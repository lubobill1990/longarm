package longarmd

import (
	"bufio"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"longarm/internal/hubclient"
	"longarm/internal/metrics"
	"longarm/internal/pki"
	"longarm/internal/server"
	"longarm/internal/supervisor"
	"longarm/internal/tenancy"
	"longarm/internal/toolchain"
	"longarm/internal/trust"
	"longarm/internal/update"
	"longarm/internal/updatesvc"
	"longarm/internal/userspace"
	"longarm/internal/version"
	"longarm/internal/workspace"
	pb "longarm/proto/longarm/v1"
)

// hubAgent is longarmd's session with longarm-hub (DESIGN §3.3): hello, metrics every
// 2 s, job changes, audit lines, toolchain state; it applies revocation
// lists and toolchain profiles, renews the certificate before it expires,
// and reconnects with backoff. Nothing here is on the data plane: the hub
// being away changes nothing for clients talking to this worker.
type hubAgent struct {
	// svcUpdate: the Longarm Update service's install or last result (MSI
	// installs; machineUpdater.serviceUpdate) for the hello; nil = none.
	svcUpdate func() *pb.UpdateStatus
	// welcomes counts sessions the hub accepted (Run's reconnect backoff
	// starts over after one).
	welcomes  atomic.Int64
	addr      string
	dataDir   string
	reloader  *pki.Reloader
	live      *pki.Bundle
	spaces    *userspace.Spaces
	srv       *server.Server
	policy    *tenancy.Policy
	sampler   *metrics.Sampler
	revoked   *pki.RevocationList
	endpoints func() []string
	labels    map[string]string
	tc        *toolchain.Reconciler
	upd       *updater // nil when self-update is off
	tailnet   *tailnetLegs
	relay     *relayLeg    // nil: no hub relay leg (relayleg.go)
	links     *linkManager // port links (nil in tests)
	peers     *peerTraffic // connections from other nodes (nil in tests)
	channel   string
	connected atomic.Bool // a session reached the welcome at least once
	log       *slog.Logger
	audit     *server.Audit
	// remoteJobs: what hub requests may do (see HubConfig.RemoteJobs).
	remoteJobs string
	// admin: the admin worker (LocalSystem) - it ignores whatever the hub
	// starts on its own (adminIgnores).
	admin bool
	// metricsErrAt / metricsSent: sendMetrics' logging
	metricsErrAt time.Time
	metricsSent  bool
	// hideJobDetails: [access] hub_job_details = false (hubredact.go).
	hideJobDetails bool
	// trust: the end-to-end trust policy (its default for remoteJobs is
	// "none"); trustStore: the node key and endorsement for renewals.
	trust      *pki.TrustSource
	trustStore trust.Store
	stop       context.CancelFunc // stops longarmd (after longarmd leave)
	// restart ends longarmd to be started again (as for a self-update):
	// after a renewal changed what the running listeners were set up with
	// (node identity: a rename). nameBound: a listener keyed by the
	// certificate name runs (longnet registers with the relay by it).
	restart     func()
	nameBound   bool
	renewNow    bool // the hub's welcome asked for a renewal (a.mu)
	logMaxBytes int64
	tel         *workerTelemetry // nil = off

	mu          sync.Mutex
	link        *pb.HubLink
	out         chan *pb.NodeReport // current session's queue (nil = offline)
	localDrain  drainState          // longarmd drain (persisted)
	limits      *pb.LocalLimits     // longarmd limits (persisted)
	limitsMu    sync.Mutex          // serializes SetLimits (file + memory)
	toolDrain   drainState          // toolchain update
	adminDrain  bool
	updAvail    *pb.UpdateAvailable // a release this worker can't install itself
	renewBefore time.Duration
	watchers    map[chan *pb.LocalEvent]struct{}

	// the endpoints the last hello reported (noteEndpoints)
	epMu     sync.Mutex
	reported []string
	epKnown  bool
}

type drainState struct {
	On     bool   `json:"draining"`
	Reason string `json:"reason,omitempty"`
}

// DrainFile persists `longarmd drain` across restarts.
const DrainFile = "drain.json"

func newHubAgent(addr string, a *hubAgent) *hubAgent {
	a.addr = addr
	a.link = &pb.HubLink{Address: addr}
	a.watchers = map[chan *pb.LocalEvent]struct{}{}
	if b, err := os.ReadFile(filepath.Join(a.dataDir, DrainFile)); err == nil {
		json.Unmarshal(b, &a.localDrain)
	}
	a.limits = loadLimits(a.dataDir)
	return a
}

func (a *hubAgent) Link() *pb.HubLink {
	a.mu.Lock()
	defer a.mu.Unlock()
	return proto.Clone(a.link).(*pb.HubLink)
}

func (a *hubAgent) setLink(connected bool, err error, nodeState string) {
	a.mu.Lock()
	changed := a.link.Connected != connected
	if changed || a.link.Since == nil {
		a.link.Since = timestamppb.Now()
	}
	a.link.Connected = connected
	if err != nil {
		a.link.Error = err.Error()
	} else if connected {
		a.link.Error = ""
	}
	// the tray: a certificate the hub refuses is no sign-in
	a.link.Refused = !connected && hubclient.CertRefused(err)
	if a.live != nil && a.live.Leaf() != nil {
		a.link.CertNotAfter = timestamppb.New(a.live.Leaf().NotAfter)
	}
	if nodeState != "" {
		a.link.NodeState = nodeState
	}
	a.mu.Unlock()
	if changed {
		msg := "hub disconnected"
		if connected {
			msg = "hub connected"
		}
		a.notify(&pb.LocalEvent{Kind: "hub", Message: msg})
	}
}

// State is the worker's effective drain state.
func (a *hubAgent) State() *pb.NodeState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stateLocked()
}

func (a *hubAgent) stateLocked() *pb.NodeState {
	st := &pb.NodeState{}
	switch {
	case a.localDrain.On:
		st.Draining, st.Reason = true, nonEmpty(a.localDrain.Reason, "drained locally")
	case a.toolDrain.On:
		st.Draining, st.Reason = true, a.toolDrain.Reason
	}
	if a.limits != nil {
		st.MaxJobs, st.ReservedMemGb = a.limits.MaxJobs, a.limits.ReservedMemGb
	}
	if a.updAvail != nil {
		st.UpdateAvailable = proto.Clone(a.updAvail).(*pb.UpdateAvailable)
	}
	return st
}

// setUpdateAvailable records a release this worker can't install itself
// (nil = none) and tells the hub and the local API's listeners on a change.
func (a *hubAgent) setUpdateAvailable(ua *pb.UpdateAvailable) {
	a.mu.Lock()
	if proto.Equal(a.updAvail, ua) {
		a.mu.Unlock()
		return
	}
	a.updAvail = ua
	st := a.stateLocked()
	a.mu.Unlock()
	a.send(&pb.NodeReport{Msg: &pb.NodeReport_State{State: st}}, false)
	if ua != nil {
		a.log.Info("update available", "version", ua.Version, "why_not_automatic", ua.Reason)
		a.notify(&pb.LocalEvent{Kind: "update", Message: "Longarm " + ua.Version + " is available (" + ua.Reason + ")"})
	}
}

// admission is server.Server.Admission: why the worker takes no new work
// ("" = it does). running counts the active jobs.
func (a *hubAgent) admission(running func() int) string {
	a.mu.Lock()
	local, admin, tool, limits := a.localDrain, a.adminDrain, a.toolDrain, a.limits
	a.mu.Unlock()
	switch {
	case local.On:
		return "drained locally (" + nonEmpty(local.Reason, "longarmd drain") + ")"
	case admin:
		return "drained by an admin"
	case tool.On:
		return "draining for a toolchain update (" + tool.Reason + ")"
	}
	if limits != nil && limits.MaxJobs > 0 {
		if n := running(); n >= int(limits.MaxJobs) {
			return fmt.Sprintf("%d active jobs, longarmd limits --max-jobs %d", n, limits.MaxJobs)
		}
	}
	return ""
}

func nonEmpty(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// SetLocalDrain implements `longarmd drain` / `longarmd undrain`.
func (a *hubAgent) SetLocalDrain(on bool, reason string) error {
	a.mu.Lock()
	a.localDrain = drainState{On: on, Reason: reason}
	b, _ := json.Marshal(a.localDrain)
	st := a.stateLocked()
	a.mu.Unlock()
	if err := os.WriteFile(filepath.Join(a.dataDir, DrainFile), b, 0o600); err != nil {
		return err
	}
	a.send(&pb.NodeReport{Msg: &pb.NodeReport_State{State: st}}, false)
	a.notify(&pb.LocalEvent{Kind: "drain", Message: map[bool]string{true: "draining: " + reason, false: "accepting work"}[on]})
	return nil
}

// setToolDrain is the toolchain reconciler's drain hook.
func (a *hubAgent) setToolDrain(on bool, reason string) {
	a.mu.Lock()
	a.toolDrain = drainState{On: on, Reason: reason}
	st := a.stateLocked()
	a.mu.Unlock()
	a.send(&pb.NodeReport{Msg: &pb.NodeReport_State{State: st}}, false)
}

// send queues a report for the current session. Lossy reports (metrics)
// are dropped when the queue is full; others wait briefly.
func (a *hubAgent) send(m *pb.NodeReport, lossy bool) {
	a.mu.Lock()
	out := a.out
	a.mu.Unlock()
	if out == nil {
		return
	}
	if lossy {
		select {
		case out <- m:
		default:
		}
		return
	}
	select {
	case out <- m:
	case <-time.After(5 * time.Second):
		a.log.Warn("hub: report queue stuck; dropping a report")
	}
}

func (a *hubAgent) notify(ev *pb.LocalEvent) {
	ev.Time = timestamppb.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for ch := range a.watchers {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (a *hubAgent) watch() (chan *pb.LocalEvent, func()) {
	ch := make(chan *pb.LocalEvent, 64)
	a.mu.Lock()
	a.watchers[ch] = struct{}{}
	a.mu.Unlock()
	return ch, func() {
		a.mu.Lock()
		delete(a.watchers, ch)
		a.mu.Unlock()
	}
}

// Run keeps a session with the hub until ctx is done.
func (a *hubAgent) Run(ctx context.Context) {
	var bo hubclient.Reconnect
	for ctx.Err() == nil {
		start, welcomed := time.Now(), a.welcomes.Load()
		err := a.session(ctx)
		if ctx.Err() != nil {
			break
		}
		var wait time.Duration
		if after, ok := hubRestartingAfter(err); ok {
			// the hub said it is restarting (a redeploy): not a failure;
			// back within seconds of the new hub answering
			bo.Restarting(after)
			wait = bo.Next(nil)
			a.setLink(false, errors.New("hub restarting; reconnecting"), "")
			a.log.Info("hub: restarting; reconnecting", "in", wait.Round(time.Millisecond))
		} else {
			a.setLink(false, err, "")
			// A session the hub accepted and kept for a while (it restarted
			// without notice, the connection broke) starts the backoff over;
			// one dropped right after the welcome keeps backing off.
			if a.welcomes.Load() != welcomed && time.Since(start) > 2*time.Second || time.Since(start) > 30*time.Second {
				bo.Connected()
			}
			wait = bo.Next(err)
			a.log.Info("hub: session ended; reconnecting", "err", err, "in", wait.Round(time.Millisecond))
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	a.setLink(false, nil, "")
}

// errHubRestarting ends a session whose hub announced a restart
// (HubCommand.restarting).
type errHubRestarting struct{ after time.Duration }

func (e errHubRestarting) Error() string { return "hub restarting" }

func hubRestartingAfter(err error) (time.Duration, bool) {
	var r errHubRestarting
	if errors.As(err, &r) {
		return r.after, true
	}
	return 0, false
}

// releaseChannel is the release channel this worker follows: [update]
// channel, else the machine's (Windows: the update service's setting, the
// tray's choice), else stable. Read on every hello and update check: the
// tray may change it while longarmd runs.
func (a *hubAgent) releaseChannel() string {
	return cmp.Or(a.channel, updatesvc.MachineChannel(), update.ChannelStable)
}

func (a *hubAgent) hello() *pb.NodeHello {
	host, _ := os.Hostname()
	h := &pb.NodeHello{Version: version.Version, Os: runtime.GOOS, Arch: runtime.GOARCH, Hostname: host,
		NumCpu: int32(runtime.NumCPU()), Endpoints: a.noteEndpoints(a.endpoints()), Labels: a.labels, State: a.State(),
		RevocationVersion: a.revoked.Version()}
	h.Channel = a.releaseChannel()
	if a.upd != nil {
		h.UpdateEnabled = a.upd.enabled()
		h.Update = a.upd.Status()
	}
	if a.svcUpdate != nil {
		// an MSI install: the Longarm Update service's install or result
		if s := a.svcUpdate(); s != nil {
			h.Update = s
		}
	}
	h.Mirrors, h.WarmRepos = a.mirrors()
	h.Tailnet = a.tailnet.state()
	h.Isolation = a.spaces.Mode()
	h.TenancyVersion = a.policy.Version()
	// node identity: this longarmd renews and restarts when the hub renames it
	h.Capabilities = []string{capNodeID}
	if !legacyRelay() {
		h.Capabilities = append(h.Capabilities, capRelaySet)
	}
	if a.srv != nil && a.srv.Desktop != nil {
		h.RemoteDesktop = remoteDesktopKind(a.srv.Desktop.Info(context.Background()))
	}
	return h
}

// remoteDesktopKind: how Remote Desktop / Windows App reaches this machine
// (NodeHello.remote_desktop), "" = it doesn't.
func remoteDesktopKind(d *pb.DesktopInfo) string {
	switch {
	case d == nil:
		return ""
	case d.Kind != "":
		return d.Kind // devbox, cloudpc
	case d.RdpPort != 0:
		return "rdp"
	}
	return ""
}

// noteEndpoints logs the endpoints a hello reports to the hub - what other
// machines can reach this worker on: the first ones and every change, at
// WARN when one went away (a relay leg that stopped). One that never came
// up shows as its absence here, and relayLeg warns about it.
func (a *hubAgent) noteEndpoints(eps []string) []string {
	a.epMu.Lock()
	defer a.epMu.Unlock()
	if a.epKnown && slices.Equal(a.reported, eps) {
		return eps
	}
	if a.log != nil {
		gone := slices.DeleteFunc(slices.Clone(a.reported), func(e string) bool { return slices.Contains(eps, e) })
		switch {
		case !a.epKnown:
			a.log.Info("hub: endpoints reported to the hub", "endpoints", eps)
		case len(gone) > 0:
			a.log.Warn("hub: the endpoints reported to the hub changed", "endpoints", eps, "gone", gone)
		default:
			a.log.Info("hub: the endpoints reported to the hub changed", "endpoints", eps, "before", a.reported)
		}
	}
	a.reported, a.epKnown = slices.Clone(eps), true
	return eps
}

// mirrors lists repo keys with a mirror and those used in the last day.
// Per-user isolation: users' mirrors are "<user>/<repo>" (the scheduler's
// affinity is per user: nobody else's mirror helps).
func (a *hubAgent) mirrors() (all, warm []string) {
	for _, sp := range a.spaces.All() {
		prefix := ""
		if sp.Owner != "" {
			prefix = sp.Owner + "/"
		} else if a.spaces.PerUser() {
			continue // legacy data: used by nobody any more
		}
		ents, _ := os.ReadDir(filepath.Join(sp.Root, workspace.MirrorsDir))
		for _, e := range ents {
			repo, ok := strings.CutSuffix(e.Name(), ".git")
			if !e.IsDir() || !ok {
				continue
			}
			all = append(all, prefix+repo)
			if time.Since(sp.WS.MirrorLastUsed(repo)) < 24*time.Hour {
				warm = append(warm, prefix+repo)
			}
		}
	}
	return all, warm
}

// fullJobLimit caps the terminal jobs of a full report (active jobs are
// always included).
const fullJobLimit = 500

func comparable(j *pb.Job) *pb.Job {
	c := proto.Clone(j).(*pb.Job)
	c.LogSize = 0 // grows constantly; not worth an update on its own
	return c
}

func (a *hubAgent) session(ctx context.Context) error {
	conn, err := hubclient.Dial(a.addr, a.live)
	if err != nil {
		return err
	}
	defer conn.Close()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	st, err := conn.Node().Connect(sctx)
	if err != nil {
		return err
	}
	hello := a.hello()
	if err := st.Send(&pb.NodeReport{Msg: &pb.NodeReport_Hello{Hello: hello}}); err != nil {
		return err
	}
	first, err := st.Recv()
	if err != nil {
		return err
	}
	w := first.GetWelcome()
	if w == nil {
		return errors.New("hub: no welcome")
	}
	interval := w.MetricsInterval.AsDuration()
	if interval <= 0 {
		interval = 2 * time.Second
	}
	a.mu.Lock()
	a.renewBefore, a.adminDrain = w.RenewBefore.AsDuration(), w.HubDraining
	a.renewNow = w.RenewNow // renamed: renew with the new name
	out := make(chan *pb.NodeReport, 256)
	a.out = out
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.out = nil
		a.mu.Unlock()
	}()
	a.setLink(true, nil, w.NodeState)
	a.welcomes.Add(1)
	a.connected.Store(true)
	if a.upd != nil {
		a.upd.reported(hello.Update)
		a.upd.trigger()
	}
	a.log.Info("hub: connected", "hub", a.addr, "state", w.NodeState)
	a.tailnet.apply(w.Tailnet)
	if len(w.Relays) > 0 && !legacyRelay() {
		a.relay.applySet(a.addr, w.Relays)
	} else {
		a.relay.apply(a.addr, w.Relay) // an older hub: its embedded relay only
	}

	errc := make(chan error, 2)
	go func() {
		for {
			select {
			case <-sctx.Done():
				return
			case m := <-out:
				if err := st.Send(m); err != nil {
					errc <- err
					return
				}
			}
		}
	}()
	go func() {
		for {
			cmd, err := st.Recv()
			if err != nil {
				errc <- err
				return
			}
			if r := cmd.GetRestarting(); r != nil {
				// end the session now: the hub's shutdown need not wait for it
				errc <- errHubRestarting{after: r.GetReconnectAfter().AsDuration()}
				return
			}
			a.handle(cmd)
		}
	}()

	// Full job report first (the hub rebuilds its index from it).
	sent := map[string]*pb.Job{}
	full := &pb.JobsReport{Full: true}
	terminal := 0
	for _, j := range a.spaces.ListJobs(nil, 0) {
		p := a.jobForHub(j)
		if j.Status.State.Terminal() {
			if terminal++; terminal > fullJobLimit {
				continue
			}
		}
		full.Jobs = append(full.Jobs, p)
		sent[p.Spec.Id] = comparable(p)
	}
	a.send(&pb.NodeReport{Msg: &pb.NodeReport_Jobs{Jobs: full}}, false)
	if a.tc != nil {
		a.tc.Kick() // refresh inventory on reconnect, even without a profile
		a.send(&pb.NodeReport{Msg: &pb.NodeReport_Toolchain{Toolchain: a.tc.Status()}}, false)
	}
	if a.links != nil {
		a.links.sendReport(true)
	}
	a.sendMetrics(sctx)

	auditOff := w.AuditOffset
	metricsT := time.NewTicker(interval)
	defer metricsT.Stop()
	slowT := time.NewTicker(2 * time.Second) // audit tail, job resync, renewal
	defer slowT.Stop()
	peersT := time.NewTicker(peerTrafficEvery) // peertraffic.go
	defer peersT.Stop()
	a.maybeRenew(sctx, conn)
	for {
		changed := a.spaces.Changed()
		select {
		case <-sctx.Done():
			return ctx.Err()
		case err := <-errc:
			return err
		case <-changed:
			a.reportJobs(sent, false)
		case <-metricsT.C:
			a.sendMetrics(sctx)
		case <-slowT.C:
			a.reportJobs(sent, true)
			auditOff = a.forwardAudit(auditOff)
			a.maybeRenew(sctx, conn)
		case <-peersT.C:
			if a.peers != nil {
				if g := a.peers.growth(); g != nil {
					a.send(&pb.NodeReport{Msg: &pb.NodeReport_PeerTraffic{PeerTraffic: g}}, false)
				}
			}
		}
	}
}

// jobForHub is a job as reported to the hub.
func (a *hubAgent) jobForHub(j supervisor.Job) *pb.Job {
	p := server.JobToPB(j)
	if a.hideJobDetails {
		return redactJob(p)
	}
	return p
}

// metricsForHub is a metrics snapshot as reported to the hub.
func (a *hubAgent) metricsForHub(m metrics.Snapshot) *pb.MetricsSnapshot {
	p := server.SnapshotToPB(m)
	if a.hideJobDetails {
		return redactMetrics(p)
	}
	return p
}

// reportJobs sends the jobs that changed since the last report (and ids
// that disappeared, e.g. by GC).
func (a *hubAgent) reportJobs(sent map[string]*pb.Job, includeRemoved bool) {
	rep := &pb.JobsReport{}
	seen := map[string]bool{}
	for _, j := range a.spaces.ListJobs(nil, 0) {
		p := a.jobForHub(j)
		id := p.Spec.Id
		seen[id] = true
		c := comparable(p)
		if old, ok := sent[id]; ok && proto.Equal(old, c) {
			continue
		}
		if _, ok := sent[id]; !ok && j.Status.State.Terminal() && len(sent) > fullJobLimit*2 {
			continue // old terminal job never reported: not interesting
		}
		sent[id] = c
		rep.Jobs = append(rep.Jobs, p)
	}
	if includeRemoved {
		for id := range sent {
			if !seen[id] {
				rep.Removed = append(rep.Removed, id)
				delete(sent, id)
			}
		}
	}
	if len(rep.Jobs) > 0 || len(rep.Removed) > 0 {
		a.send(&pb.NodeReport{Msg: &pb.NodeReport_Jobs{Jobs: rep}}, false)
	}
}

// forwardAudit sends complete audit.log lines from off (at most 256 KiB per
// batch) and returns the new offset.
func (a *hubAgent) forwardAudit(off int64) int64 {
	f, err := os.Open(filepath.Join(a.dataDir, AuditFile))
	if err != nil {
		return off
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return off
	}
	if off > fi.Size() { // audit.log was replaced: start over
		off = 0
	}
	if off == fi.Size() {
		return off
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return off
	}
	br := bufio.NewReaderSize(io.LimitReader(f, 256<<10), 64<<10)
	var lines []string
	next := off
	for {
		line, err := br.ReadString('\n')
		if err != nil { // incomplete last line: next time
			break
		}
		next += int64(len(line))
		if l := strings.TrimSpace(line); l != "" {
			if a.hideJobDetails {
				l = redactAuditLine(l)
			}
			lines = append(lines, l)
		}
	}
	if next == off {
		// No newline within the batch limit: a line longer than any record
		// longarmd writes now (older audit.log). Skip it so forwarding goes on.
		f.Seek(off, io.SeekStart)
		r := bufio.NewReader(f)
		skipped := int64(0)
		for {
			chunk, err := r.ReadSlice('\n')
			skipped += int64(len(chunk))
			if err == nil {
				break
			}
			if err != bufio.ErrBufferFull {
				return off // incomplete: wait for the newline
			}
		}
		next = off + skipped
		b, _ := json.Marshal(map[string]any{"time": time.Now().UTC().Format(time.RFC3339Nano), "who": "longarmd",
			"method": "audit", "skipped_bytes": skipped})
		lines = append(lines, string(b))
	}
	a.send(&pb.NodeReport{Msg: &pb.NodeReport_Audit{Audit: &pb.AuditBatch{Lines: lines, NextOffset: next}}}, false)
	return next
}

// adminIgnores reports whether the admin worker ignores a hub command:
// everything that would make it act (as SYSTEM) on the hub's say -
// desired toolchains (package operations), update pushes, port links,
// relayed job requests (submit, kill, logs, toolchain apply) and data
// purges. What only narrows (revocations, the access list, drain) and the
// transport (tailnet) still apply.
func adminIgnores(cmd *pb.HubCommand) bool {
	switch x := cmd.Msg.(type) {
	case *pb.HubCommand_Toolchain, *pb.HubCommand_Update, *pb.HubCommand_PortLinks:
		return true
	case *pb.HubCommand_Tenancy:
		return len(x.Tenancy.Purge) > 0
	}
	return false
}

func (a *hubAgent) handle(cmd *pb.HubCommand) {
	if a.admin && adminIgnores(cmd) {
		if t, ok := cmd.Msg.(*pb.HubCommand_Tenancy); ok {
			// the policy, without the purge
			p := proto.Clone(t.Tenancy).(*pb.TenancyPolicy)
			p.Purge = nil
			a.applyTenancy(p)
		}
		a.log.Warn("admin worker: ignoring a hub-initiated action", "command", fmt.Sprintf("%T", cmd.Msg))
		return
	}
	switch x := cmd.Msg.(type) {
	case *pb.HubCommand_Revocations:
		if err := hubclient.ApplyRevocations(a.revoked, x.Revocations); err != nil {
			a.log.Warn("hub: save revocation list", "err", err)
		}
		a.log.Info("hub: revocation list updated", "version", x.Revocations.Version, "revoked", a.revoked.Len())
		a.notify(&pb.LocalEvent{Kind: "hub", Message: "revocation list updated"})
	case *pb.HubCommand_Toolchain:
		if a.tc != nil {
			a.tc.SetDesired(x.Toolchain)
		}
	case *pb.HubCommand_Drain:
		a.mu.Lock()
		a.adminDrain = x.Drain.Draining
		a.mu.Unlock()
		a.notify(&pb.LocalEvent{Kind: "drain", Message: map[bool]string{true: "drained by an admin", false: "admin drain lifted"}[x.Drain.Draining]})
	case *pb.HubCommand_Update:
		if a.upd != nil {
			a.log.Info("hub: update available", "version", x.Update.Version)
			a.upd.trigger()
		}
	case *pb.HubCommand_Tailnet:
		a.tailnet.apply(x.Tailnet)
	case *pb.HubCommand_Relays:
		if !legacyRelay() {
			a.relay.applySet(a.addr, x.Relays.Relays)
		}
	case *pb.HubCommand_WorkerAccess:
		a.applyWorkerAccess(x.WorkerAccess)
	case *pb.HubCommand_TrustEndorsement:
		a.applyTrustEndorsement(x.TrustEndorsement)
	case *pb.HubCommand_Tenancy:
		a.applyTenancy(x.Tenancy)
	case *pb.HubCommand_PortLinks:
		if a.links != nil {
			a.links.apply(x.PortLinks, true)
		}
	case *pb.HubCommand_AuditAck:
	case *pb.HubCommand_KillJob, *pb.HubCommand_LogRequest, *pb.HubCommand_SubmitJob, *pb.HubCommand_ToolchainApply:
		go a.hubRequest(cmd) // may take a while (kill waits for the tree); never block the session
	}
}

func (a *hubAgent) applyTrustEndorsement(p *pb.TrustEndorsement) {
	if p == nil {
		return
	}
	if err := a.installTrustEndorsement(p.Endorsement); err != nil {
		a.log.Warn("hub: automatic trust endorsement rejected; continuing without it", "err", err)
		a.audit.LogAs("hub", "trust/pair-failed", map[string]any{"pairing_id": p.PairingId, "error": err.Error()})
	}
}

func (a *hubAgent) installTrustEndorsement(line string) error {
	e, err := pki.ParseEndorsement(line)
	if err != nil {
		return err
	}
	user, err := trust.ReadPinnedUser(a.dataDir)
	if err != nil {
		return fmt.Errorf("automatic trust needs a locally pinned user: %w", err)
	}
	if e.User != user.User || !ed25519.PublicKey(e.UserKey).Equal(ed25519.PublicKey(user.Key)) {
		return errors.New("the endorsement is not by the locally pinned user")
	}
	id := a.live.CurrentIdentity()
	if e.Name != id.Name {
		return errors.New("the endorsement is for another worker name")
	}
	// SetEndorsementFor checks the signature, kind, node key and certificate
	// ID, then requests renewal; the session's maybeRenew picks it up.
	return a.trustStore.SetEndorsementFor(e, pki.KindWorker, id)
}

// everConnected reports whether a hub session got as far as the welcome.
func (a *hubAgent) everConnected() bool { return a.connected.Load() }

// maybeRenew renews the certificate when it expires within renew_before.
func (a *hubAgent) maybeRenew(ctx context.Context, conn *hubclient.Conn) {
	a.mu.Lock()
	rb := a.renewBefore
	a.mu.Unlock()
	leaf := a.live.Leaf()
	// a new endorsement (longarmd trust accept) needs a certificate that
	// carries it: renew now
	asked := a.trustStore.Dir != "" && a.trustStore.RenewalRequested()
	a.mu.Lock()
	now := a.renewNow
	a.mu.Unlock()
	if !asked && !now && !hubclient.NeedsRenewal(leaf, rb) {
		return
	}
	var tr *pki.CSRTrust
	if a.trustStore.Dir != "" {
		var err error
		if tr, err = a.trustStore.CSRTrust(); err != nil {
			a.log.Warn("hub: end-to-end trust material unreadable; renewing without it", "err", err)
		}
	}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	certPEM, keyPEM, caPEM, err := hubclient.Renew(rctx, conn, a.live.Identity.Name, tr)
	if err != nil {
		a.log.Warn("hub: certificate renewal failed", "err", err, "not_after", leaf.NotAfter)
		a.tel.event("cert.renewal", map[string]string{"ok": "false", "grpc_code": status.Code(err).String()})
		return
	}
	if err := pki.WriteBundleAtomic(filepath.Join(a.dataDir, TLSDir), caPEM, certPEM, keyPEM); err != nil {
		a.log.Warn("hub: write renewed certificate", "err", err)
		return
	}
	a.mu.Lock()
	a.renewNow = false
	a.mu.Unlock()
	before := a.live.CurrentIdentity()
	if _, err := a.reloader.Check(); err != nil {
		a.log.Warn("hub: load renewed certificate", "err", err)
		return
	}
	if asked {
		a.trustStore.RenewalDone()
	}
	a.log.Info("hub: certificate renewed", "not_after", a.live.Leaf().NotAfter, "endorsed", endorsedBy(a.live.Leaf()))
	if nl, err := pki.ParseCertPEM(certPEM); err == nil {
		after, _ := pki.IdentityFromCert(nl)
		// the live bundle took the new certificate only for the same node
		// (pki.Identity.SameNode); longnet registered by the old name
		stale := pki.Serial(a.live.Leaf()) != pki.Serial(nl)
		renamed := after.Name != before.Name
		if renamed {
			a.log.Info("hub: this worker was renamed", "old", before.Name, "new", after.Name, "id", after.ID)
		}
		if (stale || (renamed && a.nameBound)) && a.restart != nil {
			a.log.Info("hub: restarting to serve the renewed identity (jobs and sessions continue in their shims)", "stale_bundle", stale, "renamed", renamed)
			a.restart()
		}
	}
	a.tel.event("cert.renewal", map[string]string{"ok": "true", "trust": strconv.FormatBool(asked)})
	a.notify(&pb.LocalEvent{Kind: "hub", Message: "certificate renewed"})
}

// clientEndpoints turns longarmd's listener names into endpoints for clients
// (no ssh listeners; loopback last). A wildcard listener (tcp://0.0.0.0:P,
// tcp://[::]:P) is advertised as this machine's LAN addresses on port P plus
// loopback, so a worker on DHCP is reached directly from its LAN without a
// fixed address in [hub] advertise.
func clientEndpoints(listeners []string) []string {
	var out, loop []string
	for _, l := range listeners {
		if strings.HasPrefix(l, "ssh+") {
			continue
		}
		if strings.HasPrefix(l, "longnet://") {
			out = append(out, l)
			continue
		}
		u, err := url.Parse(l)
		if err == nil && wildcardHost(u.Hostname()) {
			for _, ip := range lanAddrs(u.Hostname() != "0.0.0.0") {
				out = append(out, u.Scheme+"://"+net.JoinHostPort(ip.String(), u.Port()))
			}
			loop = append(loop, u.Scheme+"://"+net.JoinHostPort("127.0.0.1", u.Port()))
			continue
		}
		if err == nil && (strings.HasPrefix(u.Hostname(), "127.") || u.Hostname() == "::1" || u.Hostname() == "localhost") {
			loop = append(loop, l)
			continue
		}
		out = append(out, l)
	}
	return append(out, loop...)
}

// lanOverlays are never advertised for a wildcard listener: Tailscale's
// CGNAT and ULA ranges have their own leg (as in longnet's candidates).
var lanOverlays = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

// interfaceAddrs lists this machine's interface addresses (a var for tests).
var interfaceAddrs = func() []netip.Addr {
	var out []netip.Addr
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				if ip, ok := netip.AddrFromSlice(ipn.IP); ok {
					out = append(out, ip.Unmap())
				}
			}
		}
	}
	return out
}

// wildcardHost: a listen host that binds every interface ("" as in
// tcp://:7701, 0.0.0.0, ::).
func wildcardHost(h string) bool { return h == "" || h == "0.0.0.0" || h == "::" }

// lanAddrs are the addresses a wildcard listener is advertised on: private
// IPv4 first (the LAN), then other IPv4, then (v6) IPv6; no loopback,
// link-local, overlay or duplicate addresses; at most 8.
func lanAddrs(v6 bool) []netip.Addr {
	var lan, v4s, v6s []netip.Addr
	for _, ip := range interfaceAddrs() {
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() ||
			slices.ContainsFunc(lanOverlays, func(p netip.Prefix) bool { return p.Contains(ip) }) ||
			slices.Contains(lan, ip) || slices.Contains(v4s, ip) || slices.Contains(v6s, ip) {
			continue
		}
		switch {
		case ip.Is4() && ip.IsPrivate():
			lan = append(lan, ip)
		case ip.Is4():
			v4s = append(v4s, ip)
		case v6:
			v6s = append(v6s, ip)
		}
	}
	out := slices.Concat(lan, v4s, v6s)
	return out[:min(len(out), 8)]
}

// watchJobs turns job state changes into local events (LocalWorker.Events),
// with or without a hub.
func (a *hubAgent) watchJobs(ctx context.Context) {
	last := map[string]pb.JobState{}
	first := true
	for {
		changed := a.spaces.Changed()
		for _, j := range a.spaces.ListJobs(nil, 200) {
			a.tel.jobChanged(j, first)
			p := server.JobToPB(j)
			if old, ok := last[p.Spec.Id]; !first && (!ok || old != p.State) {
				a.notify(&pb.LocalEvent{Kind: "job", Job: p})
			}
			last[p.Spec.Id] = p.State
		}
		first = false
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// applyTenancy stores the hub's tenancy policy (users, teams, quotas) and
// purges the data of removed users.
func (a *hubAgent) applyTenancy(p *pb.TenancyPolicy) {
	old := a.policy.Version()
	if err := a.policy.Set(p); err != nil {
		a.log.Warn("hub: save tenancy policy", "err", err)
	}
	a.log.Info("hub: tenancy policy", "version", p.Version, "enabled", p.Enabled, "users", len(p.Users), "purge", p.Purge)
	// Disabled and purged users lose what they still have open (attached
	// sessions, followed logs) - their next calls are refused anyway.
	if n := a.srv.Conns.CloseIf(func(c *x509.Certificate) bool {
		id, err := pki.IdentityFromCert(c)
		return err == nil && (id.Role == pki.RoleClient || id.Role == pki.RoleAdmin) && a.policy.Disabled(id.Owner())
	}); n > 0 {
		a.log.Info("closed connections of disabled users", "count", n)
	}
	a.closeDisallowed() // left a team this worker is shared with

	a.cutLinks() // their port links' connections too (the links stay)
	if p.Version == old || len(p.Purge) == 0 {
		return
	}
	go func() {
		for _, u := range p.Purge {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			err := a.spaces.Purge(ctx, u)
			cancel()
			a.audit.LogAs("hub", "tenancy/purge", map[string]any{"user": u, "error": errText(err)})
			if err != nil {
				a.log.Warn("purge user", "user", u, "err", err)
			}
		}
	}()
}

// endorsedBy describes a certificate's end-to-end trust for logs.
func endorsedBy(c *x509.Certificate) string {
	t, err := pki.TrustOf(c)
	switch {
	case err != nil:
		return "invalid: " + err.Error()
	case t == nil:
		return "no"
	case t.Endorsement == nil:
		return "bound, not endorsed"
	default:
		return "by " + t.Endorsement.User + " (" + pki.KeyID(t.Endorsement.UserKey) + ")"
	}
}

// applyWorkerAccess stores the owner and shares the hub sent (a user-owned
// worker) and closes what users no longer allowed still have open. The rule
// only ever restricts further what [access] and end-to-end trust allow
// (server.authorize); nothing here touches either.
func (a *hubAgent) applyWorkerAccess(wa *pb.WorkerAccess) {
	if a.srv.WorkerAccess == nil {
		return
	}
	applied, err := a.srv.WorkerAccess.Set(wa)
	if err != nil {
		a.log.Warn("hub: save worker access", "err", err)
	}
	if wa.Owner != "" && a.srv.WorkerAccess.Owner() == wa.Owner {
		hc, err := hubclient.LoadFile(a.dataDir)
		if err == nil && hc.Owner != wa.Owner {
			hc.Owner = wa.Owner
			err = hubclient.SaveFile(a.dataDir, hc)
		}
		if err != nil {
			a.log.Warn("hub: save worker owner", "err", err)
		}
	}
	if !applied { // older than (or as old as) what this worker has: a stale push
		return
	}
	a.log.Info("hub: worker access", "version", wa.Version, "owner", wa.Owner, "shared_users", wa.GetShares().GetUsers(),
		"shared_teams", wa.GetShares().GetTeams(), "shared_everyone", wa.GetShares().GetEveryone())
	a.audit.LogAs("hub", "worker/access", map[string]any{"version": wa.Version, "owner": wa.Owner,
		"users": wa.GetShares().GetUsers(), "teams": wa.GetShares().GetTeams(), "everyone": wa.GetShares().GetEveryone()})
	a.closeDisallowed()
	a.cutLinks()
	a.notify(&pb.LocalEvent{Kind: "hub", Message: "worker access updated (owner " + nonEmpty(wa.Owner, "none") + ")"})
}

// cutLinks closes the open port link connections of owners this worker's
// policy refuses now (disabled, no longer shared with, not a user
// here); the links stay and are refused until that changes.
func (a *hubAgent) cutLinks() {
	if a.links == nil {
		return
	}
	if n := a.links.cutConns(func(owner string) bool { return a.srv.LinkOwnerDeny(owner) != "" }); n > 0 {
		a.log.Info("cut port link connections of users this worker refuses", "links", n)
	}
}

// closeDisallowed closes the connections (and with them their sessions,
// forwards, ssh and log streams) of users this user-owned worker no longer
// serves - after a WorkerAccess change and after every tenancy-policy
// change (team membership decides team shares).
func (a *hubAgent) closeDisallowed() {
	wa := a.srv.WorkerAccess
	if wa.Owner() == "" {
		return
	}
	if n := a.srv.Conns.CloseIf(func(c *x509.Certificate) bool {
		id, err := pki.IdentityFromCert(c)
		return err == nil && (id.Role == pki.RoleClient || id.Role == pki.RoleAdmin) &&
			!wa.Allows(id.Owner(), a.policy.Teams(id.Owner()))
	}); n > 0 {
		a.log.Info("closed connections of users this worker no longer serves", "count", n)
	}
}

// sendMetrics reports a metrics snapshot to the hub. The scheduler only
// places work on workers whose metrics it has: a sampling error must be
// visible (logged at most once a minute), not a silently "offline" worker.
func (a *hubAgent) sendMetrics(ctx context.Context) {
	m, err := a.sampler.Latest(ctx)
	if err != nil {
		if time.Since(a.metricsErrAt) > time.Minute {
			a.metricsErrAt = time.Now()
			a.log.Warn("hub: metrics unavailable; the hub's scheduler won't place work here", "err", err)
		}
		return
	}
	a.send(&pb.NodeReport{Msg: &pb.NodeReport_Metrics{Metrics: a.metricsForHub(m)}}, true)
	if !a.metricsSent {
		a.metricsSent = true
		a.log.Info("hub: metrics reported", "cpu", m.CPUPercent, "mem_used", m.MemUsed, "mem_total", m.MemTotal)
	}
}

// hasLongnetListener reports whether longarmd listens on longnet (its relay
// registration is keyed by the certificate's name).
func hasLongnetListener(listen []string) bool {
	for _, l := range listen {
		if strings.HasPrefix(l, "longnet://") {
			return true
		}
	}
	return false
}
