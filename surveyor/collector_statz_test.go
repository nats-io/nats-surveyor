package surveyor

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	st "github.com/nats-io/nats-surveyor/test"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/expfmt"
)

func TestStatzCollector_WithoutNATSConnection(t *testing.T) {
	sc := NewStatzCollector(nil, nil, 0, 0, 0, false, false, false, false, CollectJszNone, 0, false, nil, "", nil)

	registry := prometheus.NewRegistry()
	registry.MustRegister(sc)
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("error gathering metrics: %v", err)
	}
	if families == nil {
		t.Fatal("error gathering metrics: families is nil")
	}
}

func TestStatzCollector_WithStats_Stats(t *testing.T) {
	statsRaw, err := os.ReadFile("testdata/stats/stats.json")
	if err != nil {
		t.Fatalf("error reading testdata: %v", err)
	}
	stats := &server.ServerStatsMsg{}
	err = json.Unmarshal(statsRaw, stats)
	if err != nil {
		t.Fatalf("error unmarshalling stats: %v", err)
	}

	sc, err := NewStatzCollectorOpts(
		WithStats(WithStatsBatch{
			Stats: []*server.ServerStatsMsg{stats},
		}),
	)
	if err != nil {
		t.Fatalf("error creating statz collector: %v", err)
	}

	output := gatherStatzCollectorMetrics(t, sc)

	// Based on TestSurveyor_Basic
	want := []string{
		"nats_core_route_recv_msg_count",
		"nats_core_go_memlimit_bytes",
		"server_name",
		"server_cluster",
		"server_id",
		"server_gateway_name",
		"server_gateway_name_id",
		"server_route_name",
		"server_route_name_id",
		"nats_survey_surveyed_count 1",
	}
	for _, m := range want {
		if !strings.Contains(output, m) {
			t.Fatalf("invalid output, missing '%s':\n%v\n", m, output)
		}
	}
}

func TestStatzCollector_WithStats_Account(t *testing.T) {
	statsRaw, err := os.ReadFile("testdata/stats/accstatzs.json")
	if err != nil {
		t.Fatalf("error reading testdata: %v", err)
	}
	stats := &ServerAPIAccstatzResponse{}
	err = json.Unmarshal(statsRaw, stats)
	if err != nil {
		t.Fatalf("error unmarshalling stats: %v", err)
	}

	sc, err := NewStatzCollectorOpts(
		WithStats(WithStatsBatch{AccStatzs: []*ServerAPIAccstatzResponse{stats}}),
		WithCollectAccounts(true, true),
	)
	if err != nil {
		t.Fatalf("error creating statz collector: %v", err)
	}

	output := gatherStatzCollectorMetrics(t, sc)

	// Based on TestSurveyor_Account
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
			t.Fatalf("invalid output, missing '%s':\n%v\n", m, output)
		}
	}
}

func TestStatzCollector_WithStats_Gatewayz(t *testing.T) {
	statsRaw, err := os.ReadFile("testdata/stats/gatewayzs.json")
	if err != nil {
		t.Fatalf("error reading testdata: %v", err)
	}
	stats := &server.ServerAPIGatewayzResponse{}
	err = json.Unmarshal(statsRaw, stats)
	if err != nil {
		t.Fatalf("error unmarshalling stats: %v", err)
	}

	sc, err := NewStatzCollectorOpts(
		WithStats(WithStatsBatch{GatewayStatzs: []*server.ServerAPIGatewayzResponse{stats}}),
		WithCollectGatewayz(true),
	)
	if err != nil {
		t.Fatalf("error creating statz collector: %v", err)
	}

	output := gatherStatzCollectorMetrics(t, sc)

	// Based on TestSurveyor_Gatewayz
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
			t.Fatalf("invalid output, missing '%s':\n%v\n", m, output)
		}
	}
}

func TestStatzCollector_WithStats_Jsz(t *testing.T) {
	statsRaw, err := os.ReadFile("testdata/stats/jsz.json")
	if err != nil {
		t.Fatalf("error reading testdata: %v", err)
	}
	stats := &server.ServerAPIJszResponse{}
	err = json.Unmarshal(statsRaw, stats)
	if err != nil {
		t.Fatalf("error unmarshalling stats: %v", err)
	}

	streamMetrics := []string{
		"nats_stream_consumer_count",
		"nats_stream_first_seq",
		"nats_stream_last_seq",
		"nats_stream_subject_count",
		"nats_stream_total_bytes",
		"nats_stream_total_messages",
	}
	consumerMetrics := []string{
		"nats_consumer_ack_floor_consumer_seq",
		"nats_consumer_ack_floor_stream_seq",
		"nats_consumer_delivered_consumer_seq",
		"nats_consumer_delivered_stream_seq",
		"nats_consumer_num_ack_pending",
		"nats_consumer_num_pending",
		"nats_consumer_num_redelivered",
		"nats_consumer_num_waiting",
	}
	metaSnapshotMetrics := []string{
		"nats_core_jetstream_meta_snapshot_last_duration_seconds",
		"nats_core_jetstream_meta_snapshot_last_timestamp_seconds",
		"nats_core_jetstream_meta_snapshot_pending_bytes",
		"nats_core_jetstream_meta_snapshot_pending_entries",
	}

	allMetrics := []string{}
	allMetrics = append(allMetrics, streamMetrics...)
	allMetrics = append(allMetrics, consumerMetrics...)

	type test struct {
		name           string
		jsz            CollectJsz
		jszLeadersOnly bool
		jszFilters     []JszFilter
		assert         func(t *testing.T, test *test, output string)
	}

	tests := []test{
		// jsz type tests
		{
			name:           "collect none",
			jsz:            CollectJszNone,
			jszLeadersOnly: false,
			jszFilters:     nil,
			assert: func(t *testing.T, test *test, output string) {
				for _, m := range allMetrics {
					if strings.Contains(output, m) {
						t.Fatalf("invalid output, should not contain '%s':\n%v\n", m, output)
					}
				}
			},
		},
		{
			name:           "collect all",
			jsz:            CollectJszAll,
			jszLeadersOnly: false,
			jszFilters:     nil,
			assert: func(t *testing.T, test *test, output string) {
				for _, m := range append(allMetrics, metaSnapshotMetrics...) {
					if !strings.Contains(output, m) {
						t.Fatalf("invalid output, missing '%s':\n%v\n", m, output)
					}
				}
			},
		},
		{
			name:           "collect streams",
			jsz:            CollectJszStreams,
			jszLeadersOnly: false,
			jszFilters:     nil,
			assert: func(t *testing.T, test *test, output string) {
				for _, m := range streamMetrics {
					if !strings.Contains(output, m) {
						t.Fatalf("invalid output, missing '%s':\n%v\n", m, output)
					}
				}
				for _, m := range consumerMetrics {
					if strings.Contains(output, m) {
						t.Fatalf("invalid output, should not contain '%s':\n%v\n", m, output)
					}
				}
			},
		},
		{
			name:           "collect consumers",
			jsz:            CollectJszConsumers,
			jszLeadersOnly: false,
			jszFilters:     nil,
			assert: func(t *testing.T, test *test, output string) {
				for _, m := range consumerMetrics {
					if !strings.Contains(output, m) {
						t.Fatalf("invalid output, missing '%s':\n%v\n", m, output)
					}
				}
				for _, m := range streamMetrics {
					if strings.Contains(output, m) {
						t.Fatalf("invalid output, should not contain '%s':\n%v\n", m, output)
					}
				}
			},
		},
		// leaders only tests
		{
			name:           "collect leaders only",
			jsz:            CollectJszAll,
			jszLeadersOnly: true,
			jszFilters:     nil,
			assert: func(t *testing.T, test *test, output string) {
				lines := strings.Split(output, "\n")

				for _, m := range consumerMetrics {
					count := 0
					for _, line := range lines {
						if strings.Contains(line, m) && !strings.HasPrefix(line, "#") {
							count++
						}
					}
					if count != 1 {
						t.Fatalf("invalid output, expected %v, got %v: %v\n", 1, count, output)
					}
				}
			},
		},
		{
			name:           "not collect leaders only",
			jsz:            CollectJszAll,
			jszLeadersOnly: false,
			jszFilters:     nil,
			assert: func(t *testing.T, test *test, output string) {
				lines := strings.Split(output, "\n")

				for _, m := range consumerMetrics {
					count := 0
					for _, line := range lines {
						if strings.Contains(line, m) && !strings.HasPrefix(line, "#") {
							count++
						}
					}
					if count != 3 {
						t.Fatalf("invalid output, expected %v, got %v: %v\n", 3, count, output)
					}
				}
			},
		},
		// jsz filter tests
		{
			name:           "collect streams with filter",
			jsz:            CollectJszStreams,
			jszLeadersOnly: false,
			jszFilters:     []JszFilter{StreamTotalMessages},
			assert: func(t *testing.T, test *test, output string) {
				metrics := []string{}
				for _, filter := range test.jszFilters {
					id := JszFilterIds[filter][0]
					m := "nats_" + id
					metrics = append(metrics, m)
				}

				for _, m := range metrics {
					if !strings.Contains(output, m) {
						t.Fatalf("invalid output, missing '%s':\n%v\n", m, output)
					}
				}

				for _, m := range allMetrics {
					if !slices.Contains(metrics, m) && strings.Contains(output, m) {
						t.Fatalf("invalid output, should not contain '%s':\n%v\n", m, output)
					}
				}

			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sc, err := NewStatzCollectorOpts(
				WithStats(WithStatsBatch{JsStatzs: []*server.ServerAPIJszResponse{stats}}),
				WithCollectJsz(test.jsz, test.jszLeadersOnly, test.jszFilters),
			)
			if err != nil {
				t.Fatalf("error creating statz collector: %v", err)
			}

			output := gatherStatzCollectorMetrics(t, sc)
			test.assert(t, &test, output)
		})
	}
}

func TestStatzCollector_GoMemLimit(t *testing.T) {
	tests := []struct {
		name           string
		gomemlimit     int64
		expectedMetric string
	}{
		{
			name:           "GOMEMLIMIT set to 1GB",
			gomemlimit:     1073741824,
			expectedMetric: "nats_core_go_memlimit_bytes{server_cluster=\"\",server_id=\"test-server\",server_name=\"test-server\"} 1.073741824e+09",
		},
		{
			name:           "GOMEMLIMIT not set",
			gomemlimit:     0,
			expectedMetric: "nats_core_go_memlimit_bytes{server_cluster=\"\",server_id=\"test-server\",server_name=\"test-server\"} 0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stats := &server.ServerStatsMsg{
				Server: server.ServerInfo{
					ID:   "test-server",
					Name: "test-server",
				},
				Stats: server.ServerStats{
					MemLimit: tt.gomemlimit,
				},
			}

			sc, err := NewStatzCollectorOpts(
				WithStats(WithStatsBatch{
					Stats: []*server.ServerStatsMsg{stats},
				}),
			)
			if err != nil {
				t.Fatalf("error creating statz collector: %v", err)
			}

			output := gatherStatzCollectorMetrics(t, sc)

			if !strings.Contains(output, "nats_core_go_memlimit_bytes") {
				t.Fatalf("missing GOMEMLIMIT metric in output:\n%v", output)
			}

			if !strings.Contains(output, tt.expectedMetric) {
				t.Fatalf("expected metric value not found. Expected: %s\nActual output:\n%v", tt.expectedMetric, output)
			}
		})
	}
}

func TestStatzCollector_GoMaxProcs(t *testing.T) {
	stats := &server.ServerStatsMsg{
		Server: server.ServerInfo{
			ID:   "test-server",
			Name: "test-server",
		},
		Stats: server.ServerStats{
			MaxProcs: 4,
		},
	}

	sc, err := NewStatzCollectorOpts(
		WithStats(WithStatsBatch{
			Stats: []*server.ServerStatsMsg{stats},
		}),
	)
	if err != nil {
		t.Fatalf("error creating statz collector: %v", err)
	}

	output := gatherStatzCollectorMetrics(t, sc)

	expectedMetric := "nats_core_gomaxprocs{server_cluster=\"\",server_id=\"test-server\",server_name=\"test-server\"} 4"
	if !strings.Contains(output, expectedMetric) {
		t.Fatalf("expected metric value not found. Expected: %s\nActual output:\n%v", expectedMetric, output)
	}
}

func TestStatzCollector_ClientTrafficMetrics(t *testing.T) {
	const (
		sentMsgs  = 11
		sentBytes = 23
		recvMsgs  = 37
		recvBytes = 53
	)

	stats := &server.ServerStatsMsg{
		Server: server.ServerInfo{ID: "test-server", Name: "test-server"},
		Stats: server.ServerStats{
			SentToClients:       server.DataStats{MsgBytes: server.MsgBytes{Msgs: sentMsgs, Bytes: sentBytes}},
			ReceivedFromClients: server.DataStats{MsgBytes: server.MsgBytes{Msgs: recvMsgs, Bytes: recvBytes}},
		},
	}

	sc, err := NewStatzCollectorOpts(
		WithStats(WithStatsBatch{Stats: []*server.ServerStatsMsg{stats}}),
	)
	if err != nil {
		t.Fatalf("error creating statz collector: %v", err)
	}

	output := gatherStatzCollectorMetrics(t, sc)

	want := []string{
		`nats_core_sent_to_client_msgs_total{server_cluster="",server_id="test-server",server_name="test-server"} 11`,
		`nats_core_sent_to_client_bytes_total{server_cluster="",server_id="test-server",server_name="test-server"} 23`,
		`nats_core_recv_from_client_msgs_total{server_cluster="",server_id="test-server",server_name="test-server"} 37`,
		`nats_core_recv_from_client_bytes_total{server_cluster="",server_id="test-server",server_name="test-server"} 53`,
	}
	for _, w := range want {
		if !strings.Contains(output, w) {
			t.Errorf("missing or wrong metric line:\n  want: %s\n  output:\n%v", w, output)
		}
	}
}

func TestStatzCollector_MetricInfos(t *testing.T) {
	sc, err := NewStatzCollectorOpts(
		WithStats(WithStatsBatch{
			Stats:         []*server.ServerStatsMsg{},
			GatewayStatzs: []*server.ServerAPIGatewayzResponse{},
			JsStatzs:      []*server.ServerAPIJszResponse{},
			AccStatzs:     []*ServerAPIAccstatzResponse{},
		}),
		WithConstantLabels(testMetricInfoLabels),
	)
	if err != nil {
		t.Fatalf("error creating statz collector: %v", err)
	}

	infos := sc.MetricInfos()
	assertMetricInfos(t, infos)
}

func gatherStatzCollectorMetrics(t *testing.T, sc *StatzCollector) string {
	registry := prometheus.NewRegistry()
	registry.MustRegister(sc)
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("error gathering metrics: %v", err)
	}
	if len(families) == 0 {
		t.Fatal("error gathering metrics: families is empty")
	}

	// convert metrics families to text format
	buf := bytes.NewBuffer(nil)
	format := expfmt.NewFormat(expfmt.TypeTextPlain)
	enc := expfmt.NewEncoder(buf, format)
	for _, family := range families {
		enc.Encode(family)
	}
	output := buf.String()
	return output
}

func TestPollTime(t *testing.T) {
	sc := st.NewJetStreamCluster(t)
	defer sc.Shutdown()

	opt := getTestOptions()
	opt.URLs = sc.ClientURL()
	opt.Credentials = ""
	opt.NATSUser = "admin"
	opt.NATSPassword = "s3cr3t!"
	opt.ServerResponseWait = 500 * time.Millisecond
	// Set expected to 4 to simulate situation when one of the servers is down
	opt.ExpectedServers = 4
	s, err := NewSurveyor(opt)
	if err != nil {
		t.Fatalf("couldn't create surveyor: %v", err)
	}
	if err = s.Start(); err != nil {
		t.Fatalf("start error: %v", err)
	}
	defer s.Stop()

	start := time.Now()
	output, err := PollSurveyorEndpoint(t, "http://127.0.0.1:7777/metrics", false, http.StatusOK)
	if err != nil {
		t.Fatalf("%v", err)
	}
	took := time.Since(start)
	t.Logf("Response took: %v", took)
	if took >= opt.PollTimeout+opt.ServerResponseWait {
		t.Fatalf("PollTimeout should limit total wait time. "+
			"PollTimeout:%v, ServerResponseWait:%v, Response took: %v",
			opt.PollTimeout, opt.ServerResponseWait, took)
	}
	if !strings.Contains(output, `nats_survey_surveyed_count 3`) {
		t.Fatalf("Expected response from 3 servers:  %v\n", output)
	}

}

func consumerNames(s server.StreamDetail) []string {
	names := make([]string, 0, len(s.Consumer))
	for _, c := range s.Consumer {
		names = append(names, c.Name)
	}
	return names
}

func TestMergeStreamDetails(t *testing.T) {
	from := &server.AccountDetail{Streams: []server.StreamDetail{
		{Name: "A", Consumer: []*server.ConsumerInfo{{Name: "a1"}, {Name: "a2"}, {Name: "a3"}}},
		{Name: "C", Consumer: []*server.ConsumerInfo{{Name: "c1"}}},
	}}
	to := &server.AccountDetail{Streams: []server.StreamDetail{
		{Name: "B", Consumer: []*server.ConsumerInfo{{Name: "b1"}}},
		{Name: "A", Consumer: []*server.ConsumerInfo{{Name: "a2"}, {Name: "a4"}}},
	}}

	mergeStreamDetails(context.Background(), from, to)

	var names []string
	for _, s := range to.Streams {
		names = append(names, s.Name)
	}
	if want := []string{"B", "A", "C"}; !slices.Equal(names, want) {
		t.Fatalf("streams: got %v, want %v", names, want)
	}
	for i, want := range [][]string{{"b1"}, {"a2", "a4", "a1", "a3"}, {"c1"}} {
		if got := consumerNames(to.Streams[i]); !slices.Equal(got, want) {
			t.Fatalf("stream %s consumers: got %v, want %v", to.Streams[i].Name, got, want)
		}
	}
}

func TestStatzCollector_JszStreamsStayOnTheirServer(t *testing.T) {
	reply := func(name string, streams ...server.StreamDetail) *server.ServerAPIJszResponse {
		return &server.ServerAPIJszResponse{
			Server: &server.ServerInfo{ID: name, Name: name, Cluster: "C"},
			Data: &server.JSInfo{AccountDetails: []*server.AccountDetail{
				{Id: "ACC", Name: "ACC", Streams: streams},
			}},
		}
	}
	stream := func(name string, msgs uint64, consumers ...string) server.StreamDetail {
		sd := server.StreamDetail{
			Name:   name,
			Config: &server.StreamConfig{Replicas: 1},
			State:  server.StreamState{Msgs: msgs},
		}
		for _, c := range consumers {
			sd.Consumer = append(sd.Consumer, &server.ConsumerInfo{Name: c, NumPending: msgs})
		}
		return sd
	}

	sc, err := NewStatzCollectorOpts(
		WithStats(WithStatsBatch{JsStatzs: []*server.ServerAPIJszResponse{
			reply("s1", stream("ORDERS", 10, "c1"), stream("SHARED", 1, "on-s1")),
			reply("s2", stream("EVENTS", 20, "c2")),
			reply("s3", stream("SHARED", 1, "on-s3")),
		}}),
		WithCollectJsz(CollectJszAll, false, []JszFilter{StreamTotalMessages, StreamConsumerCount, ConsumerNumPending}),
	)
	if err != nil {
		t.Fatalf("error creating statz collector: %v", err)
	}
	output := gatherStatzCollectorMetrics(t, sc)

	series := func(metric string, labels ...string) []string {
		var got []string
		for _, line := range strings.Split(output, "\n") {
			if !strings.HasPrefix(line, metric+"{") {
				continue
			}
			var values []string
			for _, label := range labels {
				_, rest, _ := strings.Cut(line, label+`="`)
				value, _, _ := strings.Cut(rest, `"`)
				values = append(values, value)
			}
			got = append(got, strings.Join(values, "/"))
		}
		slices.Sort(got)
		return got
	}

	want := []string{"s1/ORDERS", "s1/SHARED", "s2/EVENTS", "s3/SHARED"}
	if got := series("nats_stream_total_messages", "server_name", "stream"); !slices.Equal(got, want) {
		t.Errorf("streams: got %v, want %v", got, want)
	}
	want = []string{"s1/ORDERS/c1", "s1/SHARED/on-s1", "s2/EVENTS/c2", "s3/SHARED/on-s3"}
	if got := series("nats_consumer_num_pending", "server_name", "stream", "consumer_name"); !slices.Equal(got, want) {
		t.Errorf("consumers: got %v, want %v", got, want)
	}

	// The account totals still cover the streams and consumers of every server.
	if !strings.Contains(output, `nats_core_account_jetstream_stream_count{account="ACC",account_name="ACC"} 3`) {
		t.Errorf("expected 3 streams in the account:\n%s", output)
	}
}
