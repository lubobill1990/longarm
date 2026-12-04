package tray

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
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
	// Others (nil: none): the other hubs signed in to, whose daemons
	// RunOthers follows; StartIn starts the daemon of a config dir
	Others  func() []HubDaemon
	StartIn func(dir string) error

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
		go c.jobsLoop(hctx, addrFile, c.jobNotes) // the shown hub's job events
		err := c.watchPool(hctx, addrFile, c.replaceOlder, func(v *pb.PoolView) { c.Apply(v, time.Now()) })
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

// watchPool streams a daemon's pool views into f until the stream ends;
// replace (nil: never) replaces a daemon older than the tray first.
func (c *Controller) watchPool(ctx context.Context, addrFile string, replace func(context.Context, pb.LocalClientClient) bool, f func(*pb.PoolView)) error {
	cc, err := localapi.DialFile(addrFile, "longarm daemon")
	if err != nil {
		return err
	}
	if replace != nil && replace(ctx, pb.NewLocalClientClient(cc)) {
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
		f(v)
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
	// Settings' mute: the state is still followed
	c.notify("", notes, LoadPrefs(c.opts.LongarmConfigDir).MuteWorkers)
}

// notify shows notes unless muted; hub names a hub other than the one
// shown in their titles.
func (c *Controller) notify(hub string, notes []Notification, muted bool) {
	if muted {
		return
	}
	for _, n := range notes {
		if hub != "" {
			n.Title = hub + ": " + n.Title
		}
		c.shell.Notify(n.Title, n.Body)
	}
}

// jobsLoop follows a daemon's jobs for the "agent session ended"
// notifications (notes: what to do with them): its job events (it has
// them from the hub anyway), never a polled list - one list of the active
// jobs when the stream starts, as the base the events are compared with.
func (c *Controller) jobsLoop(ctx context.Context, addrFile string, notes func([]*pb.FleetJob)) {
	for ctx.Err() == nil {
		c.followJobs(ctx, addrFile, notes)
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second): // the daemon restarts, or isn't there yet
		}
	}
}

// jobsBase bounds the list of active jobs a stream starts from.
const jobsBase = 200

func (c *Controller) followJobs(ctx context.Context, addrFile string, notes func([]*pb.FleetJob)) {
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
		notes(r.Jobs)
	}
	for {
		ev, err := st.Recv()
		if err != nil {
			return
		}
		if ev.Job != nil {
			notes([]*pb.FleetJob{ev.Job})
		}
	}
}

// jobNotes: the shown hub's job notifications.
func (c *Controller) jobNotes(jobs []*pb.FleetJob) {
	c.mu.Lock()
	notes := c.rules.Jobs(jobs)
	c.mu.Unlock()
	c.notify("", notes, LoadPrefs(c.opts.LongarmConfigDir).MuteJobs)
}

// ---------------------------------------------------------------- other hubs

// startIn starts the longarm daemon of the config dir dir (StartIn, else
// `longarm --config-dir dir daemon start`; a no-op when it runs).
func (c *Controller) startIn(dir string) error {
	if c.StartIn != nil {
		return c.StartIn(dir)
	}
	if c.opts.LongarmExe == "" {
		return nil
	}
	cmd := hiddenCommand(context.Background(), c.opts.LongarmExe, "--config-dir", dir, "daemon", "start")
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(b)))
	}
	return nil
}

// othersEvery: how often RunOthers reads Others (tests shorten it).
var othersEvery = 5 * time.Second

// HubDaemon is a signed-in hub other than the one shown (Others).
type HubDaemon struct{ Name, Dir string }

// RunOthers follows the daemons of the hubs signed in to but not shown
// (Others, read every 5 s) until ctx is done: their notifications, named
// by the hub, and their daemons kept running (StartIn). The icon and
// tooltip are the shown hub's (Run).
func (c *Controller) RunOthers(ctx context.Context) {
	if c.Others == nil {
		return
	}
	following := map[HubDaemon]context.CancelFunc{}
	t := time.NewTicker(othersEvery)
	defer t.Stop()
	for {
		now := map[HubDaemon]bool{}
		for _, h := range c.Others() {
			now[h] = true
			if following[h] == nil {
				hctx, cancel := context.WithCancel(ctx)
				following[h] = cancel
				go c.follow(hctx, h)
			}
		}
		for h, cancel := range following {
			if !now[h] { // shown now, signed out or removed
				cancel()
				delete(following, h)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// follow is RunOthers for one hub: its own rules (what its workers and
// jobs did), its daemon started when it is not running.
func (c *Controller) follow(ctx context.Context, h HubDaemon) {
	var mu sync.Mutex
	rules := NewRules()
	addrFile := filepath.Join(h.Dir, "daemon.addr")
	var lastStart time.Time
	for ctx.Err() == nil {
		jctx, cancel := context.WithCancel(ctx)
		go c.jobsLoop(jctx, addrFile, func(jobs []*pb.FleetJob) {
			mu.Lock()
			notes := rules.Jobs(jobs)
			mu.Unlock()
			c.notify(h.Name, notes, LoadPrefs(c.opts.LongarmConfigDir).MuteJobs)
		})
		c.watchPool(jctx, addrFile, nil, func(v *pb.PoolView) {
			mu.Lock()
			notes := rules.Pool(v, time.Now())
			mu.Unlock()
			c.notify(h.Name, notes, LoadPrefs(c.opts.LongarmConfigDir).MuteWorkers)
		})
		cancel()
		if ctx.Err() != nil {
			return
		}
		if time.Since(lastStart) > 30*time.Second {
			lastStart = time.Now()
			if err := c.startIn(h.Dir); err != nil {
				c.opts.Log.Warn("longarm daemon start", "hub", h.Name, "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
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
