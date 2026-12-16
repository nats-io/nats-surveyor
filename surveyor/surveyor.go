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

// Package surveyor is used to garner data from a NATS deployment for Prometheus
package surveyor

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"
	"github.com/sirupsen/logrus"
	"golang.org/x/crypto/bcrypt"
)

// Defaults
var (
	DefaultListenPort         = 7777
	DefaultListenAddress      = "0.0.0.0"
	DefaultURL                = nats.DefaultURL
	DefaultExpectedServers    = 1
	DefaultJszLimit           = 1024
	DefaultPollTimeout        = time.Second * 3
	DefaultServerResponseWait = 500 * time.Millisecond
	DefaultSysReqPrefix       = "$SYS.REQ"

	// bcryptPrefix from nats-server
	bcryptPrefix = "$2a$"
)

// Options are used to configure the NATS collector
type Options struct {
	Name                 string
	URLs                 string
	Credentials          string
	Nkey                 string
	JWT                  string
	Seed                 string
	NATSUser             string
	NATSPassword         string
	TokenFile            string
	PollTimeout          time.Duration
	ExpectedServers      int
	ServerResponseWait   time.Duration
	ListenAddress        string
	ListenPort           int
	CertFile             string
	KeyFile              string
	CaFile               string
	TLSFirst             bool
	HTTPCertFile         string
	HTTPKeyFile          string
	HTTPCaFile           string
	HTTPUser             string // User in metrics scrape by Prometheus.
	HTTPPassword         string
	Prefix               string // TODO
	ObservationConfigDir string
	JetStreamConfigDir   string
	Accounts             bool
	AccountsDetailed     bool
	Gatewayz             bool
	Raftz                bool
	RaftzGroups          bool
	RaftzActiveOnly      bool
	RaftzAccount         string
	Jsz                  CollectJsz
	JszLimit             int
	JszLeadersOnly       bool
	JszFilters           []JszFilter
	SysReqPrefix         string
	Logger               *logrus.Logger    // not exposed by CLI
	Provider             ConnProvider      // not exposed by CLI
	NATSOpts             []nats.Option     // not exposed by CLI
	ConstLabels          prometheus.Labels // not exposed by CLI
	EnablePprof          bool
	DisableHTTPServer    bool // not exposed by CLI
}

// GetDefaultOptions returns the default set of options
func GetDefaultOptions() *Options {
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "127.0.0.1"
	}

	opts := &Options{
		Name:               fmt.Sprintf("NATS_Surveyor - %s", hostname),
		ListenAddress:      DefaultListenAddress,
		ListenPort:         DefaultListenPort,
		URLs:               DefaultURL,
		PollTimeout:        DefaultPollTimeout,
		ExpectedServers:    DefaultExpectedServers,
		ServerResponseWait: DefaultServerResponseWait,
		Logger:             logrus.New(),
	}
	return opts
}

// A Surveyor instance
type Surveyor struct {
	sync.Mutex
	httpServer          *http.Server
	jsAdvisoryManager   *JSAdvisoryManager
	jsAdvisoryFSWatcher *jsAdvisoryFSWatcher
	listener            net.Listener
	logger              *logrus.Logger
	opts                Options
	promRegistry        *prometheus.Registry
	statzC              *StatzCollector
	serviceObsManager   *ServiceObsManager
	serviceObsFSWatcher *serviceObsFSWatcher
	connProvider        ConnProvider
	conn                Conn
	openConnections     []Conn
	running             bool
}

// NewSurveyor creates a surveyor
func NewSurveyor(opts *Options) (*Surveyor, error) {
	if opts.URLs == "" {
		return nil, fmt.Errorf("surveyor URLs field is required")
	}

	promRegistry := prometheus.NewRegistry()

	if opts.Provider == nil {
		opts.Provider = newSurveyorConnPool(opts, promRegistry)
	}

	serviceObsMetrics := NewServiceObservationMetrics(promRegistry, opts.ConstLabels)
	serviceObsManager := NewServiceObservationManager(opts.Provider, opts.Logger, serviceObsMetrics)
	serviceFsWatcher := newServiceObservationFSWatcher(opts.Logger, serviceObsManager)
	jsAdvisoryMetrics := NewJetStreamAdvisoryMetrics(promRegistry, opts.ConstLabels)
	jsAdvisoryManager := NewJetStreamAdvisoryManager(opts.Provider, opts.Logger, jsAdvisoryMetrics)
	jsFsWatcher := newJetStreamAdvisoryFSWatcher(opts.Logger, jsAdvisoryManager)
	promRegistry.MustRegister(serviceObsManager, jsAdvisoryManager)

	return &Surveyor{
		connProvider:        opts.Provider,
		openConnections:     make([]Conn, 0),
		jsAdvisoryManager:   jsAdvisoryManager,
		jsAdvisoryFSWatcher: jsFsWatcher,
		logger:              opts.Logger,
		opts:                *opts,
		promRegistry:        promRegistry,
		serviceObsManager:   serviceObsManager,
		serviceObsFSWatcher: serviceFsWatcher,
	}, nil
}

func (s *Surveyor) MetricInfos() []MetricInfo {
	infos := make([]MetricInfo, 0)
	infos = append(infos, s.statzC.MetricInfos()...)
	infos = append(infos, s.serviceObsManager.metrics.MetricInfos()...)
	infos = append(infos, s.jsAdvisoryManager.metrics.MetricInfos()...)
	return infos
}

func newSurveyorConnPool(opts *Options, registry *prometheus.Registry) *natsConnPool {
	natsDefaults := &natsContextDefaults{
		Name:    opts.Name,
		URL:     opts.URLs,
		TLSCert: opts.CertFile,
		TLSKey:  opts.KeyFile,
		TLSCA:   opts.CaFile,
	}

	reconnectCtr := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        prometheus.BuildFQName("nats", "survey", "nats_reconnects"),
		Help:        "Number of times the surveyor reconnected to the NATS cluster",
		ConstLabels: opts.ConstLabels,
	}, []string{"name"})
	registry.MustRegister(reconnectCtr)

	// nats.go reports every failed attempt of a connection that keeps retrying,
	// so log only the first one until it connects, and the first one that a server
	// turned down: that needs an operator, and may follow an outage
	var failed, turnedDown sync.Map
	forgetFailures := func(c *nats.Conn) {
		failed.Delete(c)
		turnedDown.Delete(c)
	}
	natsOpts := append([]nats.Option{},
		nats.ConnectHandler(func(c *nats.Conn) {
			forgetFailures(c)
			opts.Logger.Infof("%s connected to NATS Deployment: %s", c.Opts.Name, c.ConnectedAddr())
		}),
		nats.ReconnectHandler(func(c *nats.Conn) {
			forgetFailures(c)
			reconnectCtr.WithLabelValues(c.Opts.Name).Inc()
			opts.Logger.Infof("%q reconnected to %v", c.Opts.Name, c.ConnectedAddr())
		}),
		nats.DisconnectErrHandler(func(c *nats.Conn, err error) {
			if err != nil {
				opts.Logger.Warnf("%q disconnected, will possibly miss replies: %v", c.Opts.Name, err)
			}
		}),
		nats.ClosedHandler(func(c *nats.Conn) {
			forgetFailures(c)
			opts.Logger.Infof("%q connection closing", c.Opts.Name)
		}),
		nats.ErrorHandler(func(c *nats.Conn, s *nats.Subscription, err error) {
			if s != nil {
				opts.Logger.Warnf("Error: name=%q, subject=%s, err=%v", c.Opts.Name, s.Subject, err)
			} else {
				opts.Logger.Warnf("Error: name=%q err=%v", c.Opts.Name, err)
			}
		}),
		// Nothing replaces a closed pooled connection, so never give up on one,
		// not even on repeated auth errors (e.g. a rolled back password change).
		nats.MaxReconnects(-1),
		nats.IgnoreAuthErrorAbort(),
	)

	if opts.TLSFirst {
		natsOpts = append(natsOpts, nats.TLSHandshakeFirst())
	}

	natsOpts = append(natsOpts, opts.NATSOpts...)

	cp := newNatsConnPool(natsDefaults, natsOpts)
	cp.connectFailed = func(c *nats.Conn, user string, err error) {
		_, logged := failed.LoadOrStore(c, struct{}{})
		if !isNetworkError(err) {
			_, logged = turnedDown.LoadOrStore(c, struct{}{})
		}
		if !logged {
			opts.Logger.Warnf("%q could not connect with %s: %v", c.Opts.Name, user, err)
		}
	}
	return cp
}

// isNetworkError returns whether a connect failed because no server could be
// reached, and not because of credentials, TLS or a limit.
func isNetworkError(err error) bool {
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		// TLS alerts are an OpError as well
		return opErr.Op == "dial" || opErr.Op == "read" || opErr.Op == "write"
	}
	return errors.Is(err, nats.ErrNoServers) || errors.Is(err, io.EOF)
}

func (s *Surveyor) createStatszCollector() error {
	if s.opts.ExpectedServers == 0 {
		return nil
	}

	if s.opts.AccountsDetailed {
		s.opts.Accounts = true
	}

	if !s.opts.Accounts {
		s.logger.Debugln("Skipping per-account exports")
	}

	statzC, err := NewStatzCollectorOpts(
		WithNATSConnection(s.conn.Conn()),
		WithLogger(s.logger),
		WithNumServers(s.opts.ExpectedServers),
		WithServerDiscoveryWait(s.opts.ServerResponseWait),
		WithPollTimeout(s.opts.PollTimeout),
		WithCollectAccounts(s.opts.Accounts, s.opts.AccountsDetailed),
		WithCollectGatewayz(s.opts.Gatewayz),
		WithCollectRaftz(s.opts.Raftz),
		WithCollectRaftzGroups(s.opts.RaftzGroups),
		WithRaftzGroupsActiveOnly(s.opts.RaftzActiveOnly),
		WithRaftzAccountFilter(s.opts.RaftzAccount),
		WithCollectJsz(s.opts.Jsz, s.opts.JszLeadersOnly, s.opts.JszFilters),
		WithJszLimit(s.opts.JszLimit),
		WithSysRequestPrefix(s.opts.SysReqPrefix),
		WithConstantLabels(s.opts.ConstLabels),
	)
	if err != nil {
		return err
	}
	s.statzC = statzC

	return s.promRegistry.Register(s.statzC)
}

// generates the TLS config for https
func (s *Surveyor) generateHTTPTLSConfig() (*tls.Config, error) {
	//  Load in cert and private key
	cert, err := tls.LoadX509KeyPair(s.opts.HTTPCertFile, s.opts.HTTPKeyFile)
	if err != nil {
		return nil, fmt.Errorf("error parsing X509 certificate/key pair (%s, %s): %v",
			s.opts.HTTPCertFile, s.opts.HTTPKeyFile, err)
	}
	cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("error parsing certificate (%s): %v",
			s.opts.HTTPCertFile, err)
	}
	// Create our TLS configuration
	config := &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.NoClientCert,
		MinVersion:   tls.VersionTLS12,
	}
	// Add in CAs if applicable.
	if s.opts.HTTPCaFile != "" {
		rootPEM, err := os.ReadFile(s.opts.HTTPCaFile)
		if err != nil || rootPEM == nil {
			return nil, fmt.Errorf("failed to load root ca certificate (%s): %v", s.opts.HTTPCaFile, err)
		}
		pool := x509.NewCertPool()
		ok := pool.AppendCertsFromPEM(rootPEM)
		if !ok {
			return nil, fmt.Errorf("failed to parse root ca certificate")
		}
		config.ClientCAs = pool
	}
	return config, nil
}

// isBcrypt checks whether the given password or token is bcrypted.
func isBcrypt(password string) bool {
	return strings.HasPrefix(password, bcryptPrefix)
}

func (s *Surveyor) isValidUserPass(user, password string) bool {
	if user != s.opts.HTTPUser {
		return false
	}
	exporterPassword := s.opts.HTTPPassword
	if isBcrypt(exporterPassword) {
		if err := bcrypt.CompareHashAndPassword([]byte(exporterPassword), []byte(password)); err != nil {
			return false
		}
	} else if exporterPassword != password {
		return false
	}
	return true
}

func (s *Surveyor) httpAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if s.opts.HTTPUser != "" {
			auth := strings.SplitN(r.Header.Get("Authorization"), " ", 2)
			if len(auth) != 2 || auth[0] != "Basic" {
				http.Error(rw, "authorization failed", http.StatusUnauthorized)
				return
			}

			payload, err := base64.StdEncoding.DecodeString(auth[1])
			if err != nil {
				http.Error(rw, "authorization failed", http.StatusBadRequest)
				return
			}
			pair := strings.SplitN(string(payload), ":", 2)

			if len(pair) != 2 || !s.isValidUserPass(pair[0], pair[1]) {
				http.Error(rw, "authorization failed", http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(rw, r)
	})
}

// getScrapeHandler returns a chain of handlers that handles auth, concurency checks
// and the prometheus handlers
func (s *Surveyor) getScrapeHandler() http.Handler {
	return s.httpAuthMiddleware(promhttp.InstrumentMetricHandler(
		s.promRegistry, promhttp.HandlerFor(s.promRegistry, promhttp.HandlerOpts{}),
	))
}

// startHTTP configures and starts the HTTP server for applications to poll data from
// exporter.
// caller must lock
func (s *Surveyor) startHTTP() error {
	var hp string
	var err error
	var proto string
	var config *tls.Config
	var listener net.Listener

	hp = net.JoinHostPort(s.opts.ListenAddress, strconv.Itoa(s.opts.ListenPort))

	// If a certificate file has been specified, setup TLS with the
	// key provided.
	if s.opts.HTTPCertFile != "" {
		proto = "https"
		s.logger.Debugln("Certificate file specified; using https.")
		config, err = s.generateHTTPTLSConfig()
		if err != nil {
			return err
		}
		listener, err = tls.Listen("tcp", hp, config)
	} else {
		proto = "http"
		s.logger.Debugln("No certificate file specified; using listener.")
		listener, err = net.Listen("tcp", hp)
	}

	if err != nil {
		s.logger.Errorf("can't start HTTP listener: %v", err)
		return err
	}

	s.listener = listener
	s.logger.Infof("Prometheus exporter listening at %s://%s/metrics", proto, hp)

	mux := http.NewServeMux()
	mux.Handle("/metrics", s.getScrapeHandler())
	mux.HandleFunc("/healthz", func(resp http.ResponseWriter, req *http.Request) {
		resp.Write([]byte("ok"))
	})
	if s.opts.EnablePprof {
		// copy of Init() from 	"net/http/pprof"
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
		s.logger.Infof("Unauthenticated pprof endpoint enabled at /debug/pprof/")
	}

	httpServer := &http.Server{
		Addr:           hp,
		Handler:        mux,
		MaxHeaderBytes: 1 << 20,
		TLSConfig:      config,
	}
	s.httpServer = httpServer

	go func() {
		err := httpServer.Serve(listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Errorf("Unable to start HTTP server (may already be running): %v", err)
		}
	}()

	return nil
}

func (s *Surveyor) startJetStreamAdvisories() {
	if s.jsAdvisoryManager.IsRunning() {
		return
	}

	s.jsAdvisoryManager.Start()
	dir := s.opts.JetStreamConfigDir
	if dir == "" {
		s.logger.Debugln("skipping JetStream advisory startup, no directory configured")
		return
	}

	fs, err := os.Stat(dir)
	if err != nil {
		s.jsAdvisoryFSWatcher.configErrors.record(dir, err)
		s.logger.Errorf("could not start JetStream advisories, dir %s, error: %v", dir, err)
		return
	}

	if !fs.IsDir() {
		s.jsAdvisoryFSWatcher.configErrors.record(dir, errors.New("not a directory"))
		s.logger.Errorf("could not start JetStream advisories, %s is not a directory", dir)
		return
	}

	if err := s.jsAdvisoryFSWatcher.start(); err != nil {
		s.logger.Warnf("could not start JetStream advisories filesystem watcher: %s", err)
	}

	// the separator makes the walk follow a symlink to the directory
	_ = filepath.WalkDir(dir+string(filepath.Separator), s.jsAdvisoryFSWatcher.startAdvisoriesInDir())
	s.jsAdvisoryFSWatcher.run()
}

func (s *Surveyor) startServiceObservations() {
	if s.serviceObsManager.IsRunning() {
		return
	}

	s.serviceObsManager.Start()
	dir := s.opts.ObservationConfigDir
	if dir == "" {
		s.logger.Debugln("skipping service observation startup, no directory configured")
		return
	}

	fs, err := os.Stat(dir)
	if err != nil {
		s.serviceObsFSWatcher.configErrors.record(dir, err)
		s.logger.Errorf("could not start service observations, dir %s, error: %v", dir, err)
		return
	}

	if !fs.IsDir() {
		s.serviceObsFSWatcher.configErrors.record(dir, errors.New("not a directory"))
		s.logger.Errorf("could not start service observations, %s is not a directory", dir)
		return
	}

	if err := s.serviceObsFSWatcher.start(); err != nil {
		s.logger.Warnf("could not start service observations filesystem watcher: %s", err)
	}

	// the separator makes the walk follow a symlink to the directory
	_ = filepath.WalkDir(dir+string(filepath.Separator), s.serviceObsFSWatcher.startObservationsInDir())
	s.serviceObsFSWatcher.run()
}

func (s *Surveyor) ServiceObservationManager() *ServiceObsManager {
	return s.serviceObsManager
}

func (s *Surveyor) JetStreamAdvisoryManager() *JSAdvisoryManager {
	return s.jsAdvisoryManager
}

// Start starts the surveyor
func (s *Surveyor) Start() error {
	s.Lock()
	defer s.Unlock()

	if s.running {
		if s.conn != nil && !s.conn.IsClosed() {
			// already running
			return nil
		}

		s.Unlock()
		s.Stop()
		s.Lock()
	}

	var err error
	natsCtx := &NatsContext{
		Credentials: s.opts.Credentials,
		Nkey:        s.opts.Nkey,
		JWT:         s.opts.JWT,
		Seed:        s.opts.Seed,
		Username:    s.opts.NATSUser,
		Password:    s.opts.NATSPassword,
		TokenFile:   s.opts.TokenFile,
	}

	s.conn, err = s.connProvider.Get(natsCtx)
	if err != nil {
		return err
	}

	s.running = true

	if s.statzC == nil {
		if err := s.createStatszCollector(); err != nil {
			return err
		}
	}

	s.startServiceObservations()
	s.startJetStreamAdvisories()

	if !s.opts.DisableHTTPServer && s.listener == nil && s.httpServer == nil {
		if err := s.startHTTP(); err != nil {
			return err
		}
	}

	return nil
}

// Stop stops the surveyor
func (s *Surveyor) Stop() {
	s.Lock()
	defer s.Unlock()

	if !s.running {
		// already stopped
		return
	}

	if s.httpServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.httpServer.Shutdown(ctx)
		s.httpServer = nil
	}

	if s.listener != nil {
		_ = s.listener.Close()
		s.listener = nil
	}

	if s.statzC != nil {
		s.promRegistry.Unregister(s.statzC)
		s.statzC = nil
	}

	s.serviceObsFSWatcher.stop()
	s.serviceObsManager.Stop()

	s.jsAdvisoryFSWatcher.stop()
	s.jsAdvisoryManager.Stop()

	if s.conn != nil {
		s.conn.Close()
		s.conn = nil
	}

	s.connProvider.Close(true)
	s.running = false
}

// Gather implements the prometheus.Gatherer interface
func (s *Surveyor) Gather() ([]*dto.MetricFamily, error) {
	return s.promRegistry.Gather()
}
