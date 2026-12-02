package hub

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"longarm/internal/pki"
	"longarm/internal/tenancy"
	"longarm/internal/version"
	pb "longarm/proto/longarm/v1"
)

type fleetServer struct {
	pb.UnimplementedFleetServer
	h *Hub
}

// ListNodes returns workers (all = every node, sorted by name).
func (h *Hub) ListNodes(all bool) []*pb.NodeInfo {
	return h.ListNodesFor(tenancy.Caller{Admin: true}, all)
}

// ListNodesFor is ListNodes as v may see it: other users' devices, process
// lists and mirrors are left out for non-admins.
func (h *Hub) ListNodesFor(v tenancy.Caller, all bool) []*pb.NodeInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*pb.NodeInfo
	for _, n := range h.nodes {
		if !all && n.rec.Role != string(pki.RoleWorker) { // revoked workers too: clients must stop using them
			continue
		}
		info := h.nodeInfoLocked(n)
		if !canSeeNode(v, info) { // other users' devices and workers
			continue
		}
		out = append(out, nodeView(v, info))
	}
	// by name; a name's non-revoked node before its revoked ones (names are
	// reused): clients before node IDs take the first node of a name
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if ra, rb := a.State == stateRevoked, b.State == stateRevoked; ra != rb {
			return rb
		}
		return a.Id < b.Id
	})
	return out
}

func (s *fleetServer) ListNodes(ctx context.Context, req *pb.ListNodesRequest) (*pb.ListNodesResponse, error) {
	v := s.h.viewer(callerFrom(ctx))
	nodes := s.h.ListNodesFor(v, req.All)
	if req.Owned || req.Summary {
		kept := nodes[:0]
		for _, n := range nodes {
			if req.Owned && (n.GetRole() != string(pki.RoleWorker) || n.GetOwner() == "" || n.GetOwner() != v.User) {
				continue
			}
			if req.Summary {
				n = nodeSummary(n)
			}
			kept = append(kept, n)
		}
		nodes = kept
	}
	if !req.NodeIds {
		legacyNames(nodes)
	}
	return &pb.ListNodesResponse{Nodes: nodes}, nil
}

// nodeSummary is n without what a list polled every few seconds doesn't
// show (ListNodesRequest.summary): a copy, n may share the hub's metrics.
func nodeSummary(n *pb.NodeInfo) *pb.NodeInfo {
	s := proto.Clone(n).(*pb.NodeInfo)
	if s.Metrics != nil {
		s.Metrics.TopCpu, s.Metrics.TopMem = nil, nil
	}
	s.Toolchain, s.Tailnet = nil, nil
	return s
}

// legacyNames lists nodes for a client before node IDs: under the name in
// their certificates, the only name such a client can dial and verify (a
// worker renamed by the migration or an admin keeps its certificate's name
// until it follows renames: longarmd with the "node-id" capability).
func legacyNames(nodes []*pb.NodeInfo) {
	for _, n := range nodes {
		if n.CertName != "" && n.CertName != n.Name {
			n.Name = n.CertName
		}
	}
}

// ListJobs returns cached jobs, newest first.
func (h *Hub) ListJobs(req *pb.FleetJobsRequest) []*pb.FleetJob {
	return h.ListJobsFor(tenancy.Caller{Admin: true}, req)
}

// ListJobsFor is ListJobs as v may see it (own and team-shared jobs):
// req.Limit 0 = all, req.Before the jobs older than that cursor (an
// invalid one: none). The APIs page it (jobsPage).
func (h *Hub) ListJobsFor(v tenancy.Caller, req *pb.FleetJobsRequest) []*pb.FleetJob {
	var cur jobCursor
	if req.Before != "" {
		var ok bool
		if cur, ok = parseJobCursor(req.Before); !ok {
			return nil
		}
	}
	p := h.projector(v)
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*pb.FleetJob
	worker := ""
	if req.Worker != "" {
		n, err := h.resolveLocked(req.Worker, h.workerVisibleLocked(v), "worker")
		if err != nil {
			return nil // an unknown worker has no jobs
		}
		worker = n.rec.ID
	}
	for w, jm := range h.jobs {
		if worker != "" && w != worker {
			continue
		}
		for _, e := range jm {
			if len(req.States) > 0 && !slices.Contains(req.States, e.job.State) {
				continue
			}
			if !canSeeJob(v, e.job) {
				continue
			}
			if req.Before != "" && !cur.after(e.job) {
				continue
			}
			fj := p.fleetJob(h.fleetJobLocked(w, e))
			// as the caller sees it: the daemon compares the same field
			if req.SubmittedBy != "" && fj.GetJob().GetSpec().GetSubmittedBy() != req.SubmittedBy {
				continue
			}
			if req.Summary {
				fj = jobSummary(fj)
			}
			out = append(out, fj)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Job.GetCreatedAt().AsTime(), out[j].Job.GetCreatedAt().AsTime()
		if !a.Equal(b) {
			return a.After(b)
		}
		return out[i].Job.GetSpec().GetId() > out[j].Job.GetSpec().GetId()
	})
	if req.Limit > 0 && len(out) > int(req.Limit) {
		out = out[:req.Limit]
	}
	return out
}

// summaryArgs and summaryArgLen abbreviate a summary's argv: enough to
// show the command and tell an agent job (sched.TypeOf), not its prompt.
const (
	summaryArgs   = 8
	summaryArgLen = 60
)

// jobSummary is fj without what a job list doesn't show
// (FleetJobsRequest.summary): new messages, the cached job is untouched.
func jobSummary(fj *pb.FleetJob) *pb.FleetJob {
	j, sp := fj.GetJob(), fj.GetJob().GetSpec()
	var argv []string
	for i, a := range sp.GetArgv() {
		if i == summaryArgs {
			argv = append(argv, "…")
			break
		}
		if r := []rune(a); len(r) > summaryArgLen {
			a = string(r[:summaryArgLen]) + "…"
		}
		argv = append(argv, a)
	}
	s := &pb.Job{
		Spec: &pb.JobSpec{Id: sp.GetId(), Name: sp.GetName(), SubmittedBy: sp.GetSubmittedBy(), Owner: sp.GetOwner(),
			ShareTeams: sp.GetShareTeams(), Labels: sp.GetLabels(), Argv: argv, AgentAuth: sp.GetAgentAuth()},
		State: j.GetState(), HasExitCode: j.GetHasExitCode(), ExitCode: j.GetExitCode(),
		CreatedAt: j.GetCreatedAt(), StartedAt: j.GetStartedAt(), EndedAt: j.GetEndedAt(),
		LogSize: j.GetLogSize(), Reason: j.GetReason(), Orphaned: j.GetOrphaned(),
	}
	if st := j.GetSteer(); st != nil {
		s.Steer = &pb.SteerState{State: st.GetState(), Turns: st.GetTurns()}
	}
	return &pb.FleetJob{Worker: fj.Worker, UpdatedAt: fj.UpdatedAt, WorkerOnline: fj.WorkerOnline, WorkerId: fj.WorkerId, Job: s}
}

// Pages of job lists (FleetJobsRequest.limit, before, full): the newest
// first, 10 by default; summaries unless full.
const (
	jobsPageDefault = 10
	jobsPageMax     = 200 // summaries
	jobsPageMaxFull = 50
)

// jobCursor is a position in the newest-first order: created_at, then id.
type jobCursor struct {
	created int64 // unix nanoseconds
	id      string
}

func (c jobCursor) String() string { return strconv.FormatInt(c.created, 10) + ":" + c.id }

func parseJobCursor(s string) (jobCursor, bool) {
	t, id, ok := strings.Cut(s, ":")
	n, err := strconv.ParseInt(t, 10, 64)
	if !ok || err != nil || id == "" {
		return jobCursor{}, false
	}
	return jobCursor{created: n, id: id}, true
}

// after: j comes after c in the newest-first order (it is older).
func (c jobCursor) after(j *pb.Job) bool {
	t := j.GetCreatedAt().AsTime().UnixNano()
	return t < c.created || t == c.created && j.GetSpec().GetId() < c.id
}

// jobsPage is ListJobsFor as the APIs give it: one page of summaries (or
// whole jobs, req.full) and the cursor of the next one.
func (h *Hub) jobsPage(v tenancy.Caller, req *pb.FleetJobsRequest) (*pb.FleetJobsResponse, error) {
	if req.Before != "" {
		if _, ok := parseJobCursor(req.Before); !ok {
			return nil, status.Error(codes.InvalidArgument, "before: not a cursor of this hub (FleetJobsResponse.next)")
		}
	}
	q := proto.Clone(req).(*pb.FleetJobsRequest)
	q.Summary = !req.Full
	ceil := jobsPageMax
	if req.Full {
		ceil = jobsPageMaxFull
	}
	n := int(req.Limit)
	if n <= 0 {
		n = jobsPageDefault
	}
	n = min(n, ceil)
	q.Limit = int32(n + 1) // one more: is there a next page?
	jobs := h.ListJobsFor(v, q)
	resp := &pb.FleetJobsResponse{Jobs: jobs, SubmittedByApplied: req.SubmittedBy != ""}
	if len(jobs) > n {
		resp.Jobs = jobs[:n]
		last := jobs[n-1].GetJob()
		resp.Next = jobCursor{created: last.GetCreatedAt().AsTime().UnixNano(), id: last.GetSpec().GetId()}.String()
	}
	return resp, nil
}

func (s *fleetServer) ListJobs(ctx context.Context, req *pb.FleetJobsRequest) (*pb.FleetJobsResponse, error) {
	return s.h.jobsPage(s.h.viewer(callerFrom(ctx)), req)
}

// GetJob finds a job.
func (h *Hub) GetJob(id, worker string) (*pb.FleetJob, error) {
	return h.GetJobFor(tenancy.Caller{Admin: true}, id, worker)
}

// GetJobFor finds a job v may see (others' jobs are "not known"); worker
// is a target ("" = any).
func (h *Hub) GetJobFor(v tenancy.Caller, id, worker string) (*pb.FleetJob, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if worker != "" {
		n, err := h.resolveLocked(worker, h.workerVisibleLocked(v), "worker")
		if err != nil {
			return nil, err
		}
		worker = n.rec.ID
	}
	w, e := h.findJobLocked(id, worker)
	if e == nil || !canSeeJob(v, e.job) {
		return nil, status.Errorf(codes.NotFound, "job %s not known to the hub", id)
	}
	return h.projector(v).fleetJob(h.fleetJobLocked(w, e)), nil
}

func (s *fleetServer) GetJob(ctx context.Context, req *pb.FleetJobRequest) (*pb.FleetJob, error) {
	return s.h.GetJobFor(s.h.viewer(callerFrom(ctx)), req.Id, req.Worker)
}

// waitAppear is how long WaitJob waits for an unknown job to be reported.
var waitAppear = 15 * time.Second

// WaitJob streams a job's snapshots until it is terminal.
func (h *Hub) WaitJob(ctx context.Context, req *pb.FleetJobRequest, send func(*pb.FleetJob) error) error {
	return h.WaitJobFor(ctx, tenancy.Caller{Admin: true}, req, send)
}

// WaitJobFor is WaitJob for a job v may see.
func (h *Hub) WaitJobFor(ctx context.Context, v tenancy.Caller, req *pb.FleetJobRequest, send func(*pb.FleetJob) error) error {
	workerID, err := h.resolveWorkerFor(v, req.Worker)
	if err != nil {
		return err
	}
	sub := h.bus.subscribeFiltered([]string{"job"}, req.Id, h.eventFilter(v))
	defer h.bus.unsubscribe(sub)
	fj, err := h.GetJobFor(v, req.Id, req.Worker)
	if err == nil {
		if err := send(fj); err != nil {
			return err
		}
		if terminal(fj.Job.State) {
			return nil
		}
	}
	var appear <-chan time.Time
	if fj == nil {
		appear = time.After(waitAppear)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-appear:
			return status.Errorf(codes.NotFound, "job %s not known to the hub", req.Id)
		case ev, ok := <-sub.ch:
			if !ok {
				return status.Error(codes.Unavailable, "hub event stream closed")
			}
			if workerID != "" && ev.Job.WorkerId != workerID {
				continue
			}
			appear = nil
			if err := send(ev.Job); err != nil {
				return err
			}
			if terminal(ev.Job.Job.State) {
				return nil
			}
		}
	}
}

func (s *fleetServer) WaitJob(req *pb.FleetJobRequest, st pb.Fleet_WaitJobServer) error {
	return s.h.WaitJobFor(st.Context(), s.h.viewer(callerFrom(st.Context())), req, st.Send)
}

// Events streams fleet events. "metrics" events (one per worker every 2 s)
// are only sent when asked for explicitly.
func (h *Hub) Events(ctx context.Context, req *pb.EventsRequest, send func(*pb.FleetEvent) error) error {
	return h.EventsFor(ctx, tenancy.Caller{Admin: true}, req, send)
}

// EventsFor streams the events v may see (eventFilter).
func (h *Hub) EventsFor(ctx context.Context, v tenancy.Caller, req *pb.EventsRequest, send func(*pb.FleetEvent) error) error {
	kinds := req.Kinds
	if len(kinds) == 0 {
		kinds = []string{"job", "node", "queue"}
	}
	sub := h.bus.subscribeFiltered(kinds, req.JobId, h.eventFilter(v))
	defer h.bus.unsubscribe(sub)
	// a stream of every job: summaries unless whole jobs are asked for
	// (one job's stream is a detail view: whole)
	summaries := !req.Full && req.JobId == ""
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-sub.ch:
			if !ok {
				return status.Error(codes.Unavailable, "hub event stream closed")
			}
			if summaries && ev.Job != nil {
				ev = &pb.FleetEvent{Time: ev.Time, Kind: ev.Kind, Node: ev.Node, NodeId: ev.NodeId, NodeInfo: ev.NodeInfo,
					Message: ev.Message, Job: jobSummary(ev.Job)} // ev is shared with other subscribers
			}
			if err := send(ev); err != nil {
				return err
			}
		}
	}
}

func (s *fleetServer) Events(req *pb.EventsRequest, st pb.Fleet_EventsServer) error {
	return s.h.EventsFor(st.Context(), s.h.viewer(callerFrom(st.Context())), req, st.Send)
}

func (s *fleetServer) Place(req *pb.PlaceRequest, st pb.Fleet_PlaceServer) error {
	c := callerFrom(st.Context())
	return s.h.PlaceFor(st.Context(), c.id.String(), c.user, req, st.Send)
}

// Audit returns forwarded audit records, all of them (the hub's own
// callers; the read APIs use AuditFor). req.node: a node target, or "hub"
// for the hub's own records.
func (h *Hub) Audit(req *pb.AuditRequest) (*pb.AuditResponse, error) {
	return h.AuditFor(tenancy.Caller{Admin: true}, "", req)
}

func (s *fleetServer) Audit(ctx context.Context, req *pb.AuditRequest) (*pb.AuditResponse, error) {
	c := callerFrom(ctx)
	return s.h.AuditFor(s.h.viewer(c), c.id.String(), req)
}

func (s *fleetServer) Whoami(ctx context.Context, req *pb.WhoamiRequest) (*pb.WhoamiResponse, error) {
	c := callerFrom(ctx)
	resp := &pb.WhoamiResponse{Name: c.id.Name, Role: string(c.id.Role), HubName: s.h.cfg.Name, HubVersion: version.Version,
		CertNotAfter: tspb(c.cert.NotAfter), RenewBefore: durationpb.New(s.h.cfg.RenewBefore(string(c.id.Role))),
		Tailnet: s.h.callerTailnet(c.nodeID), User: c.user, Id: c.nodeID, PublicUrl: s.h.cfg.PublicURL}
	latest, files := s.h.latestNotice()
	resp.LatestVersion, resp.LatestPath = latest, latestPath(latest, files, req.GetOs(), req.GetArch())
	s.h.mu.Lock()
	resp.SecurityMode, resp.SecurityStage = "legacy", int32(s.h.cfg.Security.Stage)
	if c.id.Role != pki.RoleWorker {
		if t := s.h.tenants[c.user]; t != nil {
			resp.UserKey = slices.Clone(t.u.UserKey)
			if t.u.SecurityMode != "" {
				resp.SecurityMode = t.u.SecurityMode
			}
		}
		for _, n := range s.h.nodes {
			if p := n.rec.Pairing; n.rec.State != stateRevoked && p != nil && p.User == c.user && pairingOpen(p, time.Now()) {
				resp.PendingPairings++
			}
		}
	}
	if n := s.h.callerNodeLocked(c); n != nil {
		if f := forcedRenewBefore(n, c.cert); f > resp.RenewBefore.AsDuration() {
			// its certificate lacks the node ID or has an old name: renew now
			resp.RenewBefore = durationpb.New(f)
		}
	}
	if resp.Tenancy = s.h.tenancyOnLocked(); resp.Tenancy && c.id.Role != pki.RoleWorker {
		if t := s.h.tenants[c.user]; t != nil {
			resp.Teams, resp.CanShare, resp.Upn = t.u.Teams, t.u.CanShare, t.u.Upn
		}
		if q := s.h.quotaLocked(c.user); !tenancy.QuotaEmpty(q) {
			resp.Quota = q
		}
		resp.Usage = s.h.usageLocked(c.user)
	}
	s.h.mu.Unlock()
	return resp, nil
}
