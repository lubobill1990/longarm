//go:build darwin

package desktopsvc

// macOS: no service. launchd starts the agent - `longarmd desktop-agent`,
// as the signed-in user - in every login session (AgentPlist, a
// LaunchAgent for the Aqua session type), because only a process in the
// user's session sees the screen; longarmd, a LaunchDaemon that keeps
// jobs running without anybody signed in, cannot. The agent serves
// RemoteDesktop on a unix socket in the user's ~/.longarm (AgentSocket):
// the directory is the user's own and private, and both ends check the
// other's uid - the agent serves its own user (and root), longarmd uses
// only an agent of the console user that runs as longarmd's own user, so
// a worker never shows another account's session. Screen Recording and
// Accessibility are granted to longarmd in System Settings (the agent asks
// on start: screen.RequestAccess).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"longarm/internal/rdesk"
	"longarm/internal/screen"
	pb "longarm/proto/longarm/v1"
)

// AgentSocket is the agent's socket for the user whose home is home.
func AgentSocket(home string) string { return filepath.Join(home, ".longarm", "desktop-agent.sock") }

// RunService: launchd is the service on macOS.
func RunService(context.Context, string, *slog.Logger) error { return ErrUnsupported }

// RunAgent serves RemoteDesktop on AgentSocket until ctx ends (the
// signed-in user, started by launchd).
func RunAgent(ctx context.Context, log *slog.Logger) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	sock := AgentSocket(home)
	if err := privateDir(filepath.Dir(sock)); err != nil {
		return err
	}
	// Ask once (the prompts, longarmd listed in System Settings); later
	// starts only look.
	asked := filepath.Join(filepath.Dir(sock), "desktop-agent.asked")
	var scr, in bool
	if _, err := os.Stat(asked); err != nil {
		scr, in = screen.RequestAccess()
		os.WriteFile(asked, nil, 0o600)
	} else {
		scr, in = screen.AccessGranted()
	}
	log.Info("desktop agent: macOS permissions", "screen_recording", scr, "accessibility", in)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !scr || !in {
		go restartWhenGranted(ctx, cancel, scr, in, log)
	}
	// A socket left by an earlier agent of this user (one agent per
	// session: launchd starts the next only once this one is gone).
	if err := os.Remove(sock); err != nil && !os.IsNotExist(err) {
		return err
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return fmt.Errorf("%s: %w", sock, err)
	}
	defer os.Remove(sock)
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return err
	}
	me := uint32(os.Getuid())
	// a virtual display for the viewer (CGVirtualDisplay: this process keeps it)
	rdesk.VirtualDisplays = true
	g := grpc.NewServer()
	pb.RegisterRemoteDesktopServer(g, &agentServer{log: log})
	go func() { <-ctx.Done(); g.Stop() }()
	log.Info("desktop agent listening", "socket", sock)
	return g.Serve(&peerListener{Listener: ln, allow: func(uid uint32) bool { return uid == me || uid == 0 }, log: log})
}

// restartWhenGranted ends the agent (cancel; launchd starts it again) once
// a new process would have a permission this one lacks (scr: Screen
// Recording, in: Accessibility): macOS decides both once per process, so
// this one never sees a grant made after it started (seen on macOS 27).
func restartWhenGranted(ctx context.Context, cancel context.CancelFunc, scr, in bool, log *slog.Logger) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		out, err := exec.CommandContext(ctx, exe, "desktop-agent", "--check-access").Output()
		if err != nil {
			continue
		}
		s := string(out)
		if (!scr && strings.Contains(s, "screen=true")) || (!in && strings.Contains(s, "input=true")) {
			log.Info("desktop agent: a macOS permission was granted; restarting to use it", "now", strings.TrimSpace(s))
			cancel()
			return
		}
	}
}

// privateDir makes dir (0700) or checks that it is this user's and that
// nobody else may write it.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || st.Uid != uint32(os.Getuid()) {
		return fmt.Errorf("%s is not a directory of this user's", dir)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is writable by others", dir)
	}
	return nil
}

// peerUID is the uid of the process at the other end of a unix socket.
func peerUID(c net.Conn) (uint32, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("not a unix socket")
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Xucred
	var cerr error
	if err := rc.Control(func(fd uintptr) {
		cred, cerr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if cerr != nil {
		return 0, cerr
	}
	return cred.Uid, nil
}

// peerListener accepts only the processes whose uid allow takes.
type peerListener struct {
	net.Listener
	allow func(uint32) bool
	log   *slog.Logger
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		uid, err := peerUID(c)
		if err == nil && l.allow(uid) {
			return c, nil
		}
		l.log.Warn("desktop agent: refused a connection", "uid", uid, "err", err)
		c.Close()
	}
}

// consoleUID is the user signed in at the screen (root: the login window).
var consoleUID = func() (uint32, error) {
	fi, err := os.Stat("/dev/console")
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("/dev/console: no owner")
	}
	return st.Uid, nil
}

var agent struct {
	mu       sync.Mutex
	conn     *grpc.ClientConn
	uid      uint32 // the console user conn's agent belongs to
	lastMiss time.Time
}

// consoleAgentUID is the console user whose agent longarmd may use: the
// user signed in at the screen, when that is longarmd's own user (or
// longarmd is root).
func consoleAgentUID() (uint32, error) {
	uid, err := consoleUID()
	if err != nil {
		return 0, err
	}
	if uid == 0 {
		return 0, errors.New("nobody is signed in at the screen")
	}
	if me := uint32(os.Getuid()); me != 0 && me != uid {
		return 0, fmt.Errorf("the screen belongs to another account (uid %d)", uid)
	}
	return uid, nil
}

// dialAgent connects to user uid's agent and checks that the socket and
// the process serving it are that user's - and that uid is still at the
// screen (a connection made for one console user never reaches the next).
func dialAgent(ctx context.Context, uid uint32) (net.Conn, error) {
	if now, err := consoleAgentUID(); err != nil || now != uid {
		return nil, fmt.Errorf("the console user changed (%v)", err)
	}
	u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		return nil, err
	}
	sock := AgentSocket(u.HomeDir)
	fi, err := os.Lstat(sock)
	if err != nil {
		return nil, err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || fi.Mode()&os.ModeSocket == 0 || st.Uid != uid {
		return nil, fmt.Errorf("%s is not the console user's socket", sock)
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return nil, err
	}
	if peer, err := peerUID(c); err != nil || peer != uid {
		c.Close()
		return nil, fmt.Errorf("%s: served by uid %d, not the console user's (%v)", sock, peer, err)
	}
	return c, nil
}

// Agent reaches the console user's agent for longarmd (server.DesktopAgent);
// ok is false when none answers that longarmd may use.
func Agent(ctx context.Context) (pb.RemoteDesktopClient, bool) {
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if time.Since(agent.lastMiss) < 3*time.Second {
		return nil, false
	}
	uid, err := consoleAgentUID()
	if err != nil {
		agent.lastMiss = time.Now()
		return nil, false
	}
	pctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	c, err := dialAgent(pctx, uid)
	cancel()
	if err != nil {
		agent.lastMiss = time.Now()
		return nil, false
	}
	c.Close()
	if agent.conn != nil && agent.uid != uid {
		// Another user at the screen (fast user switching, longarmd as
		// root): the old connection reaches the previous user's agent.
		agent.conn.Close()
		agent.conn = nil
	}
	if agent.conn == nil {
		agent.uid = uid
		agent.conn, err = grpc.NewClient("passthrough:///longarm-desktop-agent",
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return dialAgent(ctx, uid) }),
			grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(64<<20)))
		if err != nil {
			agent.lastMiss = time.Now()
			return nil, false
		}
	}
	return pb.NewRemoteDesktopClient(agent.conn), true
}

// agentPlistXML is the LaunchAgent for longarmd at exe: every Aqua (login)
// session, kept running.
func agentPlistXML(exe string) string {
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>` + AgentLabel + `</string>
<key>ProgramArguments</key><array>
  <string>` + esc(exe) + `</string>
  <string>desktop-agent</string>
</array>
<key>LimitLoadToSessionType</key><string>Aqua</string>
<key>ProcessType</key><string>Interactive</string>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
</dict></plist>
`
}

func launchctl(args ...string) error {
	out, err := exec.Command("launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Install writes the LaunchAgent for longarmd at exe and (re)starts the
// agent in the current login session; later sessions start it themselves.
// Root. clients: Windows only.
func Install(exe string, _ []string) error {
	if err := os.WriteFile(AgentPlist, []byte(agentPlistXML(exe)), 0o644); err != nil {
		return err
	}
	var first error
	for _, uid := range agentSessions() {
		if err := restartAgent("gui/" + strconv.FormatUint(uint64(uid), 10)); err != nil && first == nil {
			first = err
		}
	}
	return first // nobody signed in: the next login starts it
}

// restartAgent boots the agent out of domain (gui/<uid>) and in again.
// bootout returns before the job is gone, and a bootstrap while launchd
// still removes it went with it (an upgrade left no agent running): wait
// until the job is gone, then bootstrap until launchd has it. A job that
// does not go within 10 s keeps running (the old agent, not none).
func restartAgent(domain string) error {
	service := domain + "/" + AgentLabel
	loaded := func() bool { return exec.Command("launchctl", "print", service).Run() == nil }
	if loaded() {
		berr := launchctl("bootout", service)
		for i := 0; i < 50 && loaded(); i++ {
			time.Sleep(200 * time.Millisecond)
		}
		if loaded() {
			return fmt.Errorf("%s did not stop for the new one (%v): it keeps running; try again", service, berr)
		}
	}
	var err error
	for i := 0; i < 5; i++ {
		if err = launchctl("bootstrap", domain, AgentPlist); err == nil {
			time.Sleep(500 * time.Millisecond)
			if loaded() {
				return nil
			}
			err = fmt.Errorf("%s: not loaded after bootstrap", service)
		}
		time.Sleep(time.Second)
	}
	return err
}

// Uninstall stops the agent in every session and removes the LaunchAgent.
// Root.
func Uninstall() error {
	for _, uid := range agentSessions() {
		_ = launchctl("bootout", "gui/"+strconv.FormatUint(uint64(uid), 10)+"/"+AgentLabel)
	}
	if err := os.Remove(AgentPlist); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// agentSessions are the users whose login session should run the agent
// now: the console user and every user an agent already runs for (fast
// user switching keeps sessions in the background).
func agentSessions() []uint32 {
	var out []uint32
	if uid, err := consoleUID(); err == nil && uid != 0 {
		out = append(out, uid)
	}
	ps, _ := exec.Command("ps", "-axo", "uid=,args=").Output()
	for _, line := range strings.Split(string(ps), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || f[2] != "desktop-agent" || filepath.Base(f[1]) != "longarmd" {
			continue
		}
		if uid, err := strconv.ParseUint(f[0], 10, 32); err == nil && uid != 0 && !slices.Contains(out, uint32(uid)) {
			out = append(out, uint32(uid))
		}
	}
	return out
}

// Installed reports whether the LaunchAgent is there.
func Installed() bool {
	_, err := os.Stat(AgentPlist)
	return err == nil
}

func Clients() []string     { return nil }
func RunningAsSystem() bool { return false }

// LogFile opens ~/.longarm/desktop-<name> for appending (the agent's log).
func LogFile(name string) (*os.File, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, ".longarm")
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, "desktop-"+name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

func AccountSID(string) (string, error) { return "", ErrUnsupported }
func CurrentUserSID() string            { return "" }
