package surveyor

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/prometheus/client_golang/prometheus"
	ptu "github.com/prometheus/client_golang/prometheus/testutil"
)

// barrier holds each caller of wait until n of them wait at once. A caller that
// is alone gives up after a second, and wait returns false.
type barrier struct {
	n       int32
	waiting atomic.Int32
	open    chan struct{}
}

func newBarrier(n int32) *barrier {
	return &barrier{n: n, open: make(chan struct{})}
}

func (b *barrier) wait() bool {
	if b.waiting.Add(1) == b.n {
		close(b.open)
	}
	select {
	case <-b.open:
		return true
	case <-time.After(time.Second):
		return false
	}
}

// barrierProvider makes Get or the Close of its connections wait for a barrier.
type barrierProvider struct {
	ConnProvider
	get, close *barrier
	alone      atomic.Bool // a call was not joined by the others
}

// wrappedConn is a Conn that can be embedded next to its method Conn.
type wrappedConn = Conn

type barrierCloseConn struct {
	wrappedConn
	p *barrierProvider
}

func (p *barrierProvider) Get(cfg *NatsContext) (Conn, error) {
	if p.get != nil && !p.get.wait() {
		p.alone.Store(true)
	}
	conn, err := p.ConnProvider.Get(cfg)
	if err != nil || p.close == nil {
		return conn, err
	}
	return &barrierCloseConn{conn, p}, nil
}

func (c *barrierCloseConn) Close() {
	if !c.p.close.wait() {
		c.p.alone.Store(true)
	}
	c.wrappedConn.Close()
}

// testListenerManager lets a test run against both managers.
type testListenerManager struct {
	set     func(id string) error
	stop    func()
	running *Gauge
}

func newTestListenerManagers(t *testing.T, s *server.Server, provider func(ConnProvider) ConnProvider) map[string]testListenerManager {
	t.Helper()
	opts := getTestOptions()
	opts.Credentials = ""
	opts.URLs = s.ClientURL()
	newProvider := func() ConnProvider { return provider(newSurveyorConnPool(opts, prometheus.NewRegistry())) }
	registry := prometheus.NewRegistry()
	am := NewJetStreamAdvisoryManager(newProvider(), opts.Logger, NewJetStreamAdvisoryMetrics(registry, nil))
	om := NewServiceObservationManager(newProvider(), opts.Logger, NewServiceObservationMetrics(registry, nil))
	am.Start()
	om.Start()
	t.Cleanup(am.Stop)
	t.Cleanup(om.Stop)
	return map[string]testListenerManager{
		"advisories": {func(id string) error {
			return am.Set(&JSAdvisoryConfig{ID: id, AccountName: "a", Username: "app", Password: "s3cret"})
		}, am.Stop, am.metrics.jsAdvisoriesGauge},
		"observations": {func(id string) error {
			return om.Set(&ServiceObsConfig{ID: id, ServiceName: "a", Topic: "a.topic", Username: "app", Password: "s3cret"})
		}, om.Stop, om.metrics.observationsGauge},
	}
}

// Two Sets of the same ID that overlap leave one listener. A second one would
// count every message again, and keep running after the manager stopped.
func TestListenerManager_OverlappingSets(t *testing.T) {
	s := runUserPassServer(t, "app", "s3cret")
	for name, m := range newTestListenerManagers(t, s, func(p ConnProvider) ConnProvider {
		return &barrierProvider{ConnProvider: p, get: newBarrier(2)}
	}) {
		errs := make(chan error, 2)
		for range 2 {
			go func() { errs <- m.set("id") }()
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatalf("%s: set: %v", name, err)
			}
		}
		if got := ptu.ToFloat64(m.running); got != 1 {
			t.Errorf("%s: %v listeners running, want 1", name, got)
		}
		m.stop()
		eventually(t, func() (string, error) {
			if n := s.NumClients(); n != 0 {
				return name + ": waiting for the connections to close", fmt.Errorf("%d still open", n)
			}
			return "", nil
		}, defaultWaitFor, 10*time.Millisecond)
	}
}

// Closing a connection waits while nats.go dials for it, so a manager must not
// stop its listeners one after another.
func TestListenerManager_StopsListenersConcurrently(t *testing.T) {
	s := runUserPassServer(t, "app", "s3cret")
	var providers []*barrierProvider
	for name, m := range newTestListenerManagers(t, s, func(p ConnProvider) ConnProvider {
		bp := &barrierProvider{ConnProvider: p, close: newBarrier(3)}
		providers = append(providers, bp)
		return bp
	}) {
		for i := range 3 {
			if err := m.set(fmt.Sprint(i)); err != nil {
				t.Fatalf("%s: set: %v", name, err)
			}
		}
		m.stop()
	}
	for _, p := range providers {
		if p.alone.Load() {
			t.Error("a listener was stopped alone, not with the others")
		}
	}
}

// stopRaceProvider holds the second Get, and the Close of the first connection,
// until released.
type stopRaceProvider struct {
	ConnProvider
	gets                      atomic.Int32
	getting, closing          chan struct{}
	releaseGet, releaseClosed chan struct{}
}

type stopRaceConn struct {
	wrappedConn
	p *stopRaceProvider
}

func (p *stopRaceProvider) Get(cfg *NatsContext) (Conn, error) {
	first := p.gets.Add(1) == 1
	if !first {
		close(p.getting)
		<-p.releaseGet
	}
	conn, err := p.ConnProvider.Get(cfg)
	if err != nil || !first {
		return conn, err
	}
	return &stopRaceConn{conn, p}, nil
}

func (c *stopRaceConn) Close() {
	close(c.p.closing)
	<-c.p.releaseClosed
	c.wrappedConn.Close()
}

// A listener that starts while its manager stops is stopped by Set. It must not
// be subtracted twice from the number of running listeners.
func TestListenerManager_SetDuringStop(t *testing.T) {
	s := runUserPassServer(t, "app", "s3cret")
	var order []*stopRaceProvider // advisories first
	managers := newTestListenerManagers(t, s, func(p ConnProvider) ConnProvider {
		rp := &stopRaceProvider{
			ConnProvider: p,
			getting:      make(chan struct{}), closing: make(chan struct{}),
			releaseGet: make(chan struct{}), releaseClosed: make(chan struct{}),
		}
		order = append(order, rp)
		return rp
	})
	for i, name := range []string{"advisories", "observations"} {
		m, p := managers[name], order[i]
		if err := m.set("running"); err != nil {
			t.Fatalf("%s: set: %v", name, err)
		}
		setErr := make(chan error, 1)
		go func() { setErr <- m.set("starting") }()
		<-p.getting

		stopped := make(chan struct{})
		go func() {
			m.stop()
			close(stopped)
		}()
		<-p.closing
		close(p.releaseGet)
		eventually(t, func() (string, error) {
			if got := ptu.ToFloat64(m.running); got != 1 {
				return name + ": waiting for the second listener to start", fmt.Errorf("%v running", got)
			}
			return "", nil
		}, defaultWaitFor, time.Millisecond)
		close(p.releaseClosed)
		<-stopped
		if err := <-setErr; err == nil {
			t.Errorf("%s: Set succeeded on a stopped manager", name)
		}
		if got := ptu.ToFloat64(m.running); got != 0 {
			t.Errorf("%s: %v listeners running after the stop, want 0", name, got)
		}
	}
}
