package surveyor

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/nats-io/nats-server/v2/server"
)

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

// Many servers each hosting a same-named stream with their own consumers, merged
// the way getJSInfos merges server replies.
func BenchmarkMergeStreamDetails(b *testing.B) {
	const servers, consumersPerServer = 150, 200
	replies := make([]server.AccountDetail, servers)
	for s := range replies {
		cons := make([]*server.ConsumerInfo, consumersPerServer)
		for c := range cons {
			cons[c] = &server.ConsumerInfo{Name: fmt.Sprintf("s%d-c%d", s, c)}
		}
		replies[s] = server.AccountDetail{Streams: []server.StreamDetail{{Name: "S", Consumer: cons}}}
	}
	ctx := context.Background()
	for b.Loop() {
		var acc *server.AccountDetail
		for s := range replies {
			r := replies[s]
			r.Streams = []server.StreamDetail{{Name: "S", Consumer: slices.Clone(replies[s].Streams[0].Consumer)}}
			if acc != nil {
				mergeStreamDetails(ctx, acc, &r)
			}
			acc = &r
		}
	}
}
