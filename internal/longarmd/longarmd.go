// Package longarmd wires the worker daemon together: data dir + single-instance
// lock, TLS bundle, job supervisor, metrics sampler, one gRPC server served on
// every configured transport listener.
package longarmd

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BurntSushi/toml"
	"google.golang.org/grpc"

	"longarm/internal/client"
	"longarm/internal/conntrack"
	"longarm/internal/desktop"
	"longarm/internal/desktopsvc"
	"longarm/internal/gc"
	"longarm/internal/hubclient"
	"longarm/internal/localapi"
	"longarm/internal/loopguard"
	"longarm/internal/metrics"
	"longarm/internal/pii"
	"longarm/internal/pki"
	"longarm/internal/platform"
	"longarm/internal/rdesk"
	"longarm/internal/sched"
	"longarm/internal/server"
	"longarm/internal/sshd"
	"longarm/internal/telemetry"
	"longarm/internal/tenancy"
	"longarm/internal/toolchain"
	"longarm/internal/transport"
	"longarm/internal/transport/longnet" // also registers longnet://
	"longarm/internal/trust"
	"longarm/internal/update"
	"longarm/internal/userspace"
	"longarm/internal/vdisplay"
	"longarm/internal/version"
	"longarm/internal/workspace"
	pb "longarm/proto/longarm/v1"
)

// Data-dir layout.
const (
	ConfigFile         = "longarmd.toml"
	TLSDir             = "tls"
	JobsDir            = "jobs"
	SessionsDir        = "sessions"
	TSNetDir           = "tsnet"
	TrustDir           = "trust" // end-to-end trust (internal/trust)
	LockFile           = "longarmd.lock"
	EndpointsFile      = "longarmd.endpoints" // listening URLs of the running longarmd, one per line
	AuditFile          = "audit.log"
	LogFileName        = "longarmd.log"
	SSHHostKeyFile     = "ssh_host_ed25519_key"
	AuthorizedKeysFile = "authorized_keys" // keys for direct sshd listeners
)

// FileConfig is <data>/longarmd.toml.
type FileConfig struct {
	// Instance: this data dir is worker instance NAME's (instance.go;
	// written by EnsureInstanceConfig), "" = the primary worker.
	Instance string `toml:"instance"`
	// Listen URLs, see transport.ParseListen.
	Listen []string `toml:"listen"`
	// MaxLogBytes caps each job's / session's out.log; beyond it the log
	// rotates to out.log.1 (so at most ~2x on disk). Default 1 GiB, 0 = off.
	MaxLogBytes *int64          `toml:"max_log_bytes"`
	GC          GCConfig        `toml:"gc"`
	Workspace   WorkspaceConfig `toml:"workspace"`
	SSH         SSHConfig       `toml:"ssh"`
	Hub         HubConfig       `toml:"hub"`
	Toolchain   ToolchainConfig `toml:"toolchain"`
	Update      UpdateConfig    `toml:"update"`
	Isolation   IsolationConfig `toml:"isolation"`
	Forward     ForwardConfig   `toml:"forward"`
	Links       LinksConfig     `toml:"links"`
	// Audit: copies of audit.log for the worker's owner (docs/security.md).
	Audit  server.AuditSinks `toml:"audit"`
	Access AccessConfig      `toml:"access"`
	Files  FilesConfig       `toml:"files"`
	// Telemetry: the owner's opt-out (docs/telemetry.md).
	Telemetry TelemetryConfig `toml:"telemetry"`
}

// FilesConfig is the [files] section.
type FilesConfig struct {
	// MaxTails caps the open `longarm tail` streams of the worker,
	// MaxTailsPerUser those of one user (with per-user isolation each holds
	// a helper process). Defaults 64 and 8; -1 = no cap.
	MaxTails        int `toml:"max_tails"`
	MaxTailsPerUser int `toml:"max_tails_per_user"`
}

// AccessConfig is the [access] section: what the hub's admins and users may
// do on this machine, decided by its owner (docs/security.md, "Worker-side
// access policy"). Nothing the hub sends changes it.
type AccessConfig struct {
	// Users may use this worker at all (empty = everybody the hub admits).
	Users []string `toml:"users"`
	// Owners always keep full rights for their certificates' role; they are
	// users implicitly.
	Owners []string `toml:"owners"`
	// Admins is what other admin certificates may do here: "full" (default),
	// "own" (like a client of their user), "observe" (node info, metrics
	// without process lists) or "none" (node info).
	Admins string `toml:"admins"`
	// HubJobDetails = false keeps command lines, environment names, working
	// directories and paths out of the job reports, audit lines and process
	// lists sent to the hub (the local audit.log keeps them). Default true.
	HubJobDetails *bool `toml:"hub_job_details"`
}

// IsolationConfig is the [isolation] section (multi-tenancy,
// docs/security.md).
type IsolationConfig struct {
	// Mode: "shared" (default; every workload runs as longarmd's account) or
	// "per-user" (longarmd runs as LocalSystem / root and runs each user's
	// jobs, sessions, shells, file access and git as a local account
	// la-<user> of its own; Windows and Linux).
	Mode string `toml:"mode"`
	// UsersDir holds the users' data (default <data>/users). Unix: every
	// parent must be traversable (o+x) for the accounts.
	UsersDir string `toml:"users_dir"`
	// AccountPrefix of the users' OS accounts (default "la-").
	AccountPrefix string `toml:"account_prefix"`
	// CgroupRoot (Linux) is the parent of the jobs' cgroups (default
	// /sys/fs/cgroup/longarm; "off" = process groups only).
	CgroupRoot string `toml:"cgroup_root"`
	// Loopback (Linux, per-user): "isolate" (default: nftables table inet
	// longarm keeps the accounts from connecting to each other's loopback
	// ports; if it can't be installed longarmd warns and runs on),
	// "require" (refuse to start / to create an account without it) or
	// "allow".
	Loopback string `toml:"loopback"`
}

// ForwardConfig is the [forward] section: what port forwards may reach
// (Forward.Open from longarm forward / fleet_forward, the built-in sshd's
// direct-tcpip and incoming port links).
type ForwardConfig struct {
	// Targets: "loopback" (default: this worker's own 127.0.0.1 / ::1 ports)
	// or "any" (any host:port the worker can reach - its LAN, other workers;
	// before this setting existed that was the behaviour in shared isolation).
	Targets string `toml:"targets"`
}

// LinksConfig is the [links] section (port links through this worker).
type LinksConfig struct {
	// MaxConns caps the open connections of each link, as its source and as
	// its target (default DefaultLinkMaxConns; -1 = no cap).
	MaxConns int `toml:"max_conns"`
}

// DefaultLinkMaxConns is [links] max_conns by default.
const DefaultLinkMaxConns = 64

// HubConfig is the [hub] section. The address usually comes from hub.toml,
// written by `longarmd join`.
type HubConfig struct {
	Address  string `toml:"address"`
	Disabled bool   `toml:"disabled"`
	// Labels reported to the hub (scheduler constraints, e.g. region="eu").
	Labels map[string]string `toml:"labels"`
	// Advertise replaces the endpoints clients learn from the hub (default:
	// the listen URLs, loopback last), e.g. ["tcp://100.64.0.11:7701"].
	Advertise []string `toml:"advertise"`
	// RemoteJobs is what the hub (web panel, longarm admin) may do with this
	// worker's jobs through the hub session: "control" (default: kill,
	// read logs, apply the toolchain now), "all" (also submit command
	// jobs, which makes the hub able to run commands here) or "none".
	RemoteJobs string `toml:"remote_jobs"`
	// Relay: "auto" (default) also listens on the hub's longnet relay when
	// every listen URL is loopback (sign-in installs) or LAN-only (a private
	// address, 0.0.0.0), so machines off the LAN reach this worker; "off"
	// never does (relayleg.go).
	Relay string `toml:"relay"`
}

// ToolchainConfig is the [toolchain] section.
type ToolchainConfig struct {
	Backend   string   `toml:"backend"`    // system (default) | fake
	FakeState string   `toml:"fake_state"` // fake backend state file
	Interval  Duration `toml:"interval"`   // re-check period (default 30m)
	Disabled  bool     `toml:"disabled"`
}

// WorkspaceConfig is the [workspace] section: limits of Git LFS uploads
// (longarm run / sync --lfs ship) per upload; 0 = the default
// (workspace.DefaultLFSLimits: 4 GiB per object, 16 GiB and 50000 objects
// per upload). Per-user isolation's helpers use the defaults.
type WorkspaceConfig struct {
	LFSMaxObjectBytes int64 `toml:"lfs_max_object_bytes"`
	LFSMaxTotalBytes  int64 `toml:"lfs_max_total_bytes"`
	LFSMaxObjects     int   `toml:"lfs_max_objects"`
	// GitTrace (debugging): the worker's git runs keep GIT_TRACE* /
	// GIT_CURL_VERBOSE from longarmd's environment (default: removed).
	// GIT_TRACE_REDACT=1 and the filtering of credential header lines stay.
	GitTrace bool `toml:"git_trace"`
}

// GCConfig is the [gc] section: automatic cleanup of job/session dirs,
// their worktrees and staging data, and unused mirrors.
type GCConfig struct {
	Disabled bool `toml:"disabled"`
	// Keep terminal jobs/sessions this long after they ended (default 7 days).
	Keep Duration `toml:"keep"`
	// When less than this % of the data dir's disk is free, also remove the
	// oldest terminal jobs (default 10; negative disables).
	MinFreePercent *float64 `toml:"min_free_percent"`
	// How often to run (default 1h).
	Interval Duration `toml:"interval"`
}

// SSHConfig is the [ssh] section of the built-in sshd. It is always reachable
// through `longarm proxy` (mTLS); Listen adds direct listeners that authenticate
// with public keys from <data>/authorized_keys.
type SSHConfig struct {
	Disabled bool     `toml:"disabled"`
	Listen   []string `toml:"listen"` // e.g. ["tcp://100.x.y.z:2222"]
	// Shell runs exec requests and pty-less shells, as argv prefix to which
	// the command line is appended (default: cmd.exe /c on Windows, like
	// OpenSSH for Windows; $SHELL -c elsewhere).
	Shell []string `toml:"shell"`
}

// Duration is a TOML string like "168h" or "30m".
type Duration struct{ time.Duration }

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	d.Duration = v
	return err
}

// Defaults.
const (
	DefaultMaxLogBytes = 1 << 30
	DefaultGCKeep      = 7 * 24 * time.Hour
	DefaultGCMinFree   = 10.0
	DefaultGCInterval  = time.Hour
)

// Config is the effective configuration.
type Config struct {
	DataDir      string
	Instance     string // worker instance ("" = the primary; longarmd.toml instance)
	Listen       []string
	LogFile      string // "" = stderr only
	MaxLogBytes  int64
	GC           GCConfig // with defaults applied
	Workspace    WorkspaceConfig
	SSH          SSHConfig
	Hub          HubConfig // address from hub.toml if unset there
	HubPollToken string    // pending enrollment (longarmd join --no-wait)
	// hubFromFile: Hub.Address came from hub.toml (longarmd.toml names
	// none), so an enrollment written later (a sign-in) may change it.
	hubFromFile bool
	hubLoaded   bool     // LoadConfig read hub.toml (reloadHubFile may again)
	Warnings    []string // config problems longarmd logs at start (and keeps running)
	Toolchain   ToolchainConfig
	Update      UpdateConfig
	Isolation   IsolationConfig
	// Access is the [access] policy (validated; nil when the section sets
	// nothing).
	Access *server.Access
	// HubJobDetails: send command lines etc. to the hub ([access]
	// hub_job_details, default true).
	HubJobDetails bool
	Audit         server.AuditSinks // paths absolute
	Forward       ForwardConfig     // Targets normalized
	Links         LinksConfig       // MaxConns: 0 = no cap
	// How longarmd was started, for the restart after a self-update: "service"
	// (the service manager restarts it), "exec" (longarmd relaunches itself
	// with Args) or "supervised" (the user-session worker's host restarts it).
	UpdateMode  string
	ServiceName string
	Args        []string
	// Telemetry is [telemetry] (the owner's opt-out).
	Telemetry TelemetryConfig
	Files     FilesConfig // 0 = server defaults
}

// LoadConfig reads longarmd.toml (if present); flags given in override win.
func LoadConfig(dataDir string, listenOverride []string) (Config, error) {
	cfg := Config{DataDir: dataDir}
	var fc FileConfig
	if _, err := toml.DecodeFile(filepath.Join(dataDir, ConfigFile), &fc); err != nil && !errors.Is(err, os.ErrNotExist) {
		return cfg, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	cfg.Listen, cfg.Instance = fc.Listen, fc.Instance
	// the loopback rules this process applies or removes are this
	// instance's (one table for all of a machine's per-user workers)
	loopguard.SetOwner(fc.Instance)
	if len(listenOverride) > 0 {
		cfg.Listen = listenOverride
	}
	if len(cfg.Listen) == 0 {
		cfg.Listen = []string{fmt.Sprintf("tcp://127.0.0.1:%d", transport.DefaultPort)}
	}
	cfg.MaxLogBytes = DefaultMaxLogBytes
	if fc.MaxLogBytes != nil {
		cfg.MaxLogBytes = *fc.MaxLogBytes
	}
	cfg.GC = fc.GC
	cfg.Files = fc.Files
	cfg.Workspace = fc.Workspace
	if cfg.GC.Keep.Duration <= 0 {
		cfg.GC.Keep.Duration = DefaultGCKeep
	}
	if cfg.GC.MinFreePercent == nil {
		v := DefaultGCMinFree
		cfg.GC.MinFreePercent = &v
	}
	if cfg.GC.Interval.Duration <= 0 {
		cfg.GC.Interval.Duration = DefaultGCInterval
	}
	cfg.SSH = fc.SSH
	cfg.Hub, cfg.Toolchain, cfg.Update = fc.Hub, fc.Toolchain, fc.Update
	cfg.Isolation = fc.Isolation
	switch cfg.Isolation.Mode {
	case "":
		cfg.Isolation.Mode = tenancy.Shared
	case tenancy.Shared, tenancy.PerUser:
	default:
		return cfg, fmt.Errorf("%s: [isolation] mode %q: want %q or %q", ConfigFile, cfg.Isolation.Mode, tenancy.Shared, tenancy.PerUser)
	}
	if _, err := loopguard.ParseMode(cfg.Isolation.Loopback); err != nil {
		return cfg, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	acc := &server.Access{Users: fc.Access.Users, Owners: fc.Access.Owners, Admins: fc.Access.Admins}
	if err := acc.Validate(); err != nil {
		return cfg, fmt.Errorf("%s: [access] %w", ConfigFile, err)
	}
	if acc.Active() {
		cfg.Access = acc
	}
	cfg.HubJobDetails = fc.Access.HubJobDetails == nil || *fc.Access.HubJobDetails
	// Admins limited here must not get around it through the hub session
	// (panel kill / logs, longarm admin run): off unless the file says so.
	if cfg.Hub.RemoteJobs == "" && (len(acc.Users) > 0 || acc.Admins != "" && acc.Admins != server.AdminsFull) {
		cfg.Hub.RemoteJobs = "none"
	}
	targets, err := server.ParseForwardTargets(fc.Forward.Targets)
	if err != nil {
		return cfg, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	cfg.Forward.Targets = targets
	switch cfg.Links = fc.Links; {
	case cfg.Links.MaxConns == 0:
		cfg.Links.MaxConns = DefaultLinkMaxConns
	case cfg.Links.MaxConns == -1:
		cfg.Links.MaxConns = 0
	case cfg.Links.MaxConns < 0:
		return cfg, fmt.Errorf("%s: [links] max_conns %d: want a positive number or -1 (no cap)", ConfigFile, fc.Links.MaxConns)
	}
	if cfg.Isolation.UsersDir != "" && !filepath.IsAbs(cfg.Isolation.UsersDir) {
		cfg.Isolation.UsersDir = filepath.Join(dataDir, cfg.Isolation.UsersDir)
	}
	cfg.Audit = fc.Audit
	cfg.Telemetry = fc.Telemetry
	for _, p := range []*string{&cfg.Audit.File, &cfg.Audit.WebhookTokenFile} {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(dataDir, *p)
		}
	}
	// a webhook URL may carry its credential in the path: never in
	// telemetry or diagnostic bundles (both scrub with pii)
	pii.RegisterSecret(cfg.Audit.Webhook)
	if cfg.Audit.WebhookTokenFile != "" {
		if b, err := os.ReadFile(cfg.Audit.WebhookTokenFile); err == nil {
			pii.RegisterSecret(string(b))
		}
	}
	if w := ProtectedDataDirWarning(dataDir); w != "" {
		cfg.Warnings = append(cfg.Warnings, w)
	}
	// Invalid labels (an older longarmd.toml: "eu,os=windows", values with
	// spaces) are dropped with a warning instead of keeping longarmd (and longarmd
	// leave, the uninstaller) from starting.
	for k, v := range cfg.Hub.Labels {
		if err := sched.ValidLabel(k, v, false); err != nil {
			delete(cfg.Hub.Labels, k)
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("%s: [hub] labels: %v - ignored (one TOML entry per label: labels = { region = \"eu\", os = \"windows\" })", ConfigFile, err))
		}
	}
	hf, err := hubclient.LoadFile(dataDir)
	if err != nil {
		return cfg, err
	}
	if cfg.Hub.Address == "" {
		cfg.hubFromFile = true
	}
	cfg.hubLoaded = true
	cfg.applyHubFile(hf)
	return cfg, nil
}

// Run runs longarmd until ctx is done or an admin calls Shutdown.
func Run(ctx context.Context, cfg Config) error {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	var logW io.Writer = os.Stderr
	if cfg.LogFile != "" {
		f, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		// A service has no usable stderr; its write errors must not keep
		// the lines from the file (io.MultiWriter stops at the first error).
		logW = io.MultiWriter(bestEffort{os.Stderr}, f)
	}
	// telemetry.Handler: trace=<id> on records of an operation; WARN and
	// ERROR also become telemetry traces when telemetry is on.
	log := slog.New(telemetry.NewHandler(slog.NewTextHandler(logW, nil)))
	slog.SetDefault(log)
	err := run(ctx, cfg, log)
	if err != nil && !errors.Is(err, update.ErrRestart) {
		log.Error("longarmd failed", "err", err) // a service has nowhere else to say it
	}
	return err
}

func run(ctx context.Context, cfg Config, log *slog.Logger) error {
	if err := platform.SetupConsole(); err != nil { // Exec children inherit it
		log.Warn("no UTF-8 console", "err", err)
	}

	unlock, err := lockDataDir(cfg.DataDir)
	if err != nil {
		return err
	}
	defer unlock()
	// [audit] is checked here, not in LoadConfig: longarmd leave and the
	// uninstaller must start with any longarmd.toml.
	audit := server.NewAudit(filepath.Join(cfg.DataDir, AuditFile))
	if err := audit.StartSinks(cfg.Audit, log.With("component", "audit")); err != nil {
		return fmt.Errorf("%s: [audit] %w", ConfigFile, err)
	}
	defer audit.Close(2 * time.Second) // best effort: flush the sinks
	// Work in the account's home: relative paths of the sshd's sftp subsystem
	// resolve against the process directory (a service starts in System32).
	if home, err := os.UserHomeDir(); err == nil {
		os.Chdir(home)
	}

	tlsDir := filepath.Join(cfg.DataDir, TLSDir)
	// An installer's sign-in to come (MSI LOGIN=1): wait for the
	// certificate the sign-in installs instead of failing.
	if err := waitSignIn(ctx, cfg.DataDir, log); err != nil {
		return err
	}
	// hub.toml as it is now, not as LoadConfig read it: an enrollment
	// (a sign-in, longarmd login) may have rewritten it since - while
	// waitSignIn waited, or before it even started.
	if err := cfg.reloadHubFile(); err != nil {
		return err
	}
	// The admin worker (LocalSystem): serves only with the credentials its
	// own sign-in recorded, and acts on nothing the hub starts by itself.
	adminWorker := IsAdminWorker(cfg)
	if adminWorker {
		if err := verifyAdminProvenance(cfg.DataDir); err != nil {
			return err
		}
		log.Info("admin worker: hub-initiated actions (toolchains, updates, port links, relayed job requests, purges) are ignored")
	}
	if cfg.HubPollToken != "" {
		// `longarmd join --no-wait`: finish the enrollment before serving.
		if err := completeEnrollment(ctx, cfg, log); err != nil {
			return err
		}
	}
	hubFile, _ := hubclient.LoadFile(cfg.DataDir)
	migrateTailnetState(cfg, hubFile.Tailnet)
	reloader, err := pki.NewReloader(tlsDir, log)
	if err != nil {
		return fmt.Errorf("%w (join a hub with `longarmd join <hub> <code>`, or issue one with `longarm admin issue --role worker --name <name> --out %s`)", err, tlsDir)
	}
	// End-to-end trust: with users in <data>/trust/trust.toml, clients must
	// present certificates endorsed by one of their keys (pki/trust.go). A
	// broken policy file stops the start: serving without it would open
	// the worker to every certificate the hub's CA can mint.
	trustStore := trust.Store{Dir: filepath.Join(cfg.DataDir, TrustDir)}
	trustSrc, err := trustStore.Source(false)
	if err != nil {
		return fmt.Errorf("end-to-end trust: %w", err)
	}
	reloader.SetTrust(trustSrc)
	go trustStore.Watch(ctx, trustSrc, false, 5*time.Second, log)
	log.Info("end-to-end trust", "policy", trust.Summary(trustSrc.Load()))
	bundle := reloader.Bundle()
	wtel := startTelemetry(cfg, bundle, cfg.Hub.Address != "" && !cfg.Hub.Disabled)
	defer wtel.client().WatchCrashes()()
	if time.Until(bundle.NotAfter) < 7*24*time.Hour {
		log.Warn("worker certificate expires soon", "not_after", bundle.NotAfter)
	}
	revoked, err := pki.LoadRevocationList(filepath.Join(cfg.DataDir, RevokedFile))
	if err != nil {
		log.Warn("revocation list unreadable; starting empty", "err", err)
		revoked, _ = pki.LoadRevocationList("")
	}

	ctx, cancelCause := context.WithCancelCause(ctx)
	cancel := func() { cancelCause(nil) }
	defer cancel()

	perUser := cfg.Isolation.Mode == tenancy.PerUser
	if perUser {
		privateUmask() // longarmd's own files: LocalSystem / root only
	}
	st, err := openState(ctx, cfg, log)
	if err != nil {
		return err
	}
	policy, err := tenancy.LoadPolicy(filepath.Join(cfg.DataDir, tenancy.PolicyFile))
	if err != nil {
		log.Warn("tenancy policy unreadable; starting empty", "err", err)
		policy, _ = tenancy.LoadPolicy("")
	}
	waPath := filepath.Join(cfg.DataDir, tenancy.WorkerAccessFile)
	workerAccess, err := tenancy.LoadWorkerAccess(waPath)
	switch {
	case err != nil:
		// fail closed: nobody gets in (Node.Info aside) until the hub
		// sends owner and shares again
		log.Warn("worker access unreadable; refusing every user until the hub sends it", "err", err)
		workerAccess = tenancy.PendingWorkerAccess(waPath, nonEmpty(hubFile.Owner, "?"))
	case workerAccess.Missing() && hubFile.Owner != "":
		// enrolled with an owned code but the file is gone: the owner only
		// (never "no owner") until the hub says more
		log.Warn("worker access missing; serving its owner only until the hub sends it", "owner", hubFile.Owner)
		workerAccess = tenancy.PendingWorkerAccess(waPath, hubFile.Owner)
	}
	if o := workerAccess.Owner(); o != "" {
		sh := workerAccess.Get().GetShares()
		log.Info("user-owned worker", "owner", o, "shared_users", sh.GetUsers(), "shared_teams", sh.GetTeams(), "shared_everyone", sh.GetEveryone())
	}
	sampler := &metrics.Sampler{Interval: 2 * time.Second, JobsFn: st.spaces.RunningJobs, DiskPath: cfg.DataDir}

	// connections from other nodes: counted for the hub (peertraffic.go)
	peers := newPeerTraffic()
	conns := conntrack.New()
	// Linux: the desktop is this process's own ($DISPLAY): it may give an
	// account without one a virtual display (internal/vdisplay: Xvfb).
	// Windows and macOS: the desktop agent does (internal/desktopsvc).
	if runtime.GOOS == "linux" {
		rdesk.VirtualDisplays = true
		// one an earlier longarmd left on (it stays: its programs live in
		// it): this one's display from the start
		if d := vdisplay.Attached(); d != "" {
			log.Info("remote desktop: the virtual display left on is this longarmd's", "display", os.Getenv("DISPLAY"))
		}
	}
	conns.Count = peers.meter
	srv := &server.Server{
		Name: bundle.Identity.Name, Version: version.Version, DataDir: cfg.DataDir, StartedAt: time.Now(),
		SelfCert: func() *x509.Certificate { return reloader.Bundle().Cert.Leaf },
		Spaces:   st.spaces, Policy: policy, LogMaxBytes: cfg.MaxLogBytes, Sampler: sampler,
		Audit: audit, Log: log, Shutdown: cancel,
		Revoked: revoked, Conns: conns, Access: cfg.Access, WorkerAccess: workerAccess,
		ForwardTargets: cfg.Forward.Targets, Trust: trustSrc,
		MaxTails: cfg.Files.MaxTails, MaxTailsPerUser: cfg.Files.MaxTailsPerUser, AdminWorker: adminWorker,
		Desktop:     &desktop.Detector{},
		DesktopHost: rdesk.Host{Log: log},
		// the Longarm Desktop service's agent (Windows): UAC prompts, the lock screen, service workers
		DesktopAgent: desktopsvc.Agent,
	}
	srv.Desktop.Start(ctx)
	srv.UnaryInterceptors, srv.StreamInterceptors = wtel.interceptors()
	trustSrc.Denied = func(err error) {
		srv.Audit.LogAs("tls", "trust/denied", map[string]any{"error": err.Error()})
		wtel.client().Count("trust.denied", nil, 1)
	}
	exe, _ := os.Executable()
	if runtime.GOOS == "windows" && exe != "" {
		srv.ExecWrapper = []string{exe, "conhost", "--"}
	}
	srv.GC = func(ctx context.Context, req *pb.GcRequest) (*pb.GcResponse, error) {
		o := cfg.gcOptions()
		if req.Keep != nil {
			o.Keep = req.Keep.AsDuration()
		}
		if req.MinFreePercent != 0 {
			o.MinFreePercent = req.MinFreePercent
		}
		o.DryRun = req.DryRun
		res := st.collect(ctx, o)
		return &pb.GcResponse{Removed: res.Removed, FreedBytes: res.Freed}, nil
	}

	var sshSrv *sshd.Server
	if !cfg.SSH.Disabled {
		sc := sshd.Config{
			HostKeyFile:        filepath.Join(cfg.DataDir, SSHHostKeyFile),
			AuthorizedKeysFile: filepath.Join(cfg.DataDir, AuthorizedKeysFile),
			Shell:              cfg.SSH.Shell,
			InteractiveShell:   server.DefaultShell,
			Audit: func(who, what string, fields map[string]any) {
				srv.Audit.LogAs(who, what, fields)
			},
			Log: log.With("component", "sshd"),
		}
		if runtime.GOOS == "windows" && exe != "" {
			sc.ConsoleHost = []string{exe, "conhost"}
		}
		sc.Forward = srv.ForwardTargetCheck
		if perUser {
			sc.Session = sshSession(srv, exe)
		}
		if sshSrv, err = sshd.New(sc); err != nil {
			return fmt.Errorf("sshd: %w", err)
		}
		defer sshSrv.Close()
		srv.SSH, srv.SSHHostKey = sshSrv, sshSrv.PublicKey()
	}

	type closer interface{ Close() error }
	var listeners, sshListeners []net.Listener
	var closers []closer
	var closersMu sync.Mutex
	longnets := map[string]*longnet.Transport{} // by relay address (closersMu): port links dial with them
	var tsLegs atomic.Pointer[tailnetLegs]      // set below; port links dial with its node
	linkDialer := client.NewDialerFor(&client.Config{Dir: filepath.Join(cfg.DataDir, linkDialDir)}, reloader.LiveBundle())
	linkDialer.LegTransport = func(e client.Endpoint) transport.Transport {
		switch e.Transport {
		case "longnet":
			closersMu.Lock()
			defer closersMu.Unlock()
			if lt := longnets[e.Address]; lt != nil {
				return lt
			}
		case "tailscale":
			if tr := tsLegs.Load().dialer(); tr != nil {
				return tr
			}
		}
		return nil // tcp; a relay or tailnet this worker doesn't use itself: a node of the dialer's own
	}
	defer linkDialer.Close()
	links := newLinkManager(ctx, cfg.DataDir, srv.Name, reloader.LiveBundle(), st.spaces, srv.Audit, log.With("component", "links"), linkDialer,
		func(m *linkManager) {
			m.maxConns = cfg.Links.MaxConns
			m.ownerDeny = srv.LinkOwnerDeny // this worker's policy wins over the hub's list
			m.trust = trustSrc
			m.learn = wtel.learn // names stay out of telemetry
		})
	srv.Links = links
	srv.PeerDial = func(name string, endpoints []string) (grpc.ClientConnInterface, func(), error) {
		w := client.Worker{Name: name, CertName: name}
		for _, s := range endpoints {
			e, err := client.ParseEndpoint(s)
			if err != nil {
				continue
			}
			if w.Address == "" {
				w.Transport, w.Address = e.Transport, e.Address
			} else {
				w.Alt = append(w.Alt, e)
			}
		}
		if w.Address == "" {
			return nil, nil, fmt.Errorf("no endpoints of %s", name)
		}
		conn, err := linkDialer.Dial(w)
		if err != nil {
			return nil, nil, err
		}
		return conn, func() { conn.Close() }, nil // a server.PathConn: speed tests report the path
	}
	defer func() {
		closersMu.Lock()
		defer closersMu.Unlock()
		for _, c := range closers {
			c.Close()
		}
	}()
	listen := func(u string) (net.Listener, string, error) {
		tr, err := transport.ParseListenEnv(u, transport.Env{StateDir: filepath.Join(cfg.DataDir, TSNetDir), Bundle: reloader.LiveBundle(), Logger: log})
		if err != nil {
			return nil, "", err
		}
		if c, ok := tr.(closer); ok {
			closersMu.Lock()
			closers = append(closers, c)
			closersMu.Unlock()
		}
		if lt, ok := tr.(*longnet.Transport); ok {
			if pu, err := url.Parse(u); err == nil {
				closersMu.Lock()
				longnets[pu.Host] = lt
				closersMu.Unlock()
			}
		}
		ln, err := tr.Listen(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("listen %s: %w", u, err)
		}
		if a, ok := tr.(transport.Advertiser); ok {
			return ln, a.AdvertiseURL(ln), nil
		}
		return ln, tr.Name() + "://" + ln.Addr().String(), nil
	}
	closeAll := func() {
		for _, l := range append(listeners, sshListeners...) {
			l.Close()
		}
	}
	for _, u := range cfg.Listen {
		if hasTailscaleListen([]string{u}) {
			continue // started in the background (tailnetLegs)
		}
		ln, name, err := listen(u)
		if err != nil {
			closeAll()
			return err
		}
		listeners = append(listeners, ln)
		srv.Listeners = append(srv.Listeners, name)
	}
	if sshSrv != nil && perUser && len(cfg.SSH.Listen) > 0 {
		log.Warn("per-user isolation: [ssh] listen (direct listeners with authorized_keys) is ignored; use longarm ssh (mTLS identities)")
	} else if sshSrv != nil {
		for _, u := range cfg.SSH.Listen {
			ln, name, err := listen(u)
			if err != nil {
				closeAll()
				return fmt.Errorf("ssh %w", err)
			}
			sshListeners = append(sshListeners, ln)
			srv.Listeners = append(srv.Listeners, "ssh+"+name)
		}
	}
	g := srv.GRPC(reloader.TLSConfig())

	// The local control API listens before longarmd.endpoints is written, so that
	// file's existence means "ready" for both channels.
	var lln net.Listener
	var laddr string
	lch, lerr := localapi.ListenChannel("longarmd", cfg.DataDir, filepath.Join(cfg.DataDir, LocalAddrFile))
	if lerr != nil {
		log.Warn("local control API unavailable", "err", lerr)
	} else {
		lln, laddr = lch.Listener, lch.Addr
		defer lch.Release() // only while it is still this longarmd's
	}

	endpoints := filepath.Join(cfg.DataDir, EndpointsFile)
	writeEndpoints := func() error {
		return os.WriteFile(endpoints, []byte(strings.Join(srv.ListenerNames(), "\n")+"\n"), 0o600)
	}
	if err := writeEndpoints(); err != nil {
		closeAll()
		if lln != nil {
			lln.Close()
		}
		return err
	}
	defer os.Remove(endpoints)

	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); <-ctx.Done(); st.spaces.Wait() }()
	go func() { defer wg.Done(); sampler.Run(ctx) }()
	go func() { defer wg.Done(); reloader.Watch(ctx, TLSReloadInterval) }()
	go func() { defer wg.Done(); st.gcLoop(ctx, cfg) }()

	// Hub session, toolchain reconciler and the local control API.
	agent := newHubAgent(cfg.Hub.Address, &hubAgent{
		dataDir: cfg.DataDir, reloader: reloader, live: reloader.LiveBundle(), spaces: st.spaces, srv: srv, policy: policy,
		sampler: sampler, revoked: revoked, labels: cfg.Hub.Labels, log: log.With("component", "hub"),
		admin: adminWorker,
		audit: srv.Audit, remoteJobs: cfg.Hub.RemoteJobs, hideJobDetails: !cfg.HubJobDetails, trust: trustSrc, trustStore: trustStore,
		stop: cancel, logMaxBytes: cfg.MaxLogBytes, tel: wtel, peers: peers,
		restart:   func() { cancelCause(update.ErrRestart) },
		nameBound: hasLongnetListener(cfg.Listen),
		endpoints: func() []string {
			if len(cfg.Hub.Advertise) > 0 {
				return cfg.Hub.Advertise
			}
			return clientEndpoints(srv.ListenerNames())
		},
	})
	srv.Admission = func() string { return agent.admission(st.spaces.RunningJobs) }
	wg.Add(1)
	go func() { defer wg.Done(); agent.watchJobs(ctx) }()
	wg.Add(1)
	go func() {
		defer wg.Done()
		srv.Conns.Watch(ctx, revoked.Changed, revoked.Revoked, func(n int) {
			log.Info("closed connections of revoked certificates", "count", n)
		})
	}()
	hubOn := cfg.Hub.Address != "" && !cfg.Hub.Disabled
	legs := &tailnetLegs{ctx: ctx, log: log, dataDir: cfg.DataDir, live: reloader.LiveBundle(), srv: srv,
		serve: func(ln net.Listener, name string) {
			if err := g.Serve(ln); err != nil && ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				log.Debug("serve", "listener", name, "err", err)
			}
		},
		changed: func(endpoints bool) {
			if endpoints {
				writeEndpoints()
			}
			agent.rehello()
		}}
	legs.env = transport.Env{StateDir: filepath.Join(cfg.DataDir, TSNetDir), Bundle: reloader.LiveBundle(), Logger: log}
	if hubOn {
		legs.hubAddr = cfg.Hub.Address
		legs.env.TailnetKey = legs.hubKey
	}
	agent.tailnet = legs
	tsLegs.Store(legs)
	agent.links = links
	links.report = func(r *pb.PortLinkReport) {
		if agent.hideJobDetails {
			r = redactLinkReport(r)
		}
		agent.send(&pb.NodeReport{Msg: &pb.NodeReport_PortLinks{PortLinks: r}}, false)
	}
	wg.Add(1)
	go func() { defer wg.Done(); links.run(ctx) }()
	agent.channel = cfg.Update.Channel // "": the machine's (releaseChannel)
	// longarm worker update (the owner's; machineupdate.go)
	selfWhy := ""
	switch {
	case !hubOn:
		selfWhy = "this worker has no hub to update from"
	case adminWorker:
		selfWhy = "the admin worker updates with its MSI (the Longarm Update service is not installed here)"
	case cfg.Update.Disabled:
		selfWhy = "self-update is off in longarmd.toml ([update] disabled)"
	}
	mupd := newMachineUpdater(srv.Name, log, func() *updater { return agent.upd }, selfWhy)
	if cfg.Update.FollowBinary && exe != "" {
		// an instance: the primary worker updates the binary, this one
		// restarts with it (jobs keep running in their shims)
		wg.Add(1)
		go func() {
			defer wg.Done()
			followBinary(ctx, exe, time.Minute, func() {
				log.Info("the longarmd binary changed (the primary worker updated it): restarting")
				cancelCause(update.ErrRestart)
			})
		}()
	}
	if hubOn && !cfg.Update.Disabled {
		agent.upd = newUpdater(cfg, agent, exe, log, func() { cancelCause(update.ErrRestart) })
		if adminWorker {
			// the admin worker updates with the MSI only: it checks for
			// the notice, never applies
			agent.upd.canApply = errors.New("an admin worker updates with the MSI only")
		}
		// the notice says whether longarm worker update can install it
		agent.upd.remote = mupd.RemoteMethod
		agent.upd.startup(ctx, hubOn)
		wg.Add(1)
		go func() { defer wg.Done(); agent.upd.Run(ctx) }()
	}
	srv.MachineUpdate = mupd
	if hubOn {
		mupd.report = func(s *pb.UpdateStatus, lossy bool) {
			agent.send(&pb.NodeReport{Msg: &pb.NodeReport_Update{Update: s}}, lossy)
		}
		agent.svcUpdate = mupd.serviceUpdate
		mupd.pollService(ctx, new(time.Time)) // before the first hello: an update that just restarted us
		wg.Add(1)
		go func() { defer wg.Done(); mupd.watchService(ctx) }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); mupd.reportActivity(ctx, st.spaces) }()
	legs.start(cfg.Listen, hubFile.Tailnet)
	wg.Add(1)
	go func() { defer wg.Done(); <-ctx.Done(); legs.wait() }()
	if hubOn && autoRelayLeg(cfg) {
		agent.relay = &relayLeg{ctx: ctx, log: log, node: srv.Name, env: legs.env, srv: srv, serve: legs.serve,
			track: func(relay string, lt *longnet.Transport) {
				closersMu.Lock()
				defer closersMu.Unlock()
				if lt != nil {
					longnets[relay] = lt
				} else {
					delete(longnets, relay)
				}
			},
			changed: func() { writeEndpoints(); agent.rehello() }, cache: filepath.Join(cfg.DataDir, RelaySetFile)}
		if !legacyRelay() {
			agent.relay.loadCache(agent.addr) // the hub may be down: listen on the external relays now
		}
		wg.Add(1)
		go func() { defer wg.Done(); <-ctx.Done(); agent.relay.wait() }()
	}
	if hubOn {
		backend, err := toolchain.New(cfg.Toolchain.Backend, cfg.Toolchain.FakeState)
		if sys, ok := backend.(*toolchain.System); ok {
			sys.MachineWide = perUser
		}
		if err != nil {
			log.Warn("toolchain disabled", "err", err)
		} else {
			agent.tc = &toolchain.Reconciler{Backend: backend, Log: log.With("component", "toolchain"),
				// Neither version probes nor PATH changes may execute user
				// tools with an admin worker's elevated privileges.
				Disabled: cfg.Toolchain.Disabled || adminWorker,
				// every worker of this machine (instances) installs into the same places
				MachineLock: toolchainLock,
				Running:     st.spaces.RunningJobs, Drain: agent.setToolDrain, Interval: cfg.Toolchain.Interval.Duration,
				Report: func(r *pb.ToolchainReport) {
					wtel.event("toolchain.reconcile", map[string]string{"state": r.State, "error": r.Error, "profile": r.Profile})
					agent.send(&pb.NodeReport{Msg: &pb.NodeReport_Toolchain{Toolchain: r}}, false)
					agent.notify(&pb.LocalEvent{Kind: "toolchain", Message: r.State + " " + r.Error})
				}}
			wg.Add(1)
			go func() { defer wg.Done(); agent.tc.Run(ctx) }()
		}
	}
	if hubOn {
		wg.Add(1)
		go func() { defer wg.Done(); agent.Run(ctx) }()
	}
	lw := &localWorker{srv: srv, agent: agent, st: st}
	if lerr == nil {
		log.Info("local control API", "addr", laddr)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := localapi.Serve(ctx, lln, lw.grpcServer(), lw.gateway()); err != nil {
				log.Warn("local control API", "err", err)
			}
		}()
	}

	serveErr := make(chan error, len(listeners))
	for _, ln := range listeners {
		go func() { serveErr <- g.Serve(ln) }()
	}
	for _, ln := range sshListeners {
		go func() {
			if err := sshSrv.Serve(ln); err != nil {
				log.Warn("ssh listener", "err", err)
			}
		}()
	}
	for _, w := range cfg.Warnings {
		log.Warn(w)
	}
	if runtime.GOOS == "windows" && platform.RunningAsSystem() && !perUser {
		log.Warn("longarmd runs as LocalSystem: jobs run as SYSTEM with the system profile, not as a user (DESIGN §3.1); reinstall the service with a user account (MSI SERVICE_USER/SERVICE_PASSWORD, longarmd service install --user)")
	}
	log.Info("access policy", "policy", cfg.Access.String(), "remote_jobs", nonEmpty(cfg.Hub.RemoteJobs, "control"),
		"hub_job_details", cfg.HubJobDetails)
	if a := cfg.Access; a != nil && len(a.Owners)+len(a.Users) > 0 && !trustSrc.Load().Active() {
		// the names are what the hub's CA vouches for: any hub admin can
		// enroll a device under an owner's name (docs/security.md)
		log.Warn("[access] owners/users name users the hub vouches for: a hub admin can enroll a device under such a name; pin owners' keys with end-to-end trust to stop that")
	}
	log.Info("longarmd started", "name", srv.Name, "version", version.Version, "data", cfg.DataDir,
		"listen", srv.Listeners, "pid", os.Getpid(), "isolation", cfg.Isolation.Mode)
	wtel.event("process.start", map[string]string{"isolation": cfg.Isolation.Mode, "update_mode": cfg.UpdateMode,
		"trust": strconv.FormatBool(trustSrc.Load().Active()), "access": strconv.FormatBool(cfg.Access != nil),
		"ssh": strconv.FormatBool(sshSrv != nil), "listeners": strconv.Itoa(len(srv.Listeners))})
	if wtel != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			wtel.run(ctx, cfg.Hub.Address, reloader.LiveBundle(), log.With("component", "telemetry"), srv.StartedAt)
		}()
	}

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-serveErr:
		log.Error("serve", "err", runErr)
	}
	cancel()
	for _, l := range sshListeners {
		l.Close()
	}
	stopped := make(chan struct{})
	go func() { g.GracefulStop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second): // follow streams never end on their own
		g.Stop()
	}
	wg.Wait()
	if errors.Is(context.Cause(ctx), update.ErrRestart) {
		log.Info("longarmd stopped for a self-update; running jobs and sessions continue in their shims")
		return update.ErrRestart
	}
	log.Info("longarmd stopped; running jobs and sessions continue in their shims")
	return runErr
}

// TLSReloadInterval is how often the TLS bundle files are checked.
var TLSReloadInterval = 5 * time.Second

func lockDataDir(dataDir string) (func(), error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dataDir, LockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := platform.LockFile(lock); err != nil {
		lock.Close()
		return nil, fmt.Errorf("another longarmd is already running on %s (%v)", dataDir, err)
	}
	return func() { lock.Close() }, nil
}

// state is the persistent part of longarmd: the users' spaces (job and
// session supervisors, workspace stores) and the garbage collection over
// them.
type state struct {
	spaces *userspace.Spaces
	log    *slog.Logger
}

func openState(ctx context.Context, cfg Config, log *slog.Logger) (*state, error) {
	workspace.GitTrace = cfg.Workspace.GitTrace
	if cfg.Workspace.GitTrace {
		log.Warn("[workspace] git_trace = true: git traces of workspace fetches go into job logs (credential header lines dropped)")
	}
	shared := &workspace.Store{Root: cfg.DataDir, LFSLimits: workspace.LFSLimits{MaxObjectBytes: cfg.Workspace.LFSMaxObjectBytes,
		MaxTotalBytes: cfg.Workspace.LFSMaxTotalBytes, MaxObjects: cfg.Workspace.LFSMaxObjects}}
	sp, err := userspace.Open(ctx, userspace.Config{
		Mode: cfg.Isolation.Mode, DataDir: cfg.DataDir, UsersDir: cfg.Isolation.UsersDir,
		Prefix: cfg.Isolation.AccountPrefix, CgroupRoot: cfg.Isolation.CgroupRoot, Loopback: cfg.Isolation.Loopback, Log: log, Prepare: shared.PrepareJob,
	})
	if err != nil {
		return nil, err
	}
	return &state{spaces: sp, log: log}, nil
}

// collect runs a collection in every space.
func (s *state) collect(ctx context.Context, o gc.Options) gc.Result {
	var res gc.Result
	for _, sp := range s.spaces.All() {
		c := &gc.Collector{DataDir: sp.Root, Jobs: sp.Jobs, Sessions: sp.Sessions, WS: sp.WS, Log: s.log}
		r := c.Run(ctx, o)
		prefix := ""
		if sp.Owner != "" {
			prefix = "users/" + sp.Owner + "/"
		}
		for _, x := range r.Removed {
			res.Removed = append(res.Removed, prefix+x)
		}
		res.Freed += r.Freed
	}
	return res
}

func (c Config) gcOptions() gc.Options {
	return gc.Options{Keep: c.GC.Keep.Duration, MinFreePercent: *c.GC.MinFreePercent}
}

func (s *state) gcLoop(ctx context.Context, cfg Config) {
	if cfg.GC.Disabled {
		return
	}
	first := time.After(time.Minute)
	t := time.NewTicker(cfg.GC.Interval.Duration)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first:
		case <-t.C:
		}
		s.collect(ctx, cfg.gcOptions())
	}
}

// GC runs one collection with longarmd stopped (`longarmd gc`). It takes the data dir
// lock, so it refuses to run next to a live longarmd (use `longarm admin gc` then).
func GC(ctx context.Context, cfg Config, o gc.Options) (gc.Result, error) {
	unlock, err := lockDataDir(cfg.DataDir)
	if err != nil {
		return gc.Result{}, fmt.Errorf("%w; while longarmd runs use `longarm admin gc <worker>`", err)
	}
	defer unlock()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	st, err := openState(ctx, cfg, log)
	if err != nil {
		return gc.Result{}, err
	}
	return st.collect(ctx, o), nil
}

// bestEffort is a writer whose errors are ignored.
type bestEffort struct{ w io.Writer }

func (b bestEffort) Write(p []byte) (int, error) {
	b.w.Write(p)
	return len(p), nil
}
