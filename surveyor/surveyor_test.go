// Copyright 2019-2023 The NATS Authors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package surveyor

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/nats-io/nats-server/v2/server"
	st "github.com/nats-io/nats-surveyor/test"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	ptu "github.com/prometheus/client_golang/prometheus/testutil"
	io_prometheus_client "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

// Testing constants
const (
	clientCert         = "../test/certs/client-cert.pem"
	clientKey          = "../test/certs/client-key.pem"
	serverCert         = "../test/certs/server-cert.pem"
	serverKey          = "../test/certs/server-key.pem"
	caCertFile         = "../test/certs/ca.pem"
	defaultSurveyorURL = "http://127.0.0.1:7777/metrics"
)

func httpGetSecure(url string) (*http.Response, error) {
	tlsConfig, err := parseTLSConfig(clientCert, clientKey, caCertFile)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{TLSClientConfig: tlsConfig}
	httpClient := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	return httpClient.Get(url)
}

func parseTLSConfig(certFile, keyFile, caFile string) (*tls.Config, error) {
	tlsConfig := &tls.Config{}
	caCert, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("Got error reading RootCA file: %s", err)
	}
	caCertPool := x509.NewCertPool()
	caCertPool.AppendCertsFromPEM(caCert)
	tlsConfig.RootCAs = caCertPool

	cert, err := tls.LoadX509KeyPair(
		certFile,
		keyFile)
	if err != nil {
		return nil, fmt.Errorf("Got error reading client certificates: %s", err)
	}
	tlsConfig.Certificates = []tls.Certificate{cert}
	return tlsConfig, nil
}

func httpGet(url string) (*http.Response, error) {
	httpClient := &http.Client{Timeout: 10 * time.Second}
	return httpClient.Get(url)
}

func getTestOptions() *Options {
	o := GetDefaultOptions()
	o.Credentials = st.SystemCreds
	o.Logger.SetLevel(logrus.ErrorLevel) // reduce logging noise
	return o
}

// PollSurveyorEndpoint polls a surveyor endpoint for data
func PollSurveyorEndpoint(t *testing.T, url string, secure bool, expectedRc int) (string, error) {
	t.Helper()
	var resp *http.Response
	var err error

	if secure {
		resp, err = httpGetSecure(url)
	} else {
		resp, err = httpGet(url)
	}
	if err != nil {
		return "", fmt.Errorf("error from get: %v", err)
	}
	defer resp.Body.Close()

	rc := resp.StatusCode
	if rc != expectedRc {
		return "", fmt.Errorf("expected a %d response, got %d", expectedRc, rc)
	}
	if rc != 200 {
		return "", nil
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("got an error reading the body: %v", err)
	}
	return string(body), nil
}

func pollAndCheckDefault(t *testing.T, result string) string {
	t.Helper()
	results, err := PollSurveyorEndpoint(t, defaultSurveyorURL, false, http.StatusOK)
	if err != nil {
		t.Fatalf("Error polling surveyor: %s", err)
	}
	if !strings.Contains(results, result) {
		t.Fatalf("Response does not contain expected data: %s", result)
	}
	return results
}

func TestSurveyor_Basic(t *testing.T) {
	sc := st.NewSuperCluster(t)
	defer sc.Shutdown()
	checkOutput := func(t *testing.T, output string) {
		t.Helper()
		// check for route output
		if !strings.Contains(output, "nats_core_route_recv_msg_count") {
			t.Fatalf("invalid output, missing 'nats_core_route_recv_msg_count':  %v\n", output)
		}
		// check for gateway output
		if !strings.Contains(output, "nats_core_gateway_sent_bytes") {
			t.Fatalf("invalid output, missing 'nats_core_gateway_sent_bytes':  %v\n", output)
		}
		if !strings.Contains(output, "server_name") {
			t.Fatalf("invalid output, missing 'server_name':  %v\n", output)
		}
		if !strings.Contains(output, "server_cluster") {
			t.Fatalf("invalid output, missing 'server_cluster':  %v\n", output)
		}
		if !strings.Contains(output, "server_id") {
			t.Fatalf("invalid output, missing 'server_id':  %v\n", output)
		}
		if !strings.Contains(output, "server_gateway_name") {
			t.Fatalf("invalid output, missing 'server_gateway_name':  %v\n", output)
		}
		if !strings.Contains(output, "server_gateway_name_id") {
			t.Fatalf("invalid output, missing 'server_gateway_name_id':  %v\n", output)
		}
		if !strings.Contains(output, "server_route_name") {
			t.Fatalf("invalid output, missing 'server_route_name':  %v\n", output)
		}
		if !strings.Contains(output, "server_route_name_id") {
			t.Fatalf("invalid output, missing 'server_route_name_id':  %v\n", output)
		}
		if !strings.Contains(output, "nats_survey_surveyed_count 3") {
			t.Fatalf("invalid output, missing 'nats_survey_surveyed_count 3':  %v\n", output)
		}
	}

	testOpts := getTestOptions()
	testOpts.URLs = sc.ClientURL()
	t.Run("with 3 expected servers", func(t *testing.T) {
		testOpts.ExpectedServers = 3
		s, err := NewSurveyor(testOpts)
		if err != nil {
			t.Fatalf("couldn't create surveyor: %v", err)
		}
		if err = s.Start(); err != nil {
			t.Fatalf("start error: %v", err)
		}
		defer s.Stop()

		// poll and check for basic core NATS output
		output := pollAndCheckDefault(t, "nats_core_mem_bytes")

		checkOutput(t, output)
	})

	t.Run("with unlimited expected servers", func(t *testing.T) {
		testOpts.ExpectedServers = -1
		testOpts.ServerResponseWait = 100 * time.Millisecond
		s, err := NewSurveyor(testOpts)
		if err != nil {
			t.Fatalf("couldn't create surveyor: %v", err)
		}
		if err = s.Start(); err != nil {
			t.Fatalf("start error: %v", err)
		}
		defer s.Stop()

		// poll and check for basic core NATS output
		output := pollAndCheckDefault(t, "nats_core_mem_bytes")

		if !strings.Contains(output, "nats_survey_expected_count -1") {
			t.Fatalf("invalid output:  %v\n", output)
		}
		checkOutput(t, output)
	})
}

func TestSurveyor_StartTwice(t *testing.T) {
	sc := st.NewSuperCluster(t)
	defer sc.Shutdown()

	opts := getTestOptions()
	opts.URLs = sc.ClientURL()
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	s.Lock()
	statzConn := s.conn.Conn()
	s.Unlock()
	s.Stop()
	if !statzConn.IsClosed() {
		t.Fatal("Stop left the statz connection open")
	}
	if err = s.Start(); err != nil {
		t.Fatalf("second start error: %v", err)
	}
	s.Stop()
}

// The statz connection never gives up reconnecting, so starting a running
// Surveyor must keep it rather than replace it.
func TestSurveyor_StartWhileReconnecting(t *testing.T) {
	ns := st.NewSingleServer(t)
	defer ns.Shutdown()

	opts := getTestOptions()
	opts.URLs = ns.ClientURL()
	opts.DisableHTTPServer = true
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()
	s.Lock()
	statzConn := s.conn.Conn()
	s.Unlock()

	ns.Shutdown()
	eventually(t, func() (string, error) {
		if statzConn.IsConnected() {
			return "waiting for disconnect", fmt.Errorf("status %v", statzConn.Status())
		}
		return "", nil
	}, 5*time.Second, 10*time.Millisecond)
	if err = s.Start(); err != nil {
		t.Fatalf("start while reconnecting: %v", err)
	}
	if statzConn.IsClosed() {
		t.Fatal("Start closed the reconnecting statz connection")
	}
}

// A password rotated on the server and rolled back makes it reject the
// credentials for a while. Nothing replaces a closed pooled connection, so it
// must keep retrying.
func TestSurveyor_PooledConnSurvivesAuthorizationViolation(t *testing.T) {
	confFile := filepath.Join(t.TempDir(), "server.conf")
	writeConf := func(pass string) {
		t.Helper()
		conf := fmt.Sprintf("listen: 127.0.0.1:-1\nauthorization { users: [ { user: app, password: %q } ] }\n", pass)
		if err := os.WriteFile(confFile, []byte(conf), 0o600); err != nil {
			t.Fatalf("write server config: %v", err)
		}
	}
	writeConf("s3cret")
	serverOpts, err := server.ProcessConfigFile(confFile)
	if err != nil {
		t.Fatalf("process server config: %v", err)
	}
	serverOpts.NoLog, serverOpts.NoSigs = true, true
	ns, err := server.NewServer(serverOpts)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	go ns.Start()
	if !ns.ReadyForConnections(10 * time.Second) {
		t.Fatal("server not ready")
	}
	defer ns.Shutdown()
	reload := func(pass string) {
		t.Helper()
		writeConf(pass)
		if err := ns.Reload(); err != nil {
			t.Fatalf("reload server: %v", err)
		}
	}

	opts := getTestOptions()
	opts.URLs = ns.ClientURL()
	opts.NATSOpts = []nats.Option{nats.ReconnectWait(50 * time.Millisecond)}
	conn, err := newSurveyorConnPool(opts, prometheus.NewRegistry()).Get(&NatsContext{Username: "app", Password: "s3cret"})
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	defer conn.Close()
	nc := conn.Conn()
	if nc.Opts.MaxReconnect != -1 {
		t.Fatalf("MaxReconnect = %d, want -1", nc.Opts.MaxReconnect)
	}

	reload("rotated")
	eventually(t, func() (string, error) {
		if nc.IsConnected() {
			return "waiting for the server to reject the credentials", fmt.Errorf("status %v", nc.Status())
		}
		return "", nil
	}, 5*time.Second, 10*time.Millisecond)
	// without IgnoreAuthErrorAbort nats.go closes on the second rejection,
	// within one ReconnectWait plus jitter
	time.Sleep(time.Second)
	if nc.IsClosed() {
		t.Fatalf("connection closed while credentials were rejected: %v", nc.LastError())
	}

	reload("s3cret")
	eventually(t, func() (string, error) {
		if !nc.IsConnected() {
			return "waiting for reconnect", fmt.Errorf("status %v", nc.Status())
		}
		return "", nil
	}, 5*time.Second, 10*time.Millisecond)
}

// recoveryServer runs a server from a config file on a fixed port, so that it
// can be stopped, restarted and reloaded under a running surveyor.
type recoveryServer struct {
	t        *testing.T
	confFile string
	port     int
	s        *server.Server
}

func newRecoveryServer(t *testing.T, appPassword string) *recoveryServer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("could not pick a port: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()

	rs := &recoveryServer{t: t, confFile: filepath.Join(t.TempDir(), "server.conf"), port: port}
	rs.writeConf(appPassword)
	return rs
}

func (rs *recoveryServer) writeConf(appPassword string) {
	rs.t.Helper()
	conf := fmt.Sprintf(`
listen: 127.0.0.1:%d
system_account: sys
accounts {
  app: { users: [{user: app, password: %q}] }
  sys: { users: [{user: sys, password: sys}] }
}
`, rs.port, appPassword)
	if err := os.WriteFile(rs.confFile, []byte(conf), 0o600); err != nil {
		rs.t.Fatalf("could not write server config: %v", err)
	}
}

func (rs *recoveryServer) start() {
	rs.t.Helper()
	opts, err := server.ProcessConfigFile(rs.confFile)
	if err != nil {
		rs.t.Fatalf("could not process server config: %v", err)
	}
	opts.NoLog = true
	s, err := server.NewServer(opts)
	if err != nil {
		rs.t.Fatalf("could not create server: %v", err)
	}
	go s.Start()
	if !s.ReadyForConnections(10 * time.Second) {
		rs.t.Fatal("server not ready")
	}
	rs.s = s
}

func (rs *recoveryServer) stop() {
	if rs.s != nil {
		rs.s.Shutdown()
		rs.s.WaitForShutdown()
		rs.s = nil
	}
}

func (rs *recoveryServer) url() string {
	return fmt.Sprintf("nats://127.0.0.1:%d", rs.port)
}

func newRecoverySurveyor(t *testing.T, rs *recoveryServer, jsDir, obsDir string, more ...func(*Options)) *Surveyor {
	t.Helper()
	opts := getTestOptions()
	opts.Credentials = ""
	opts.NATSUser = "sys"
	opts.NATSPassword = "sys"
	opts.URLs = rs.url()
	opts.JetStreamConfigDir = jsDir
	opts.ObservationConfigDir = obsDir
	opts.NATSOpts = []nats.Option{nats.ReconnectWait(50 * time.Millisecond)}
	for _, o := range more {
		o(opts)
	}
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err := s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	return s
}

// The server is down when the config files are loaded, and rejects the
// credentials once it is back. The log has to show the rejection, which needs an
// operator, and not only the outage that came first. Once the server accepts the
// credentials, the listeners have to receive without their files being touched.
func TestListenerRecovery_RejectionAfterOutage(t *testing.T) {
	rs := newRecoveryServer(t, "old")
	rs.start()
	defer rs.stop()

	jsDir, obsDir := t.TempDir(), t.TempDir()
	logger, logs := logtest.NewNullLogger()
	s := newRecoverySurveyor(t, rs, jsDir, obsDir, func(o *Options) { o.Logger = logger })
	defer s.Stop()

	rs.stop()
	if err := os.WriteFile(filepath.Join(jsDir, "app.json"), []byte(`{"name":"app","username":"app","password":"new"}`), 0o600); err != nil {
		t.Fatalf("could not write advisory config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(obsDir, "svc.json"), []byte(`{"name":"svc","topic":"svc.latency","username":"app","password":"new"}`), 0o600); err != nil {
		t.Fatalf("could not write observation config: %v", err)
	}
	eventually(t, func() (string, error) {
		if n := countLogs(logs, "is not connected yet"); n != 2 {
			return "waiting for the listeners to start", fmt.Errorf("%d started, want 2", n)
		}
		return "", nil
	}, 10*time.Second, 10*time.Millisecond)

	rs.start()
	// the listeners have the same credentials, so they share a connection
	rejections := func() int {
		return countLogs(logs, "could not connect with user app: nats: Authorization Violation")
	}
	eventually(t, func() (string, error) {
		if rejections() == 0 {
			return "waiting for the rejection in the log", errors.New("not logged")
		}
		return "", nil
	}, 10*time.Second, 10*time.Millisecond)
	// several more rejected attempts
	time.Sleep(500 * time.Millisecond)
	if n := rejections(); n != 1 {
		t.Errorf("rejection logged %d times, want 1", n)
	}

	rs.writeConf("new")
	if err := rs.s.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	nc, err := nats.Connect(rs.url(), nats.UserInfo("app", "new"))
	if err != nil {
		t.Fatalf("app connect: %v", err)
	}
	defer nc.Close()
	// neither message can be parsed, which the listeners count
	advisories := s.JetStreamAdvisoryManager().metrics.jsAdvisoryParseErrorCtr.WithLabelValues("app")
	observations := s.ServiceObservationManager().metrics.invalidObservationsReceived.WithLabelValues("svc", "")
	eventually(t, func() (string, error) {
		for _, subject := range []string{"$JS.EVENT.ADVISORY.TEST", "svc.latency"} {
			if err := nc.Publish(subject, []byte("invalid")); err != nil {
				return "publishing", err
			}
		}
		if a, o := ptu.ToFloat64(advisories), ptu.ToFloat64(observations); a == 0 || o == 0 {
			return "waiting for both listeners to receive", fmt.Errorf("received %v advisories and %v observations", a, o)
		}
		return "", nil
	}, 10*time.Second, 50*time.Millisecond)
}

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

// On macOS and BSD, fsnotify can report a deleted file as the creation of ".",
// or as the removal of a file without a name. The first would load every JSON
// file below the working directory, which has valid ones here, and the second
// would stop every listener whose config has an absolute path.
func TestSurveyor_WatchersIgnoreStrayEvents(t *testing.T) {
	js := st.NewJetStreamServer(t)
	defer js.Shutdown()

	opts := getTestOptions()
	opts.URLs = js.ClientURL()
	opts.DisableHTTPServer = true
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err := s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	am, om := s.JetStreamAdvisoryManager(), s.ServiceObservationManager()
	path := filepath.Join(t.TempDir(), "a.json")
	if err := am.Set(&JSAdvisoryConfig{ID: path, AccountName: "a", Username: "a", Password: "a"}); err != nil {
		t.Fatalf("set advisory: %v", err)
	}
	if err := om.Set(&ServiceObsConfig{ID: path, ServiceName: "a", Topic: "a.topic", Username: "a", Password: "a"}); err != nil {
		t.Fatalf("set observation: %v", err)
	}
	for _, event := range []fsnotify.Event{{Name: ".", Op: fsnotify.Create}, {Op: fsnotify.Remove}} {
		for name, handle := range map[string]func(fsnotify.Event) error{"advisories": s.jsAdvisoryFSWatcher.handleWatcherEvent, "observations": s.serviceObsFSWatcher.handleWatcherEvent} {
			if err := handle(event); err != nil {
				t.Errorf("%s: event %v: %v", name, event, err)
			}
		}
		advs, obs := am.ConfigMap(), om.ConfigMap()
		if len(advs) != 1 || advs[path] == nil || len(obs) != 1 || obs[path] == nil {
			t.Errorf("after event %v: %d advisories and %d observations, want only %s", event, len(advs), len(obs), path)
		}
	}
}

func TestSurveyor_Account(t *testing.T) {
	sc := st.NewSuperCluster(t)
	defer sc.Shutdown()

	opt := getTestOptions()
	opt.URLs = sc.ClientURL()
	opt.Accounts = true
	opt.ExpectedServers = 3
	s, err := NewSurveyor(opt)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}

	defer s.Stop()

	output, err := PollSurveyorEndpoint(t, "http://127.0.0.1:7777/metrics", false, http.StatusOK)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"nats_core_account_count",
		"nats_core_account_conn_count",
		"nats_core_account_total_conn_count",
		"nats_core_account_leaf_count",
		"nats_core_account_sub_count",
		"nats_core_account_slow_consumer_count",
		"nats_core_account_bytes_sent",
		"nats_core_account_bytes_recv",
		"nats_core_account_msgs_sent",
		"nats_core_account_msgs_recv",
		"nats_core_account_jetstream_enabled",
		"nats_core_account_jetstream_stream_count",
	}
	for _, m := range want {
		if !strings.Contains(output, m) {
			t.Logf("output: %s", output)
			t.Fatalf("missing: %s", m)
		}
	}
}

func TestSurveyor_Gatewayz(t *testing.T) {
	sc := st.NewSuperCluster(t)
	defer sc.Shutdown()

	opt := getTestOptions()
	opt.URLs = sc.ClientURL()
	opt.Gatewayz = true
	opt.ExpectedServers = 3
	s, err := NewSurveyor(opt)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}

	defer s.Stop()

	output, err := PollSurveyorEndpoint(t, "http://127.0.0.1:7777/metrics", false, http.StatusOK)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"nats_core_gatewayz_inbound_gateway_configured",
		"nats_core_gatewayz_inbound_gateway_conn_idle_seconds",
		"nats_core_gatewayz_inbound_gateway_conn_in_bytes",
		"nats_core_gatewayz_inbound_gateway_conn_in_msgs",
		"nats_core_gatewayz_inbound_gateway_conn_last_activity_seconds",
		"nats_core_gatewayz_inbound_gateway_conn_out_bytes",
		"nats_core_gatewayz_inbound_gateway_conn_out_msgs",
		"nats_core_gatewayz_inbound_gateway_conn_pending_bytes",
		"nats_core_gatewayz_inbound_gateway_conn_rtt",
		"nats_core_gatewayz_inbound_gateway_conn_subscriptions",
		"nats_core_gatewayz_inbound_gateway_conn_uptime_seconds",
		"nats_core_gatewayz_outbound_gateway_configured",
		"nats_core_gatewayz_outbound_gateway_conn_idle_seconds",
		"nats_core_gatewayz_outbound_gateway_conn_in_bytes",
		"nats_core_gatewayz_outbound_gateway_conn_in_msgs",
		"nats_core_gatewayz_outbound_gateway_conn_last_activity_seconds",
		"nats_core_gatewayz_outbound_gateway_conn_out_bytes",
		"nats_core_gatewayz_outbound_gateway_conn_out_msgs",
		"nats_core_gatewayz_outbound_gateway_conn_pending_bytes",
		"nats_core_gatewayz_outbound_gateway_conn_rtt",
		"nats_core_gatewayz_outbound_gateway_conn_subscriptions",
		"nats_core_gatewayz_outbound_gateway_conn_uptime_seconds",
	}
	for _, m := range want {
		if !strings.Contains(output, m) {
			t.Logf("output: %s", output)
			t.Fatalf("missing: %s", m)
		}
	}
}

func TestSurveyor_Raftz(t *testing.T) {

	sc := st.NewJetStreamCluster(t)
	defer sc.Shutdown()

	opt := getTestOptions()
	opt.URLs = sc.ClientURL()
	opt.Credentials = ""
	opt.NATSUser = "admin"
	opt.NATSPassword = "s3cr3t!"
	opt.ExpectedServers = 3
	opt.Raftz = true
	s, err := NewSurveyor(opt)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}

	defer s.Stop()

	output, err := PollSurveyorEndpoint(t, "http://127.0.0.1:7777/metrics", false, http.StatusOK)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"nats_core_raftz_meta_committed",
		"nats_core_raftz_meta_applied",
		"nats_core_raftz_meta_pindex",
	}
	for _, m := range want {
		if !strings.Contains(output, m) {
			t.Logf("output: %s", output)
			t.Fatalf("missing: %s", m)
		}
	}
}

func TestSurveyor_AccountJetStreamAssets(t *testing.T) {
	sc := st.NewJetStreamCluster(t)
	defer sc.Shutdown()

	opt := getTestOptions()
	opt.URLs = sc.ClientURL()
	opt.Credentials = ""
	opt.NATSUser = "admin"
	opt.NATSPassword = "s3cr3t!"
	opt.Accounts = true
	opt.ExpectedServers = 3
	s, err := NewSurveyor(opt)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	nc := sc.Clients[0]
	js, err := nc.JetStream()
	if err != nil {
		t.Fatalf("Error creating JetStream context: %s", err)
	}
	// create 10 streams, half of them with replicas
	for i := 0; i < 5; i++ {
		_, err = js.AddStream(&nats.StreamConfig{Name: fmt.Sprintf("single%d", i), Subjects: []string{fmt.Sprintf("SINGLE.%d", i)}})
		if err != nil {
			t.Fatalf("Error adding stream: %s", err)
		}
		_, err = js.AddStream(&nats.StreamConfig{Name: fmt.Sprintf("repl%d", i), Subjects: []string{fmt.Sprintf("REPL.%d", i)}, Replicas: 3})
		if err != nil {
			t.Fatalf("Error adding stream: %s", err)
		}
	}

	// create 15 consumers, 3 variants
	for i := 0; i < 5; i++ {
		// non-replicated consumer on non-replicated stream
		_, err = js.AddConsumer("single1", &nats.ConsumerConfig{Durable: fmt.Sprintf("singlecons_%d", i)})
		if err != nil {
			t.Fatalf("Error adding consumer: %s", err)
		}
		// consumer with replicas on stream with replicas
		_, err = js.AddConsumer("repl1", &nats.ConsumerConfig{Durable: fmt.Sprintf("replcons_%d", i), Replicas: 3})
		if err != nil {
			t.Fatalf("Error adding consumer: %s", err)
		}
		// non-replicated consumer on stream with replicas
		_, err = js.AddConsumer("repl2", &nats.ConsumerConfig{Durable: fmt.Sprintf("singleonrepl_%d", i), Replicas: 1})
		if err != nil {
			t.Fatalf("Error adding consumer: %s", err)
		}
	}

	output, err := PollSurveyorEndpoint(t, "http://127.0.0.1:7777/metrics", false, http.StatusOK)
	if err != nil {
		t.Fatal(err)
	}

	want := []*regexp.Regexp{
		regexp.MustCompile(`nats_core_account_bytes_recv`),
		regexp.MustCompile(`nats_core_account_bytes_sent`),
		regexp.MustCompile(`nats_core_account_conn_count`),
		regexp.MustCompile(`nats_core_account_count`),
		regexp.MustCompile(`nats_core_account_jetstream_enabled`),
		regexp.MustCompile(`nats_core_account_jetstream_stream_count\{account="JS",account_name="[^"]+"} 10`),
		regexp.MustCompile(`nats_core_account_jetstream_consumer_count\{account="JS",account_name="[^"]+",raft_group="[^"]+",stream="repl1"} 5`),
		regexp.MustCompile(`nats_core_account_jetstream_consumer_count\{account="JS",account_name="[^"]+",raft_group="[^"]+",stream="repl2"} 5`),
		regexp.MustCompile(`nats_core_account_jetstream_consumer_count\{account="JS",account_name="[^"]+",raft_group="[^"]+",stream="single1"} 5`),
		regexp.MustCompile(`nats_core_account_jetstream_tiered_storage_used\{account="JS",account_name="[^"]+",tier="R1"}`),
		regexp.MustCompile(`nats_core_account_jetstream_tiered_storage_used\{account="JS",account_name="[^"]+",tier="R3"}`),
		regexp.MustCompile(`nats_core_account_jetstream_tiered_storage_reserved\{account="JS",account_name="[^"]+",tier="R1"}`),
		regexp.MustCompile(`nats_core_account_jetstream_tiered_storage_reserved\{account="JS",account_name="[^"]+",tier="R3"}`),
	}
	for _, m := range want {
		if !m.MatchString(output) {
			t.Logf("output: %s", output)
			t.Fatalf("missing: %s", m)
		}
	}
}

func TestSurveyor_JetStream_Server(t *testing.T) {
	sc := st.NewSuperCluster(t)
	defer sc.Shutdown()

	opt := getTestOptions()
	opt.URLs = sc.ClientURL()
	opt.Accounts = true
	opt.ExpectedServers = 3
	s, err := NewSurveyor(opt)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}

	defer s.Stop()

	output, err := PollSurveyorEndpoint(t, "http://127.0.0.1:7777/metrics", false, http.StatusOK)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"nats_core_jetstream_server_jetstream_disabled",
		"nats_core_jetstream_server_total_streams",
		"nats_core_jetstream_server_total_consumers",
		"nats_core_jetstream_server_total_stream_leaders",
		"nats_core_jetstream_server_total_consumer_leaders",
		"nats_core_jetstream_server_total_messages",
		"nats_core_jetstream_server_total_message_bytes",
		"nats_core_jetstream_server_max_memory",
		"nats_core_jetstream_server_max_storage",
	}
	for _, m := range want {
		if !strings.Contains(output, m) {
			t.Logf("output: %s", output)
			t.Fatalf("missing: %s", m)
		}
	}
}

func TestSurveyor_Reconnect(t *testing.T) {
	ns := st.NewSingleServer(t)
	defer ns.Shutdown()
	// Save the port so we can restart on the same port for reconnect.
	srvAddr := ns.Addr().(*net.TCPAddr)

	opts := getTestOptions()
	opts.URLs = ns.ClientURL()
	opts.ExpectedServers = 1
	opts.PollTimeout = time.Second
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	// poll and check for basic core NATS output
	pollAndCheckDefault(t, "nats")

	// shutdown the server
	ns.Shutdown()

	time.Sleep(time.Second * 2)

	pollAndCheckDefault(t, "nats_up 0")

	// restart the server on the same port so surveyor can reconnect
	ns = st.NewSingleServerOnPort(t, srvAddr.Port)
	defer ns.Shutdown()

	// poll and check for basic core NATS output, the next server should
	for i := 0; i < 5; i++ {
		var results string
		results, err = PollSurveyorEndpoint(t, defaultSurveyorURL, false, http.StatusOK)
		if err == nil || strings.Contains(results, "nats_up 1") {
			break
		}
		time.Sleep(1 * time.Second)
	}
	if err != nil {
		t.Fatalf("Reconnect failed: %v.", err)
	}
}

// fsnotify stops delivering events until a reported error is received, so the
// config watchers must keep reading their Errors channel.
func TestSurveyor_ConfigWatchersReadErrors(t *testing.T) {
	js := st.NewJetStreamServer(t)
	defer js.Shutdown()

	opts := getTestOptions()
	opts.URLs = js.ClientURL()
	opts.DisableHTTPServer = true
	opts.JetStreamConfigDir = t.TempDir()
	opts.ObservationConfigDir = t.TempDir()
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	s.jsAdvisoryFSWatcher.Lock()
	advErrors := s.jsAdvisoryFSWatcher.watcher.Errors
	s.jsAdvisoryFSWatcher.Unlock()
	s.serviceObsFSWatcher.Lock()
	obsErrors := s.serviceObsFSWatcher.watcher.Errors
	s.serviceObsFSWatcher.Unlock()

	for name, errs := range map[string]chan error{"advisories": advErrors, "observations": obsErrors} {
		// a second error is only received if the watcher keeps running
		for range 2 {
			select {
			case errs <- errors.New("injected watcher error"):
			case <-time.After(5 * time.Second):
				t.Fatalf("%s watcher did not receive the error", name)
			}
		}
	}

	// configs written afterwards must still load; waiting for them also orders
	// the injected sends before fsnotify closes Errors when the watchers stop
	advFile := filepath.Join(opts.JetStreamConfigDir, "c.json")
	obsFile := filepath.Join(opts.ObservationConfigDir, "c.json")
	for path, content := range map[string]string{advFile: `{"name":"global"}`, obsFile: `{"name":"svc","topic":"svc.topic"}`} {
		tmp := filepath.Join(t.TempDir(), "c.json")
		if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatalf("move config: %v", err)
		}
	}
	eventually(t, func() (string, error) {
		_, adv := s.JetStreamAdvisoryManager().ConfigMap()[advFile]
		_, obs := s.ServiceObservationManager().ConfigMap()[obsFile]
		if !adv || !obs {
			return "waiting for configs written after the errors", fmt.Errorf("advisory loaded: %v, observation loaded: %v", adv, obs)
		}
		return "", nil
	}, defaultWaitFor, defaultTick)
}

func TestSurveyor_ClientTLSFail(t *testing.T) {
	ns := st.StartServer(t, "../test/r1s1.conf")
	st.ConnectAndVerify(t, ns.ClientURL(), nats.UserCredentials("../test/myuser.creds"))
	defer ns.Shutdown()

	opts := getTestOptions()
	opts.URLs = ns.ClientURL()
	opts.CaFile = caCertFile
	opts.CertFile = clientCert
	opts.KeyFile = clientKey

	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	err = s.Start()
	defer s.Stop()

	if err == nil {
		t.Fatalf("Connected to a server that required TLS")
	}
}

func TestSurveyor_ClientTLS(t *testing.T) {
	ns := st.StartServer(t, "../test/tls.conf")
	defer ns.Shutdown()
	t.Run("pass cert and key files", func(t *testing.T) {
		opts := getTestOptions()
		opts.URLs = ns.ClientURL()
		opts.CaFile = caCertFile
		opts.CertFile = clientCert
		opts.KeyFile = clientKey

		s, err := NewSurveyor(opts)
		if err != nil {
			t.Fatalf("couldn't create surveyor: %v", err)
		}
		if err = s.Start(); err != nil {
			t.Fatalf("start error: %v", err)
		}
		defer s.Stop()

		pollAndCheckDefault(t, "nats_core_mem_bytes")
	})
	t.Run("pass tls config", func(t *testing.T) {
		tlsConfig, err := parseTLSConfig(clientCert, clientKey, caCertFile)
		if err != nil {
			t.Fatalf("Error parsing TLS config: %s", err)
		}

		opts := getTestOptions()
		opts.URLs = ns.ClientURL()
		opts.NATSOpts = []nats.Option{nats.Secure(tlsConfig)}

		s, err := NewSurveyor(opts)
		if err != nil {
			t.Fatalf("couldn't create surveyor: %v", err)
		}
		if err = s.Start(); err != nil {
			t.Fatalf("start error: %v", err)
		}
		defer s.Stop()

		pollAndCheckDefault(t, "nats_core_mem_bytes")
	})
}

func TestSurveyor_HTTPS(t *testing.T) {
	sc := st.NewSuperCluster(t)
	defer sc.Shutdown()

	opts := getTestOptions()
	opts.URLs = sc.ClientURL()
	opts.HTTPCaFile = caCertFile
	opts.HTTPCertFile = serverCert
	opts.HTTPKeyFile = serverKey

	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	// Check that we CANNOT connect with http
	if _, err = PollSurveyorEndpoint(t, defaultSurveyorURL, false, http.StatusOK); err == nil {
		t.Fatalf("didn't receive an error")
	}
	// Check that we CAN connect with https
	if _, err = PollSurveyorEndpoint(t, "https://127.0.0.1:7777/metrics", true, http.StatusOK); err != nil {
		t.Fatalf("received unexpected error: %v", err)
	}
}

func TestSurveyor_UserPass(t *testing.T) {
	ns := st.NewSingleServer(t)
	defer ns.Shutdown()

	opts := getTestOptions()
	opts.URLs = ns.ClientURL()
	opts.HTTPUser = "colin"
	opts.HTTPPassword = "secret"
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	if _, err = PollSurveyorEndpoint(t, "http://colin:secret@127.0.0.1:7777/metrics", false, http.StatusOK); err != nil {
		t.Fatalf("received unexpected error: %v", err)
	}

	if _, err = PollSurveyorEndpoint(t, defaultSurveyorURL, false, http.StatusUnauthorized); err != nil {
		t.Fatalf("received unexpected error: %v", err)
	}

	if _, err = PollSurveyorEndpoint(t, "http://garbage:badpass@127.0.0.1:7777/metrics", false, http.StatusUnauthorized); err != nil {
		t.Fatalf("received unexpected error: %v", err)
	}

	if _, err = PollSurveyorEndpoint(t, "http://colin:badpass@127.0.0.1:7777/metrics", false, http.StatusUnauthorized); err != nil {
		t.Fatalf("received unexpected error: %v", err)
	}

	if _, err = PollSurveyorEndpoint(t, "http://foo:secret@127.0.0.1:7777/metrics", false, http.StatusUnauthorized); err != nil {
		t.Fatalf("received unexpected error: %v", err)
	}
}

func TestSurveyor_NoServer(t *testing.T) {
	s, err := NewSurveyor(getTestOptions())
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	err = s.Start()
	defer s.Stop()

	if err == nil {
		t.Fatalf("didn't get expected error")
	}
}

// A listener started earlier with the statz credentials leaves a connection
// that keeps retrying in the pool, which Start must not share: the statz
// connection still fails fast.
func TestSurveyor_NoServerWithListenerConn(t *testing.T) {
	ns := st.NewSingleServer(t)
	port := ns.Addr().(*net.TCPAddr).Port
	ns.Shutdown()

	opts := getTestOptions()
	opts.URLs = fmt.Sprintf("nats://127.0.0.1:%d", port)
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	am := s.JetStreamAdvisoryManager()
	am.Start()
	defer am.Stop()
	if err := am.Set(&JSAdvisoryConfig{ID: "id", AccountName: "acc", Credentials: st.SystemCreds}); err != nil {
		t.Fatalf("Set while the server is unreachable: %v", err)
	}

	err = s.Start()
	defer s.Stop()
	if err == nil {
		t.Fatal("Start succeeded without a connection")
	}
}

func TestSurveyor_NoSystemAccount(t *testing.T) {
	ns := st.StartBasicServer()
	defer ns.Shutdown()

	opts := getTestOptions()
	opts.HTTPUser = "colin"
	opts.HTTPPassword = "secret"
	opts.URLs = ns.ClientURL()
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	resp, err := httpGet("http://colin:secret@127.0.0.1:7777/metrics")
	if err != nil {
		// Connection error is acceptable — means server couldn't respond.
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	output := string(body)
	if !strings.Contains(output, "nats_survey_surveyed_count 0") {
		t.Fatalf("expected no servers surveyed without system account, got: %s", output)
	}
}

func TestSurveyor_MissingResponses(t *testing.T) {
	sc := st.NewSuperCluster(t)
	defer sc.Shutdown()

	testOpts := getTestOptions()
	testOpts.URLs = sc.ClientURL()

	t.Run("with 3 expected servers", func(t *testing.T) {
		testOpts.ExpectedServers = 3
		testOpts.PollTimeout = 300 * time.Millisecond
		s, err := NewSurveyor(testOpts)
		if err != nil {
			t.Fatalf("couldn't create surveyor: %v", err)
		}
		if err = s.Start(); err != nil {
			t.Fatalf("start error: %v", err)
		}
		defer s.Stop()
		output := pollAndCheckDefault(t, "nats_core_mem_bytes")
		if !strings.Contains(output, `nats_survey_surveyed_count 3`) {
			t.Fatalf("invalid output:  %v\n", output)
		}
		if strings.Contains(output, `nats_survey_no_replies_count`) {
			t.Fatalf("invalid output:  %v\n", output)
		}

		sc.Servers[2].Shutdown()

		// poll and check for basic core NATS output
		output = pollAndCheckDefault(t, "nats_core_mem_bytes")
		if !strings.Contains(output, `nats_survey_surveyed_count 2`) {
			t.Fatalf("invalid output:  %v\n", output)
		}
		// expect missing servers reported
		if !strings.Contains(output, `nats_survey_no_replies_count{expected="3"} 1`) {
			t.Fatalf("invalid output:  %v\n", output)
		}
	})

	t.Run("with unlimited expected servers", func(t *testing.T) {
		testOpts.ExpectedServers = -1
		testOpts.ServerResponseWait = 100 * time.Millisecond

		s, err := NewSurveyor(testOpts)
		if err != nil {
			t.Fatalf("couldn't create surveyor: %v", err)
		}
		if err = s.Start(); err != nil {
			t.Fatalf("start error: %v", err)
		}
		defer s.Stop()
		output := pollAndCheckDefault(t, "nats_core_mem_bytes")
		if !strings.Contains(output, `nats_survey_surveyed_count 2`) {
			t.Fatalf("invalid output:  %v\n", output)
		}
		if strings.Contains(output, `nats_survey_no_replies_count`) {
			t.Fatalf("invalid output:  %v\n", output)
		}

		sc.Servers[1].Shutdown()

		// poll and check for basic core NATS output
		output = pollAndCheckDefault(t, "nats_core_mem_bytes")
		if !strings.Contains(output, `nats_survey_surveyed_count 1`) {
			t.Fatalf("invalid output:  %v\n", output)
		}
		// expect missing servers reported
		if strings.Contains(output, `nats_survey_no_replies_count`) {
			t.Fatalf("invalid output:  %v\n", output)
		}
	})
}

func TestSurveyor_Concurrent(t *testing.T) {
	sc := st.NewSuperCluster(t)
	defer sc.Shutdown()

	testOptions := getTestOptions()
	testOptions.URLs = sc.ClientURL()
	testOptions.ExpectedServers = 3
	s, err := NewSurveyor(testOptions)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()
	metricFamily := "nats_core_uptime"
	metrics := make([]*io_prometheus_client.Metric, 0)
	mutex := sync.Mutex{}
	var wg sync.WaitGroup

	for range 3 {
		wg.Go(func() {
			output, err := PollSurveyorEndpoint(t, defaultSurveyorURL, false, http.StatusOK)
			if err != nil {
				t.Errorf("%v", err)
				return
			}

			metricsParser := expfmt.NewTextParser(model.UTF8Validation)
			metricFamilies, err := metricsParser.TextToMetricFamilies(strings.NewReader(output))
			if err != nil {
				t.Errorf("Error parsing metrics: %s", err)
				return
			}
			metricFamily, found := metricFamilies[metricFamily]
			if !found || len(metricFamily.Metric) == 0 {
				t.Errorf("Missing expected metric")
				return
			}

			metric := metricFamily.Metric[0]

			mutex.Lock()
			defer mutex.Unlock()
			metrics = append(metrics, metric)
		})
	}

	wg.Wait()

	if len(metrics) == 0 {
		t.Fatal("All concurrent requests failed, no metrics collected")
	}
	if len(metrics) != 3 {
		t.Fatalf("Expected 3 metric results, got %d", len(metrics))
	}

	baseVal := metrics[0]

	for _, v := range metrics {
		if *(v.Gauge.Value) != *(baseVal.Gauge.Value) {
			t.Fatalf("Expected that singleflight should have prevented concurrent polling,"+
				" and all uptime values to be the same. "+
				"Got baseVal: %v. current value: %v (GOMAXPROCS=%d)", baseVal, v, runtime.GOMAXPROCS(0))
		}
	}
}

// A config file or directory that cannot be loaded must not stop the rest of
// the config directory from loading.
func TestSurveyor_ConfigDirSkipsFailingEntries(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read the unreadable directory")
	}
	js := st.NewJetStreamServer(t)
	defer js.Shutdown()

	// each failing entry sorts before a valid one, which an aborted walk
	// would leave unloaded
	setUpDir := func(good, missingCreds string) (string, []string) {
		dir := t.TempDir()
		for name, content := range map[string]string{
			"a_invalid.json":    `{}`,
			"b_good.json":       good,
			"c_badcreds.json":   missingCreds,
			"d_good.json":       good,
			"f_sub/g_good.json": good,
		} {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatalf("create config dir: %v", err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
		}
		unreadable := filepath.Join(dir, "e_unreadable")
		if err := os.Mkdir(unreadable, 0o000); err != nil {
			t.Fatalf("create unreadable dir: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(unreadable, 0o700) })
		return dir, []string{
			filepath.Join(dir, "b_good.json"),
			filepath.Join(dir, "d_good.json"),
			filepath.Join(dir, "f_sub", "g_good.json"),
		}
	}
	advDir, wantAdv := setUpDir(`{"name":"a","username":"a","password":"a"}`, `{"name":"z","credential":"missing.creds"}`)
	obsDir, wantObs := setUpDir(`{"name":"a","topic":"a.topic","username":"a","password":"a"}`, `{"name":"z","topic":"z.topic","credential":"missing.creds"}`)

	logger, logs := logtest.NewNullLogger()
	opts := getTestOptions()
	opts.URLs = js.ClientURL()
	opts.DisableHTTPServer = true
	opts.Logger = logger
	opts.JetStreamConfigDir = advDir
	opts.ObservationConfigDir = obsDir
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	if got := slices.Sorted(maps.Keys(s.JetStreamAdvisoryManager().ConfigMap())); !slices.Equal(got, wantAdv) {
		t.Errorf("loaded advisories %v, want %v", got, wantAdv)
	}
	if got := slices.Sorted(maps.Keys(s.ServiceObservationManager().ConfigMap())); !slices.Equal(got, wantObs) {
		t.Errorf("loaded observations %v, want %v", got, wantObs)
	}
	for _, failing := range []string{
		filepath.Join(advDir, "a_invalid.json"), filepath.Join(advDir, "c_badcreds.json"), filepath.Join(advDir, "e_unreadable"),
		filepath.Join(obsDir, "a_invalid.json"), filepath.Join(obsDir, "c_badcreds.json"), filepath.Join(obsDir, "e_unreadable"),
	} {
		if !slices.ContainsFunc(logs.AllEntries(), func(e *logrus.Entry) bool {
			return e.Level == logrus.ErrorLevel && strings.Contains(e.Message, failing)
		}) {
			t.Errorf("no error logged for %s", failing)
		}
	}
	// a_invalid, c_badcreds and the unreadable directory
	if got := ptu.ToFloat64(s.JetStreamAdvisoryManager().metrics.jsAdvisoryFailedConfigs); got != 3 {
		t.Errorf("failed advisory configs = %v, want 3", got)
	}
	if got := ptu.ToFloat64(s.ServiceObservationManager().metrics.observationFailedConfigs); got != 3 {
		t.Errorf("failed observation configs = %v, want 3", got)
	}

	s.Stop()
	if got := ptu.ToFloat64(s.JetStreamAdvisoryManager().metrics.jsAdvisoryFailedConfigs) + ptu.ToFloat64(s.ServiceObservationManager().metrics.observationFailedConfigs); got != 0 {
		t.Errorf("failed configs after stop = %v, want 0", got)
	}
}

// A config file that failed to load is counted until it loads or is removed.
func TestSurveyor_FailedConfigsFollowFileChanges(t *testing.T) {
	js := st.NewJetStreamServer(t)
	defer js.Shutdown()

	opts := getTestOptions()
	opts.URLs = js.ClientURL()
	opts.DisableHTTPServer = true
	opts.JetStreamConfigDir = t.TempDir()
	opts.ObservationConfigDir = t.TempDir()
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	for _, w := range []struct {
		dir, valid    string
		failedConfigs *Gauge
	}{
		{opts.JetStreamConfigDir, `{"name":"a","username":"a","password":"a"}`, s.JetStreamAdvisoryManager().metrics.jsAdvisoryFailedConfigs},
		{opts.ObservationConfigDir, `{"name":"a","topic":"a.topic","username":"a","password":"a"}`, s.ServiceObservationManager().metrics.observationFailedConfigs},
	} {
		path := filepath.Join(w.dir, "c.json")
		write := func(content string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
		}
		waitFor := func(want float64) {
			t.Helper()
			eventually(t, func() (string, error) {
				if got := ptu.ToFloat64(w.failedConfigs); got != want {
					return fmt.Sprintf("waiting for %v failed configs in %s", want, w.dir), fmt.Errorf("got %v", got)
				}
				return "", nil
			}, 5*time.Second, 10*time.Millisecond)
		}
		write(`{}`)
		waitFor(1)
		write(w.valid)
		waitFor(0)
		write(`{}`)
		waitFor(1)
		if err := os.Remove(path); err != nil {
			t.Fatalf("remove config: %v", err)
		}
		waitFor(0)

		// renaming a file away is the usual way to disable it
		write(`{}`)
		waitFor(1)
		if err := os.Rename(path, path+".disabled"); err != nil {
			t.Fatalf("rename config: %v", err)
		}
		waitFor(0)

		// a directory moved away takes its files along
		sub := filepath.Join(w.dir, "sub")
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatalf("create dir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(sub, "c.json"), []byte(`{}`), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		waitFor(1)
		if err := os.Rename(sub, filepath.Join(t.TempDir(), "moved")); err != nil {
			t.Fatalf("move dir: %v", err)
		}
		waitFor(0)
	}
}

// The failed-config count drops a path that is gone, also when kqueue reports
// the rename together with a write, or when a load in flight while the watcher
// stopped recorded it after the stop.
func TestSurveyor_FailedConfigsDropGonePaths(t *testing.T) {
	s, err := NewSurveyor(getTestOptions())
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	path := filepath.Join(t.TempDir(), "gone.json")
	for name, w := range map[string]struct {
		configErrors       *configErrors
		handleWatcherEvent func(fsnotify.Event) error
		start              func() error
		stop               func()
	}{
		"advisories":   {s.jsAdvisoryFSWatcher.configErrors, s.jsAdvisoryFSWatcher.handleWatcherEvent, s.jsAdvisoryFSWatcher.start, s.jsAdvisoryFSWatcher.stop},
		"observations": {s.serviceObsFSWatcher.configErrors, s.serviceObsFSWatcher.handleWatcherEvent, s.serviceObsFSWatcher.start, s.serviceObsFSWatcher.stop},
	} {
		w.configErrors.record(path, errors.New("invalid config"))
		_ = w.handleWatcherEvent(fsnotify.Event{Name: path, Op: fsnotify.Write | fsnotify.Rename})
		if got := ptu.ToFloat64(w.configErrors.gauge); got != 0 {
			t.Errorf("%s: failed configs after a rename = %v, want 0", name, got)
		}

		w.stop()
		w.configErrors.record(path, errors.New("manager is stopped"))
		if err := w.start(); err != nil {
			t.Fatalf("%s: start watcher: %v", name, err)
		}
		if got := ptu.ToFloat64(w.configErrors.gauge); got != 0 {
			t.Errorf("%s: failed configs recorded before a start = %v, want 0", name, got)
		}
		w.stop()
	}
}

// A mistyped config directory loads nothing, so it counts as a failed config.
func TestSurveyor_FailedConfigsCountMissingDir(t *testing.T) {
	js := st.NewJetStreamServer(t)
	defer js.Shutdown()

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	for name, dir := range map[string]string{"missing": filepath.Join(t.TempDir(), "missing"), "not a directory": file} {
		opts := getTestOptions()
		logger, logs := logtest.NewNullLogger()
		opts.Logger = logger
		opts.URLs = js.ClientURL()
		opts.DisableHTTPServer = true
		opts.JetStreamConfigDir = dir
		opts.ObservationConfigDir = dir
		s, err := NewSurveyor(opts)
		if err != nil {
			t.Fatalf("couldn't create surveyor: %v", err)
		}
		failed := func() [2]float64 {
			return [2]float64{
				ptu.ToFloat64(s.JetStreamAdvisoryManager().metrics.jsAdvisoryFailedConfigs),
				ptu.ToFloat64(s.ServiceObservationManager().metrics.observationFailedConfigs),
			}
		}
		// also after a restart
		for range 2 {
			logs.Reset()
			if err := s.Start(); err != nil {
				t.Fatalf("start error: %v", err)
			}
			if got := failed(); got != [2]float64{1, 1} {
				t.Errorf("%s: failed advisory and observation configs = %v, want 1 each", name, got)
			}
			errorLogs := slices.DeleteFunc(logs.AllEntries(), func(e *logrus.Entry) bool {
				return e.Level != logrus.ErrorLevel || !strings.Contains(e.Message, dir)
			})
			if len(errorLogs) != 2 {
				t.Errorf("%s: %d errors naming the directory logged, want 2", name, len(errorLogs))
			}
			s.Stop()
			if got := failed(); got != [2]float64{} {
				t.Errorf("%s: failed configs after stop = %v, want 0 each", name, got)
			}
		}
	}
}

// A config directory can be a symlink. Its listeners keep the path of the link,
// whether the file was there at start or is added later.
func TestSurveyor_SymlinkedConfigDir(t *testing.T) {
	js := st.NewJetStreamServer(t)
	defer js.Shutdown()

	dir, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	// valid for both kinds of listener
	config := []byte(`{"name":"a","topic":"a.topic","username":"a","password":"a"}`)
	if err := os.WriteFile(filepath.Join(dir, "a.json"), config, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	opts := getTestOptions()
	opts.URLs = js.ClientURL()
	opts.DisableHTTPServer = true
	opts.JetStreamConfigDir = link
	opts.ObservationConfigDir = link
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err := s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	waitFor := func(files ...string) {
		t.Helper()
		eventually(t, func() (string, error) {
			advs, obs := s.JetStreamAdvisoryManager().ConfigMap(), s.ServiceObservationManager().ConfigMap()
			if len(advs) != len(files) || len(obs) != len(files) {
				return "waiting for " + strings.Join(files, ", "), fmt.Errorf("%d advisories and %d observations", len(advs), len(obs))
			}
			for _, file := range files {
				if path := filepath.Join(link, file); advs[path] == nil || obs[path] == nil {
					return "looking for " + path, errors.New("not loaded")
				}
			}
			return "", nil
		}, defaultWaitFor, 10*time.Millisecond)
	}
	waitFor("a.json")
	if err := os.WriteFile(filepath.Join(dir, "b.json"), config, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	waitFor("a.json", "b.json")
	if err := os.Remove(filepath.Join(dir, "a.json")); err != nil {
		t.Fatalf("remove config: %v", err)
	}
	waitFor("b.json")
}

// Each listener reports whether its connection is connected, so a listener
// that runs but receives nothing can be alerted on.
func TestSurveyor_ListenerConnectedMetrics(t *testing.T) {
	ns := st.NewSingleServer(t)
	defer ns.Shutdown()

	opts := getTestOptions()
	opts.URLs = ns.ClientURL()
	opts.DisableHTTPServer = true
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	am, om := s.JetStreamAdvisoryManager(), s.ServiceObservationManager()
	adv := &JSAdvisoryConfig{ID: "adv", AccountName: "acc", Credentials: "../test/myuser.creds"}
	if err := am.Set(adv); err != nil {
		t.Fatalf("set advisory: %v", err)
	}
	if err := om.Set(&ServiceObsConfig{ID: "obs", ServiceName: "svc", Topic: "svc.latency", Credentials: "../test/myuser.creds"}); err != nil {
		t.Fatalf("set observation: %v", err)
	}
	if err := ptu.GatherAndCompare(s, strings.NewReader(`
# HELP nats_jetstream_advisory_listener_connected Whether the connection of a JetStream Advisory listener is connected (1) or not (0)
# TYPE nats_jetstream_advisory_listener_connected gauge
nats_jetstream_advisory_listener_connected{account="acc",listener_id="adv"} 1
`), "nats_jetstream_advisory_listener_connected"); err != nil {
		t.Fatal(err)
	}
	if err := ptu.GatherAndCompare(s, strings.NewReader(`
# HELP nats_latency_observation_listener_connected Whether the connection of a Service Latency listener is connected (1) or not (0)
# TYPE nats_latency_observation_listener_connected gauge
nats_latency_observation_listener_connected{listener_id="obs",service="svc"} 1
`), "nats_latency_observation_listener_connected"); err != nil {
		t.Fatal(err)
	}

	ns.Shutdown()
	eventually(t, func() (string, error) {
		if ptu.ToFloat64(am) != 0 || ptu.ToFloat64(om) != 0 {
			return "waiting for the listeners to report the disconnect", errors.New("still connected")
		}
		return "", nil
	}, 5*time.Second, 10*time.Millisecond)

	if err := am.Delete("adv"); err != nil {
		t.Fatalf("delete advisory: %v", err)
	}
	if err := om.Delete("obs"); err != nil {
		t.Fatalf("delete observation: %v", err)
	}
	if n := ptu.CollectAndCount(am) + ptu.CollectAndCount(om); n != 0 {
		t.Fatalf("%d series left after deleting the listeners", n)
	}
}

// A const label named like a label of a listener metric would make the
// registration panic.
func TestSurveyor_ConstLabelID(t *testing.T) {
	opts := getTestOptions()
	opts.ConstLabels = prometheus.Labels{"id": "x"}
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if _, err := s.Gather(); err != nil {
		t.Fatalf("gather error: %v", err)
	}
}

func TestSurveyor_NATSUserPass(t *testing.T) {
	ns := st.StartServer(t, "../test/trad.conf")
	defer ns.Shutdown()

	opts := getTestOptions()
	opts.URLs = ns.ClientURL()
	opts.Credentials = ""

	opts.NATSUser = "invalid_user"
	opts.NATSPassword = "password"
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	err = s.Start()
	if err == nil {
		t.Fatalf("didn't receive expected error")
	}
	if !strings.Contains(err.Error(), "Auth") {
		t.Fatalf("didn't receive expected error: %v", err)
	}
	s.Stop()

	opts.NATSUser = "sys"
	opts.NATSPassword = "password"
	s, err = NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	if _, err = PollSurveyorEndpoint(t, "http://127.0.0.1:7777/metrics", false, http.StatusOK); err != nil {
		t.Fatalf("received unexpected error: %v", err)
	}
}

func TestSurveyor_AccountJetStreamJszLeaderOnly(t *testing.T) {
	sc := st.NewJetStreamCluster(t)
	defer sc.Shutdown()

	opt := getTestOptions()
	opt.URLs = sc.ClientURL()
	opt.Credentials = ""
	opt.NATSUser = "admin"
	opt.NATSPassword = "s3cr3t!"
	opt.Accounts = true
	opt.ExpectedServers = 3
	opt.Jsz = CollectJszAll
	opt.JszLeadersOnly = true
	s, err := NewSurveyor(opt)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	nc := sc.Clients[0]
	js, err := nc.JetStream()
	if err != nil {
		t.Fatalf("Error creating JetStream context: %s", err)
	}
	// create 10 streams, half of them with replicas
	for i := 0; i < 5; i++ {
		_, err = js.AddStream(&nats.StreamConfig{Name: fmt.Sprintf("single%d", i), Subjects: []string{fmt.Sprintf("SINGLE.%d", i)}})
		if err != nil {
			t.Fatalf("Error adding stream: %s", err)
		}
		_, err = js.AddStream(&nats.StreamConfig{Name: fmt.Sprintf("repl%d", i), Subjects: []string{fmt.Sprintf("REPL.%d", i)}, Replicas: 3})
		if err != nil {
			t.Fatalf("Error adding stream: %s", err)
		}
	}

	// create 15 consumers, 3 variants
	for i := 0; i < 5; i++ {
		// non-replicated consumer on non-replicated stream
		_, err = js.AddConsumer("single1", &nats.ConsumerConfig{Durable: fmt.Sprintf("singlecons_%d", i)})
		if err != nil {
			t.Fatalf("Error adding consumer: %s", err)
		}
		// consumer with replicas on stream with replicas
		_, err = js.AddConsumer("repl1", &nats.ConsumerConfig{Durable: fmt.Sprintf("replcons_%d", i), Replicas: 3})
		if err != nil {
			t.Fatalf("Error adding consumer: %s", err)
		}
		// non-replicated consumer on stream with replicas
		_, err = js.AddConsumer("repl2", &nats.ConsumerConfig{Durable: fmt.Sprintf("singleonrepl_%d", i), Replicas: 1})
		if err != nil {
			t.Fatalf("Error adding consumer: %s", err)
		}
	}

	output, err := PollSurveyorEndpoint(t, "http://127.0.0.1:7777/metrics", false, http.StatusOK)
	if err != nil {
		t.Fatal(err)
	}
	want := []*regexp.Regexp{
		regexp.MustCompile(`nats_stream_consumer_count`),
		regexp.MustCompile(`nats_stream_first_seq`),
		regexp.MustCompile(`nats_stream_last_seq`),
		regexp.MustCompile(`nats_stream_subject_count`),
		regexp.MustCompile(`nats_stream_total_bytes`),
		regexp.MustCompile(`nats_stream_total_messages`),
		regexp.MustCompile(`nats_consumer_ack_floor_consumer_seq`),
		regexp.MustCompile(`nats_consumer_ack_floor_stream_seq`),
		regexp.MustCompile(`nats_consumer_delivered_consumer_seq`),
		regexp.MustCompile(`nats_consumer_delivered_stream_seq`),
		regexp.MustCompile(`nats_consumer_num_ack_pending`),
		regexp.MustCompile(`nats_consumer_num_pending`),
		regexp.MustCompile(`nats_consumer_num_redelivered`),
		regexp.MustCompile(`nats_consumer_num_waiting`),
	}
	for _, m := range want {
		if !m.MatchString(output) {
			t.Logf("output: %s", output)
			t.Fatalf("missing: %s", m)
		}
	}

	var totalStreams, totalConsumers int

	reader := strings.NewReader(output)
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := scanner.Text()
		metric, labels := parseLabels(line)
		if strings.HasPrefix(metric, "nats_stream") {
			var (
				serverName, streamLeader string
				got, expected            string
				ok                       bool
			)
			if got, ok = labels["account"]; !ok {
				t.Fatalf("Expected account label")
			}
			expected = "JS"
			if got != expected {
				t.Errorf("Expected %v, got %v", expected, got)
			}
			// With leaders only, the stream name and leader should always match.
			if serverName, ok = labels["server_name"]; !ok {
				t.Errorf("Expected server_name label")
			}
			if streamLeader, ok = labels["stream_leader"]; !ok {
				t.Errorf("Expected stream_leader label")
			}
			if serverName != streamLeader {
				t.Fatalf("Expected stream_leader and server_name to be the same label")
			}
			raftGroup, ok := labels["raft_group"]
			if !ok {
				t.Fatalf("Expected raft_group label")
			}
			if !strings.HasPrefix(raftGroup, "S-") {
				t.Errorf("Unexpected prefix for raft group: %v", raftGroup)
			}

			totalStreams++
		} else if strings.HasPrefix(metric, "nats_consumer") {
			var (
				serverName, consumerLeader string
				got, expected              string
				ok                         bool
			)
			if got, ok = labels["account"]; !ok {
				t.Fatalf("Expected account label")
			}
			expected = "JS"
			if got != expected {
				t.Errorf("Expected %v, got %v", expected, got)
			}
			if serverName, ok = labels["server_name"]; !ok {
				t.Errorf("Expected server_name label")
			}
			if consumerLeader, ok = labels["consumer_leader"]; !ok {
				t.Errorf("Expected stream_leader label")
			}
			if serverName != consumerLeader {
				t.Fatalf("Expected consumer_leader and server_name to be the same label")
			}
			raftGroup, ok := labels["raft_group"]
			if !ok {
				t.Fatalf("Expected raft_group label")
			}
			if !strings.HasPrefix(raftGroup, "C-") {
				t.Errorf("Unexpected prefix for raft group: %v", raftGroup)
			}

			totalConsumers++
		}
	}
	expectedConsumerMetrics := 120
	if totalConsumers != expectedConsumerMetrics {
		t.Errorf("Expected %v, got %v", expectedConsumerMetrics, totalConsumers)
	}
	expectedStreamMetrics := 60
	if totalStreams != expectedStreamMetrics {
		t.Errorf("Expected %v, got %v", expectedStreamMetrics, totalStreams)
	}
}

func TestSurveyor_AccountJetStreamJszFilters(t *testing.T) {
	sc := st.NewJetStreamCluster(t)
	defer sc.Shutdown()

	opt := getTestOptions()
	opt.URLs = sc.ClientURL()
	opt.Credentials = ""
	opt.NATSUser = "admin"
	opt.NATSPassword = "s3cr3t!"
	opt.Accounts = true
	opt.ExpectedServers = 3
	opt.Jsz = CollectJszAll
	opt.JszLeadersOnly = true
	opt.JszFilters = []JszFilter{
		StreamConsumerCount,
		StreamFirstSeq,
		StreamLastSeq,
		StreamSubjectCount,
		StreamTotalBytes,
		StreamTotalMessages,
		ConsumerNumAckPending,
		ConsumerNumPending,
		ConsumerNumAckPending,
		ConsumerNumPending,
	}
	s, err := NewSurveyor(opt)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	nc := sc.Clients[0]
	js, err := nc.JetStream()
	if err != nil {
		t.Fatalf("Error creating JetStream context: %s", err)
	}
	// create 10 streams, half of them with replicas
	for i := 0; i < 5; i++ {
		_, err = js.AddStream(&nats.StreamConfig{Name: fmt.Sprintf("single%d", i), Subjects: []string{fmt.Sprintf("SINGLE.%d", i)}})
		if err != nil {
			t.Fatalf("Error adding stream: %s", err)
		}
		_, err = js.AddStream(&nats.StreamConfig{Name: fmt.Sprintf("repl%d", i), Subjects: []string{fmt.Sprintf("REPL.%d", i)}, Replicas: 3})
		if err != nil {
			t.Fatalf("Error adding stream: %s", err)
		}
	}

	// create 15 consumers, 3 variants
	for i := 0; i < 5; i++ {
		// non-replicated consumer on non-replicated stream
		_, err = js.AddConsumer("single1", &nats.ConsumerConfig{Durable: fmt.Sprintf("singlecons_%d", i)})
		if err != nil {
			t.Fatalf("Error adding consumer: %s", err)
		}
		// consumer with replicas on stream with replicas
		_, err = js.AddConsumer("repl1", &nats.ConsumerConfig{Durable: fmt.Sprintf("replcons_%d", i), Replicas: 3})
		if err != nil {
			t.Fatalf("Error adding consumer: %s", err)
		}
		// non-replicated consumer on stream with replicas
		_, err = js.AddConsumer("repl2", &nats.ConsumerConfig{Durable: fmt.Sprintf("singleonrepl_%d", i), Replicas: 1})
		if err != nil {
			t.Fatalf("Error adding consumer: %s", err)
		}
	}

	output, err := PollSurveyorEndpoint(t, "http://127.0.0.1:7777/metrics", false, http.StatusOK)
	if err != nil {
		t.Fatal(err)
	}
	want := []*regexp.Regexp{
		regexp.MustCompile(`nats_stream_consumer_count`),
		regexp.MustCompile(`nats_stream_first_seq`),
		regexp.MustCompile(`nats_stream_last_seq`),
		regexp.MustCompile(`nats_stream_subject_count`),
		regexp.MustCompile(`nats_stream_total_bytes`),
		regexp.MustCompile(`nats_stream_total_messages`),
		regexp.MustCompile(`nats_consumer_num_ack_pending`),
		regexp.MustCompile(`nats_consumer_num_pending`),
	}
	for _, m := range want {
		if !m.MatchString(output) {
			t.Logf("output: %s", output)
			t.Fatalf("missing: %s", m)
		}
	}

	notWanted := []*regexp.Regexp{
		regexp.MustCompile(`nats_consumer_ack_floor_consumer_seq`),
		regexp.MustCompile(`nats_consumer_ack_floor_stream_seq`),
		regexp.MustCompile(`nats_consumer_delivered_consumer_seq`),
		regexp.MustCompile(`nats_consumer_delivered_stream_seq`),
		regexp.MustCompile(`nats_consumer_num_redelivered`),
		regexp.MustCompile(`nats_consumer_num_waiting`),
	}
	for _, m := range notWanted {
		if m.MatchString(output) {
			t.Logf("output: %s", output)
			t.Fatalf("unexpected: %s", m)
		}
	}

	var totalStreams, totalConsumers int

	reader := strings.NewReader(output)
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := scanner.Text()
		metric, labels := parseLabels(line)
		if strings.HasPrefix(metric, "nats_stream") {
			var (
				serverName, streamLeader string
				got, expected            string
				ok                       bool
			)
			if got, ok = labels["account"]; !ok {
				t.Fatalf("Expected account label")
			}
			expected = "JS"
			if got != expected {
				t.Errorf("Expected %v, got %v", expected, got)
			}
			// With leaders only, the stream name and leader should always match.
			if serverName, ok = labels["server_name"]; !ok {
				t.Errorf("Expected server_name label")
			}
			if streamLeader, ok = labels["stream_leader"]; !ok {
				t.Errorf("Expected stream_leader label")
			}
			if serverName != streamLeader {
				t.Fatalf("Expected stream_leader and server_name to be the same label")
			}
			raftGroup, ok := labels["raft_group"]
			if !ok {
				t.Fatalf("Expected raft_group label")
			}
			if !strings.HasPrefix(raftGroup, "S-") {
				t.Errorf("Unexpected prefix for raft group: %v", raftGroup)
			}

			totalStreams++
		} else if strings.HasPrefix(metric, "nats_consumer") {
			var (
				serverName, consumerLeader string
				got, expected              string
				ok                         bool
			)
			if got, ok = labels["account"]; !ok {
				t.Fatalf("Expected account label")
			}
			expected = "JS"
			if got != expected {
				t.Errorf("Expected %v, got %v", expected, got)
			}
			if serverName, ok = labels["server_name"]; !ok {
				t.Errorf("Expected server_name label")
			}
			if consumerLeader, ok = labels["consumer_leader"]; !ok {
				t.Errorf("Expected stream_leader label")
			}
			if serverName != consumerLeader {
				t.Fatalf("Expected consumer_leader and server_name to be the same label")
			}
			raftGroup, ok := labels["raft_group"]
			if !ok {
				t.Fatalf("Expected raft_group label")
			}
			if !strings.HasPrefix(raftGroup, "C-") {
				t.Errorf("Unexpected prefix for raft group: %v", raftGroup)
			}

			totalConsumers++
		}
	}
	expectedConsumerMetrics := 30
	if totalConsumers != expectedConsumerMetrics {
		t.Errorf("Expected %v, got %v", expectedConsumerMetrics, totalConsumers)
	}
	expectedStreamMetrics := 60
	if totalStreams != expectedStreamMetrics {
		t.Errorf("Expected %v, got %v", expectedStreamMetrics, totalStreams)
	}
}

// parseLabels is a simple function that parses the prometheus format
// and returns the metric name plus a map with the fields.
func parseLabels(line string) (string, map[string]string) {
	re := regexp.MustCompile(`(\w+)\s*=\s*"([^"]*)"`)
	start := -1
	end := -1
	for i, c := range line {
		if c == '{' && start == -1 {
			start = i
		}
		if c == '}' {
			end = i
			break
		}
	}
	if start == -1 || end == -1 || start >= end {
		return "", nil
	}

	labelPart := line[start+1 : end]
	metric := line[:start]
	matches := re.FindAllStringSubmatch(labelPart, -1)
	labels := make(map[string]string)
	for _, match := range matches {
		key := match[1]
		value := match[2]
		labels[key] = value
	}
	return metric, labels
}

func TestIsNetworkError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nats.ErrNoServers, true},
		{io.EOF, true},
		{fmt.Errorf("connect: %w", &net.OpError{Op: "dial", Err: errors.New("connection refused")}), true},
		{&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, true},
		{&net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}, false},
		{x509.UnknownAuthorityError{}, false},
		{nats.ErrAuthorization, false},
		{nats.ErrMaxConnectionsExceeded, false},
	} {
		if got := isNetworkError(tc.err); got != tc.want {
			t.Errorf("isNetworkError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// slowConnProvider holds every Get for the user "slow" until released.
type slowConnProvider struct {
	ConnProvider
	waiting chan struct{}
	release chan struct{}
}

func (p *slowConnProvider) Get(cfg *NatsContext) (Conn, error) {
	if cfg.Username == "slow" {
		p.waiting <- struct{}{}
		<-p.release
	}
	return p.ConnProvider.Get(cfg)
}

// newSlowConnSurveyor returns a surveyor with both config directories in dir.
func newSlowConnSurveyor(t *testing.T, url, dir string) (*Surveyor, *slowConnProvider, *logtest.Hook) {
	t.Helper()
	opts := getTestOptions()
	logger, logs := logtest.NewNullLogger()
	opts.Logger = logger
	opts.URLs = url
	opts.DisableHTTPServer = true
	opts.JetStreamConfigDir = filepath.Join(dir, "js")
	opts.ObservationConfigDir = filepath.Join(dir, "obs")
	for _, dir := range []string{opts.JetStreamConfigDir, opts.ObservationConfigDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("create dir: %v", err)
		}
	}
	provider := &slowConnProvider{
		ConnProvider: newSurveyorConnPool(opts, prometheus.NewRegistry()),
		waiting:      make(chan struct{}, 10),
		release:      make(chan struct{}),
	}
	opts.Provider = provider
	s, err := NewSurveyor(opts)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	return s, provider, logs
}

// slowConfigs are configs whose listener takes long to connect, by directory.
var slowConfigs = map[string]string{
	"js":  `{"name":"a","username":"slow","password":"a"}`,
	"obs": `{"name":"a","topic":"a.topic","username":"slow","password":"a"}`,
}

func (p *slowConnProvider) waitForGet(t *testing.T) {
	t.Helper()
	select {
	case <-p.waiting:
	case <-time.After(defaultWaitFor):
		t.Fatal("no config loaded")
	}
}

// Stop does not wait for a listener that is still connecting. That listener
// then finds its manager stopped, which is not a config that failed to load.
func TestSurveyor_StopDuringConfigLoad(t *testing.T) {
	js := st.NewJetStreamServer(t)
	defer js.Shutdown()
	for kind, config := range slowConfigs {
		t.Run(kind, func(t *testing.T) {
			dir, clients := t.TempDir(), js.NumClients()
			s, provider, logs := newSlowConnSurveyor(t, js.ClientURL(), dir)
			if err := s.Start(); err != nil {
				t.Fatalf("start error: %v", err)
			}
			// a directory moved in is walked, loading one file after another
			sub := t.TempDir()
			for _, file := range []string{"a.json", "b.json", "c.json"} {
				if err := os.WriteFile(filepath.Join(sub, file), []byte(config), 0o600); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}
			if err := os.Rename(sub, filepath.Join(dir, kind, "sub")); err != nil {
				t.Fatalf("move dir: %v", err)
			}
			provider.waitForGet(t)

			stopped := make(chan struct{})
			go func() {
				s.Stop()
				close(stopped)
			}()
			select {
			case <-stopped:
			case <-time.After(defaultWaitFor):
				t.Error("Stop waits for the listener to connect")
			}
			close(provider.release)
			eventually(t, func() (string, error) {
				if n := js.NumClients(); n > clients {
					return "waiting for the listener to stop", fmt.Errorf("%d connections, want %d", n, clients)
				}
				return "", nil
			}, defaultWaitFor, 10*time.Millisecond)
			time.Sleep(100 * time.Millisecond) // for the rest of the walk

			for _, e := range logs.AllEntries() {
				if e.Level <= logrus.ErrorLevel {
					t.Errorf("error logged while stopping: %s", e.Message)
				}
			}
			if n := ptu.ToFloat64(s.JetStreamAdvisoryManager().metrics.jsAdvisoryFailedConfigs) + ptu.ToFloat64(s.ServiceObservationManager().metrics.observationFailedConfigs); n != 0 {
				t.Errorf("failed configs = %v, want 0", n)
			}
		})
	}
}

// A file can change while Start connects its listener. The change is handled
// after that, or the listener of a removed file would be kept.
func TestSurveyor_ConfigRemovedDuringStart(t *testing.T) {
	js := st.NewJetStreamServer(t)
	defer js.Shutdown()
	for kind, config := range slowConfigs {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			s, provider, _ := newSlowConnSurveyor(t, js.ClientURL(), dir)
			path := filepath.Join(dir, kind, "a.json")
			if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			started := make(chan error, 1)
			go func() { started <- s.Start() }()
			provider.waitForGet(t)
			if err := os.Remove(path); err != nil {
				t.Fatalf("remove config: %v", err)
			}
			time.Sleep(200 * time.Millisecond) // for the event
			close(provider.release)
			if err := <-started; err != nil {
				t.Fatalf("start error: %v", err)
			}
			defer s.Stop()
			eventually(t, func() (string, error) {
				if n := len(s.JetStreamAdvisoryManager().ConfigMap()) + len(s.ServiceObservationManager().ConfigMap()); n != 0 {
					return "waiting for the listener of the removed file to stop", fmt.Errorf("%d listeners", n)
				}
				return "", nil
			}, defaultWaitFor, 10*time.Millisecond)
		})
	}
}

// A listener that started to connect before its manager was stopped and started
// again belongs to the previous run. Its config may be gone by now.
func TestListenerManager_SetAcrossRestart(t *testing.T) {
	js := st.NewJetStreamServer(t)
	defer js.Shutdown()
	for _, kind := range []string{"advisories", "observations"} {
		s, provider, _ := newSlowConnSurveyor(t, js.ClientURL(), t.TempDir())
		am, om := s.JetStreamAdvisoryManager(), s.ServiceObservationManager()
		start, stop, set := am.Start, am.Stop, func() error {
			return am.Set(&JSAdvisoryConfig{ID: "a", AccountName: "a", Username: "slow", Password: "a"})
		}
		if kind == "observations" {
			start, stop, set = om.Start, om.Stop, func() error {
				return om.Set(&ServiceObsConfig{ID: "a", ServiceName: "a", Topic: "a.topic", Username: "slow", Password: "a"})
			}
		}

		start()
		setErr := make(chan error, 1)
		go func() { setErr <- set() }()
		provider.waitForGet(t)
		stop()
		start()
		close(provider.release)
		if err := <-setErr; !errors.Is(err, errManagerStopped) {
			t.Errorf("%s: Set = %v, want %v", kind, err, errManagerStopped)
		}
		if n := len(am.ConfigMap()) + len(om.ConfigMap()); n != 0 {
			t.Errorf("%s: %d listeners running, want 0", kind, n)
		}
		stop()
	}
}
