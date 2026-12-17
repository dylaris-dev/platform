package services

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"dylaris-pkg/protocol"
)

// A redeployed Core has a new id and so a new group, which reads the whole
// backlog. The Core before it already recorded those events, and a component
// whose last word is minutes old is not live.
func TestANewGroupNeitherCountsNorRevivesTheBacklog(t *testing.T) {
	for _, tc := range []struct {
		name       string
		groupKept  bool // the same Core id, back after a gap nobody read
		wantLogins int64
	}{
		{"new core id", false, 2},
		{"same core id", true, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rdb := newQueueTestRedis(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			add := func(id string, at time.Time, logins int) {
				data := fmt.Sprintf(`{"v":%d,"component":"edge","id":"%s","counters":{"logins":%d}}`, protocol.GatewayStatsVersion, id, logins)
				if err := rdb.XAdd(ctx, &redis.XAddArgs{Stream: "dylaris:edge:" + id + ":stats", ID: fmt.Sprintf("%d-0", at.UnixMilli()), Values: map[string]any{"data": data}}).Err(); err != nil {
					t.Fatal(err)
				}
			}
			now := time.Now()
			add("e1", now.Add(-10*time.Minute), 5)
			add("dead", now.Add(-10*time.Minute), 0)
			s := NewGatewayBandwidthConsumerService(nil, rdb, "core-new")
			if tc.groupKept {
				rdb.XGroupCreateMkStream(ctx, "dylaris:edge:e1:stats", gwbwGroup+"-core-new", "0")
			}
			add("e1", now.Add(2*time.Second), 2)

			go s.consume(ctx, "dylaris:edge:e1:stats")
			go s.consume(ctx, "dylaris:edge:dead:stats")
			waitForGroupRead(t, rdb, "dylaris:edge:e1:stats")
			waitForGroupRead(t, rdb, "dylaris:edge:dead:stats")

			var logins int64
			for _, b := range s.DrainCounters() {
				logins += b.Counters["logins"]
			}
			if logins != tc.wantLogins {
				t.Errorf("counted %d logins, want %d", logins, tc.wantLogins)
			}
			live := s.Snapshot()
			if len(live) != 1 || live[0].ID != "e1" {
				t.Errorf("live components %+v, want only e1", live)
			}
		})
	}
}

// waitForGroupRead waits until the one group of stream has acked all of it.
func waitForGroupRead(t *testing.T, rdb *redis.Client, stream string) {
	t.Helper()
	ctx := context.Background()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		last, _ := rdb.XRevRangeN(ctx, stream, "+", "-", 1).Result()
		groups, _ := rdb.XInfoGroups(ctx, stream).Result()
		if len(last) == 1 && len(groups) == 1 && groups[0].LastDeliveredID == last[0].ID && groups[0].Pending == 0 {
			return
		}
	}
	t.Fatalf("%s was not read", stream)
}
