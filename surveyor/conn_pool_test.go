package surveyor

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/nats-io/nats-server/v2/server"
	natsservertest "github.com/nats-io/nats-server/v2/test"
	testifyAssert "github.com/stretchr/testify/assert"
)

func TestConnPool(t *testing.T) {
	t.Parallel()

	s := natsservertest.RunRandClientPortServer()
	defer s.Shutdown()
	o1 := &NatsContext{
		Name: "Client 1",
	}
	o2 := &NatsContext{
		Name: "Client 1",
	}
	o3 := &NatsContext{
		Name: "Client 2",
	}

	natsDefaults := &natsContextDefaults{
		URL: s.ClientURL(),
	}
	natsOptions := []nats.Option{
		nats.MaxReconnects(10240),
	}
	cp := newNatsConnPool(natsDefaults, natsOptions)

	var c1, c2, c3 Conn
	var c1e, c2e, c3e error
	wg := &sync.WaitGroup{}
	wg.Add(3)
	go func() {
		c1, c1e = cp.Get(o1)
		wg.Done()
	}()
	go func() {
		c2, c2e = cp.Get(o2)
		wg.Done()
	}()
	go func() {
		c3, c3e = cp.Get(o3)
		wg.Done()
	}()
	wg.Wait()

	assert := testifyAssert.New(t)
	if assert.NoError(c1e) && assert.NoError(c2e) {
		assert.Same(c1, c2)
	}
	if assert.NoError(c3e) {
		assert.NotSame(c1, c3)
		assert.NotSame(c2, c3)
	}

	c1.Close()
	c3.Close()
	time.Sleep(1 * time.Second)
	assert.False(c1.Conn().IsClosed())
	assert.False(c2.Conn().IsClosed())
	assert.True(c3.Conn().IsClosed())

	c4, c4e := cp.Get(o1)
	if assert.NoError(c4e) {
		assert.Same(c2, c4)
	}

	c2.Close()
	c4.Close()
	time.Sleep(1 * time.Second)
	assert.True(c1.Conn().IsClosed())
	assert.True(c2.Conn().IsClosed())
	assert.True(c4.Conn().IsClosed())

	c5, c5e := cp.Get(o1)
	if assert.NoError(c5e) {
		assert.NotSame(c1, c5)
	}

	c5.Close()
	time.Sleep(1 * time.Second)
	assert.True(c5.Conn().IsClosed())
}

func writeTempFile(t *testing.T, contents string) string {
	t.Helper()
	dir := t.TempDir()
	fp := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(fp, []byte(contents), 0o600); err != nil {
		t.Fatalf("write temp: %v", err)
	}
	return fp
}

func newPoolForTest(t *testing.T, url string) *natsConnPool {
	t.Helper()
	def := &natsContextDefaults{Name: "test", URL: url}
	return newNatsConnPool(def, nil)
}

func runTokenServer(t *testing.T, token string) *server.Server {
	t.Helper()
	opts := &server.Options{
		Host:          "127.0.0.1",
		Port:          -1,
		Authorization: token,
	}
	s, err := server.NewServer(opts)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	go s.Start()
	if !s.ReadyForConnections(5 * time.Second) {
		t.Fatal("server not ready")
	}
	t.Cleanup(s.Shutdown)
	return s
}

func runUserPassServer(t *testing.T, user, pass string) *server.Server {
	t.Helper()
	opts := &server.Options{
		Host: "127.0.0.1",
		Port: -1,
		Users: []*server.User{
			{Username: user, Password: pass},
		},
	}
	s, err := server.NewServer(opts)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	go s.Start()
	if !s.ReadyForConnections(5 * time.Second) {
		t.Fatal("server not ready")
	}
	t.Cleanup(s.Shutdown)
	return s
}

func TestConnPool_TokenFile_TokenAuth(t *testing.T) {
	const token = "abc123"
	s := runTokenServer(t, token)

	fp := writeTempFile(t, token)

	cp := newPoolForTest(t, s.ClientURL())
	conn, err := cp.Get(&NatsContext{
		TokenFile: fp,
	})
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	defer conn.Close()

	if !conn.IsConnected() {
		t.Fatal("expected connected")
	}
}

func TestConnPool_Username_WithTokenFile_UserPassAuth(t *testing.T) {
	const user = "sys"
	const pass = "s3cr3t"

	s := runUserPassServer(t, user, pass)
	fp := writeTempFile(t, pass)

	cp := newPoolForTest(t, s.ClientURL())
	conn, err := cp.Get(&NatsContext{
		Username:  user,
		TokenFile: fp,
	})
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	defer conn.Close()

	if !conn.IsConnected() {
		t.Fatal("expected connected")
	}
}

func TestConnPool_Username_WithTokenFile_AgainstTokenServer_Fails(t *testing.T) {
	const user = "sys"
	const pass = "s3cr3t"
	const token = "abc123"

	s := runTokenServer(t, token)
	fp := writeTempFile(t, pass)

	cp := newPoolForTest(t, s.ClientURL())
	_, err := cp.Get(&NatsContext{
		Username:  user,
		TokenFile: fp,
	})
	if err == nil {
		t.Fatalf("expected auth failure, but got success")
	}
}

func TestConnPool_TokenFile_TakesPrecedence_Over_StaticToken(t *testing.T) {
	const fileTok = "filetok"
	s := runTokenServer(t, fileTok)

	fp := writeTempFile(t, fileTok)

	cp := newPoolForTest(t, s.ClientURL())
	conn, err := cp.Get(&NatsContext{
		Token:     "wrong",
		TokenFile: fp,
	})
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	defer conn.Close()

	if !conn.IsConnected() {
		t.Fatal("expected connected")
	}
}

// The pool's base options are shared by concurrent Gets for different
// credentials, so Get must not write into their spare capacity.
func TestConnPool_GetDoesNotModifyBaseOptions(t *testing.T) {
	s := runUserPassServer(t, "user", "pass")
	base := make([]nats.Option, 0, 8)
	cp := newNatsConnPool(&natsContextDefaults{URL: s.ClientURL()}, base)

	conn, err := cp.Get(&NatsContext{
		Username: "user",
		Password: "pass",
		// also catches clipping only after NatsOpts are appended
		NatsOpts: []nats.Option{nats.MaxReconnects(5)},
	})
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	defer conn.Close()

	for i, opt := range base[:cap(base)] {
		if opt != nil {
			t.Fatalf("Get wrote into the pool's base options at index %d", i)
		}
	}
}

// A cached connection that is reconnecting recovers by itself, so Get must
// share it rather than dial another one for the same credentials.
func TestConnPool_GetReusesReconnectingConn(t *testing.T) {
	s := runUserPassServer(t, "app", "s3cret")
	cp := newPoolForTest(t, s.ClientURL())
	cfg := &NatsContext{Username: "app", Password: "s3cret", RetryOnFailedConnect: true}
	first, err := cp.Get(cfg)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	defer first.Close()

	s.Shutdown()
	eventually(t, func() (string, error) {
		if first.IsConnected() {
			return "waiting for disconnect", fmt.Errorf("status %v", first.Conn().Status())
		}
		return "", nil
	}, 5*time.Second, 10*time.Millisecond)

	second, err := cp.Get(cfg)
	if err != nil {
		t.Fatalf("Get while reconnecting failed: %v", err)
	}
	defer second.Close()
	if second != first {
		t.Fatal("Get dialed another connection while the cached one was reconnecting")
	}
}

// A context without RetryOnFailedConnect expects Get to fail while the server
// is down, also if another user of the pool holds a connection to it.
func TestConnPool_GetFailsFastWhileReconnecting(t *testing.T) {
	s := runUserPassServer(t, "app", "s3cret")
	cp := newPoolForTest(t, s.ClientURL())
	cfg := &NatsContext{Username: "app", Password: "s3cret"}
	first, err := cp.Get(cfg)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	defer first.Close()

	s.Shutdown()
	eventually(t, func() (string, error) {
		if first.IsConnected() {
			return "waiting for disconnect", fmt.Errorf("status %v", first.Conn().Status())
		}
		return "", nil
	}, 5*time.Second, 10*time.Millisecond)

	if c, err := cp.Get(cfg); err == nil {
		c.Close()
		t.Fatal("Get succeeded while the server is down")
	}
}

// A context that retries on a failed connect gets its own connection, so a
// context that expects Get to fail fast never shares one that is still
// connecting.
func TestConnPool_RetryOnFailedConnectGetsOwnConn(t *testing.T) {
	s := runUserPassServer(t, "app", "s3cret")
	cp := newPoolForTest(t, s.ClientURL())
	cfg := &NatsContext{Username: "app", Password: "s3cret"}
	retryCfg := &NatsContext{Username: "app", Password: "s3cret", RetryOnFailedConnect: true}

	plain, err := cp.Get(cfg)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	defer plain.Close()
	retrying, err := cp.Get(retryCfg)
	if err != nil {
		t.Fatalf("Get with RetryOnFailedConnect failed: %v", err)
	}
	defer retrying.Close()
	if plain == retrying {
		t.Fatal("contexts that differ in RetryOnFailedConnect share a connection")
	}
	if plain.Conn().Opts.RetryOnFailedConnect {
		t.Fatal("connection without RetryOnFailedConnect in its context retries")
	}
	if !retrying.Conn().Opts.RetryOnFailedConnect {
		t.Fatal("connection with RetryOnFailedConnect in its context does not retry")
	}

	// with the server down, only the retrying context gets a connection
	s.Shutdown()
	other := &NatsContext{Name: "other", Username: "app", Password: "s3cret"}
	if c, err := cp.Get(other); err == nil {
		c.Close()
		t.Fatal("Get without RetryOnFailedConnect succeeded while the server is down")
	}
	other.RetryOnFailedConnect = true
	c, err := cp.Get(other)
	if err != nil {
		t.Fatalf("Get with RetryOnFailedConnect while the server is down: %v", err)
	}
	c.Close()
}

// A cached connection that nats.go closed, for example after a server error,
// does not recover, so Get must dial another one.
func TestConnPool_GetReplacesClosedConn(t *testing.T) {
	s := runUserPassServer(t, "app", "s3cret")
	cp := newPoolForTest(t, s.ClientURL())
	cfg := &NatsContext{Username: "app", Password: "s3cret"}
	first, err := cp.Get(cfg)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	defer first.Close()
	first.Conn().Close()

	second, err := cp.Get(cfg)
	if err != nil {
		t.Fatalf("Get after the cached connection closed failed: %v", err)
	}
	defer second.Close()
	if second.IsClosed() {
		t.Fatal("Get returned the closed connection")
	}
}

// Surveyors built from the same Options share a pool, so closing the pool must
// leave a connection to its last user.
func TestConnPool_CloseLeavesConnInUseOpen(t *testing.T) {
	s := runUserPassServer(t, "app", "s3cret")
	cp := newPoolForTest(t, s.ClientURL())
	conn, err := cp.Get(&NatsContext{Username: "app", Password: "s3cret"})
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	cp.Close(true)
	if conn.IsClosed() {
		t.Fatal("Close(true) closed a connection still in use")
	}
	conn.Close()
	if !conn.IsClosed() {
		t.Fatal("returning the last user left the connection open")
	}
}

// Every listener logs with the client name of surveyor, so the user tells them
// apart. It must not contain a secret.
func TestNatsContext_User(t *testing.T) {
	for _, tc := range []struct {
		cfg  NatsContext
		want string
	}{
		{NatsContext{Credentials: "a.creds"}, "credentials a.creds"},
		{NatsContext{Nkey: "a.nk"}, "nkey a.nk"},
		{NatsContext{JWT: "secret", Seed: "secret"}, "a JWT"},
		{NatsContext{Username: "a", Password: "secret"}, "user a"},
		{NatsContext{Token: "secret"}, "a token"},
		{NatsContext{TokenFile: "a.token"}, "a token"},
		{NatsContext{}, "no credentials"},
	} {
		if got := tc.cfg.user(); got != tc.want {
			t.Errorf("user() = %q, want %q", got, tc.want)
		}
	}
}
