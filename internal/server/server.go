// Package server implements longarmd's gRPC API (proto/longarm/v1) on top of the
// supervisor, the metrics sampler and app-level mTLS.
package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"longarm/internal/conntrack"
	"longarm/internal/desktop"
	"longarm/internal/jobs"
	"longarm/internal/metrics"
	"longarm/internal/pki"
	"longarm/internal/platform"
	"longarm/internal/sched"
	"longarm/internal/supervisor"
	"longarm/internal/telemetry"
	"longarm/internal/tenancy"
	"longarm/internal/userspace"
	"longarm/internal/workspace"
	pb "longarm/proto/longarm/v1"
)

// AddListener records a listener that came up after start (thread-safe).
func (s *Server) AddListener(name string) {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	s.late = append(s.late, name)
}

// RemoveListener forgets a listener added with AddListener (a tailscale
// leg that stopped or switched tailnets).
func (s *Server) RemoveListener(name string) {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	for i, l := range s.late {
		if l == name {
			s.late = append(s.late[:i:i], s.late[i+1:]...)
			return
		}
	}
}

// ListenerNames are Listeners plus the ones added later.
func (s *Server) ListenerNames() []string {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	return append(append([]string(nil), s.Listeners...), s.late...)
}

// Server holds everything the services need.
type Server struct {
	Name string // worker name (from its certificate)
	// SelfCert is this worker's current certificate (node ID, endorsement:
	// port link checks); nil = only Name is known.
	SelfCert  func() *x509.Certificate
	Version   string
	DataDir   string
	StartedAt time.Time
	// Listeners are the listen URLs set before serving; listeners that come
	// up later (tailscale) are added with AddListener.
	Listeners []string
	// Spaces are the users' jobs, sessions and data (one shared space
	// unless [isolation] mode = "per-user").
	Spaces *userspace.Spaces
	// Policy is the hub's tenancy policy (users, teams, quotas); nil = none.
	Policy *tenancy.Policy
	// Access is the worker owner's local access policy ([access]); nil =
	// none. The hub cannot change it.
	Access *Access
	// WorkerAccess is the owner and shares the hub pushed (user-owned
	// workers); nil = none. Only ever an extra restriction after Access
	// and end-to-end trust (auth.go).
	WorkerAccess *tenancy.WorkerAccess
	// Trust is the end-to-end trust policy the TLS layer applies (nil =
	// none); port links check their other worker against it too
	// (linktunnel.go).
	Trust *pki.TrustSource

	Sampler *metrics.Sampler
	Audit   *Audit
	Log     *slog.Logger
	// ExecWrapper is prepended to Exec argv (Windows: longarmd conhost --).
	ExecWrapper []string
	// Shutdown is invoked (asynchronously) by Admin.Shutdown.
	Shutdown func()
	// LogMaxBytes caps out.log of new jobs and sessions (0 = unlimited).
	LogMaxBytes int64
	// Admission says why this worker takes no new work right now ("" =
	// it does): a local, admin or toolchain drain, or `longarmd limits
	// --max-jobs`. The scheduler avoids such a worker; this makes the
	// worker refuse what reaches it anyway (pinned jobs, exec, a client
	// selecting while the hub is down). nil = always admits.
	Admission func() string
	// MaxTails / MaxTailsPerUser cap the open Files.Tail streams of the
	// worker / of one user (each holds a user helper process with per-user
	// isolation): 0 = DefaultMaxTails / DefaultMaxTailsPerUser, < 0 = none.
	MaxTails, MaxTailsPerUser int
	tails                     tailCounter
	// Links are longarmd's port links (LinkTunnel.Dial, job environment);
	// nil = none.
	Links LinkRegistry
	// ForwardTargets is [forward] targets: ForwardLoopback ("" too) or
	// ForwardAny.
	ForwardTargets string
	// forwardWarned: the refusal of a non-loopback target was logged.
	forwardWarned atomic.Bool

	lmu  sync.Mutex
	late []string
	// SSH is the built-in sshd behind Forward.Ssh (nil = disabled) and
	// SSHHostKey its public key (authorized_keys format) for Node.Info.
	SSH        SSHHandler
	SSHHostKey string
	// Revoked lists revoked certificates (pushed by the hub); calls with
	// them are refused.
	Revoked *pki.RevocationList
	// Conns tracks client connections so revoked ones can be closed.
	Conns *conntrack.Tracker
	// GC runs a garbage collection for Admin.Gc.
	GC func(ctx context.Context, req *pb.GcRequest) (*pb.GcResponse, error)
	// MachineUpdate updates this machine for its owner (MachineUpdate;
	// nil = not served).
	MachineUpdate MachineUpdater
	// AdminWorker: this is an admin worker (InfoResponse.admin_worker).
	AdminWorker bool
	// Desktop says how this machine's desktop is reached
	// (InfoResponse.desktop); nil = not reported.
	Desktop *desktop.Detector
	// DesktopAgent reaches the Longarm Desktop agent for RemoteDesktop (nil:
	// capture in this process).
	DesktopAgent DesktopAgent
	// DesktopHost shows this process's desktop (rdesk.Host; nil: none).
	DesktopHost DesktopHost

	// UnaryInterceptors / StreamInterceptors run before the authorization
	// (telemetry: they also see refused calls).
	UnaryInterceptors  []grpc.UnaryServerInterceptor
	StreamInterceptors []grpc.StreamServerInterceptor

	// helperWS: this Server is a user helper's (ServeUserHelper).
	helperWS *workspace.Store
	// PeerDial connects to another worker over the port-link legs
	// (Handoff.Pull); nil: this worker does not dial other workers.
	PeerDial PeerDialer
}

// GRPC builds the gRPC server with mTLS and the authorization interceptors.
func (s *Server) GRPC(tlsCfg *tls.Config) *grpc.Server {
	creds := credentials.NewTLS(tlsCfg)
	if s.Conns != nil {
		creds = s.Conns.Wrap(creds)
	}
	g := grpc.NewServer(
		grpc.Creds(creds),
		grpc.ChainUnaryInterceptor(append(slices.Clip(s.UnaryInterceptors), s.unaryAuth)...),
		grpc.ChainStreamInterceptor(append(slices.Clip(s.StreamInterceptors), s.streamAuth)...),
		// Long-lived Wait/Logs streams cross NATs: keep them warm and allow
		// client pings.
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 30 * time.Second, Timeout: 20 * time.Second}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second, PermitWithoutStream: true}),
	)
	pb.RegisterNodeServer(g, &nodeServer{s: s})
	pb.RegisterExecServer(g, &execServer{s: s})
	pb.RegisterJobsServer(g, &jobsServer{s: s})
	pb.RegisterMetricsServer(g, &metricsServer{s: s})
	pb.RegisterAdminServer(g, &adminServer{s: s})
	pb.RegisterSessionsServer(g, &sessionsServer{s: s})
	pb.RegisterForwardServer(g, &forwardServer{s: s})
	pb.RegisterFilesServer(g, &filesServer{s: s})
	pb.RegisterWorkspaceServer(g, &workspaceServer{s: s})
	pb.RegisterLinkTunnelServer(g, &linkTunnelServer{s: s})
	pb.RegisterMachineUpdateServer(g, &machineUpdateServer{s: s})
	pb.RegisterHandoffServer(g, &handoffServer{s: s})
	pb.RegisterCopyServer(g, &copyServer{s: s})
	pb.RegisterRemoteDesktopServer(g, &remoteDesktopServer{s: s})
	return g
}

// ---------------------------------------------------------------- Node

// WorkerFeatures are the optional features of this longarmd
// (InfoResponse.features).
var WorkerFeatures = []string{jobs.FeatureStdin, jobs.FeatureStdinBinding, jobs.FeatureKillIfCreatedAt, jobs.FeatureGitAuth, jobs.FeatureSessionStart, jobs.FeatureSessionSend,
	jobs.FeatureSessionSendIfIdle, jobs.FeatureSessionStop, jobs.FeatureSessionInfo, jobs.FeatureFileTail, jobs.FeatureAgentAuth,
	jobs.FeatureSessionEnv, jobs.FeatureFileLstat, jobs.FeatureHandoffDirect, jobs.FeatureHandoffPush, jobs.FeatureSteer,
	jobs.FeatureSessionIfInputSeq, jobs.FeatureSessionPasteEnter, jobs.FeatureSessionHuman, jobs.FeatureCopy, jobs.FeatureSpeedtest, jobs.FeatureSessionTitle}

type nodeServer struct {
	pb.UnimplementedNodeServer
	s *Server
}

func (n *nodeServer) Info(ctx context.Context, _ *pb.InfoRequest) (*pb.InfoResponse, error) {
	host, _ := os.Hostname()
	id := IdentityFrom(ctx)
	out := &pb.InfoResponse{
		Name: n.s.Name, Version: n.s.Version, Os: runtime.GOOS, Arch: runtime.GOARCH,
		Hostname: host, NumCpu: int32(runtime.NumCPU()), DataDir: n.s.DataDir,
		StartedAt: timestamppb.New(n.s.StartedAt), CallerName: id.Name, CallerRole: string(id.Role),
		Listeners: n.s.ListenerNames(), SshHostKey: n.s.SSHHostKey,
		Isolation: n.s.Spaces.Mode(), CallerUser: id.Owner(), Features: WorkerFeatures,
		Owner: n.s.WorkerAccess.Owner(), AdminWorker: n.s.AdminWorker,
	}
	if n.s.Desktop != nil {
		out.Desktop = n.s.Desktop.Info(ctx)
		if out.Desktop.NativeReason = n.s.desktopReason(ctx); out.Desktop.NativeReason == "" {
			out.Features = append(slices.Clip(out.Features), FeatureDesktopNative)
		}
	}
	if n.s.MachineUpdate != nil {
		out.Features = append(slices.Clip(out.Features), FeatureMachineUpdate)
	}
	if platform.FreshPath && !platform.FreshPathOff() {
		out.Features = append(slices.Clip(out.Features), jobs.FeatureFreshPath)
	}
	if n.s.perUser() {
		out.Account = n.s.Spaces.AccountName(id.Owner())
		if !n.s.callerOf(ctx).Admin {
			out.DataDir = "" // where other users' data lives is none of a client's business
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- Admin

type adminServer struct {
	pb.UnimplementedAdminServer
	s *Server
}

func (a *adminServer) Shutdown(ctx context.Context, _ *pb.ShutdownRequest) (*pb.ShutdownResponse, error) {
	a.s.Audit.Log(IdentityFrom(ctx), pb.Admin_Shutdown_FullMethodName, nil)
	a.s.Log.Info("shutdown requested", "by", IdentityFrom(ctx).String())
	if a.s.Shutdown != nil {
		go func() {
			time.Sleep(100 * time.Millisecond) // let the response go out
			a.s.Shutdown()
		}()
	}
	return &pb.ShutdownResponse{}, nil
}

// ---------------------------------------------------------------- Metrics

type metricsServer struct {
	pb.UnimplementedMetricsServer
	s *Server
}

// SnapshotToPB converts a metrics snapshot to the API type.
func SnapshotToPB(m metrics.Snapshot) *pb.MetricsSnapshot {
	out := &pb.MetricsSnapshot{
		Time: timestamppb.New(m.Time), CpuPercent: m.CPUPercent, Threads: int32(m.Threads),
		MemTotalBytes: m.MemTotal, MemUsedBytes: m.MemUsed, MemMaxBytes: m.MemMax, JobsRunning: int32(m.JobsRunning),
		UptimeSeconds: int64(m.Uptime / time.Second), Nproc: int32(m.NProc),
		Agents:        map[string]*pb.AgentStat{},
		DiskFreeBytes: m.DiskFree, DiskTotalBytes: m.DiskTotal,
		NetRxBytesPerSec: m.NetRxBps, NetTxBytesPerSec: m.NetTxBps,
	}
	for k, v := range m.Agents {
		out.Agents[k] = &pb.AgentStat{Sessions: int32(v.Sessions), Processes: int32(v.Processes), MemBytes: v.MemBytes}
	}
	conv := func(gs []metrics.ProcGroup) []*pb.ProcGroup {
		r := make([]*pb.ProcGroup, len(gs))
		for i, g := range gs {
			r[i] = &pb.ProcGroup{Name: g.Name, Count: int32(g.Count), MemBytes: g.MemBytes, CpuPercent: g.CPUPercent}
		}
		return r
	}
	out.TopCpu, out.TopMem = conv(m.TopCPU), conv(m.TopMem)
	return out
}

func (m *metricsServer) Snapshot(ctx context.Context, _ *pb.MetricsRequest) (*pb.MetricsSnapshot, error) {
	snap, err := m.s.Sampler.Latest(ctx)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return m.s.metricsFor(ctx, SnapshotToPB(snap)), nil
}

// metricsFor strips the machine's top-process lists for non-admins when
// users are separated: other users' process names and sizes are theirs.
func (s *Server) metricsFor(ctx context.Context, m *pb.MetricsSnapshot) *pb.MetricsSnapshot {
	if s.enforceFor(ctx) && !s.callerOf(ctx).Admin {
		m.TopCpu, m.TopMem = nil, nil
	}
	return m
}

func (m *metricsServer) Stream(req *pb.MetricsStreamRequest, st pb.Metrics_StreamServer) error {
	interval := 2 * time.Second
	if req.Interval != nil {
		interval = req.Interval.AsDuration()
	}
	if interval < 500*time.Millisecond {
		interval = 500 * time.Millisecond
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		snap, err := m.s.Sampler.Latest(st.Context())
		if err != nil {
			return status.Error(codes.Internal, err.Error())
		}
		if err := st.Send(m.s.metricsFor(st.Context(), SnapshotToPB(snap))); err != nil {
			return err
		}
		select {
		case <-st.Context().Done():
			return nil
		case <-t.C:
		}
	}
}

// ---------------------------------------------------------------- Jobs

type jobsServer struct {
	pb.UnimplementedJobsServer
	s *Server
}

var stateToPB = map[jobs.State]pb.JobState{
	jobs.Queued: pb.JobState_JOB_STATE_QUEUED, jobs.Assigned: pb.JobState_JOB_STATE_ASSIGNED,
	jobs.Preparing: pb.JobState_JOB_STATE_PREPARING, jobs.Running: pb.JobState_JOB_STATE_RUNNING,
	jobs.Done: pb.JobState_JOB_STATE_DONE, jobs.Failed: pb.JobState_JOB_STATE_FAILED,
	jobs.Killed: pb.JobState_JOB_STATE_KILLED, jobs.Lost: pb.JobState_JOB_STATE_LOST,
}

// StateFromPB maps a proto state to the job model.
func StateFromPB(s pb.JobState) (jobs.State, bool) {
	for k, v := range stateToPB {
		if v == s {
			return k, true
		}
	}
	return "", false
}

func ts(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

// JobToPB converts a supervisor snapshot to the API type.
func JobToPB(j supervisor.Job) *pb.Job {
	out := &pb.Job{
		Spec: &pb.JobSpec{
			Id: j.Spec.ID, Name: j.Spec.Name, Argv: j.Spec.Argv, Cwd: j.Spec.Cwd, Env: j.Spec.Env,
			SecretEnvNames: j.Spec.SecretEnvNames, MemLimitBytes: j.Spec.MemLimitBytes, Labels: j.Spec.Labels,
			SubmittedBy: j.Spec.SubmittedBy, Owner: j.Spec.OwnerName(), ShareTeams: j.Spec.ShareTeams,
			CpuLimit: j.Spec.CPULimit, StdinBytes: j.Spec.StdinBytes, AgentAuth: j.Spec.AgentAuth,
		},
		State: stateToPB[j.Status.State], Pid: int32(j.Status.PID), ShimPid: int32(j.Status.ShimPID),
		CreatedAt: ts(j.Status.CreatedAt), StartedAt: ts(j.Status.StartedAt), EndedAt: ts(j.Status.EndedAt),
		LogSize: j.LogSize, Reason: j.Status.Reason, Orphaned: j.Status.Orphaned, Workdir: j.Status.Workdir,
	}
	if w := j.Spec.Workspace; w != nil {
		out.Spec.Workspace = &pb.JobWorkspace{Repo: w.Repo, Url: w.URL, Ref: w.Ref, Commit: w.Commit, StagingId: w.StagingID,
			LfsFetch: w.LFSFetch, GitAuth: w.GitAuth}
	}
	if j.Status.ExitCode != nil {
		out.HasExitCode, out.ExitCode = true, int32(*j.Status.ExitCode)
	}
	if s := j.Spec.Steer; s != nil {
		out.Spec.Steer = &pb.SteerSpec{Agent: s.Agent, UntilExit: s.UntilExit}
	}
	if st := j.Steer; st != nil {
		out.Steer = &pb.SteerState{State: st.State, Turns: int32(st.Turns), Message: st.Message, SessionId: st.SessionID,
			Transcript: st.Transcript, UpdatedAt: ts(st.UpdatedAt)}
	}
	return out
}

func MgrErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, supervisor.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, supervisor.ErrAlreadyExists):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, supervisor.ErrInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, supervisor.ErrReplaced):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	}
	return status.Error(codes.Internal, err.Error())
}

func (j *jobsServer) Submit(ctx context.Context, req *pb.SubmitRequest) (*pb.Job, error) {
	if req.Spec == nil {
		return nil, status.Error(codes.InvalidArgument, "missing spec")
	}
	id := IdentityFrom(ctx)
	owner := id.Owner()
	spec := jobs.Spec{
		ID: req.Spec.Id, Name: req.Spec.Name, Argv: req.Spec.Argv, Cwd: req.Spec.Cwd, Env: req.Spec.Env,
		MemLimitBytes: req.Spec.MemLimitBytes, Labels: req.Spec.Labels, SubmittedBy: id.String(),
		LogMaxBytes: j.s.LogMaxBytes, Owner: owner, CPULimit: req.Spec.CpuLimit,
	}
	if w := req.Spec.Workspace; w != nil {
		if !workspace.ValidRepo(w.Repo) {
			return nil, status.Errorf(codes.InvalidArgument, "bad workspace repo %q", w.Repo)
		}
		spec.Workspace = &jobs.Workspace{Repo: w.Repo, URL: w.Url, Ref: w.Ref, Commit: w.Commit, StagingID: w.StagingId,
			LFSFetch: w.LfsFetch}
	}
	auth := GitAuthFromPB(req.GitAuth)
	if req.GitAuth != nil && !auth.Valid() {
		auth.Clear()
		return nil, status.Error(codes.InvalidArgument, "git_auth: want scheme bearer or basic and a secret")
	}
	if auth != nil && (spec.Workspace == nil || spec.Workspace.URL == "") {
		auth.Clear()
		return nil, status.Error(codes.InvalidArgument, "git_auth goes with a workspace url")
	}
	var copilotHome bool
	var err error
	if spec.AgentAuth, copilotHome, err = agentAuthFromPB(req.AgentAuth); err != nil {
		auth.Clear()
		return nil, err
	}
	if err := j.steerSpec(&spec, req, copilotHome); err != nil {
		auth.Clear()
		return nil, err
	}
	telemetry.Remember(ctx, "job/"+spec.ID) // before it starts: it may end at once
	job, err := j.submit(ctx, owner, spec, req.SecretEnv, supervisor.Input{Stdin: req.Stdin, GitAuth: auth}, req.Share, copilotHome)
	if err != nil {
		auth.Clear() // not handed to a workspace preparation
	}
	// the stdin payload and the fetch credential are like secrets: never
	// their bytes
	j.s.Audit.Log(id, pb.Jobs_Submit_FullMethodName, map[string]any{
		"job": spec.ID, "argv": spec.Argv, "cwd": spec.Cwd, "env_keys": keys(spec.Env),
		"secret_keys": keys(req.SecretEnv), "stdin_bytes": len(req.Stdin), "git_auth": auth != nil, "share": req.Share,
		"agent_auth": spec.AgentAuth, "error": errString(err),
	})
	if err != nil {
		if _, ok := status.FromError(err); ok {
			return nil, err
		}
		return nil, MgrErr(err)
	}
	// telemetry: what kind of job, never its command line
	telemetry.Event(ctx, "job.submitted", map[string]string{"workspace": strconv.FormatBool(spec.Workspace != nil),
		"shared": strconv.FormatBool(len(req.Share) > 0), "secrets": strconv.FormatBool(len(req.SecretEnv) > 0),
		"stdin": strconv.FormatBool(len(req.Stdin) > 0), "git_auth": strconv.FormatBool(auth != nil), "agent_auth": strings.Join(spec.AgentAuth, ","), "caller_role": string(id.Role), "isolation": j.s.Spaces.Mode()},
		map[string]float64{"mem_limit_gb": float64(job.Spec.MemLimitBytes) / (1 << 30), "cpu_limit": job.Spec.CPULimit})
	return JobToPB(job), nil
}

// SubmitAs submits a job for owner (the hub's SubmitJob relays it with the
// owner it checked).
func (s *Server) SubmitAs(ctx context.Context, owner string, spec jobs.Spec, secrets map[string]string) (supervisor.Job, error) {
	if !s.Access.AllowsUser(owner) { // the hub admits whom it likes; this worker's users are local
		return supervisor.Job{}, status.Errorf(codes.PermissionDenied, "user %s may not use this worker ([access] users)", owner)
	}
	if why := s.ownerDeny(owner); why != "" {
		return supervisor.Job{}, status.Errorf(codes.PermissionDenied, "user %s may not use this worker (%s)", owner, why)
	}
	spec.Owner = owner
	return (&jobsServer{s: s}).submit(ctx, owner, spec, secrets, supervisor.Input{}, nil, false)
}

// submit places a job in owner's space with the owner's sharing, limits and
// per-worker quota.
// copilotHome: give a new job a private COPILOT_HOME (forwarded Copilot
// credentials).
func (j *jobsServer) submit(ctx context.Context, owner string, spec jobs.Spec, secrets map[string]string, in supervisor.Input, share []string, copilotHome bool) (supervisor.Job, error) {
	var teams []string
	if j.s.Policy != nil {
		teams = j.s.Policy.Teams(owner)
	}
	var err error
	if spec.ShareTeams, err = tenancy.ResolveShare(share, teams); err != nil {
		return supervisor.Job{}, status.Error(codes.InvalidArgument, err.Error())
	}
	if !jobs.ValidID(spec.ID) {
		return supervisor.Job{}, fmt.Errorf("%w: bad id %q", supervisor.ErrInvalid, spec.ID)
	}
	sp, err := j.s.spaceFor(owner)
	if err != nil {
		return supervisor.Job{}, err
	}
	if w := spec.Workspace; w != nil && w.StagingID != "" && sp.WS != nil {
		// what was uploaded, not under which id: a retry uploads anew
		w.Overlay = sp.WS.StagingDigest(w.StagingID)
	}
	if esp, existing, err := j.s.Spaces.FindJob(spec.ID); err == nil {
		if esp != sp || existing.Spec.OwnerName() != owner {
			return supervisor.Job{}, supervisor.ErrAlreadyExists // somebody else's id
		}
		// a retried submit: the supervisor compares the specs (with the
		// link variables the first submit got)
		spec.Env = retryLinkEnv(spec.Env, existing.Spec.Env)
	} else {
		if err := j.s.admit(); err != nil { // a retried submit above still finds its job
			return supervisor.Job{}, err
		}
		spec.Env = j.s.linkEnv(owner, spec.Env) // a new job: the owner's port links
		if j.s.enforce() {
			q := j.s.quota(owner)
			if spec.MemLimitBytes, spec.CPULimit, err = tenancy.JobLimits(q, spec.MemLimitBytes, spec.CPULimit); err != nil {
				return supervisor.Job{}, status.Error(codes.InvalidArgument, err.Error())
			}
			if err := j.s.checkJobQuota(sp, owner, q, spec.MemLimitBytes, spec.Labels[sched.LabelMemGB]); err != nil {
				return supervisor.Job{}, err
			}
		}
		if copilotHome {
			if spec.AgentHome, err = sp.NewAgentHome("j", spec.ID); err != nil {
				in.GitAuth.Clear()
				return supervisor.Job{}, status.Errorf(codes.Internal, "agent home: %v", err)
			}
		}
	}
	job, err := j.s.Spaces.SubmitJob(ctx, sp, spec, secrets, in)
	if spec.AgentHome != "" && (err != nil || job.Spec.AgentHome != spec.AgentHome) {
		sp.RemoveAgentHome(spec.AgentHome) // not this job's (a retry found it existing), or no job
	}
	return job, err
}

// admit refuses new work while the worker is drained or full (Admission),
// as a capacity refusal: ResourceExhausted, `longarm` exit 75.
func (s *Server) admit() error {
	if s.Admission == nil {
		return nil
	}
	if why := s.Admission(); why != "" {
		return status.Errorf(codes.ResourceExhausted, "worker %s takes no new work: %s", s.Name, why)
	}
	return nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (j *jobsServer) Get(ctx context.Context, req *pb.GetJobRequest) (*pb.Job, error) {
	_, job, err := j.s.findJob(ctx, req.Id, false)
	if err != nil {
		return nil, err
	}
	return JobToPB(job), nil
}

func (j *jobsServer) List(ctx context.Context, req *pb.ListJobsRequest) (*pb.ListJobsResponse, error) {
	var states []jobs.State
	for _, s := range req.States {
		if st, ok := StateFromPB(s); ok {
			states = append(states, st)
		}
	}
	c := j.s.callerOf(ctx)
	out := &pb.ListJobsResponse{}
	for _, job := range j.s.Spaces.ListJobs(states, 0) {
		if !c.CanRead(job.Spec.OwnerName(), job.Spec.ShareTeams) {
			continue
		}
		out.Jobs = append(out.Jobs, JobToPB(job))
		if req.Limit > 0 && len(out.Jobs) >= int(req.Limit) {
			break
		}
	}
	return out, nil
}

const logChunk = 64 << 10

func (j *jobsServer) Logs(req *pb.LogsRequest, st pb.Jobs_LogsServer) error {
	sp, _, err := j.s.findJob(st.Context(), req.Id, false)
	if err != nil {
		return err
	}
	return StreamLogs(sp.Jobs, req, st)
}

// StreamLogs serves Jobs.Logs and Sessions.Logs (and longarmd's local API).
func StreamLogs(mgr *supervisor.Manager, req *pb.LogsRequest, st interface {
	Send(*pb.LogChunk) error
	Context() context.Context
}) error {
	dir, err := mgr.Dir(req.Id)
	if err != nil {
		return MgrErr(err)
	}
	ctx := st.Context()
	off := req.Offset
	tick := time.NewTicker(100 * time.Millisecond) // log growth is not a state change
	defer tick.Stop()
	for {
		changed := mgr.Changed()
		job, err := mgr.Get(req.Id)
		if err != nil {
			return MgrErr(err)
		}
		terminal := job.Status.State.Terminal() // checked before reading: the shim
		// writes all output before the terminal status.
		data, start, _, err := dir.ReadLog(off, logChunk)
		if err != nil {
			return status.Error(codes.Internal, err.Error())
		}
		off = start
		if len(data) > 0 {
			if err := st.Send(&pb.LogChunk{Offset: start, Data: data}); err != nil {
				return err
			}
			off += int64(len(data))
			continue
		}
		if !req.Follow || terminal {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		case <-tick.C:
		}
	}
}

func (j *jobsServer) Wait(req *pb.WaitRequest, st pb.Jobs_WaitServer) error {
	ctx := st.Context()
	sp, _, err := j.s.findJob(ctx, req.Id, false)
	if err != nil {
		return err
	}
	var lastSeq uint64
	var lastState jobs.State
	first := true
	for {
		changed := sp.Jobs.Changed()
		job, err := sp.Jobs.Get(req.Id)
		if err != nil {
			return MgrErr(err)
		}
		if first || job.Status.Seq != lastSeq || job.Status.State != lastState {
			if err := st.Send(JobToPB(job)); err != nil {
				return err
			}
			first, lastSeq, lastState = false, job.Status.Seq, job.Status.State
		}
		if job.Status.State.Terminal() {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		}
	}
}

func (j *jobsServer) Kill(ctx context.Context, req *pb.KillRequest) (*pb.Job, error) {
	var created time.Time
	if req.IfCreatedAt != nil {
		if err := req.IfCreatedAt.CheckValid(); err != nil || req.IfCreatedAt.AsTime().IsZero() {
			return nil, status.Error(codes.InvalidArgument, "if_created_at must be a valid nonzero timestamp")
		}
		created = req.IfCreatedAt.AsTime()
	}
	sp, _, err := j.s.findJob(ctx, req.Id, true)
	var job supervisor.Job
	if err == nil {
		job, err = sp.Jobs.KillGen(ctx, req.Id, created)
		err = MgrErr(err)
	}
	j.s.Audit.Log(IdentityFrom(ctx), pb.Jobs_Kill_FullMethodName, map[string]any{"job": req.Id, "error": errString(err)})
	if err != nil {
		return nil, err
	}
	return JobToPB(job), nil
}

func (a *adminServer) Gc(ctx context.Context, req *pb.GcRequest) (*pb.GcResponse, error) {
	if a.s.GC == nil {
		return nil, status.Error(codes.Unimplemented, "gc not configured")
	}
	resp, err := a.s.GC(ctx, req)
	a.s.Audit.Log(IdentityFrom(ctx), pb.Admin_Gc_FullMethodName, map[string]any{
		"dry_run": req.DryRun, "removed": len(resp.GetRemoved()), "freed": resp.GetFreedBytes(), "error": errString(err),
	})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return resp, nil
}
