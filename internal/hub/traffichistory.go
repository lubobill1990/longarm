package hub

// Traffic history: the counters of traffic.go (gRPC, relay) and of the
// panel's HTTP server, written to the store every trafficFlushEvery as
// bytes per UTC hour (store.TrafficSample), so they outlive restarts and
// add up per user: what each user's machines and logins cost the hub,
// and what the hub's egress is made of. Each sample is attributed when
// it is written - a worker's bytes to its owner, a client's to its user,
// a panel login's to its tenant - like audit records, never by today's
// ownership. GET /api/traffic/history serves them: users their own,
// admins everybody's, with the egress price of [traffic] for estimates.

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"longarm/internal/hub/store"
	"longarm/internal/pki"
	pb "longarm/proto/longarm/v1"
)

// trafficFlushEvery is how often the counters' growth is written to the
// history (variable for tests).
var trafficFlushEvery = time.Minute

// TrafficConfig is [traffic].
type TrafficConfig struct {
	// RetentionDays: hours older than this are deleted (default 90).
	RetentionDays int `toml:"retention_days"`
	// EgressUSDPerGB is what a GB the hub sends costs (its cloud's
	// egress price; 0 = unknown): GET /api/traffic/history estimates
	// with it.
	EgressUSDPerGB float64 `toml:"egress_usd_per_gb"`
}

// ---------------------------------------------------------------- HTTP

// httpKey is one row of the HTTP counters: a panel account (the session's
// user; "" = nobody signed in) and the kind of page.
type httpKey struct{ user, class string }

// httpTraffic counts the HTTP server's payload bytes (bodies, not
// headers) per httpKey.
type httpTraffic struct {
	mu   sync.Mutex
	rows map[httpKey]*trafficCounter
}

func (t *httpTraffic) counter(k httpKey) *trafficCounter {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rows == nil {
		t.rows = map[httpKey]*trafficCounter{}
	}
	c := t.rows[k]
	if c == nil {
		c = &trafficCounter{}
		t.rows[k] = c
	}
	return c
}

func (t *httpTraffic) snapshot() map[httpKey][2]uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	m := make(map[httpKey][2]uint64, len(t.rows))
	for k, c := range t.rows {
		m[k] = [2]uint64{c.in.Load(), c.out.Load()}
	}
	return m
}

// httpClass is the kind of page of a path: bounded, so the rows are.
func httpClass(path string) string {
	switch {
	case strings.HasPrefix(path, "/releases/") || strings.HasPrefix(path, "/install.") || path == "/uninstall.ps1":
		return "downloads"
	case strings.HasPrefix(path, "/api/"):
		return "api"
	case strings.HasPrefix(path, "/auth/") || strings.HasPrefix(path, "/link") || path == "/login" || path == "/logout":
		return "signin"
	case path == "/healthz" || path == "/ca.crt" || strings.HasPrefix(path, "/.well-known/"):
		return "meta"
	}
	return "panel"
}

type httpCountKey struct{}

// httpCount is a request's counting: its row is found at the first byte,
// when requireUser has said whose request it is (noteHTTPUser).
type httpCount struct {
	t     *httpTraffic
	class string
	user  string
	c     atomic.Pointer[trafficCounter]
}

func (n *httpCount) counter() *trafficCounter {
	if c := n.c.Load(); c != nil {
		return c
	}
	c := n.t.counter(httpKey{user: n.user, class: n.class})
	n.c.Store(c)
	return c
}

// noteHTTPUser records the panel account of a request for its counting.
func noteHTTPUser(r *http.Request, user string) {
	if n, ok := r.Context().Value(httpCountKey{}).(*httpCount); ok && n.c.Load() == nil {
		n.user = user
	}
}

type countingBody struct {
	r interface {
		Read([]byte) (int, error)
		Close() error
	}
	n *httpCount
}

func (b *countingBody) Read(p []byte) (int, error) {
	k, err := b.r.Read(p)
	if k > 0 {
		b.n.counter().in.Add(uint64(k))
	}
	return k, err
}

func (b *countingBody) Close() error { return b.r.Close() }

type countingWriter struct {
	http.ResponseWriter
	n *httpCount
}

func (w *countingWriter) Write(p []byte) (int, error) {
	k, err := w.ResponseWriter.Write(p)
	if k > 0 {
		w.n.counter().out.Add(uint64(k))
	}
	return k, err
}

// Flush keeps SSE working (handlers ask w.(http.Flusher)).
func (w *countingWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the server's writer.
func (w *countingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// countHTTP counts the bytes of next's requests and responses.
func (h *Hub) countHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := &httpCount{t: &h.httpTraffic, class: httpClass(r.URL.Path)}
		r = r.WithContext(context.WithValue(r.Context(), httpCountKey{}, n))
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = &countingBody{r: r.Body, n: n}
		}
		next.ServeHTTP(&countingWriter{ResponseWriter: w, n: n}, r)
	})
}

// ---------------------------------------------------------------- history

// histKey is one counter the history follows: a gRPC method of a node, a
// node's relay sessions, an HTTP row (panel: its panel account), a
// worker's connections from a peer on a path (p2p: peer, peerID).
type histKey struct{ kind, nodeID, node, detail, panel, peer, peerID string }

// ---------------------------------------------------------------- p2p

// p2pPaths are the paths workers report (anything else: "other"), and
// p2pMaxRows bounds one worker's rows: a worker can't grow the hub's
// memory or history without end.
var p2pPaths = map[string]bool{"direct": true, "relay": true, "peer-relay": true, "derp": true, "tailnet": true, "tcp": true, "unknown": true}

const p2pMaxRows = 512

// peerBytes adds up the workers' peer traffic reports (each the growth
// since the last one; longarmd's peertraffic.go) into totals since the
// hub started, per worker, peer and path.
type peerBytes struct {
	mu     sync.Mutex
	rows   map[histKey][2]uint64
	ofNode map[string]int // rows per worker
}

func (p *peerBytes) add(n *node, r *pb.PeerTraffic) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rows == nil {
		p.rows, p.ofNode = map[histKey][2]uint64{}, map[string]int{}
	}
	for _, b := range r.GetPeers() {
		path := b.GetPath()
		if !p2pPaths[path] {
			path = "other"
		}
		peer, peerID := b.GetPeer(), b.GetPeerId()
		if len(peer) > 200 || len(peerID) > 64 {
			peer, peerID = "", ""
		}
		k := histKey{kind: "p2p", nodeID: n.rec.ID, node: n.rec.Role + "/" + n.rec.Name, detail: path, peer: peer, peerID: peerID}
		v, ok := p.rows[k]
		if !ok {
			if p.ofNode[n.rec.ID] >= p2pMaxRows {
				k.peer, k.peerID = "", "" // the rest as one row (nobody's)
				v, ok = p.rows[k]
			}
			if !ok {
				p.ofNode[n.rec.ID]++
			}
		}
		p.rows[k] = [2]uint64{v[0] + b.GetBytesIn(), v[1] + b.GetBytesOut()}
	}
}

func (p *peerBytes) snapshot() map[histKey][2]uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	m := make(map[histKey][2]uint64, len(p.rows))
	for k, v := range p.rows {
		m[k] = v
	}
	return m
}

// trafficHistory: the totals already written per counter (the largest
// seen: a relay node's total can dip for a moment, and must not count
// twice when it comes back).
type trafficHistory struct {
	mu     sync.Mutex
	base   map[histKey][2]uint64
	pruned time.Time
}

// trafficTotals are the counters' totals since the hub started.
func (h *Hub) trafficTotals() map[histKey][2]uint64 {
	m := map[histKey][2]uint64{}
	add := func(k histKey, in, out uint64) {
		v := m[k]
		m[k] = [2]uint64{v[0] + in, v[1] + out}
	}
	for _, r := range h.traffic.snapshot() {
		add(histKey{kind: "grpc", nodeID: r.NodeID, node: r.Node, detail: r.Method}, r.BytesIn, r.BytesOut)
	}
	if h.relay != nil {
		// the ended sessions first: one ending in between is missing for
		// one flush (the next one has it), never in both
		ended := h.relayEnded.snapshot()
		st := h.relay.Stats()
		for _, r := range ended {
			add(histKey{kind: "relay", nodeID: r.NodeID, node: r.Node}, r.BytesIn, r.BytesOut)
		}
		for _, s := range st.Sessions {
			add(histKey{kind: "relay", nodeID: s.NodeID, node: s.Node}, s.BytesIn, s.BytesOut)
		}
	}
	for k, v := range h.httpTraffic.snapshot() {
		add(histKey{kind: "http", detail: k.class, panel: k.user}, v[0], v[1])
	}
	for k, v := range h.peerBytes.snapshot() {
		add(k, v[0], v[1])
	}
	return m
}

// trafficUserLocked is the user a node's bytes are attributed to: a
// worker's owner ("" = a shared worker), a client's or admin's user.
func (h *Hub) trafficUserLocked(nodeID, nodeName string) string {
	var n *node
	switch {
	case nodeID != "":
		n = h.nodes[nodeID]
	case nodeName != "":
		_, name, _ := strings.Cut(nodeName, "/")
		n = h.nodeLocked(name)
	}
	if n == nil {
		return ""
	}
	if n.rec.Role == string(pki.RoleWorker) {
		return n.rec.Owner
	}
	return nodeUser(n.rec)
}

// flushTraffic writes the counters' growth since the last flush to the
// hour of now, and once a day deletes the hours past the retention.
func (h *Hub) flushTraffic(now time.Time) error {
	h.hist.mu.Lock()
	defer h.hist.mu.Unlock()
	if h.hist.base == nil {
		h.hist.base = map[histKey][2]uint64{}
	}
	cur := h.trafficTotals()
	type grown struct {
		k histKey
		d [2]uint64
	}
	var rows []grown
	for k, v := range cur {
		b := h.hist.base[k]
		d := [2]uint64{sub0(v[0], b[0]), sub0(v[1], b[1])}
		if d != ([2]uint64{}) {
			rows = append(rows, grown{k, d})
		}
	}
	if len(rows) > 0 {
		samples := make([]store.TrafficSample, len(rows))
		tenants := map[string]string{} // panel account -> its tenant
		for i, r := range rows {
			if r.k.kind == "http" && r.k.panel != "" {
				if _, ok := tenants[r.k.panel]; !ok {
					if u, err := h.store.GetUser(r.k.panel); err == nil {
						tenants[r.k.panel] = u.Tenant
					} else {
						tenants[r.k.panel] = ""
					}
				}
			}
			samples[i] = store.TrafficSample{Hour: now, Kind: r.k.kind, NodeID: r.k.nodeID, Node: r.k.node, Detail: r.k.detail,
				BytesIn: r.d[0], BytesOut: r.d[1]}
		}
		h.mu.Lock()
		for i, r := range rows {
			switch r.k.kind {
			case "http":
				samples[i].User = tenants[r.k.panel]
			case "p2p": // the user of the node that opened the connection
				samples[i].User = h.trafficUserLocked(r.k.peerID, r.k.peer)
			default:
				samples[i].User = h.trafficUserLocked(r.k.nodeID, r.k.node)
			}
		}
		h.mu.Unlock()
		if err := h.store.AddTraffic(samples); err != nil {
			return err // the growth stays for the next flush
		}
		for _, r := range rows {
			v, b := cur[r.k], h.hist.base[r.k]
			h.hist.base[r.k] = [2]uint64{max(v[0], b[0]), max(v[1], b[1])}
		}
	}
	if now.Sub(h.hist.pruned) >= 24*time.Hour {
		if err := h.store.PruneTraffic(now.AddDate(0, 0, -h.cfg.Traffic.RetentionDays)); err != nil {
			return err
		}
		h.hist.pruned = now
	}
	return nil
}

func sub0(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

// runTrafficHistory flushes every trafficFlushEvery, and once more when
// the hub stops.
func (h *Hub) runTrafficHistory(ctx context.Context) {
	tk := time.NewTicker(trafficFlushEvery)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			if err := h.flushTraffic(time.Now()); err != nil {
				h.log.Warn("traffic history: last write", "err", err)
			}
			return
		case <-tk.C:
		}
		if err := h.flushTraffic(time.Now()); err != nil {
			h.log.Warn("traffic history: write", "err", err)
		}
	}
}

// ---------------------------------------------------------------- API

// maskTrafficNodes names the nodes of rows not attributed to user
// otherUsers and adds up the rows that become equal (order kept).
func maskTrafficNodes(rows []store.TrafficSample, user string) []store.TrafficSample {
	out := rows[:0:0]
	at := map[store.TrafficSample]int{} // a row without its bytes -> its index in out
	for _, r := range rows {
		if r.User != user && (r.Node != "" || r.NodeID != "") {
			r.Node, r.NodeID = otherUsers, ""
		}
		k := r
		k.BytesIn, k.BytesOut = 0, 0
		if i, ok := at[k]; ok {
			out[i].BytesIn += r.BytesIn
			out[i].BytesOut += r.BytesOut
			continue
		}
		at[k] = len(out)
		out = append(out, r)
	}
	return out
}

// TrafficHistoryRow is a row of GET /api/traffic/history.
type TrafficHistoryRow struct {
	Time     time.Time `json:"t"` // the bucket's start
	Kind     string    `json:"kind,omitempty"`
	User     string    `json:"user,omitempty"`
	Node     string    `json:"node,omitempty"`
	NodeID   string    `json:"node_id,omitempty"`
	Detail   string    `json:"detail,omitempty"`
	BytesIn  uint64    `json:"bytes_in"`
	BytesOut uint64    `json:"bytes_out"`
}

// TrafficHistory is GET /api/traffic/history.
type TrafficHistory struct {
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
	Step  string    `json:"step"` // hour, day or all
	By    []string  `json:"by"`
	// User: whose rows these are ("" = everybody's: an admin)
	User string              `json:"user,omitempty"`
	Rows []TrafficHistoryRow `json:"rows"`
	// BytesIn, BytesOut: the hub's own (grpc, relay, http); the p2p rows,
	// between nodes, cost the hub nothing and are summed apart
	BytesIn        uint64  `json:"bytes_in"`
	BytesOut       uint64  `json:"bytes_out"`
	P2PBytesIn     uint64  `json:"p2p_bytes_in,omitempty"`
	P2PBytesOut    uint64  `json:"p2p_bytes_out,omitempty"`
	EgressUSDPerGB float64 `json:"egress_usd_per_gb,omitempty"`
	EgressUSD      float64 `json:"egress_usd,omitempty"` // BytesOut at that price
}

// apiTrafficHistory serves GET /api/traffic/history?days=30&step=day&by=kind,user
// (&user=<name>: an admin's filter). A user sees the bytes attributed to
// them; an admin everybody's.
func (h *Hub) apiTrafficHistory(w http.ResponseWriter, r *http.Request, user string) {
	v := h.panelViewer(user)
	qs := r.URL.Query()
	days := min(max(atoiDefault(qs.Get("days"), 30), 1), h.cfg.Traffic.RetentionDays)
	now := time.Now().UTC()
	q := store.TrafficQuery{Since: now.Truncate(time.Hour).Add(-time.Duration(days) * 24 * time.Hour), Until: now}
	step := qs.Get("step")
	switch step {
	case "hour":
		q.Step = time.Hour
	case "all":
	case "", "day":
		step, q.Step = "day", 24*time.Hour
	default:
		httpError(w, http.StatusBadRequest, "step: hour, day or all")
		return
	}
	q.By = []string{"kind"}
	if b := qs.Get("by"); b != "" {
		q.By = strings.Split(b, ",")
	}
	if !slices.Contains(q.By, "kind") { // p2p never adds to the hub's bytes
		q.By = append(q.By, "kind")
	}
	if h.panelAdmin(user) {
		q.User, q.AllUsers = qs.Get("user"), qs.Get("user") == ""
	} else {
		q.User = v.User // "" (no tenant): nothing
	}
	rows, err := h.store.Traffic(q)
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !v.Admin {
		// with multi-tenancy an administrator sees other users' bytes per
		// user, not their machines (docs/security.md "What admins see")
		rows = maskTrafficNodes(rows, v.User)
	}
	out := TrafficHistory{Since: q.Since, Until: now, Step: step, By: q.By, User: q.User, Rows: make([]TrafficHistoryRow, 0, len(rows)),
		EgressUSDPerGB: h.cfg.Traffic.EgressUSDPerGB}
	for _, s := range rows {
		out.Rows = append(out.Rows, TrafficHistoryRow{Time: s.Hour, Kind: s.Kind, User: s.User, Node: s.Node, NodeID: s.NodeID,
			Detail: s.Detail, BytesIn: s.BytesIn, BytesOut: s.BytesOut})
		if s.Kind == "p2p" {
			out.P2PBytesIn += s.BytesIn
			out.P2PBytesOut += s.BytesOut
			continue
		}
		out.BytesIn += s.BytesIn
		out.BytesOut += s.BytesOut
	}
	if p := h.cfg.Traffic.EgressUSDPerGB; p > 0 {
		out.EgressUSD, _ = strconv.ParseFloat(strconv.FormatFloat(float64(out.BytesOut)/1e9*p, 'f', 4, 64), 64)
	}
	writeJSON(w, out)
}
