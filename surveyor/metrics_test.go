package surveyor

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/prometheus/client_golang/prometheus"
	ptu "github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
)

var testMetricInfoLabels = prometheus.Labels{"foo": "bar"}

func assertMetricInfos(t *testing.T, infos []MetricInfo) {
	t.Helper()

	if len(infos) == 0 {
		t.Fatal("error getting metric infos: infos is empty")
	}

	for _, info := range infos {
		if info.Name() == "" {
			t.Fatalf("error getting metric infos: name is empty: %s", info.Name())
		}
		if info.Help() == "" {
			t.Fatalf("error getting metric infos: help is empty: %s", info.Name())
		}
		if info.Type() == dto.MetricType_UNTYPED {
			t.Fatalf("error getting metric infos: type is untyped: %s", info.Name())
		}
		if info.Desc() == nil {
			t.Fatalf("error getting metric infos: desc is nil: %s", info.Name())
		}

		labels := info.ConstLabels()
		if len(labels) != 1 {
			t.Fatalf("error getting metric infos: expected 1 label, got %d: %s", len(labels), info.Name())
		}
		if labels["foo"] != "bar" {
			t.Fatalf("error getting metric infos: expected label foo=bar, got %+v: %s", labels, info.Name())
		}
	}
}

// Forgetting a directory drops the files under it, not those of a directory
// that merely shares its name as a prefix.
func TestConfigErrors_ForgetDirectory(t *testing.T) {
	c := newConfigErrors(newGauge("failed_configs", "Number of failed configs", nil))
	for _, path := range []string{filepath.Join("dir", "a.json"), filepath.Join("dir", "sub", "b.json"), filepath.Join("dir2", "c.json")} {
		c.record(path, errors.New("invalid config"))
	}
	c.forget("dir")
	if got := ptu.ToFloat64(c.gauge); got != 1 {
		t.Fatalf("failed configs after forgetting dir = %v, want 1", got)
	}
}

// barrierConn reports connected if all IsConnected calls are in flight at once.
type barrierConn struct {
	*pooledNatsConn // nil, only IsConnected is called
	*barrier
}

func (c *barrierConn) IsConnected() bool { return c.wait() }

// IsConnected waits while nats.go dials a reconnect, so a scrape must not check
// the listeners' connections one after another.
func TestCollectConnected(t *testing.T) {
	conn := &barrierConn{barrier: newBarrier(3)}
	gauge := newGaugeVec("listener_connected", "Whether a listener is connected", nil, []string{"listener_id", "account"})
	// a listener ID is a file path, which need not be valid UTF-8, and two
	// series with the same labels fail the whole scrape
	listeners := []listenerConn{{conn, "a", "acc"}, {conn, "\xfe", "acc"}, {conn, "\xff", "\xff"}}
	ch := make(chan prometheus.Metric, len(listeners))
	collectConnected(ch, gauge, listeners)
	close(ch)
	ids := map[string]bool{}
	for m := range ch {
		var out dto.Metric
		if err := m.Write(&out); err != nil {
			t.Fatalf("write metric: %v", err)
		}
		if out.GetGauge().GetValue() != 1 {
			t.Errorf("%v: connection was checked alone, not with the others", out.GetLabel())
		}
		for _, label := range out.GetLabel() {
			if !utf8.ValidString(label.GetValue()) {
				t.Errorf("label %s = %q is not valid UTF-8", label.GetName(), label.GetValue())
			}
			if label.GetName() == "listener_id" {
				if ids[label.GetValue()] {
					t.Errorf("two listeners share listener_id %q", label.GetValue())
				}
				ids[label.GetValue()] = true
			}
		}
	}
}

// blockedConn is a connection that nats.go is dialing for.
type blockedConn struct {
	*pooledNatsConn // nil, only IsConnected is called
	release         chan struct{}
}

func (c *blockedConn) IsConnected() bool {
	<-c.release
	return true
}

// A dial can take longer than the scrape timeout of Prometheus, so one listener
// that is connecting must not hold up the scrape.
func TestCollectConnected_BlockedConn(t *testing.T) {
	conn := &blockedConn{release: make(chan struct{})}
	defer close(conn.release)
	gauge := newGaugeVec("listener_connected", "Whether a listener is connected", nil, []string{"listener_id", "account"})
	ch := make(chan prometheus.Metric, 1)
	done := make(chan struct{})
	go func() {
		collectConnected(ch, gauge, []listenerConn{{conn, "a", "acc"}})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(defaultWaitFor):
		t.Fatal("the scrape waits for the connection")
	}
	var out dto.Metric
	if err := (<-ch).Write(&out); err != nil {
		t.Fatalf("write metric: %v", err)
	}
	if got := out.GetGauge().GetValue(); got != 0 {
		t.Errorf("connected = %v, want 0", got)
	}
}
