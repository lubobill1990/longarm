package tray

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"longarm/internal/localapi"
	"longarm/internal/update"
	pb "longarm/proto/longarm/v1"
)

// Shell is what the controller drives: the tray icon and notifications.
type Shell interface {
	SetIcon(png []byte)
	SetTooltip(text string)
	Notify(title, body string)
}

// Controller follows longarm daemon's pool view (WatchPool, every 2 s) and this
// client's jobs (every 10 s) and keeps the tray icon, its tooltip and the
// notifications current. It starts the daemon (longarm daemon start) when the
// client role is installed and the daemon is not running.
type Controller struct {
	opts  Options
	shell Shell
	rules *Rules
	start func() error // longarm daemon start
	// version: the tray's (Options.Version); a daemon older than it is
	// replaced once (longarm daemon start replaces an older daemon)
	version string
	tried   map[int32]bool // daemon pids it tried to replace
	// Want (nil: always): whether the daemon should run now - not after a
	// sign-out or with the client role removed (Server.WantDaemon)
	Want func() bool
	// Dir (nil: Options.LongarmConfigDir): the config dir of the hub the
	// tray shows (docs/multi-hub.md), read again every second
	Dir func() string

	mu   sync.Mutex
	last *pb.PoolView
	err  error
}

// NewController returns a controller; Run drives it.
func NewController(opts Options, shell Shell, startDaemon func() error) *Controller {
	return &Controller{opts: opts, shell: shell, rules: NewRules(), start: startDaemon, version: opts.Version, tried: map[int32]bool{}}
}

// Last is the latest pool view (nil before the first) and the last error.
func (c *Controller) Last() (*pb.PoolView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last, c.err
}

// dir is the config dir of the hub shown (Dir, else Options).
func (c *Controller) dir() string {
	if c.Dir != nil {
		return c.Dir()
	}
	return c.opts.LongarmConfigDir
}

// Run follows the daemon until ctx is done: the daemon of the hub shown,
// and another's from the moment the tray shows another hub.
func (c *Controller) Run(ctx context.Context) {
	c.shell.SetIcon(IconPNG(nil))
	c.shell.SetTooltip("Longarm: starting")
	var lastStart time.Time
	prev := c.dir()
	for ctx.Err() == nil {
		dir := c.dir()
		if dir != prev {
			// another hub: what its workers and jobs did before is no news,
			// and its daemon is started at once
			prev, lastStart = dir, time.Time{}
			c.mu.Lock()
			c.rules, c.last, c.err = NewRules(), nil, nil
			c.mu.Unlock()
		}
		addrFile := filepath.Join(dir, "daemon.addr")
		hctx, cancel := context.WithCancel(ctx)
		go func() { // another hub shown: follow its daemon
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				select {
				case <-hctx.Done():
					return
				case <-t.C:
					if c.dir() != dir {
						cancel()
						return
					}
				}
			}
		}()
		go c.jobsLoop(hctx, addrFile)
		err := c.watch(hctx, addrFile)
		switched := hctx.Err() != nil && ctx.Err() == nil
		cancel()
		if ctx.Err() != nil {
			return
		}
		if switched {
			continue
		}
		c.mu.Lock()
		c.err, c.last = err, nil // the pool it showed is gone with the daemon
		c.mu.Unlock()
		want := c.Want == nil || c.Want()
		if want {
			c.shell.SetTooltip("Longarm: longarm daemon unreachable")
		} else {
			c.shell.SetIcon(IconPNG(nil))
			c.shell.SetTooltip("Longarm")
		}
		if want && c.start != nil && time.Since(lastStart) > 30*time.Second {
			lastStart = time.Now()
			if err := c.start(); err != nil {
				c.opts.Log.Warn("longarm daemon start", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (c *Controller) watch(ctx context.Context, addrFile string) error {
	cc, err := localapi.DialFile(addrFile, "longarm daemon")
	if err != nil {
		return err
	}
	if c.replaceOlder(ctx, pb.NewLocalClientClient(cc)) {
		cc.Close()
		if cc, err = localapi.DialFile(addrFile, "longarm daemon"); err != nil {
			return err
		}
	}
	defer cc.Close()
	st, err := pb.NewLocalClientClient(cc).WatchPool(ctx, &pb.PoolRequest{})
	if err != nil {
		return err
	}
	for {
		v, err := st.Recv()
		if err != nil {
			return err
		}
		c.Apply(v, time.Now())
	}
}

// Apply updates the icon, tooltip and notifications from a pool view.
func (c *Controller) Apply(v *pb.PoolView, now time.Time) {
	c.mu.Lock()
	c.last, c.err = v, nil
	notes := c.rules.Pool(v, now)
	c.mu.Unlock()
	c.shell.SetIcon(IconPNG(IconWorkers(v)))
	c.shell.SetTooltip(Tooltip(v))
	if LoadPrefs(c.opts.LongarmConfigDir).MuteWorkers { // Settings: the state is still followed
		return
	}
	for _, n := range notes {
		c.shell.Notify(n.Title, n.Body)
	}
}

// jobsLoop follows this client's jobs for the "agent session ended"
// notifications: the daemon's job events (it has them from the hub
// anyway), never a polled list - one list of the active jobs when the
// stream starts, as the base the events are compared with.
func (c *Controller) jobsLoop(ctx context.Context, addrFile string) {
	for ctx.Err() == nil {
		c.followJobs(ctx, addrFile)
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second): // the daemon restarts, or isn't there yet
		}
	}
}

// jobsBase bounds the list of active jobs a stream starts from.
const jobsBase = 200

func (c *Controller) followJobs(ctx context.Context, addrFile string) {
	cc, err := localapi.DialFile(addrFile, "longarm daemon")
	if err != nil {
		return
	}
	defer cc.Close()
	lc := pb.NewLocalClientClient(cc)
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	st, err := lc.Events(sctx, &pb.EventsRequest{Kinds: []string{"job"}, Mine: true})
	if err != nil {
		return
	}
	// subscribed first: nothing ends unseen between the list and the stream
	lctx, lcancel := context.WithTimeout(ctx, 20*time.Second)
	r, err := lc.ListJobs(lctx, &pb.ClientJobsRequest{Mine: true, Active: true, Summary: true, Limit: jobsBase})
	lcancel()
	if err == nil {
		c.jobNotes(r.Jobs)
	}
	for {
		ev, err := st.Recv()
		if err != nil {
			return
		}
		if ev.Job != nil {
			c.jobNotes([]*pb.FleetJob{ev.Job})
		}
	}
}

func (c *Controller) jobNotes(jobs []*pb.FleetJob) {
	c.mu.Lock()
	notes := c.rules.Jobs(jobs)
	c.mu.Unlock()
	if LoadPrefs(c.opts.LongarmConfigDir).MuteJobs {
		return
	}
	for _, n := range notes {
		c.shell.Notify(n.Title, n.Body)
	}
}

// replaceOlder runs longarm daemon start when the running daemon is older
// than the tray - an upgrade restarted the tray, not the daemon it left
// running, or another app's bundled older longarm started it - once per
// daemon process: it replaces an older daemon with this install's (never
// a newer one). Reports whether it ran.
func (c *Controller) replaceOlder(ctx context.Context, lc pb.LocalClientClient) bool {
	if c.start == nil {
		return false
	}
	sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	st, err := lc.Status(sctx, &pb.LocalStatusRequest{})
	cancel()
	if err != nil || !update.NewerRelease(c.version, st.GetVersion()) || c.tried[st.GetPid()] {
		return false
	}
	c.tried[st.GetPid()] = true
	c.opts.Log.Info("longarm daemon is older than the tray: replacing it", "daemon", st.GetVersion(), "pid", st.GetPid(), "tray", c.version)
	if err := c.start(); err != nil {
		c.opts.Log.Warn("longarm daemon start", "err", err)
	}
	return true
}
