package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"

	pb "longarm/proto/longarm/v1"

	"longarm/internal/hub/store"
)

// TestTrafficHistory: the flush writes the counters' growth attributed to
// users (a worker's owner, a client's user, a panel login's tenant,
// nobody for anonymous pages), a second flush adds nothing, and the API
// shows users their own rows and admins everybody's.
func TestTrafficHistory(t *testing.T) {
	th := newTenancyHub(t)
	h := th.h
	h.mu.Lock()
	h.putTestNode(&node{rec: &store.Node{Name: "wb", Role: "worker", State: stateApproved, Owner: "bob"}})
	h.putTestNode(&node{rec: &store.Node{Name: "bob-laptop", Role: "client", State: stateApproved, User: "bob"}})
	h.mu.Unlock()
	h.traffic.counter(trafficKey{method: "/longarm.v1.Node/Session", node: "worker/wb"}).out.Add(1000)
	h.traffic.counter(trafficKey{method: "/longarm.v1.Fleet/ListJobs", node: "client/bob-laptop"}).out.Add(10)

	pr, err := h.PutUser("test", &pb.PutUserRequest{Name: "carol", Panel: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AddUser(h.store, "admin1", "admin-password-1", false); err != nil {
		t.Fatal(err)
	}
	u, _ := h.store.GetUser("admin1")
	base := "http://" + h.Addr("http")
	login := func(user, pass, secret string) *http.Client {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar}
		code, _ := TOTP(secret, time.Now())
		body, _ := json.Marshal(map[string]string{"user": user, "password": pass, "totp": code})
		resp, err := c.Post(base+"/api/login", "application/json", bytes.NewReader(body))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("login %s: %v %v", user, err, resp)
		}
		resp.Body.Close()
		return c
	}
	get := func(c *http.Client, path string) (int, []byte) {
		resp, err := c.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	carol := login("carol", pr.PanelPassword, pr.TotpSecret)
	admin := login("admin1", "admin-password-1", u.TOTPSecret)
	if code, _ := get(carol, "/api/me"); code != 200 {
		t.Fatal(code)
	}
	if code, _ := get(http.DefaultClient, "/healthz"); code != 200 {
		t.Fatal(code)
	}

	now := time.Now()
	if err := h.flushTraffic(now); err != nil {
		t.Fatal(err)
	}
	if err := h.flushTraffic(now); err != nil { // nothing grew: nothing added
		t.Fatal(err)
	}
	all, _ := h.store.Traffic(store.TrafficQuery{Since: now.Add(-time.Hour), Until: now.Add(time.Hour), By: []string{"kind", "user", "detail"}, AllUsers: true})
	got := map[[3]string]uint64{}
	for _, r := range all {
		got[[3]string{r.Kind, r.User, r.Detail}] = r.BytesOut
	}
	if got[[3]string{"grpc", "bob", "/longarm.v1.Node/Session"}] != 1000 || got[[3]string{"grpc", "bob", "/longarm.v1.Fleet/ListJobs"}] != 10 {
		t.Errorf("gRPC rows %v", got)
	}
	if got[[3]string{"http", "carol", "api"}] == 0 || got[[3]string{"http", "", "meta"}] == 0 {
		t.Errorf("HTTP rows %v", got)
	}

	history := func(c *http.Client, q string) TrafficHistory {
		code, b := get(c, "/api/traffic/history?"+q)
		var th TrafficHistory
		if code != 200 || json.Unmarshal(b, &th) != nil {
			t.Fatalf("history %s: %d %s", q, code, b)
		}
		return th
	}
	mine := history(carol, "by=user,kind&user=bob") // a user can't ask for another's
	if mine.User != "carol" || len(mine.Rows) == 0 {
		t.Fatalf("carol's history %+v", mine)
	}
	for _, r := range mine.Rows {
		if r.User != "carol" {
			t.Errorf("carol sees %+v", r)
		}
	}
	everybody := history(admin, "by=user&step=all")
	users := map[string]uint64{}
	for _, r := range everybody.Rows {
		users[r.User] = r.BytesOut
	}
	if users["bob"] != 1010 || users["carol"] == 0 || everybody.User != "" || everybody.Step != "all" {
		t.Errorf("admin's history %+v", everybody)
	}
	// multi-tenancy: an admin sees other users' bytes, not their machines
	for _, r := range history(admin, "by=user,node&step=all").Rows {
		if r.User == "bob" && (r.Node != otherUsers || r.NodeID != "" || r.BytesOut != 1010) {
			t.Errorf("admin sees bob's machines: %+v", r)
		}
	}
	if code, _ := get(admin, "/api/traffic/history?by=nope"); code != 400 {
		t.Errorf("unknown column: %d", code)
	}
}

// TestTrafficHistoryBase: a total that dips (a relay session ending
// between the snapshots) is not counted again when it comes back.
func TestTrafficHistoryBase(t *testing.T) {
	th := newTenancyHub(t)
	h := th.h
	c := h.traffic.counter(trafficKey{method: "/m", node: ""})
	c.out.Add(100)
	now := time.Now()
	if err := h.flushTraffic(now); err != nil {
		t.Fatal(err)
	}
	h.hist.mu.Lock()
	k := histKey{kind: "grpc", detail: "/m"}
	h.hist.base[k] = [2]uint64{0, 150} // as if it had been 150 and dipped to 100
	h.hist.mu.Unlock()
	c.out.Add(70) // 170: 20 more than the largest written
	if err := h.flushTraffic(now); err != nil {
		t.Fatal(err)
	}
	rows, _ := h.store.Traffic(store.TrafficQuery{Since: now.Add(-time.Hour), Until: now.Add(time.Hour), By: []string{"detail"}, AllUsers: true})
	var out uint64
	for _, r := range rows {
		if r.Detail == "/m" {
			out = r.BytesOut
		}
	}
	if out != 120 {
		t.Errorf("written %d, want 100 + 20", out)
	}
}

// TestTrafficHistoryP2P: a worker's peer traffic is attributed to the user
// of the node that connected, unknown paths fold into "other", a worker's
// rows are bounded, and the API keeps p2p out of the hub's bytes.
func TestTrafficHistoryP2P(t *testing.T) {
	th := newTenancyHub(t)
	h := th.h
	wb := &node{rec: &store.Node{Name: "wb", Role: "worker", State: stateApproved, Owner: "bob"}}
	h.mu.Lock()
	h.putTestNode(wb)
	h.putTestNode(&node{rec: &store.Node{Name: "alice-laptop", Role: "client", State: stateApproved, User: "alice"}})
	h.mu.Unlock()
	h.peerBytes.add(wb, &pb.PeerTraffic{Peers: []*pb.PeerBytes{
		{Peer: "client/alice-laptop", Path: "direct", BytesIn: 10, BytesOut: 1000},
		{Peer: "client/alice-laptop", Path: "direct", BytesOut: 1}, // the same row grows
		{Peer: "client/nobody", Path: "warp-drive", BytesOut: 5},
	}})
	h.traffic.counter(trafficKey{method: "/m", node: "worker/wb"}).out.Add(7)
	now := time.Now()
	if err := h.flushTraffic(now); err != nil {
		t.Fatal(err)
	}
	rows, _ := h.store.Traffic(store.TrafficQuery{Since: now.Add(-time.Hour), Until: now.Add(time.Hour), By: []string{"kind", "user", "node", "detail"}, AllUsers: true})
	got := map[string]uint64{}
	for _, r := range rows {
		got[r.Kind+" "+r.User+" "+r.Node+" "+r.Detail] = r.BytesOut
	}
	if got["p2p alice worker/wb direct"] != 1001 || got["p2p  worker/wb other"] != 5 || got["grpc bob worker/wb /m"] != 7 {
		t.Fatalf("rows %v", got)
	}

	// the API: p2p apart from the hub's bytes, kind always kept apart
	if _, err := AddUser(h.store, "admin1", "admin-password-1", false); err != nil {
		t.Fatal(err)
	}
	u, _ := h.store.GetUser("admin1")
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	code, _ := TOTP(u.TOTPSecret, time.Now())
	body, _ := json.Marshal(map[string]string{"user": "admin1", "password": "admin-password-1", "totp": code})
	resp, err := c.Post("http://"+h.Addr("http")+"/api/login", "application/json", bytes.NewReader(body))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("login: %v %v", err, resp)
	}
	resp.Body.Close()
	resp, err = c.Get("http://" + h.Addr("http") + "/api/traffic/history?by=user&step=all")
	if err != nil {
		t.Fatal(err)
	}
	var hist TrafficHistory
	json.NewDecoder(resp.Body).Decode(&hist)
	resp.Body.Close()
	if hist.P2PBytesOut != 1006 || hist.BytesOut < 7 || hist.BytesOut >= 1000 || len(hist.By) != 2 || hist.By[1] != "kind" {
		t.Fatalf("history %+v", hist)
	}
	for _, r := range hist.Rows {
		if r.Kind == "" {
			t.Errorf("a row without its kind: %+v", r)
		}
	}

	// a worker's rows are bounded: the rest add up in one row of nobody
	many := &pb.PeerTraffic{}
	for i := range p2pMaxRows + 50 {
		many.Peers = append(many.Peers, &pb.PeerBytes{Peer: fmt.Sprintf("client/c%d", i), Path: "relay", BytesOut: 1})
	}
	h.peerBytes.add(wb, many)
	if n := len(h.peerBytes.snapshot()); n > p2pMaxRows+1 {
		t.Fatalf("%d rows for one worker", n)
	}
}
