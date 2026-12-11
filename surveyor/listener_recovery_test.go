package surveyor

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	ptu "github.com/prometheus/client_golang/prometheus/testutil"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

// recoveryServer runs a JetStream server from a config file on a fixed port,
// so that it can be stopped, restarted and reloaded under a running surveyor.
type recoveryServer struct {
	t         *testing.T
	confFile  string
	extraConf string
	port      int
	storeDir  string
	s         *server.Server
}

func newRecoveryServer(t *testing.T, appPassword string) *recoveryServer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("could not pick a port: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()

	dir := t.TempDir()
	rs := &recoveryServer{
		t:        t,
		confFile: filepath.Join(dir, "server.conf"),
		port:     port,
		storeDir: filepath.Join(dir, "js"),
	}
	rs.writeConf(appPassword)
	return rs
}

func (rs *recoveryServer) writeConf(appPassword string) {
	rs.t.Helper()
	conf := fmt.Sprintf(`
server_name: recovery
listen: 127.0.0.1:%d
jetstream { store_dir: %q }
%s
system_account: sys
accounts {
  app: { jetstream: enabled, users: [{user: app, password: %q}] }
  sys: { users: [{user: sys, password: sys}] }
}
`, rs.port, rs.storeDir, rs.extraConf, appPassword)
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

// waitForStreamCreateAudit creates streams as the app user until the advisory
// listener has counted a stream create for the app account.
func waitForStreamCreateAudit(t *testing.T, rs *recoveryServer, am *JSAdvisoryManager, opts ...nats.Option) {
	t.Helper()
	nc, err := nats.Connect(rs.url(), append(opts, nats.UserInfo("app", "new"))...)
	if err != nil {
		t.Fatalf("app connect: %v", err)
	}
	defer nc.Close()
	js, err := nc.JetStream()
	if err != nil {
		t.Fatalf("jetstream: %v", err)
	}
	audit := am.metrics.jsAPIAuditCtr.WithLabelValues("$JS.API.STREAM.CREATE", "app")
	n := 0
	eventually(t, func() (string, error) {
		// keep creating streams until one is audited: the listener may still be
		// reconnecting when the first is created
		n++
		if _, err := js.AddStream(&nats.StreamConfig{Name: fmt.Sprintf("S%d", n), Subjects: []string{fmt.Sprintf("s%d", n)}}); err != nil {
			return "creating stream", err
		}
		if ptu.ToFloat64(audit) == 0 {
			return "waiting for a stream create advisory", fmt.Errorf("none counted after %d creates", n)
		}
		return "", nil
	}, 20*time.Second, 250*time.Millisecond)
}

// Surveyor is running, NATS is down, a valid advisory file is added during the
// outage, NATS comes back. The advisory must start without the file being
// touched again.
func TestListenerRecovery_AdvisoryAddedDuringOutage(t *testing.T) {
	rs := newRecoveryServer(t, "new")
	rs.start()
	defer rs.stop()

	jsDir := t.TempDir()
	s := newRecoverySurveyor(t, rs, jsDir, "")
	defer s.Stop()

	rs.stop()
	if err := os.WriteFile(filepath.Join(jsDir, "app.json"), []byte(`{"name":"app","username":"app","password":"new"}`), 0o600); err != nil {
		t.Fatalf("could not write advisory config: %v", err)
	}
	// let the watcher handle the file while the server is down
	time.Sleep(time.Second)

	rs.start()
	waitForStreamCreateAudit(t, rs, s.JetStreamAdvisoryManager())
}

// Credentials not accepted yet when the file is loaded (the server still has an
// old password), then the server config is fixed and reloaded. The advisory must
// start without the file being touched again.
func TestListenerRecovery_AdvisoryRejectedThenReloaded(t *testing.T) {
	rs := newRecoveryServer(t, "old")
	rs.start()
	defer rs.stop()

	jsDir := t.TempDir()
	s := newRecoverySurveyor(t, rs, jsDir, "")
	defer s.Stop()

	if err := os.WriteFile(filepath.Join(jsDir, "app.json"), []byte(`{"name":"app","username":"app","password":"new"}`), 0o600); err != nil {
		t.Fatalf("could not write advisory config: %v", err)
	}
	// several rejected attempts, enough for nats.go to give up on an auth error
	// without IgnoreAuthErrorAbort
	time.Sleep(2 * time.Second)

	rs.writeConf("new")
	if err := rs.s.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	waitForStreamCreateAudit(t, rs, s.JetStreamAdvisoryManager())
}

// The server is down when the file is loaded and rejects the credentials once it
// is back. The log has to show the rejection, which needs an operator, and not
// only the outage that came first.
func TestListenerRecovery_RejectionAfterOutageIsLogged(t *testing.T) {
	rs := newRecoveryServer(t, "old")
	rs.start()
	defer rs.stop()

	jsDir := t.TempDir()
	logger, logs := logtest.NewNullLogger()
	s := newRecoverySurveyor(t, rs, jsDir, "", func(o *Options) { o.Logger = logger })
	defer s.Stop()

	rs.stop()
	if err := os.WriteFile(filepath.Join(jsDir, "app.json"), []byte(`{"name":"app","username":"app","password":"new"}`), 0o600); err != nil {
		t.Fatalf("could not write advisory config: %v", err)
	}
	eventually(t, func() (string, error) {
		if countLogs(logs, "is not connected yet") == 0 {
			return "waiting for the listener to start", errors.New("not started")
		}
		return "", nil
	}, 10*time.Second, 10*time.Millisecond)

	rs.start()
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
}

// The server is down when the file is loaded, and the listener does not trust its
// certificate once it is back. The log has to show that, and the listener has to
// connect once its CA file is fixed. nats.go reads the file for every dial.
func TestListenerRecovery_TLSFailureAfterOutage(t *testing.T) {
	rs := newRecoveryServer(t, "new")
	rs.extraConf = `tls { cert_file: "../test/certs/server-cert.pem", key_file: "../test/certs/server-key.pem", timeout: 2 }`
	rs.writeConf("new")
	rs.start()
	defer rs.stop()

	jsDir := t.TempDir()
	logger, logs := logtest.NewNullLogger()
	s := newRecoverySurveyor(t, rs, jsDir, "", func(o *Options) {
		o.Logger = logger
		o.CaFile = caCertFile
	})
	defer s.Stop()

	copyFile := func(from, to string) {
		t.Helper()
		content, err := os.ReadFile(from)
		if err != nil {
			t.Fatalf("read %s: %v", from, err)
		}
		if err := os.WriteFile(to, content, 0o600); err != nil {
			t.Fatalf("write %s: %v", to, err)
		}
	}
	waitForLog := func(text string) {
		t.Helper()
		eventually(t, func() (string, error) {
			if countLogs(logs, text) == 0 {
				return "waiting for the log", fmt.Errorf("no %q", text)
			}
			return "", nil
		}, 10*time.Second, 10*time.Millisecond)
	}

	rs.stop()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	copyFile("../test/certs/client-cert.pem", ca) // not the CA of the server
	if err := os.WriteFile(filepath.Join(jsDir, "app.json"), fmt.Appendf(nil, `{"name":"app","username":"app","password":"new","tls_ca":%q}`, ca), 0o600); err != nil {
		t.Fatalf("could not write advisory config: %v", err)
	}
	waitForLog("is not connected yet")
	rs.start()
	waitForLog("could not connect with user app: nats: tls error: ")

	copyFile(caCertFile, ca)
	waitForStreamCreateAudit(t, rs, s.JetStreamAdvisoryManager(), nats.RootCAs(caCertFile))
}

// The service observation variant of the outage case.
func TestListenerRecovery_ObservationAddedDuringOutage(t *testing.T) {
	rs := newRecoveryServer(t, "new")
	rs.start()
	defer rs.stop()

	obsDir := t.TempDir()
	s := newRecoverySurveyor(t, rs, "", obsDir)
	defer s.Stop()

	rs.stop()
	if err := os.WriteFile(filepath.Join(obsDir, "svc.json"), []byte(`{"name":"svc","topic":"svc.latency","username":"app","password":"new"}`), 0o600); err != nil {
		t.Fatalf("could not write observation config: %v", err)
	}
	time.Sleep(time.Second)

	rs.start()
	nc, err := nats.Connect(rs.url(), nats.UserInfo("app", "new"))
	if err != nil {
		t.Fatalf("app connect: %v", err)
	}
	defer nc.Close()
	invalid := s.ServiceObservationManager().metrics.invalidObservationsReceived.WithLabelValues("svc", "")
	eventually(t, func() (string, error) {
		if err := nc.Publish("svc.latency", []byte("not an observation")); err != nil {
			return "publishing", err
		}
		if ptu.ToFloat64(invalid) == 0 {
			return "waiting for the observation listener to receive", fmt.Errorf("nothing received")
		}
		return "", nil
	}, 20*time.Second, 250*time.Millisecond)
}
