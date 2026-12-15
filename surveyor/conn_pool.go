package surveyor

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/nats-io/nats.go"
	"golang.org/x/sync/singleflight"
)

type ConnProvider interface {
	Get(*NatsContext) (Conn, error)
	Close(bool)
}

type Conn interface {
	Conn() *nats.Conn
	Close()
	IsConnected() bool
	IsClosed() bool
}

type NatsContext struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	JWT         string `json:"jwt"`
	Seed        string `json:"seed"`
	Credentials string `json:"credential"`
	Nkey        string `json:"nkey"`
	Token       string `json:"token"`
	TokenFile   string `json:"token_file"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	TLSCA       string `json:"tls_ca"`
	TLSCert     string `json:"tls_cert"`
	TLSKey      string `json:"tls_key"`

	// only passed programmatically
	NatsOptsID string        `json:"nats_opts_id"`
	NatsOpts   []nats.Option `json:"-"`
	// RetryOnFailedConnect makes the connection keep connecting in the
	// background when its first connect fails, so Get returns a connection that
	// is not connected yet instead of an error. It is part of the pool key, so
	// such a connection is never shared with a context that expects Get to fail
	// fast. NatsOpts come after it and can turn it off.
	RetryOnFailedConnect bool `json:"retry_on_failed_connect,omitempty"`
}

func (c *NatsContext) copy() *NatsContext {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

// user describes whose credentials a context has, for logs.
func (c *NatsContext) user() string {
	switch {
	case c.Credentials != "":
		return "credentials " + c.Credentials
	case c.Nkey != "":
		return "nkey " + c.Nkey
	case c.JWT != "":
		return "a JWT"
	case c.Username != "":
		return "user " + c.Username
	case c.Token != "" || c.TokenFile != "":
		return "a token"
	}
	return "no credentials"
}

func (c *NatsContext) hash() (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("error marshaling context to json: %v", err)
	}
	if c.Nkey != "" {
		fb, err := os.ReadFile(c.Nkey)
		if err != nil {
			return "", fmt.Errorf("error opening nkey file %s: %v", c.Nkey, err)
		}
		b = append(b, fb...)
	}
	if c.Credentials != "" {
		fb, err := os.ReadFile(c.Credentials)
		if err != nil {
			return "", fmt.Errorf("error opening creds file %s: %v", c.Credentials, err)
		}
		b = append(b, fb...)
	}
	if c.TLSCA != "" {
		fb, err := os.ReadFile(c.TLSCA)
		if err != nil {
			return "", fmt.Errorf("error opening ca file %s: %v", c.TLSCA, err)
		}
		b = append(b, fb...)
	}
	if c.TLSCert != "" {
		fb, err := os.ReadFile(c.TLSCert)
		if err != nil {
			return "", fmt.Errorf("error opening cert file %s: %v", c.TLSCert, err)
		}
		b = append(b, fb...)
	}
	if c.TLSKey != "" {
		fb, err := os.ReadFile(c.TLSKey)
		if err != nil {
			return "", fmt.Errorf("error opening key file %s: %v", c.TLSKey, err)
		}
		b = append(b, fb...)
	}
	hash := sha256.New()
	hash.Write(b)
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

type natsContextDefaults struct {
	Name      string
	URL       string
	TLSCA     string
	TLSCert   string
	TLSKey    string
	TLSConfig *tls.Config
}

type pooledNatsConn struct {
	nc     *nats.Conn
	cp     *natsConnPool
	key    string
	count  uint64
	closed bool
}

func (pc *pooledNatsConn) Conn() *nats.Conn {
	return pc.nc
}

func (pc *pooledNatsConn) Close() {
	pc.ReturnToPool()
}

func (pc *pooledNatsConn) IsConnected() bool {
	return pc.nc.IsConnected()
}

func (pc *pooledNatsConn) IsClosed() bool {
	return pc.nc.IsClosed()
}

func (pc *pooledNatsConn) ReturnToPool() {
	pc.cp.cacheMu.Lock()
	pc.count--
	if pc.count == 0 {
		if pooledConn, ok := pc.cp.cache[pc.key]; ok && pc == pooledConn {
			delete(pc.cp.cache, pc.key)
		}
		pc.closed = true
		pc.cp.cacheMu.Unlock()
		pc.nc.Close()
		return
	}
	pc.cp.cacheMu.Unlock()
}

type natsConnPool struct {
	cache        map[string]*pooledNatsConn
	cacheMu      sync.Mutex
	group        *singleflight.Group
	natsDefaults *natsContextDefaults
	natsOpts     []nats.Option
	// connectFailed is called for every failed attempt to connect, unless
	// natsOpts or the options of a context have a ReconnectErrHandler
	connectFailed func(c *nats.Conn, user string, err error)
}

func newNatsConnPool(natsDefaults *natsContextDefaults, natsOpts []nats.Option) *natsConnPool {
	return &natsConnPool{
		cache:        make(map[string]*pooledNatsConn, 0),
		group:        &singleflight.Group{},
		natsDefaults: natsDefaults,
		natsOpts:     natsOpts,
	}
}

const getPooledConnMaxTries = 10

// Close does nothing: each pooled connection is closed when its last user
// returns it, and a connection in use may belong to another user of the pool.
func (cp *natsConnPool) Close(bool) {}

// Get returns a *pooledNatsConn
func (cp *natsConnPool) Get(cfg *NatsContext) (Conn, error) {
	if cfg == nil {
		return nil, fmt.Errorf("nats context must not be nil")
	}

	// copy cfg
	cfg = cfg.copy()

	// set defaults
	if cfg.Name == "" {
		cfg.Name = cp.natsDefaults.Name
	}
	if cfg.URL == "" {
		cfg.URL = cp.natsDefaults.URL
	}
	if cfg.TLSCA == "" {
		cfg.TLSCA = cp.natsDefaults.TLSCA
	}
	if cfg.TLSCert == "" {
		cfg.TLSCert = cp.natsDefaults.TLSCert
	}
	if cfg.TLSKey == "" {
		cfg.TLSKey = cp.natsDefaults.TLSKey
	}

	// get hash
	key, err := cfg.hash()
	if err != nil {
		return nil, err
	}

	for range getPooledConnMaxTries {
		connection, err := cp.getPooledConn(key, cfg)
		if err != nil {
			return nil, err
		}

		cp.cacheMu.Lock()
		if connection.closed {
			// ReturnToPool closed this while lock not held, try again
			cp.cacheMu.Unlock()
			continue
		}

		// increment count out of the pool
		connection.count++
		cp.cacheMu.Unlock()
		return connection, nil
	}

	return nil, fmt.Errorf("failed to get pooled connection after %d attempts", getPooledConnMaxTries)
}

// getPooledConn gets or establishes a *pooledNatsConn in a singleflight group, but does not increment its count
func (cp *natsConnPool) getPooledConn(key string, cfg *NatsContext) (*pooledNatsConn, error) {
	conn, err, _ := cp.group.Do(key, func() (any, error) {
		cp.cacheMu.Lock()
		pooledConn, ok := cp.cache[key]
		cp.cacheMu.Unlock()
		// a connection that is reconnecting recovers by itself, so share it
		// instead of dialing another one for the same credentials, unless the
		// caller expects Get to fail while the server is unreachable
		if ok && !pooledConn.IsClosed() && (cfg.RetryOnFailedConnect || pooledConn.IsConnected()) {
			return pooledConn, nil
		}

		// a new slice, as concurrent Gets for other credentials share cp.natsOpts
		var opts []nats.Option
		if cp.connectFailed != nil {
			user := cfg.user()
			opts = append(opts, nats.ReconnectErrHandler(func(c *nats.Conn, err error) {
				cp.connectFailed(c, user, err)
			}))
		}
		opts = append(opts, cp.natsOpts...)
		if cfg.RetryOnFailedConnect {
			opts = append(opts, nats.RetryOnFailedConnect(true))
		}
		opts = append(opts, cfg.NatsOpts...)

		if cfg.TokenFile != "" && cfg.Username != "" {
			opts = append(opts, nats.UserInfoHandler(func() (string, string) {
				return cfg.Username, getTokenFromFile(cfg.TokenFile)
			}))
		} else if cfg.TokenFile != "" {
			opts = append(opts, nats.TokenHandler(func() string {
				return getTokenFromFile(cfg.TokenFile)
			}))
		} else if cfg.Token != "" {
			opts = append(opts, nats.Token(cfg.Token))
		} else if cfg.Username != "" || cfg.Password != "" {
			opts = append(opts, nats.UserInfo(cfg.Username, cfg.Password))
		}

		opts = append(opts, func(o *nats.Options) error {
			if cfg.Name != "" {
				o.Name = cfg.Name
			}
			return nil
		})

		if cfg.JWT != "" && cfg.Seed != "" {
			opts = append(opts, nats.UserJWTAndSeed(cfg.JWT, cfg.Seed))
		}

		if cfg.Nkey != "" {
			opt, err := nats.NkeyOptionFromSeed(cfg.Nkey)
			if err != nil {
				return nil, fmt.Errorf("unable to load nkey: %v", err)
			}
			opts = append(opts, opt)
		}

		if cfg.Credentials != "" {
			opts = append(opts, nats.UserCredentials(cfg.Credentials))
		}

		if cfg.TLSCA != "" {
			opts = append(opts, nats.RootCAs(cfg.TLSCA))
		}

		if cfg.TLSCert != "" && cfg.TLSKey != "" {
			opts = append(opts, nats.ClientCert(cfg.TLSCert, cfg.TLSKey))
		}

		nc, err := nats.Connect(cfg.URL, opts...)
		if err != nil {
			return nil, err
		}

		connection := &pooledNatsConn{
			nc:  nc,
			cp:  cp,
			key: key,
		}

		cp.cacheMu.Lock()
		cp.cache[key] = connection
		cp.cacheMu.Unlock()

		return connection, err
	})

	if err != nil {
		return nil, err
	}

	connection, ok := conn.(*pooledNatsConn)
	if !ok {
		return nil, fmt.Errorf("not a pooledNatsConn")
	}
	return connection, nil
}

func getTokenFromFile(tokenfile string) string {
	b, err := os.ReadFile(tokenfile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
