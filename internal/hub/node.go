package hub

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"longarm/internal/hub/store"
	"longarm/internal/machine"
	"longarm/internal/pki"
	"longarm/internal/sched"
	"longarm/internal/tenancy"
	pb "longarm/proto/longarm/v1"
)

type hubNodeServer struct {
	pb.UnimplementedHubNodeServer
	h *Hub
}

func (s *hubNodeServer) Renew(ctx context.Context, req *pb.RenewRequest) (*pb.RenewResponse, error) {
	return s.h.renew(callerFrom(ctx), req.CsrPem)
}

// Connect is a worker's session (see the proto).
func (s *hubNodeServer) Connect(stream pb.HubNode_ConnectServer) error {
	h := s.h
	c := callerFrom(stream.Context())
	first := make(chan *pb.NodeReport, 1)
	errc := make(chan error, 1)
	go func() {
		m, err := stream.Recv()
		if err != nil {
			errc <- err
			return
		}
		first <- m
	}()
	var hello *pb.NodeHello
	select {
	case m := <-first:
		if hello = m.GetHello(); hello == nil {
			return status.Error(codes.InvalidArgument, "the first message must be hello")
		}
	case err := <-errc:
		return err
	case <-time.After(30 * time.Second):
		return status.Error(codes.DeadlineExceeded, "no hello")
	}

	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	if hook := testHookConnect.Load(); hook != nil {
		(*hook)()
	}
	h.mu.Lock()
	n := h.callerNodeLocked(c)
	if n == nil || n.rec.State != stateApproved {
		h.mu.Unlock()
		return status.Errorf(codes.FailedPrecondition, "node %s is not approved", c.id.Name)
	}
	if n.sess != nil { // newest session wins (a reconnect raced the old one's timeout)
		n.sess.cancel()
		h.setOfflineLocked(n, n.sess.id)
	}
	h.sessionSeq++
	sess := &nodeSession{id: h.sessionSeq, out: make(chan *pb.HubCommand, 128), cancel: cancel}
	n.sess = sess
	// The revocation list as of now, taken after registering the session: a
	// Revoke from here on broadcasts to it, one before is in this snapshot
	// (both under h.mu) - none falls in between.
	revs := h.revocationsMsgLocked()
	now := time.Now()
	n.lastReport = now
	h.applyHelloLocked(n, hello)
	h.updateHelloLocked(n, hello, now)
	n.encodeUpdate()
	if n.rec.IssuedCert != "" && n.rec.CertSerial == pki.Serial(c.cert) {
		// The node collected its enrollment certificate: forget the pending data.
		n.rec.IssuedCert, n.rec.PollTokenHash = "", ""
	}
	n.rec.LastSeen, n.savedSeen = now.UTC(), now
	if err := h.store.PutNode(n.rec); err != nil {
		h.log.Warn("save node", "err", err)
	}
	var policy *pb.TenancyPolicy
	if hello.TenancyVersion != h.tenancyVersion {
		policy = h.policyLocked()
	}
	welcome := &pb.HubWelcome{
		NodeState: n.rec.State, AuditOffset: n.rec.AuditOffset,
		MetricsInterval: durationpb.New(h.cfg.Heartbeat.Interval.Duration),
		RenewBefore:     durationpb.New(max(h.cfg.RenewBefore(n.rec.Role), forcedRenewBefore(n, c.cert))),
		HubDraining:     n.rec.AdminDrain,
		Tailnet:         h.tailnetInfo(n),
		Relay:           h.relayAdvert(),
		Relays:          h.relaySetLocked(),
		// renamed: a worker that follows renames renews with the new name
		RenewNow: renameRenewal(n, c.cert) || idMismatch(n, c.cert),
	}
	// The session's first messages are queued before h.mu is released: from
	// then on other goroutines may push to it too (port links, share changes,
	// updates), and the worker expects the welcome first and the initial
	// state before any change. The worker's access always goes out: small,
	// and it corrects what the worker kept.
	send := func(cmd *pb.HubCommand) { sess.out <- cmd } // fresh channel: cannot block yet
	send(&pb.HubCommand{Msg: &pb.HubCommand_Welcome{Welcome: welcome}})
	send(workerAccessCmd(workerAccessLocked(n)))
	if cmd := h.pairingConnectLocked(n, c.cert); cmd != nil {
		send(cmd)
	}
	if hello.RevocationVersion != revs.GetRevocations().GetVersion() {
		send(revs)
	}
	send(&pb.HubCommand{Msg: &pb.HubCommand_Toolchain{Toolchain: h.desiredToolchainLocked(n)}})
	if policy != nil {
		send(&pb.HubCommand{Msg: &pb.HubCommand_Tenancy{Tenancy: policy}})
	}
	send(h.portLinksMsgLocked(n.rec.ID))    // always: the list is authoritative (empty = none)
	h.portLinkTargetChangedLocked(n.rec.ID) // its endpoints may have changed
	h.checkTenancyFlipLocked()              // may push a new policy (after the welcome)
	h.log.Info("node online", "node", n.rec.Name, "id", n.rec.ID, "version", hello.Version, "endpoints", hello.Endpoints)
	h.tel().Count("node.connected", map[string]string{"node_version": hello.Version, "os": hello.Os, "isolation": hello.Isolation}, 1)
	h.publishNodeLocked(n, "online")
	h.advanceReleaseLocked()
	h.mu.Unlock()
	h.kickQueue()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case cmd := <-sess.out:
				if err := stream.Send(cmd); err != nil {
					cancel()
					return
				}
			}
		}
	}()
	nodeName := c.id.Name
	defer func() {
		h.mu.Lock()
		h.setOfflineLocked(n, sess.id)
		h.mu.Unlock()
	}()
	reports := make(chan *pb.NodeReport)
	go func() {
		defer close(reports)
		for {
			m, err := stream.Recv()
			if err != nil {
				if err != io.EOF && ctx.Err() == nil {
					h.log.Info("node session ended", "node", nodeName, "err", err)
				}
				cancel()
				return
			}
			select {
			case reports <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case m, ok := <-reports:
			if !ok {
				return nil
			}
			h.handleReport(n, sess, m)
		}
	}
}

func (h *Hub) applyHelloLocked(n *node, hello *pb.NodeHello) {
	r := n.rec
	r.Version, r.OS, r.Arch, r.Hostname = hello.Version, hello.Os, hello.Arch, hello.Hostname
	r.Endpoints, r.Mirrors, r.WarmRepos = hello.Endpoints, hello.Mirrors, hello.WarmRepos
	// a worker's own labels never carry the hub's (longarm.io/...: an
	// admin worker is marked by the hub at its enrollment, not by itself)
	r.HelloLabels = maps.Clone(hello.Labels)
	maps.DeleteFunc(r.HelloLabels, func(k, _ string) bool { return sched.ReservedLabel(k) })
	r.Isolation = hello.Isolation
	n.caps = slices.Clone(hello.Capabilities)
	if st := hello.State; st != nil {
		n.localDrain, n.localReason = st.Draining, st.Reason
		n.maxJobs, n.reservedGB = st.MaxJobs, st.ReservedMemGb
		n.updateAvail = st.UpdateAvailable
	}
	r.Channel, r.UpdateEnabled = hello.Channel, hello.UpdateEnabled
	r.Capabilities = hello.Capabilities
	r.RemoteDesktop = hello.RemoteDesktop
	h.applyTailnetLocked(n, hello.Tailnet)
	if hello.Update != nil {
		if b, err := protojson.Marshal(legacyUpdateStatus(hello.Update)); err == nil {
			r.Update = b
		}
	}
}

func (h *Hub) handleReport(n *node, sess *nodeSession, m *pb.NodeReport) {
	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if n.sess != sess { // replaced meanwhile
		return
	}
	n.lastReport = now
	if now.Sub(n.savedSeen) > 30*time.Second {
		n.rec.LastSeen, n.savedSeen = now.UTC(), now
		h.store.PutNode(n.rec)
	}
	switch x := m.Msg.(type) {
	case *pb.NodeReport_Metrics:
		n.metrics = x.Metrics
		h.updateMetricsLocked(n, x.Metrics, now)
		recordMetricsLocked(n, x.Metrics)
		h.bus.publish(&pb.FleetEvent{Kind: "metrics", Node: n.rec.Name, NodeId: n.rec.ID, NodeInfo: h.nodeInfoLocked(n)})
		h.kickQueue()
	case *pb.NodeReport_Jobs:
		h.applyJobsLocked(n, x.Jobs)
	case *pb.NodeReport_Audit:
		h.storeAuditLocked(n, sess, x.Audit)
	case *pb.NodeReport_Toolchain:
		n.toolchain = x.Toolchain
		if b, err := protojson.Marshal(x.Toolchain); err == nil {
			n.rec.Toolchain = b
			h.store.PutNode(n.rec)
		}
		h.publishNodeLocked(n, "toolchain "+x.Toolchain.State)
		h.advanceRolloutsLocked()
	case *pb.NodeReport_State:
		n.localDrain, n.localReason = x.State.Draining, x.State.Reason
		n.maxJobs, n.reservedGB = x.State.MaxJobs, x.State.ReservedMemGb
		n.updateAvail = x.State.UpdateAvailable
		h.publishNodeLocked(n, "state changed")
		h.kickQueue()
	case *pb.NodeReport_Update:
		u := x.Update
		prevState := ""
		if len(n.rec.Update) > 0 {
			prev := &pb.UpdateStatus{}
			if (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(n.rec.Update, prev) == nil && prev.To == u.To {
				prevState = prev.State
			}
		}
		changed := h.updateReportLocked(n, u, now)
		if prevState == u.State && !changed {
			// progress only (bytes, the same phase again): shown, not
			// saved, logged or fed to the rollout
			h.publishNodeLocked(n, "update "+u.State+" "+u.To)
			break
		}
		if b, err := protojson.Marshal(legacyUpdateStatus(u)); err == nil {
			n.rec.Update = b // what older hubs read too (a downgrade)
		}
		n.encodeUpdate()
		h.store.PutNode(n.rec)
		h.log.Info("node update", "node", n.rec.Name, "state", u.State, "phase", u.Phase, "from", u.From, "to", u.To, "err", u.Error)
		h.event(context.Background(), "node.update", map[string]string{"state": u.State, "phase": u.Phase, "from": u.From, "to": u.To, "error": u.Error})
		h.publishNodeLocked(n, "update "+u.State+" "+u.To)
		h.advanceReleaseLocked()
	case *pb.NodeReport_PortLinks:
		h.applyPortLinkReportLocked(n, x.PortLinks)
	case *pb.NodeReport_PeerTraffic:
		if n.rec.Role == string(pki.RoleWorker) { // only workers accept connections from nodes
			h.peerBytes.add(n, x.PeerTraffic)
		}
	case *pb.NodeReport_Reply:
		h.deliverReplyLocked(n, sess, x.Reply)
	case *pb.NodeReport_Hello:
		h.applyHelloLocked(n, x.Hello)
		h.portLinkTargetChangedLocked(n.rec.ID)
		h.store.PutNode(n.rec)
		h.publishNodeLocked(n, "hello")
		h.checkTenancyFlipLocked()
	}
}

// maxWorkerJobs caps one worker's entries in the job index.
const maxWorkerJobs = 20000

// jobOwnerFitsLocked reports whether a job new to the index may enter it.
// A user's own worker is that user's machine: it may not report jobs of
// another hub user who can't use it (they would count against that user's
// quota and show in their lists); jobs already indexed stay (a share taken
// back doesn't hide what still runs).
func (h *Hub) jobOwnerFitsLocked(n *node, j *pb.Job, indexed int) bool {
	if indexed >= maxWorkerJobs {
		h.log.Debug("job index full: job ignored", "node", n.rec.Name, "job", j.GetSpec().GetId())
		return false
	}
	o := tenancy.OwnerOf(j.GetSpec())
	if n.rec.Owner == "" || o == "" || o == n.rec.Owner || h.tenants[o] == nil || h.mayUseLocked(o, n) {
		return true
	}
	h.log.Debug("job of a user who may not use the worker: ignored", "node", n.rec.Name, "job", j.GetSpec().GetId(), "owner", o)
	return false
}

// applyJobsLocked merges a jobs report into the index (worker = source of
// truth) and publishes changes.
func (h *Hub) applyJobsLocked(n *node, rep *pb.JobsReport) {
	worker := n.rec.ID
	jm := h.jobMap(worker)
	now := time.Now()
	seen := map[string]bool{}
	changed := false
	for _, j := range rep.Jobs {
		id := j.GetSpec().GetId()
		if id == "" {
			continue
		}
		seen[id] = true
		old := jm[id]
		if old == nil && !h.jobOwnerFitsLocked(n, j, len(jm)) {
			continue
		}
		if r := h.reservations[id]; r != nil && r.worker == worker { // the placement turned into a job
			delete(h.reservations, id)
		}
		if old != nil && proto.Equal(old.job, j) {
			continue
		}
		jm[id] = &jobEntry{job: j, updated: now}
		changed = true
		if !rep.Full {
			if b, err := proto.Marshal(j); err == nil {
				h.store.PutJob(store.JobRow{Worker: worker, ID: id, State: int32(j.State), UpdatedAt: now, Data: b})
			}
		}
		h.bus.publish(&pb.FleetEvent{Kind: "job", Node: n.rec.Name, NodeId: worker, Job: h.fleetJobLocked(worker, jm[id])})
	}
	removed := rep.Removed
	if rep.Full {
		for id := range jm {
			if !seen[id] {
				removed = append(removed, id)
			}
		}
	}
	for _, id := range removed {
		if _, ok := jm[id]; ok {
			delete(jm, id)
			changed = true
			if !rep.Full {
				h.store.DeleteJob(worker, id)
			}
		}
	}
	if rep.Full {
		rows := make([]store.JobRow, 0, len(jm))
		for id, e := range jm {
			if b, err := proto.Marshal(e.job); err == nil {
				rows = append(rows, store.JobRow{Worker: worker, ID: id, State: int32(e.job.State), UpdatedAt: e.updated, Data: b})
			}
		}
		if err := h.store.ReplaceWorkerJobs(worker, rows); err != nil {
			h.log.Warn("save jobs", "err", err)
		}
	}
	h.portLinkJobsLocked(worker)
	if changed {
		h.kickQueue()
	}
}

func (h *Hub) storeAuditLocked(n *node, sess *nodeSession, b *pb.AuditBatch) {
	rows := make([]store.AuditRow, 0, len(b.Lines))
	for _, l := range b.Lines {
		var rec struct {
			Time   string `json:"time"`
			Who    string `json:"who"`
			Method string `json:"method"`
			User   string `json:"user"` // the caller's user, as the worker saw its certificate
		}
		json.Unmarshal([]byte(l), &rec)
		t, err := time.Parse(time.RFC3339Nano, rec.Time)
		if err != nil {
			t = time.Now()
		}
		// attribution, fixed at arrival: the acting user, and the worker's
		// owner as the user the record is about ("" for fleet workers)
		actor := rec.User
		if actor == "" {
			actor = h.auditActorUser(rec.Who)
		}
		rows = append(rows, store.AuditRow{Node: n.rec.Name, NodeID: n.rec.ID, Time: t, Who: rec.Who, Method: rec.Method, Line: l,
			ActorUser: actor, SubjectUser: n.rec.Owner, Attributed: true})
	}
	if err := h.store.AddAudit(rows); err != nil {
		h.log.Warn("store audit", "node", n.rec.Name, "err", err)
		return
	}
	n.rec.AuditOffset = b.NextOffset
	h.store.PutNode(n.rec)
	h.sendLocked(n, &pb.HubCommand{Msg: &pb.HubCommand_AuditAck{AuditAck: &pb.AuditAck{Offset: b.NextOffset}}})
}

// setOfflineLocked ends session id of n (if it is still the current one).
func (h *Hub) setOfflineLocked(n *node, id uint64) {
	if n.sess == nil || n.sess.id != id {
		return
	}
	n.sess = nil
	h.failPendingLocked(n.rec.ID, id)
	h.updateOfflineLocked(n, time.Now())
	n.rec.LastSeen = time.Now().UTC()
	h.store.PutNode(n.rec)
	h.log.Info("node offline", "node", n.rec.Name)
	h.publishNodeLocked(n, "offline")
}

// sendLocked queues a command for n's session; a session that does not
// keep up is closed (the worker reconnects and gets a fresh state).
func (h *Hub) sendLocked(n *node, cmd *pb.HubCommand) {
	if n.sess == nil {
		return
	}
	select {
	case n.sess.out <- cmd:
	default:
		h.log.Warn("node session backlog full; closing it", "node", n.rec.Name)
		n.sess.cancel()
	}
}

// broadcast sends cmd to every connected worker.
func (h *Hub) broadcast(cmd *pb.HubCommand) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, n := range h.nodes {
		h.sendLocked(n, cmd)
	}
}

func (h *Hub) publishNodeLocked(n *node, msg string) {
	h.bus.publish(&pb.FleetEvent{Kind: "node", Node: n.rec.Name, NodeId: n.rec.ID, NodeInfo: h.nodeInfoLocked(n), Message: msg})
}

// labelsLocked are the node's effective labels: longarmd.toml's, the admin's
// (join code / SetLabels, which win) and os/arch.
func labelsOf(n *node) map[string]string {
	m := map[string]string{}
	maps.Copy(m, n.rec.HelloLabels)
	maps.Copy(m, n.rec.Labels)
	// the admin mark comes from the enrollment record only (rec.Admin)
	delete(m, sched.AdminLabel)
	if n.rec.Admin {
		m[sched.AdminLabel] = "true"
	}
	if n.rec.OS != "" {
		m["os"] = n.rec.OS
	}
	if n.rec.Arch != "" {
		m["arch"] = n.rec.Arch
	}
	return m
}

func (h *Hub) nodeInfoLocked(n *node) *pb.NodeInfo {
	r := n.rec
	info := &pb.NodeInfo{
		Name: r.Name, Role: r.Role, State: r.State, Online: n.sess != nil,
		Draining: r.AdminDrain || n.localDrain, AdminDrain: r.AdminDrain, Labels: labelsOf(n),
		Os: r.OS, Arch: r.Arch, Version: r.Version, Hostname: r.Hostname, Endpoints: r.Endpoints,
		Metrics: n.metrics, LastSeen: tspb(r.LastSeen), JoinedAt: tspb(r.JoinedAt), CertNotAfter: tspb(r.CertNotAfter),
		Mirrors: r.Mirrors, WarmRepos: r.WarmRepos, Profile: r.Profile, Toolchain: n.toolchain, AdminWorker: r.Admin,
		MaxJobs: n.maxJobs, ReservedMemGb: n.reservedGB, Tailnet: n.tailnet, Isolation: r.Isolation,
		UpdateAvailable: n.updateAvail,
		Id:              r.ID, CertName: r.DialName(), LegacySerials: h.legacySerials[r.ID],
		RemoteDesktop: r.RemoteDesktop,
	}
	if r.Role != string(pki.RoleWorker) {
		info.User = nodeUser(r)
	} else {
		info.Owner, info.Shares = r.Owner, sharesPB(r.Shares)
		info.Machine = r.Name
		if c := h.companionLocked(n); c != nil {
			info.Companion, info.CompanionId = c.rec.Name, c.rec.ID
			if r.Admin {
				info.Machine = c.rec.Name // the session worker names the machine
			}
		}
	}
	switch {
	case r.AdminDrain:
		info.DrainReason = "drained by an admin"
	case n.localDrain:
		info.DrainReason = n.localReason
	}
	if n.sess != nil {
		info.LastSeen = tspb(n.lastReport)
	}
	info.JobsActive, info.ReservedGb = h.loadLocked(r.ID)
	info.Update = h.updateInfoLocked(n)
	return info
}

// companionLocked is the other worker on n's machine: the companion its
// record links by node ID (both ways), while the two still fit (package
// machine: live workers, one an admin worker, the same owner and host);
// nil = none. No name matching: the link is the node ID.
func (h *Hub) companionLocked(n *node) *node {
	c := h.nodes[n.rec.Companion]
	if c == nil || c == n || c.rec.Companion != n.rec.ID {
		return nil
	}
	session, admin := n, c
	if n.rec.Admin {
		session, admin = c, n
	}
	if !machine.Match(machineWorker(session.rec), machineWorker(admin.rec)) {
		return nil
	}
	return c
}

func machineWorker(r *store.Node) machine.Worker {
	return machine.Worker{Name: r.Name, Owner: r.Owner, Hostname: r.Hostname, Admin: r.Admin, Companion: r.Companion,
		Revoked: r.State == stateRevoked, Worker: r.Role == string(pki.RoleWorker)}
}

// loadLocked returns the active jobs and reserved memory of a worker (ID).
func (h *Hub) loadLocked(worker string) (int32, float64) {
	var active int32
	var gb float64
	for _, e := range h.jobs[worker] {
		if terminal(e.job.State) {
			continue
		}
		active++
		gb += jobMemGB(e.job, h.params)
	}
	for _, r := range h.reservations {
		if r.worker == worker {
			gb += r.memGB
		}
	}
	return active, gb
}

func jobMemGB(j *pb.Job, p sched.Params) float64 {
	labels := j.GetSpec().GetLabels()
	if v, err := strconv.ParseFloat(labels[sched.LabelMemGB], 64); err == nil && v > 0 {
		return v
	}
	typ := labels[sched.LabelType]
	if typ == "" {
		typ = sched.TypeOf(j.GetSpec().GetArgv())
	}
	return p.MemFor(typ, 0)
}

func terminal(s pb.JobState) bool {
	switch s {
	case pb.JobState_JOB_STATE_DONE, pb.JobState_JOB_STATE_FAILED, pb.JobState_JOB_STATE_KILLED, pb.JobState_JOB_STATE_LOST:
		return true
	}
	return false
}

// fleetJobLocked is a job of the worker with ID worker.
func (h *Hub) fleetJobLocked(worker string, e *jobEntry) *pb.FleetJob {
	n := h.nodes[worker]
	name := worker
	if n != nil {
		name = n.rec.Name
	}
	return &pb.FleetJob{Worker: name, WorkerId: worker, Job: e.job, UpdatedAt: tspb(e.updated), WorkerOnline: n != nil && n.sess != nil}
}

// findJobLocked finds a job by id (on worker - an ID -, or anywhere); it
// returns the worker's ID.
func (h *Hub) findJobLocked(id, worker string) (string, *jobEntry) {
	if worker != "" {
		if e := h.jobs[worker][id]; e != nil {
			return worker, e
		}
		return "", nil
	}
	workers := make([]string, 0, len(h.jobs))
	for w := range h.jobs {
		workers = append(workers, w)
	}
	sort.Strings(workers)
	for _, w := range workers {
		if e := h.jobs[w][id]; e != nil {
			return w, e
		}
	}
	return "", nil
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

// Leave deregisters the calling node (longarmd leave / longarm leave / uninstall):
// it is revoked like an admin revocation, so its certificates stop working
// everywhere at once.
func (s *hubNodeServer) Leave(ctx context.Context, req *pb.LeaveRequest) (*pb.LeaveResponse, error) {
	c := callerFrom(ctx)
	who := "self/" + c.id.Name
	if r := strings.TrimSpace(req.Reason); r != "" {
		if len(r) > 200 {
			r = r[:200]
		}
		who += " (" + r + ")"
	}
	// Revoking closes the caller's connections, this one included: answer
	// first, revoke right after.
	time.AfterFunc(300*time.Millisecond, func() {
		if _, err := s.h.Revoke(who, "id:"+c.nodeID); err != nil {
			s.h.log.Warn("leave", "node", c.id.Name, "err", err)
			return
		}
		s.h.log.Info("node left", "node", c.id.Name, "role", c.id.Role)
	})
	return &pb.LeaveResponse{Name: c.id.Name, Message: "node " + c.id.Name + " left " + s.h.cfg.Name + "; its certificates are revoked"}, nil
}

// testHookConnect runs in Connect after the hello, before the session is
// registered (tests: a revocation racing a reconnect).
var testHookConnect atomic.Pointer[func()]
