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
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/fsnotify/fsnotify"
	"github.com/nats-io/jsm.go"
	"github.com/nats-io/jsm.go/api/server/metric"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/sirupsen/logrus"
)

type ServiceObsMetrics struct {
	observationsGauge            *Gauge
	observationListenerConnected *GaugeVec // collected by ServiceObsManager
	observationFailedConfigs     *Gauge

	observationsReceived        *CounterVec
	serviceRequestStatus        *CounterVec
	invalidObservationsReceived *CounterVec
	serviceLatency              *HistogramVec
	totalLatency                *HistogramVec
	requestorRTT                *HistogramVec
	responderRTT                *HistogramVec
	systemRTT                   *HistogramVec
}

func NewServiceObservationMetrics(registry *prometheus.Registry, constLabels prometheus.Labels) *ServiceObsMetrics {
	metrics := &ServiceObsMetrics{
		observationsGauge: newGauge(
			prometheus.BuildFQName("nats", "latency", "observations_count"),
			"Number of Service Latency listeners that are running",
			constLabels,
		),

		observationListenerConnected: newGaugeVec(
			prometheus.BuildFQName("nats", "latency", "observation_listener_connected"),
			"Whether the connection of a Service Latency listener is connected (1) or not (0)",
			constLabels,
			[]string{"listener_id", "service"},
		),

		observationFailedConfigs: newGauge(
			prometheus.BuildFQName("nats", "latency", "observation_failed_configs"),
			"Number of Service Latency config files and directories that currently fail to load",
			constLabels,
		),

		observationsReceived: newCounterVec(
			prometheus.BuildFQName("nats", "latency", "observations_received_count"),
			"Number of observations received by this surveyor across all services",
			constLabels,
			[]string{"service", "app", "account"},
		),

		serviceRequestStatus: newCounterVec(
			prometheus.BuildFQName("nats", "latency", "observation_status_count"),
			"The status result codes for requests to a service",
			constLabels,
			[]string{"service", "status", "account"},
		),

		invalidObservationsReceived: newCounterVec(
			prometheus.BuildFQName("nats", "latency", "observation_error_count"),
			"Number of observations received by this surveyor across all services that could not be handled",
			constLabels,
			[]string{"service", "account"},
		),

		serviceLatency: newHistogramVec(
			prometheus.BuildFQName("nats", "latency", "service_duration"),
			"Time spent serving the request in the service",
			constLabels,
			[]string{"service", "app", "account"},
		),

		totalLatency: newHistogramVec(
			prometheus.BuildFQName("nats", "latency", "total_duration"),
			"Total time spent serving a service including network overheads",
			constLabels,
			[]string{"service", "app", "account"},
		),

		requestorRTT: newHistogramVec(
			prometheus.BuildFQName("nats", "latency", "requestor_rtt"),
			"The RTT to the client making a request",
			constLabels,
			[]string{"service", "app", "account"},
		),

		responderRTT: newHistogramVec(
			prometheus.BuildFQName("nats", "latency", "responder_rtt"),
			"The RTT to the service serving the request",
			constLabels,
			[]string{"service", "app", "account"},
		),

		systemRTT: newHistogramVec(
			prometheus.BuildFQName("nats", "latency", "system_rtt"),
			"The RTT within the NATS system - time traveling clusters, gateways and leaf nodes",
			constLabels,
			[]string{"service", "app", "account"},
		),
	}

	registry.MustRegister(metrics.invalidObservationsReceived)
	registry.MustRegister(metrics.observationsReceived)
	registry.MustRegister(metrics.serviceRequestStatus)
	registry.MustRegister(metrics.serviceLatency)
	registry.MustRegister(metrics.totalLatency)
	registry.MustRegister(metrics.requestorRTT)
	registry.MustRegister(metrics.responderRTT)
	registry.MustRegister(metrics.systemRTT)
	registry.MustRegister(metrics.observationsGauge)
	registry.MustRegister(metrics.observationFailedConfigs)

	return metrics
}

// MetricInfos returns metadata about the metrics used by ServiceObsMetrics
func (s *ServiceObsMetrics) MetricInfos() []MetricInfo {
	return []MetricInfo{
		s.observationsGauge,
		s.observationListenerConnected,
		s.observationFailedConfigs,
		s.observationsReceived,
		s.serviceRequestStatus,
		s.invalidObservationsReceived,
		s.serviceLatency,
		s.totalLatency,
		s.requestorRTT,
		s.responderRTT,
		s.systemRTT,
	}
}

// ServiceObsConfig is used to configure service observations
type ServiceObsConfig struct {
	// unique identifier
	ID string `json:"id"`

	// service settings
	ServiceName string `json:"name"`
	Topic       string `json:"topic"`

	// connection options
	JWT         string `json:"jwt"`
	Seed        string `json:"seed"`
	Credentials string `json:"credential"`
	Nkey        string `json:"nkey"`
	Token       string `json:"token"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	TLSCA       string `json:"tls_ca"`
	TLSCert     string `json:"tls_cert"`
	TLSKey      string `json:"tls_key"`

	// additional opts available via ServiceObsConfig directly (not from config file)

	// optional configuration for importing observations from other accounts
	ExternalAccountConfig *ServiceObservationExternalAccountConfig `json:"-"`

	// optional provided interface for obtaining NATS connection
	ConnProvider ConnProvider `json:"-"`
	// unique identifier for set of NATS options, to permit reload on change
	// required with NatsOpts that differ between configs: the options cannot be
	// compared, so configs that are otherwise equal share a connection, even one
	// that the server rejects
	NatsOptsID string `json:"nats_opts_id"`
	// nats options appended to base surveyor options
	NatsOpts []nats.Option `json:"-"`
}

type ServiceObservationExternalAccountConfig struct {
	// account name position in subject, used when aggregating services across multiple accounts
	AccountTokenPosition int `json:"account_token_position"`
	// optional service name position in subject, useful when aggregating services across multiple accounts
	// if not set, account name from account_token_position is used
	ServiceNamePosition int `json:"service_name_position"`
}

// Validate is used to validate a ServiceObsConfig
func (o *ServiceObsConfig) Validate() error {
	if o == nil {
		return fmt.Errorf("service observation config cannot be nil")
	}

	var errs []string
	if o.ID == "" {
		errs = append(errs, "id is required")
	}

	if o.ServiceName == "" {
		errs = append(errs, "name is required")
	}

	if o.Topic == "" {
		errs = append(errs, "topic is required")
	} else if err := validateSubject("topic", o.Topic); err != nil {
		errs = append(errs, err.Error())
	}
	if o.ExternalAccountConfig != nil {
		topicTokens := strings.Split(o.Topic, ".")
		switch {
		case o.ExternalAccountConfig.AccountTokenPosition <= 0:
			errs = append(errs, "external_account_config.account_token_position is required")
		case o.ExternalAccountConfig.AccountTokenPosition > len(topicTokens):
			errs = append(errs, "external_account_config.account_token_position is greater than the number of tokens in the topic")
		case topicTokens[o.ExternalAccountConfig.AccountTokenPosition-1] != "*":
			errs = append(errs, "external_account_config.account_token_position must point to a wildcard token in the topic")
		}
		switch {
		case o.ExternalAccountConfig.ServiceNamePosition < 0:
			errs = append(errs, "external_account_config.service_name_position must be greater than 0")
		case o.ExternalAccountConfig.ServiceNamePosition == 0:
			// optional
		case o.ExternalAccountConfig.ServiceNamePosition > len(topicTokens):
			errs = append(errs, "external_account_config.service_name_position is greater than the number of tokens in the topic")
		case topicTokens[o.ExternalAccountConfig.ServiceNamePosition-1] != "*":
			errs = append(errs, "external_account_config.service_name_position must point to a wildcard token in the topic")
		}
	}

	if len(errs) == 0 {
		return nil
	}

	return errors.New(strings.Join(errs, ", "))
}

func (o *ServiceObsConfig) copy() *ServiceObsConfig {
	if o == nil {
		return nil
	}
	cp := *o
	return &cp
}

// NewServiceObservationConfigFromFile creates a new ServiceObsConfig from a file
// the ID of the ServiceObsConfig is set to the filename f
func NewServiceObservationConfigFromFile(f string) (*ServiceObsConfig, error) {
	js, err := os.ReadFile(f)
	if err != nil {
		return nil, err
	}

	obs := &ServiceObsConfig{}
	err = json.Unmarshal(js, obs)
	if err != nil {
		return nil, fmt.Errorf("invalid service observation config: %s: %s", f, err)
	}
	obs.ID = f
	err = obs.Validate()
	if err != nil {
		return nil, fmt.Errorf("invalid service observation config: %s: %s", f, err)
	}

	return obs, nil
}

// serviceObsListener listens for observations from nats service latency checks
type serviceObsListener struct {
	sync.Mutex
	config   *ServiceObsConfig
	provider ConnProvider
	logger   *logrus.Logger
	metrics  *ServiceObsMetrics
	conn     Conn
	sub      *nats.Subscription
	running  bool
}

func newServiceObservationListener(config *ServiceObsConfig, provider ConnProvider, logger *logrus.Logger, metrics *ServiceObsMetrics) (*serviceObsListener, error) {
	err := config.Validate()
	if err != nil {
		return nil, fmt.Errorf("invalid service observation config for id: %s, service name: %s, error: %v", config.ID, config.ServiceName, err)
	}

	return &serviceObsListener{
		config:   config,
		provider: provider,
		logger:   logger,
		metrics:  metrics,
	}, nil
}

func (o *serviceObsListener) natsContext() *NatsContext {
	natsCtx := &NatsContext{
		JWT:         o.config.JWT,
		Seed:        o.config.Seed,
		Credentials: o.config.Credentials,
		Nkey:        o.config.Nkey,
		Token:       o.config.Token,
		Username:    o.config.Username,
		Password:    o.config.Password,
		TLSCA:       o.config.TLSCA,
		TLSCert:     o.config.TLSCert,
		TLSKey:      o.config.TLSKey,
		NatsOptsID:  o.config.NatsOptsID,
		NatsOpts:    o.config.NatsOpts,
		// nothing restarts a listener that failed to start, so keep connecting
		// in the background
		RetryOnFailedConnect: true,
	}

	// legacy Credentials field
	if natsCtx.Credentials == "" && o.config.Credentials != "" {
		natsCtx.Credentials = o.config.Credentials
		o.logger.Warnf("deprecated service observation config field 'credential', use 'creds' instead for id: %s, service name: %s", o.config.ID, o.config.ServiceName)
	}
	return natsCtx
}

// Start starts listening for observations
func (o *serviceObsListener) Start() error {
	o.Lock()
	defer o.Unlock()

	if o.running {
		if o.conn != nil && o.conn.IsConnected() {
			// already started
			return nil
		}
		o.Unlock()
		o.Stop()
		o.Lock()
	}

	var err error
	o.conn, err = o.provider.Get(o.natsContext())
	if err != nil {
		return fmt.Errorf("nats connection failed for id: %s, service name: %s, error: %v", o.config.ID, o.config.ServiceName, err)
	}

	o.running = true

	sub, err := o.conn.Conn().Subscribe(o.config.Topic, o.observationHandler)
	if err != nil {
		o.conn.Close()
		return fmt.Errorf("could not subscribe to service observation topic for id: %s, service name: %s, topic: %s, error: %v", o.config.ID, o.config.ServiceName, o.config.Topic, err)
	}

	o.sub = sub
	o.metrics.observationsGauge.Inc()
	o.logger.Infof("started service observation for id: %s, service name: %s, topic: %s", o.config.ID, o.config.ServiceName, o.config.Topic)
	if !o.conn.IsConnected() {
		o.logger.Warnf("service observation for id: %s, service name: %s is not connected yet, retrying in the background", o.config.ID, o.config.ServiceName)
	}
	return nil
}

func (o *serviceObsListener) observationHandler(m *nats.Msg) {
	serviceName := o.config.ServiceName
	var accountName string
	var err error
	if o.config.ExternalAccountConfig != nil {
		if o.config.ExternalAccountConfig.AccountTokenPosition != 0 {
			accountName, err = getTokenFromSubject(m.Subject, o.config.ExternalAccountConfig.AccountTokenPosition)
			if err != nil {
				o.metrics.invalidObservationsReceived.WithLabelValues(o.config.ServiceName, accountName).Inc()
				o.logger.Warnf("invalid service observation subject received for id: %s, service name: %s, error: %v, subject: %s", o.config.ID, o.config.ServiceName, err, m.Subject)
				return
			}
		}
		if o.config.ExternalAccountConfig.ServiceNamePosition != 0 {
			serviceName, err = getTokenFromSubject(m.Subject, o.config.ExternalAccountConfig.ServiceNamePosition)
			if err != nil {
				o.metrics.invalidObservationsReceived.WithLabelValues(o.config.ServiceName, accountName).Inc()
				o.logger.Warnf("invalid service observation subject received for id: %s, service name: %s, error: %v, subject: %s", o.config.ID, o.config.ServiceName, err, m.Subject)
				return
			}
		} else {
			serviceName = accountName
		}
	}
	kind, obs, err := jsm.ParseEvent(m.Data)
	if err != nil {
		o.metrics.invalidObservationsReceived.WithLabelValues(serviceName, accountName).Inc()
		o.logger.Warnf("unparsable service observation received for id: %s, service name: %s, error: %v, data: %q", o.config.ID, serviceName, err, m.Data)
		return
	}

	switch obs := obs.(type) {
	case *metric.ServiceLatencyV1:
		o.metrics.observationsReceived.WithLabelValues(serviceName, obs.Responder.Name, accountName).Inc()
		o.metrics.serviceLatency.WithLabelValues(serviceName, obs.Responder.Name, accountName).Observe(obs.ServiceLatency.Seconds())
		o.metrics.totalLatency.WithLabelValues(serviceName, obs.Responder.Name, accountName).Observe(obs.TotalLatency.Seconds())
		o.metrics.requestorRTT.WithLabelValues(serviceName, obs.Responder.Name, accountName).Observe(obs.Requestor.RTT.Seconds())
		o.metrics.responderRTT.WithLabelValues(serviceName, obs.Responder.Name, accountName).Observe(obs.Responder.RTT.Seconds())
		o.metrics.systemRTT.WithLabelValues(serviceName, obs.Responder.Name, accountName).Observe(obs.SystemLatency.Seconds())

		if obs.Status == 0 {
			o.metrics.serviceRequestStatus.WithLabelValues(serviceName, "500", accountName).Inc()
		} else {
			o.metrics.serviceRequestStatus.WithLabelValues(serviceName, strconv.Itoa(obs.Status), accountName).Inc()
		}

	default:
		o.metrics.invalidObservationsReceived.WithLabelValues(serviceName, accountName).Inc()
		o.logger.Warnf("unsupported service observation received for id: %s, service name: %s, kind: %s", o.config.ID, serviceName, kind)
		return
	}
}

// maxSubjectLen is the longest subject that fits in the control line of a
// server with the default max_control_line, next to the two spaces and the
// subscription id nats.go sends after it. A server does not announce its limit,
// so a lower one is not covered.
const maxSubjectLen = server.MAX_CONTROL_LINE_SIZE - len("  9223372036854775807")

// validateSubject returns an error if subscribing to subject would close the
// connection: the server answers an invalid or too long subject with an -ERR on
// which nats.go closes it for good. Listeners with the same credentials share a
// connection, so that would stop all of them.
func validateSubject(name, subject string) error {
	if len(subject) > maxSubjectLen {
		return fmt.Errorf("%s is longer than %d bytes", name, maxSubjectLen)
	}
	if !server.IsValidSubject(subject) {
		return fmt.Errorf("%s is not a valid subject", name)
	}
	return nil
}

func getTokenFromSubject(subject string, token int) (string, error) {
	parts := strings.Split(subject, ".")
	if token <= 0 || token > len(parts) {
		return "", fmt.Errorf("invalid subject: %q: expected token on position %d", subject, token)
	}
	return parts[token-1], nil
}

// Stop stops listening for observations
func (o *serviceObsListener) Stop() {
	o.Lock()
	defer o.Unlock()
	if !o.running {
		// already stopped
		return
	}

	if o.sub != nil {
		_ = o.sub.Unsubscribe()
		o.sub = nil
	}

	o.metrics.observationsGauge.Dec()
	o.conn.Close()
	o.conn = nil
	o.running = false
}

// ServiceObsManager exposes methods to operate on service observations
type ServiceObsManager struct {
	sync.Mutex
	provider    ConnProvider
	listenerMap map[string]*serviceObsListener
	runs        int // counts calls of Start
	logger      *logrus.Logger
	metrics     *ServiceObsMetrics
}

// NewServiceObservationManager creates a ServiceObsManager for managing Service Observations
func NewServiceObservationManager(provider ConnProvider, logger *logrus.Logger, metrics *ServiceObsMetrics) *ServiceObsManager {
	return &ServiceObsManager{
		provider: provider,
		logger:   logger,
		metrics:  metrics,
	}
}

func (om *ServiceObsManager) Start() {
	om.Lock()
	defer om.Unlock()
	if om.listenerMap != nil {
		// already started
		return
	}

	om.listenerMap = map[string]*serviceObsListener{}
	om.runs++
}

// IsRunning returns true if the observation manager is running or false if it is stopped
func (om *ServiceObsManager) IsRunning() bool {
	om.Lock()
	defer om.Unlock()
	return om.listenerMap != nil
}

func (om *ServiceObsManager) Stop() {
	om.Lock()
	defer om.Unlock()
	if om.listenerMap == nil {
		// already stopped
		return
	}

	// all at once, as each may wait for nats.go to finish a dial
	var wg sync.WaitGroup
	for _, obs := range om.listenerMap {
		wg.Go(obs.Stop)
	}
	wg.Wait()
	om.listenerMap = nil
}

// ConfigMap returns a map of id:*ServiceObsConfig for all running observations
func (om *ServiceObsManager) ConfigMap() map[string]*ServiceObsConfig {
	om.Lock()
	defer om.Unlock()

	obsMap := make(map[string]*ServiceObsConfig, len(om.listenerMap))
	if om.listenerMap == nil {
		return obsMap
	}

	for id, obs := range om.listenerMap {
		// copy so that internal references cannot be changed
		obsMap[id] = obs.config.copy()
	}

	return obsMap
}

// Set creates or updates an observation
// if an observation exists with the same ID, it is updated
// otherwise, a new observation is created
//
// Set returns nil even if the observation is not connected yet, because NATS is
// unreachable, rejects the credentials or fails the TLS handshake: it keeps
// connecting in the background. To get an error instead, add
// nats.RetryOnFailedConnect(false) to NatsOpts, and set a NatsOptsID that only
// configs with this option use. Without one, the observation may share the
// connection of another config that is still retrying.
func (om *ServiceObsManager) Set(config *ServiceObsConfig) error {
	err := config.Validate()
	if err != nil {
		return err
	}

	// copy so that internal references cannot be changed
	config = config.copy()

	om.Lock()
	if om.listenerMap == nil {
		om.Unlock()
		return fmt.Errorf("observation %w; could not set observation for id: %s, service name: %s", errManagerStopped, config.ID, config.ServiceName)
	}

	existingObs, found := om.listenerMap[config.ID]
	runs := om.runs
	om.Unlock()

	if found && reflect.DeepEqual(config, existingObs.config) {
		return nil
	}

	provider := om.provider
	if config.ConnProvider != nil {
		provider = config.ConnProvider
	}

	obs, err := newServiceObservationListener(config, provider, om.logger, om.metrics)
	if err != nil {
		return fmt.Errorf("could not set observation for id: %s, service name: %s, error: %v", config.ID, config.ServiceName, err)
	}

	if err := obs.Start(); err != nil {
		return fmt.Errorf("could not start observation for id: %s, service name: %s, error: %v", config.ID, config.ServiceName, err)
	}

	om.Lock()
	// also if it was started again, as the config may be outdated
	if om.listenerMap == nil || om.runs != runs {
		om.Unlock()
		obs.Stop()
		return fmt.Errorf("observation %w; could not set observation for id: %s, service name: %s", errManagerStopped, config.ID, config.ServiceName)
	}

	// not the one from before Start, as another Set may have replaced it since
	existingObs, found = om.listenerMap[config.ID]
	om.listenerMap[config.ID] = obs
	om.Unlock()

	if found {
		existingObs.Stop()
	}
	return nil
}

// Delete deletes existing observations with provided ID
func (om *ServiceObsManager) Delete(id string) error {
	om.Lock()
	if om.listenerMap == nil {
		om.Unlock()
		return fmt.Errorf("could not delete observation id: %s: observation manager is stopped", id)
	}

	existingObs, found := om.listenerMap[id]
	if !found {
		om.Unlock()
		return fmt.Errorf("observation with given ID does not exist: %s", id)
	}

	delete(om.listenerMap, id)
	om.Unlock()

	existingObs.Stop()
	return nil
}

// Describe implements prometheus.Collector.
func (om *ServiceObsManager) Describe(ch chan<- *prometheus.Desc) {
	ch <- om.metrics.observationListenerConnected.Desc()
}

// Collect implements prometheus.Collector, reporting whether each observation's
// connection is connected.
func (om *ServiceObsManager) Collect(ch chan<- prometheus.Metric) {
	om.Lock()
	listeners := make([]listenerConn, 0, len(om.listenerMap))
	// listeners in the map are running, so their conn is set
	for id, obs := range om.listenerMap {
		listeners = append(listeners, listenerConn{obs.conn, id, obs.config.ServiceName})
	}
	om.Unlock()
	collectConnected(ch, om.metrics.observationListenerConnected, listeners)
}

type serviceObsFSWatcher struct {
	sync.Mutex
	logger       *logrus.Logger
	om           *ServiceObsManager
	stopCh       chan struct{}
	watcher      *fsnotify.Watcher
	configErrors *configErrors
}

func newServiceObservationFSWatcher(logger *logrus.Logger, om *ServiceObsManager) *serviceObsFSWatcher {
	return &serviceObsFSWatcher{
		logger:       logger,
		om:           om,
		configErrors: newConfigErrors(om.metrics.observationFailedConfigs),
	}
}

func (w *serviceObsFSWatcher) start() error {
	w.Lock()
	defer w.Unlock()
	w.configErrors.reset()
	if w.watcher != nil {
		return nil
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	w.watcher = watcher
	w.stopCh = make(chan struct{}, 1)
	return nil
}

// run handles the events since start, if that succeeded. It is called once the
// directory is loaded, so that a file that changes meanwhile is not loaded
// twice at the same time.
func (w *serviceObsFSWatcher) run() {
	w.Lock()
	defer w.Unlock()
	if w.watcher == nil {
		return
	}

	watcher, stopCh := w.watcher, w.stopCh
	go func() {
		for {
			select {
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if err := w.handleWatcherEvent(event); err != nil {
					w.logger.Warn(err)
				}
			// Errors is unbuffered: fsnotify delivers no further events until an
			// error is received or the watcher is closed
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				w.logger.Warnf("service observations filesystem watcher error: %v", err)
			case <-stopCh:
				return
			}
		}
	}()
}

func (w *serviceObsFSWatcher) stop() {
	w.Lock()
	defer w.Unlock()
	w.configErrors.reset()

	if w.watcher == nil {
		return
	}

	w.stopCh <- struct{}{}
	_ = w.watcher.Close()
	w.watcher = nil
}

// startObservationsInDir logs entries that fail to load and continues the walk.
func (w *serviceObsFSWatcher) startObservationsInDir() fs.WalkDirFunc {
	return func(path string, info fs.DirEntry, err error) error {
		if err != nil {
			w.configErrors.record(path, err)
			w.logger.Errorf("could not read observation path: %s, error: %v", path, err)
			return nil
		}

		// skip directories starting with '..'
		// this prevents double observation loading when using kubernetes mounts
		if info.IsDir() && strings.HasPrefix(info.Name(), "..") {
			return filepath.SkipDir
		}

		if info.IsDir() {
			w.Lock()
			if w.watcher != nil {
				_ = w.watcher.Add(path)
			}
			w.Unlock()
		}

		if filepath.Ext(info.Name()) != ".json" {
			return nil
		}

		w.load(path)
		return nil
	}
}

// load starts or updates the observation configured in path, logging and
// counting a failure.
func (w *serviceObsFSWatcher) load(path string) {
	config, err := NewServiceObservationConfigFromFile(path)
	if err == nil {
		err = w.om.Set(config)
	}
	if errors.Is(err, errManagerStopped) {
		// surveyor stopped while the listener was connecting
		return
	}
	w.configErrors.record(path, err)
	if err != nil {
		w.logger.Errorf("could not create observation from path: %s, error: %v", path, err)
	}
}

func (w *serviceObsFSWatcher) handleWatcherEvent(event fsnotify.Event) error {
	path := event.Name

	// on macOS and BSD, fsnotify can report a deleted file as the creation of
	// ".", or as the removal of a file without a name
	if filepath.Clean(path) == "." {
		return nil
	}

	// a renamed file or directory no longer fails to load under its old path
	if event.Has(fsnotify.Rename) {
		w.configErrors.forget(path)
	}

	switch {
	case event.Has(fsnotify.Create):
		return w.handleCreateEvent(path)
	case event.Has(fsnotify.Write) && !event.Has(fsnotify.Remove):
		return w.handleWriteEvent(path)
	case event.Has(fsnotify.Remove):
		return w.handleRemoveEvent(path)
	}
	return nil
}

func (w *serviceObsFSWatcher) handleCreateEvent(path string) error {
	stat, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("could not stat observation path: %s, error: %v", path, err)
	}

	// if a new directory was created, start observations in dir
	if stat.IsDir() {
		return filepath.WalkDir(path, w.startObservationsInDir())
	}

	// if not a directory and not a JSON, ignore
	if filepath.Ext(stat.Name()) != ".json" {
		return nil
	}

	// handle as a write event
	return w.handleWriteEvent(path)
}

func (w *serviceObsFSWatcher) handleWriteEvent(path string) error {
	stat, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("could not stat observation path: %s, error: %v", path, err)
	}

	// if not a JSON file, ignore
	if stat.IsDir() || filepath.Ext(stat.Name()) != ".json" {
		return nil
	}

	w.load(path)
	return nil
}

func (w *serviceObsFSWatcher) handleRemoveEvent(path string) error {
	w.configErrors.forget(path)
	var removeIDs []string
	configMap := w.om.ConfigMap()
	dir := strings.TrimSuffix(path, string(filepath.Separator)) + string(filepath.Separator)
	for id := range configMap {
		if id == path {
			// file
			removeIDs = append(removeIDs, id)
		} else if strings.HasPrefix(id, dir) {
			// directory
			removeIDs = append(removeIDs, id)
		}
	}

	var err error
	if len(removeIDs) > 0 {
		for _, removeID := range removeIDs {
			if removeErr := w.om.Delete(removeID); removeErr != nil {
				err = removeErr
			}
		}
	}

	return err
}
