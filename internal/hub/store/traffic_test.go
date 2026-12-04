package store

import (
	"path/filepath"
	"testing"
	"time"
)

// TestTraffic: samples of an hour add up; queries fold by bucket and the
// chosen columns, keep to one user, and say nothing without a user;
// pruning drops old hours.
func TestTraffic(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	h := func(n int) time.Time { return day.Add(time.Duration(n)*time.Hour + 17*time.Minute) } // inside hour n
	if err := s.AddTraffic([]TrafficSample{
		{Hour: h(1), Kind: "grpc", User: "bob", Node: "worker/wb", NodeID: "n1", Detail: "/m", BytesIn: 1, BytesOut: 10},
		{Hour: h(1), Kind: "grpc", User: "bob", Node: "worker/wb", NodeID: "n1", Detail: "/m", BytesIn: 2, BytesOut: 20}, // same row
		{Hour: h(2), Kind: "relay", User: "bob", Node: "worker/wb", NodeID: "n1", BytesOut: 300},
		{Hour: h(3), Kind: "http", User: "carol", Detail: "api", BytesOut: 4000},
		{Hour: h(25), Kind: "http", User: "", Detail: "downloads", BytesOut: 50000}, // the next day
	}); err != nil {
		t.Fatal(err)
	}
	until := day.Add(72 * time.Hour)
	all, err := s.Traffic(TrafficQuery{Since: day, Until: until, By: []string{"kind", "user", "node", "detail"}, Step: time.Hour, AllUsers: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 || all[0].BytesIn != 3 || all[0].BytesOut != 30 || !all[0].Hour.Equal(day.Add(time.Hour)) || all[0].NodeID != "n1" || all[0].Detail != "/m" {
		t.Fatalf("hourly rows %+v", all)
	}
	days, _ := s.Traffic(TrafficQuery{Since: day, Until: until, By: []string{"user"}, Step: 24 * time.Hour, AllUsers: true})
	if len(days) != 3 || days[0].User != "carol" || days[0].BytesOut != 4000 || days[1].User != "bob" || days[1].BytesOut != 330 ||
		!days[2].Hour.Equal(day.Add(24*time.Hour)) || days[2].BytesOut != 50000 || days[0].Kind != "" {
		t.Fatalf("daily rows by user %+v", days)
	}
	bob, _ := s.Traffic(TrafficQuery{Since: day, Until: until, By: []string{"kind"}, User: "bob"})
	if len(bob) != 2 || bob[0].Kind != "relay" || bob[0].BytesOut != 300 || bob[1].BytesOut != 30 || !bob[0].Hour.Equal(day) {
		t.Fatalf("bob's totals %+v", bob)
	}
	if none, err := s.Traffic(TrafficQuery{Since: day, Until: until}); err != nil || none != nil {
		t.Fatalf("no user: %v %v", none, err)
	}
	if _, err := s.Traffic(TrafficQuery{Since: day, By: []string{"bytes_out; DROP TABLE traffic"}, AllUsers: true}); err == nil {
		t.Fatal("unknown column: want an error")
	}
	if err := s.PruneTraffic(day.Add(24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	left, _ := s.Traffic(TrafficQuery{Since: day, Until: until, AllUsers: true})
	if len(left) != 1 || left[0].BytesOut != 50000 {
		t.Fatalf("after pruning %+v", left)
	}
}
