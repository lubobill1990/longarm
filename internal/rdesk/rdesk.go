// Package rdesk serves one viewer of Longarm's remote desktop
// (docs/remote-desktop.md): it captures a display (internal/screen),
// encodes it as H.264 or JPEG tiles, sends frames as fast as the viewer
// acknowledges them, and injects the viewer's input. longarmd's
// RemoteDesktop service runs it in-process; the Longarm Desktop agent runs
// it as SYSTEM in the console session. It knows nothing about who may
// connect: the caller decides that.
package rdesk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"longarm/internal/rdesk/quality"
	"longarm/internal/screen"
	"longarm/internal/vdisplay"
	pb "longarm/proto/longarm/v1"
)

// Stream is the worker's side of RemoteDesktop.Stream.
type Stream = interface {
	Context() context.Context
	Send(*pb.DesktopServerMessage) error
	Recv() (*pb.DesktopClientMessage, error)
}

// Codecs this worker can encode, best first.
func Codecs() []string { return []string{"h264", "jpeg"} }

const (
	window       = 3 // frames in flight before capture waits for an ack
	defaultFPS   = 30
	maxFPS       = 60
	jpegQuality  = 70
	refreshAfter = 150 * time.Millisecond // still that long: encode again, sharper
	refreshes    = 2
)

// SwitchSessions: this process may move Windows sessions to the console
// (the Longarm Desktop service's agent, SYSTEM on the console): the
// viewer's session menu, and on connect the one disconnected session when
// nobody is signed in at the console (screen.ReattachCandidate).
var SwitchSessions bool

// Serve runs a viewer's session after its start message, until the
// stream ends.
func Serve(st Stream, start *pb.DesktopStart, log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	ctx, cancel := context.WithCancel(st.Context())
	defer cancel()
	s := &session{st: st, start: start, log: log, ackCh: make(chan struct{}, 1), kfCh: make(chan struct{}, 1)}
	// Nobody signed in at the console and one session of the machine's
	// waiting disconnected (its Remote Desktop window was closed): show
	// that one instead of the sign-in screen.
	if SwitchSessions && !start.GetViewOnly() {
		if ss, err := screen.Sessions(); err == nil {
			if c, ok := screen.ReattachCandidate(ss); ok {
				if s.switchSession(c.ID, c.User) {
					return nil
				}
			}
		}
	}
	s.fps = int(start.GetMaxFps())
	if s.fps <= 0 {
		s.fps = defaultFPS
	}
	s.fps = min(s.fps, maxFPS)
	s.setQuality(start.GetQuality())
	s.display.Store(start.GetDisplay())
	s.switchCh = make(chan struct{}, 1)
	// A virtual display already on (the last viewer's, its agent gone before
	// it could turn it off, or the one this viewer takes over) is this
	// viewer's now - if it may control it (not watching only): reported
	// on, so it can be turned off, and off when this viewer goes.
	controls := VirtualDisplays && vdisplay.Supported() && !start.GetViewOnly()
	headless := controls && vdisplay.Headless()
	// The monitors off (screen_off): a Windows machine's own monitors, with
	// the virtual display to show instead (macOS and Linux:
	// todo/remote-desktop.md).
	s.canDark = controls && runtime.GOOS == "windows" && !headless
	if controls {
		s.adoptVirtualDisplay()
	}
	defer s.leave()
	// A machine without a screen of its own (no monitor: a VM's or a Cloud
	// PC's console adapter only, a Mac mini with nothing plugged in; Linux
	// with no desktop running) gets one of the viewer's size, which goes
	// when the viewer does (as one turned on from the viewer). Before the
	// input and the clipboard: they need it there.
	if headless && !start.GetNoVirtualDisplay() {
		if !s.virtualOn() {
			s.log.Info("remote desktop: no screen here: a virtual display of the viewer's", "width", start.GetScreenWidth(), "height", start.GetScreenHeight())
			s.virtualDisplay(&pb.DesktopVirtualDisplay{On: true, Width: start.GetScreenWidth(), Height: start.GetScreenHeight()})
		}
		// the only display while this viewer is here: the console's windows
		// and taskbar move to it (put back when it goes: vdisplay.Disable;
		// a new desktop agent puts them back too - one taken over from the
		// last viewer's agent is made the only one again)
		if name := vdisplay.Attached(); name != "" && s.virtualOn() {
			if err := vdisplay.Sole(true); err != nil {
				s.log.Info("remote desktop: the virtual display alone", "err", err)
			} else {
				s.showDisplay(name)
			}
		}
	}
	if !start.GetViewOnly() {
		in, err := screen.NewInjector()
		if err != nil {
			return fmt.Errorf("input: %w", err)
		}
		defer in.Close()
		s.in = in
	}
	// The clipboard both ways (where this OS has one): what is copied here
	// goes to the viewer.
	if cb, err := screen.OpenClipboard(); err == nil {
		defer cb.Close()
		s.clip = cb
		go func() {
			for text := range cb.Changes() {
				if ctx.Err() != nil {
					return
				}
				s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_Clipboard{Clipboard: text}})
			}
		}()
	}
	// Speakers to capture (a machine without any - a Cloud PC nobody is
	// connected to over RDP, say - offers no sound).
	if c, err := screen.OpenAudioCapture(); err == nil {
		c.Close()
		s.canSound = true
	}
	s.canMic = screen.MicFeedAvailable()
	if o := start.GetOptions(); o != nil {
		s.setOptions(o)
	} else if controls {
		s.setOptions(&pb.DesktopOptions{}) // virtual_display as it is, on or off
	}
	go func() { s.recv(ctx); cancel() }()
	err := s.capture(ctx)
	if ctx.Err() != nil {
		return nil // the viewer went (or another took over): that is how sessions end
	}
	return err
}

type session struct {
	st    Stream
	start *pb.DesktopStart
	log   *slog.Logger
	in    screen.Injector
	fps   int

	sent, acked atomic.Uint64
	ackCh       chan struct{}
	kfCh        chan struct{}

	mu      sync.Mutex
	origin  [2]int // the display's desktop coordinates (input is relative to it)
	source  [2]int // the display's size (even) ...
	picture [2]int // ... and the picture's (smaller at a lower quality): input and the cursor are in its pixels

	qMu     sync.Mutex
	preset  string           // DesktopQuality.preset asked for ("" = the default)
	adapter *quality.Adapter // preset "auto"
	level   quality.Level    // the level in force (preset "" : zero)
	maxH    int              // the viewer's limits over it (DesktopQuality.max_height, max_kbps; 0: none)
	maxKbps int

	sendMu sync.Mutex       // frames and clipboard text come from two goroutines
	clip   screen.Clipboard // nil: no clipboard here

	display  atomic.Int32  // the display being shown
	switchCh chan struct{} // switch_display: the capture loop opens it

	optMu       sync.Mutex
	curtain     screen.Curtain // privacy mode on
	lockOnLeave bool
	sound       screen.AudioCapture // sound on: this machine's sound to the viewer
	canSound    bool                // there are speakers to capture
	mic         bool                // microphone on: the viewer's goes to micFeed
	micFeed     screen.AudioPlayer  // opened with the first packet's format
	micFormat   screen.AudioFormat
	canMic      bool // the Longarm audio driver is here (screen.MicFeedAvailable)
	vdisp       bool // a virtual display is on for this viewer
	left        bool // leave ran (optMu): a virtual display coming up after it goes off
	canDark     bool // screen_off: Windows, the virtual display, monitors of its own
	dark        bool // screen_off on: the virtual display alone, the monitors without a picture
	darkMade    bool // ... on a virtual display made for it (off with it)
}

// micPacket plays a packet of the viewer's microphone into the Longarm
// audio driver (programs here record it from "Longarm Microphone").
func (s *session) micPacket(a *pb.DesktopAudio) {
	if a.Codec != screen.AudioCodec {
		return
	}
	f := screen.AudioFormat{Rate: int(a.Rate), Channels: int(a.Channels)}
	pcm, err := screen.DecodeADPCM(a.Data, f.Channels)
	if err != nil {
		return
	}
	s.optMu.Lock()
	defer s.optMu.Unlock()
	if !s.mic {
		return
	}
	if s.micFeed == nil || f != s.micFormat {
		if s.micFeed != nil {
			s.micFeed.Close()
			s.micFeed = nil
		}
		p, err := screen.OpenMicFeed(f)
		if err != nil {
			s.log.Info("remote desktop: microphone", "err", err)
			s.mic = false // say so below, once
			go s.setOptions(&pb.DesktopOptions{})
			return
		}
		s.micFeed, s.micFormat = p, f
	}
	s.micFeed.Write(pcm)
}

// startSound sends what this machine's speakers play until the capture is
// closed (sound off, the viewer gone). Under optMu.
func (s *session) startSound() error {
	c, err := screen.OpenAudioCapture()
	if err != nil {
		return err
	}
	s.sound = c
	go func() {
		f := c.Format()
		enc := screen.NewADPCMEncoder(f.Channels)
		var seq uint64
		for {
			pcm, err := c.Read()
			if err != nil {
				return // closed
			}
			seq++
			if err := s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_Sound{Sound: &pb.DesktopAudio{
				Codec: screen.AudioCodec, Rate: int32(f.Rate), Channels: int32(f.Channels), Data: enc.Encode(pcm), Seq: seq}}}); err != nil {
				return
			}
		}
	}()
	return nil
}

// setOptions applies what the viewer switched (unset fields stay) and tells
// it what is in force.
func (s *session) setOptions(o *pb.DesktopOptions) {
	if o.ScreenOff != nil && s.canDark {
		// seconds (a virtual display to make): reported when done
		on := *o.ScreenOff
		go func() {
			s.screenOff(on)
			s.setOptions(&pb.DesktopOptions{})
		}()
	}
	s.optMu.Lock()
	if o.Privacy != nil && !s.start.GetViewOnly() {
		switch {
		case *o.Privacy && s.curtain == nil:
			c, err := screen.NewCurtain("This computer is being used remotely (Longarm)")
			if err != nil {
				s.log.Info("remote desktop: privacy mode", "err", err)
			} else {
				s.curtain = c
			}
		case !*o.Privacy && s.curtain != nil:
			s.curtain.Close()
			s.curtain = nil
		}
	}
	if o.LockOnLeave != nil {
		s.lockOnLeave = *o.LockOnLeave
	}
	if o.Sound != nil {
		switch {
		case *o.Sound && s.sound == nil && s.canSound:
			if err := s.startSound(); err != nil {
				s.log.Info("remote desktop: sound", "err", err)
			}
		case !*o.Sound && s.sound != nil:
			s.sound.Close()
			s.sound = nil
		}
	}
	if o.Microphone != nil && !s.start.GetViewOnly() {
		s.mic = *o.Microphone && s.canMic
		if !s.mic && s.micFeed != nil {
			s.micFeed.Close()
			s.micFeed = nil
		}
	}
	privacy, lock, sound, mic, vd, dark := s.curtain != nil, s.lockOnLeave, s.sound != nil, s.mic, s.vdisp, s.dark
	s.optMu.Unlock()
	s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_State{State: &pb.DesktopState{
		Options: &pb.DesktopOptions{Privacy: &privacy, LockOnLeave: &lock, Sound: &sound, Microphone: &mic, VirtualDisplay: &vd, ScreenOff: &dark}}}})
}

// screenOff turns this machine's monitors off (on: the virtual display -
// made at the viewer's size when none is on - the only display, so the
// monitors get no picture and go to standby, and show it) or back on as
// they were (the virtual display made for it goes).
func (s *session) screenOff(on bool) {
	vdOwner.mu.Lock()
	defer vdOwner.mu.Unlock()
	s.optMu.Lock()
	dark, made, vd, left := s.dark, s.darkMade, s.vdisp, s.left
	s.optMu.Unlock()
	if on == dark || left {
		return
	}
	note := func(err error) {
		s.log.Info("remote desktop: screen off", "on", on, "err", err)
		s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_State{State: &pb.DesktopState{
			Note: fmt.Sprintf("the screen there: %v", err)}}})
	}
	if !on {
		if err := vdisplay.Sole(false); err != nil {
			note(err)
		}
		s.optMu.Lock()
		s.dark, s.darkMade = false, false
		s.optMu.Unlock()
		if made {
			s.disableOwnedLocked()
			s.optMu.Lock()
			s.vdisp = false
			s.optMu.Unlock()
			s.display.Store(0)
			signal(s.switchCh)
		} else if name := vdisplay.Attached(); name != "" {
			s.showDisplay(name) // the displays were numbered again
		}
		return
	}
	if !vd {
		m := vdisplay.Mode{W: int(s.start.GetScreenWidth()), H: int(s.start.GetScreenHeight())}
		if m.W <= 0 || m.H <= 0 {
			// the viewer did not say (the phone): the size of the display shown
			m = vdisplay.Mode{W: 1920, H: 1080}
			if ds, _ := screen.Displays(); int(s.display.Load()) < len(ds) {
				d := ds[s.display.Load()]
				m = vdisplay.Mode{W: d.W, H: d.H}
			}
		}
		wasAttached := vdisplay.Attached() != ""
		if _, err := vdisplay.Enable(m); err != nil {
			if !wasAttached && vdisplay.Attached() != "" { // it came up late after all
				s.disableOwnedLocked()
			}
			note(err)
			return
		}
		vdOwner.s = s
		s.optMu.Lock()
		s.vdisp, made = true, true
		s.optMu.Unlock()
	}
	if err := vdisplay.Sole(true); err != nil {
		if made {
			s.disableOwnedLocked()
			s.optMu.Lock()
			s.vdisp = false
			s.optMu.Unlock()
		}
		note(err)
		return
	}
	s.optMu.Lock()
	if s.left {
		// the viewer went meanwhile: its leave saw the monitors on
		s.optMu.Unlock()
		vdisplay.Sole(false)
		if made {
			s.disableOwnedLocked()
		}
		return
	}
	s.dark, s.darkMade = true, made
	s.optMu.Unlock()
	s.log.Info("remote desktop: the monitors off", "display", vdisplay.Attached())
	s.showDisplay(vdisplay.Attached())
}

// setQuality takes the preset the viewer asked for (unknown: the
// default) and its limits; the capture loop opens the picture again at
// its size.
func (s *session) setQuality(q *pb.DesktopQuality) {
	preset := q.GetPreset()
	if quality.Valid(preset) != nil {
		preset = ""
	}
	s.qMu.Lock()
	defer s.qMu.Unlock()
	s.preset, s.adapter, s.level = preset, nil, quality.Level{}
	s.maxH, s.maxKbps = max(int(q.GetMaxHeight()), 0), max(int(q.GetMaxKbps()), 0)
	switch preset {
	case "":
	case quality.Auto:
		s.adapter = quality.NewAdapter()
		s.level = s.adapter.Level()
	default:
		s.level, _ = quality.Find(preset)
	}
}

// observe tells "auto" how the last frame went: elapsed since the one
// before, waited of it for acks. true: another level (open the picture
// again).
func (s *session) observe(elapsed, waited time.Duration) bool {
	s.qMu.Lock()
	defer s.qMu.Unlock()
	if s.adapter == nil || !s.adapter.Observe(elapsed.Seconds(), waited.Seconds()) {
		return false
	}
	s.level = s.adapter.Level()
	s.log.Info("remote desktop: quality", "level", s.level.Name)
	return true
}

// frameRate is the frames per second in force.
func (s *session) frameRate() int {
	s.qMu.Lock()
	defer s.qMu.Unlock()
	if s.level.FPS > 0 {
		return min(s.level.FPS, s.fps)
	}
	return s.fps
}

// VirtualDisplays: this process may add a virtual display (the Longarm
// Desktop service's agent: SYSTEM, on the console; internal/vdisplay).
var VirtualDisplays bool

// vdOwner: the session the virtual display is for (one per machine: the
// agent's sessions share it). Only its owner turns it off; a session that
// takes over (a new viewer, the next one after an agent that ended) becomes
// the owner, so the previous one's late leave leaves it alone. mu also
// serializes the driver's operations (turning it on takes seconds).
var vdOwner struct {
	mu sync.Mutex
	s  *session
}

// adoptVirtualDisplay: at the start of a session that may control it, a
// virtual display already on is this session's now.
func (s *session) adoptVirtualDisplay() {
	vdOwner.mu.Lock()
	defer vdOwner.mu.Unlock()
	if vdisplay.Attached() == "" {
		return
	}
	vdOwner.s = s
	s.optMu.Lock()
	s.vdisp = true
	s.optMu.Unlock()
}

// virtualOn: a virtual display is on for this session.
func (s *session) virtualOn() bool {
	s.optMu.Lock()
	defer s.optMu.Unlock()
	return s.vdisp
}

// disableOwnedLocked turns the virtual display off if s owns it (or nobody
// does); vdOwner.mu held.
func (s *session) disableOwnedLocked() {
	if vdOwner.s != nil && vdOwner.s != s {
		return
	}
	if err := vdisplay.Disable(); err != nil {
		s.log.Info("remote desktop: virtual display off", "err", err)
	}
	vdOwner.s = nil
}

// virtualDisplay turns the worker's virtual display on (at the viewer's
// size, then shows it) or off (back to the first display). Every outcome
// ends in a State with virtual_display as it is, so the viewer's choice
// follows it (also after a failure).
func (s *session) virtualDisplay(v *pb.DesktopVirtualDisplay) {
	vdOwner.mu.Lock()
	defer vdOwner.mu.Unlock()
	if !v.On {
		s.disableOwnedLocked() // the monitors back too, if off (screen_off)
		s.optMu.Lock()
		s.vdisp, s.dark, s.darkMade = false, false, false
		s.optMu.Unlock()
		s.display.Store(0)
		signal(s.switchCh)
		s.setOptions(&pb.DesktopOptions{})
		return
	}
	m := vdisplay.Mode{W: int(v.Width), H: int(v.Height)}
	if m.W <= 0 || m.H <= 0 {
		m = vdisplay.Mode{W: 1920, H: 1080}
	}
	// on already (the viewer turned, or asks another size): a new mode,
	// at once when the driver has it
	s.optMu.Lock()
	on := s.vdisp
	s.optMu.Unlock()
	wasAttached := vdisplay.Attached() != ""
	enable := vdisplay.Enable
	if on {
		enable = vdisplay.Resize
	}
	name, err := enable(m)
	if err != nil {
		s.log.Info("remote desktop: virtual display", "err", err)
		s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_State{State: &pb.DesktopState{
			Note: fmt.Sprintf("no virtual display: %v", err)}}})
		if name == "" {
			// It may have come up after all ("did not come up" in time):
			// off again - only one this attempt turned on, not one that
			// was on before it.
			if !wasAttached && vdisplay.Attached() != "" {
				s.disableOwnedLocked()
			}
			s.setOptions(&pb.DesktopOptions{})
			return
		}
	}
	s.log.Info("remote desktop: virtual display on", "display", name, "width", m.W, "height", m.H)
	vdOwner.s = s
	s.optMu.Lock()
	if s.left {
		// the viewer went while it came up (seconds): its leave saw none
		s.optMu.Unlock()
		s.disableOwnedLocked()
		return
	}
	s.vdisp = true
	s.optMu.Unlock()
	s.showDisplay(name)
	s.setOptions(&pb.DesktopOptions{})
}

// showDisplay shows the display named so once the capture lists it (a few
// seconds at most).
func (s *session) showDisplay(name string) {
	for i := 0; i < 20; i++ {
		ds, _ := screen.Displays()
		if idx := slices.IndexFunc(ds, func(d screen.Display) bool { return strings.EqualFold(d.Name, name) }); idx >= 0 {
			s.display.Store(int32(ds[idx].Index))
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	signal(s.switchCh)
}

// leave: the viewer went - privacy mode ends, the virtual display it owns
// goes, the session locks if asked.
func (s *session) leave() {
	// the virtual display was for this viewer: nobody else sees it (one
	// another session took over stays); before optMu - virtualDisplay
	// takes vdOwner.mu, then optMu
	vdOwner.mu.Lock()
	s.optMu.Lock()
	s.left = true
	vd, dark := s.vdisp, s.dark
	s.vdisp, s.dark = false, false
	s.optMu.Unlock()
	if dark {
		// the monitors back on (the virtual display stays if it was on before)
		if err := vdisplay.Sole(false); err != nil {
			s.log.Info("remote desktop: the monitors back on", "err", err)
		}
	}
	if vd && vdOwner.s == s {
		if vdisplay.Persistent() {
			vdOwner.s = nil // its programs live in it: the next viewer's
		} else {
			s.disableOwnedLocked()
		}
	}
	vdOwner.mu.Unlock()
	s.optMu.Lock()
	defer s.optMu.Unlock()
	if s.curtain != nil {
		s.curtain.Close()
		s.curtain = nil
	}
	if s.sound != nil {
		s.sound.Close()
		s.sound = nil
	}
	if s.micFeed != nil {
		s.micFeed.Close()
		s.micFeed = nil
	}
	if s.lockOnLeave {
		if err := screen.LockSession(); err != nil {
			s.log.Info("remote desktop: lock on leave", "err", err)
		}
	}
}

// switchSession moves session id (user's) to the console and tells the
// viewer, which connects again: the Longarm Desktop service moves its
// agent - this process - to the new console session. false: it did not
// move (said in the state's note).
func (s *session) switchSession(id uint32, user string) bool {
	who := user
	if who == "" {
		who = fmt.Sprintf("session %d", id)
	}
	if err := screen.ConnectToConsole(id); err != nil {
		s.log.Info("remote desktop: switch session", "session", id, "err", err)
		s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_State{State: &pb.DesktopState{
			Note: fmt.Sprintf("could not show %s: %v", who, err)}}})
		return false
	}
	s.log.Info("remote desktop: moved a session to the console", "session", id, "user", user)
	s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_State{State: &pb.DesktopState{
		SwitchingSession: true, Note: "showing " + who}}})
	// The service ends this agent once it sees the console's new session;
	// until then there is nothing to show.
	for i := 0; i < 40 && screen.ConsoleSession() != id; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	return true
}

// sessionUser: who is signed in to session id ("" = nobody or not known).
func sessionUser(id uint32) string {
	ss, _ := screen.Sessions()
	for _, x := range ss {
		if x.ID == id {
			return x.User
		}
	}
	return ""
}

// sessionsPB: the machine's sessions for DesktopStarted (can "sessions").
func sessionsPB() []*pb.DesktopSession {
	if !SwitchSessions {
		return nil
	}
	ss, err := screen.Sessions()
	if err != nil {
		return nil
	}
	out := make([]*pb.DesktopSession, 0, len(ss))
	for _, x := range ss {
		out = append(out, &pb.DesktopSession{Id: x.ID, User: x.User, State: x.State, Station: x.Station, Console: x.Console})
	}
	return out
}

// can: what this worker offers (DesktopStarted.can).
func (s *session) can() []string {
	// limits: the viewer's own (DesktopQuality.max_height, max_kbps)
	out := []string{"quality", "limits"}
	if runtime.GOOS == "windows" { // elsewhere: todo/remote-desktop.md
		out = append(out, "privacy", "lock_on_leave", "lock")
	}
	if s.clip != nil {
		out = append(out, "clipboard")
	}
	if SwitchSessions && !s.start.GetViewOnly() {
		out = append(out, "sessions")
	}
	if VirtualDisplays && vdisplay.Supported() && !s.start.GetViewOnly() {
		out = append(out, "virtual_display")
	}
	if s.canDark {
		out = append(out, "screen_off")
	}
	if s.canSound {
		out = append(out, "sound")
	}
	// Your microphone here: only with the Longarm audio driver installed
	// (it needs Microsoft's signature to load; without it no microphone).
	if s.canMic && !s.start.GetViewOnly() {
		out = append(out, "microphone")
	}
	return out
}

// recv takes the viewer's acks, keyframe requests and input.
func (s *session) recv(ctx context.Context) error {
	for {
		m, err := s.st.Recv()
		if err != nil {
			return err
		}
		switch v := m.Msg.(type) {
		case *pb.DesktopClientMessage_Ack:
			if v.Ack > s.acked.Load() {
				s.acked.Store(v.Ack)
			}
			signal(s.ackCh)
		case *pb.DesktopClientMessage_Clipboard:
			// The viewer copied: paste-able here (not when only watching).
			if s.clip != nil && !s.start.GetViewOnly() && len(v.Clipboard) <= screen.MaxClipboardText {
				if err := s.clip.Set(v.Clipboard); err != nil {
					s.log.Debug("remote desktop: clipboard", "err", err)
				}
			}
		case *pb.DesktopClientMessage_Keyframe:
			signal(s.kfCh)
		case *pb.DesktopClientMessage_Options:
			s.setOptions(v.Options)
		case *pb.DesktopClientMessage_Microphone:
			s.micPacket(v.Microphone)
		case *pb.DesktopClientMessage_VirtualDisplay:
			if VirtualDisplays && !s.start.GetViewOnly() {
				go s.virtualDisplay(v.VirtualDisplay)
			}
		case *pb.DesktopClientMessage_SwitchSession:
			// the session menu: this stream ends once it moved (the viewer connects again)
			if SwitchSessions && !s.start.GetViewOnly() && s.switchSession(v.SwitchSession, sessionUser(v.SwitchSession)) {
				return nil
			}
		case *pb.DesktopClientMessage_SwitchDisplay:
			s.display.Store(v.SwitchDisplay)
			signal(s.switchCh)
		case *pb.DesktopClientMessage_Quality:
			s.setQuality(v.Quality)
			signal(s.switchCh) // a new picture: its size, rate and bitrate
		case *pb.DesktopClientMessage_Input:
			if s.in != nil {
				if err := s.input(v.Input); err != nil {
					s.log.Debug("remote desktop: input", "err", err)
				}
			}
		}
	}
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func (s *session) input(e *pb.DesktopInput) error {
	s.mu.Lock()
	ox, oy := s.origin[0], s.origin[1]
	src, pic := s.source, s.picture
	s.mu.Unlock()
	switch v := e.Event.(type) {
	case *pb.DesktopInput_Mouse:
		m := v.Mouse
		if m.WheelX != 0 || m.WheelY != 0 {
			return s.in.Wheel(int(m.WheelX), int(m.WheelY))
		}
		x, y := int(m.X), int(m.Y)
		if pic[0] > 0 && pic != src { // a smaller picture: back to the display's pixels
			x, y = x*src[0]/pic[0], y*src[1]/pic[1]
		}
		if err := s.in.Move(ox+x, oy+y); err != nil {
			return err
		}
		if m.Button != 0 {
			return s.in.Button(int(m.Button), m.Down)
		}
	case *pb.DesktopInput_Key:
		return s.in.Key(uint16(v.Key.Scan), v.Key.Down)
	case *pb.DesktopInput_Text:
		return s.in.Text(v.Text)
	case *pb.DesktopInput_SecureAttention:
		return s.in.SecureAttention()
	case *pb.DesktopInput_Lock:
		return screen.LockSession()
	}
	return nil
}

// pipeline is what turns a source's frames into messages.
type pipeline struct {
	src    screen.Source
	sw, sh int // the display, even
	w, h   int // the picture: the display's, or smaller (quality)
	sc     *scaler
	cursor *scaler // the cursor's shape at the picture's scale
	codec  string
	enc    screen.VideoEncoder
	es     screen.EncodedSource // the source encodes itself (no enc)
	prev   []byte               // jpeg: the last frame sent
	crop   []byte
	sentAt time.Time
}

func (p *pipeline) close() {
	if p.enc != nil {
		p.enc.Close()
	}
	if p.src != nil {
		p.src.Close()
	}
}

func (s *session) open() (*pipeline, error) {
	display := int(s.display.Load())
	// The lock and sign-in screens (Winlogon): the primary display, wherever
	// the viewer looks - Windows draws the sign-in box only there, a virtual
	// display (the phone's shape) or another monitor showed just the
	// background. The switch to and from that desktop makes the capture
	// open again (access lost): signed in, the chosen display again.
	if screen.SecureDesktop() {
		if p := screen.PrimaryDisplay(); p >= 0 && p != display {
			s.log.Debug("remote desktop: the secure desktop: the primary display", "display", p, "chosen", display)
			display = p
		}
	}
	src, err := screen.OpenSource(display)
	if err != nil {
		return nil, err
	}
	p := &pipeline{src: src}
	w, h := src.Size()
	p.sw, p.sh = w&^1, h&^1
	s.qMu.Lock()
	preset, level, maxH, maxKbps := s.preset, s.level, s.maxH, s.maxKbps
	s.qMu.Unlock()
	p.w, p.h = quality.Size(p.sw, p.sh, quality.Lower(level.MaxHeight, maxH))
	if p.w != p.sw || p.h != p.sh {
		p.sc = newScaler(p.sw, p.sh, p.w, p.h)
	}
	fps := s.frameRate()
	bitrate := int(s.start.GetBitrateKbps()) * 1000
	if level.Kbps > 0 {
		bitrate = level.Kbps * 1000
	}
	if bitrate <= 0 {
		bitrate = min(max(p.w*p.h*2, 2_000_000), 20_000_000)
	}
	if maxKbps > 0 {
		bitrate = min(bitrate, maxKbps*1000)
	}
	want := s.start.GetCodecs()
	if len(want) == 0 {
		want = Codecs()
	}
	var encErr error
	if es, ok := src.(screen.EncodedSource); ok {
		// The OS encodes (Android): H.264 or nothing - for good, not a
		// screen to wait out.
		if !slices.Contains(want, "h264") {
			src.Close()
			return nil, fmt.Errorf("no codec the viewer takes (%v); this worker sends H.264 only: %w", want, screen.ErrUnsupported)
		}
		if encErr = es.Start(p.w, p.h, bitrate); encErr == nil {
			p.es, p.codec = es, "h264"
		}
		want = nil
	}
	for _, c := range want {
		switch c {
		case "h264":
			p.enc, encErr = screen.NewH264Encoder(screen.EncoderOptions{Width: p.w, Height: p.h, FPS: fps, Bitrate: bitrate})
			if encErr == nil {
				p.codec = "h264"
			}
		case "jpeg":
			p.codec = "jpeg"
		}
		if p.codec != "" {
			break
		}
	}
	if p.codec == "" {
		src.Close()
		if encErr != nil {
			return nil, fmt.Errorf("no codec the viewer takes (%v): %w", want, encErr)
		}
		return nil, fmt.Errorf("no codec the viewer takes (%v); this worker encodes %v", want, Codecs())
	}
	d := src.Display()
	s.mu.Lock()
	s.origin = [2]int{d.X, d.Y}
	s.source, s.picture = [2]int{p.sw, p.sh}, [2]int{p.w, p.h}
	s.mu.Unlock()
	encoder := "jpeg"
	if p.enc != nil {
		encoder = p.enc.Name()
	} else if p.es != nil {
		encoder = "hardware"
	} else {
		bitrate = 0 // JPEG tiles: no bitrate to speak of
	}
	return p, s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_Started{Started: &pb.DesktopStarted{
		Width: int32(p.w), Height: int32(p.h), Codec: p.codec, Encoder: encoder,
		Displays: displays(), Can: s.can(), Sessions: sessionsPB(),
		Display: &pb.DesktopDisplay{Index: int32(d.Index), Name: d.Name, X: int32(d.X), Y: int32(d.Y), Width: int32(d.W), Height: int32(d.H)},
		Quality: preset, QualityLevel: level.Name, Fps: int32(fps), BitrateKbps: int32(bitrate / 1000),
	}}})
}

// capture is the session's main loop (one goroutine: sources and
// encoders are tied to their thread on some OSes).
func (s *session) capture(ctx context.Context) error {
	var p *pipeline
	defer func() {
		if p != nil {
			p.close()
		}
	}()
	interval := time.Second / time.Duration(s.frameRate())
	hidden := false
	var lastCursor screen.Cursor
	refresh := 0
	// "auto": how long each frame waited for acks (the link's share)
	var waited time.Duration
	var lastSent time.Time
	for ctx.Err() == nil {
		if p == nil {
			interval = time.Second / time.Duration(s.frameRate())
			lastSent, waited = time.Time{}, 0
			var err error
			if p, err = s.open(); err != nil {
				if errors.Is(err, screen.ErrUnsupported) {
					return err
				}
				// A secure screen this process may not capture (or the
				// display is changing): say so, and try again.
				if !hidden {
					hidden = true
					s.log.Debug("remote desktop: cannot capture", "err", err)
					if err := s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_State{State: &pb.DesktopState{SecureHidden: true, Note: err.Error()}}}); err != nil {
						return err
					}
				}
				select {
				case <-ctx.Done():
				case <-time.After(500 * time.Millisecond):
				}
				continue
			}
			if hidden {
				hidden = false
				if err := s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_State{State: &pb.DesktopState{}}}); err != nil {
					return err
				}
			}
			lastCursor = screen.Cursor{}
			refresh = 0
		}
		// Flow control: wait for the viewer.
		waitFrom := time.Now()
		for s.sent.Load()-s.acked.Load() >= window && ctx.Err() == nil {
			select {
			case <-s.ackCh:
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
				// No ack for long: the viewer may have lost them (it acks
				// the newest it showed); carry on.
				s.acked.Store(s.sent.Load())
			}
		}
		waited += time.Since(waitFrom)
		// (An encoding source's every access unit goes: no pacing.)
		if wait := interval - time.Since(p.sentAt); wait > 0 && p.es == nil {
			time.Sleep(wait) // pace before capturing, so the frame is fresh
		}
		timeout := 100 * time.Millisecond
		if refresh > 0 {
			timeout = refreshAfter
		}
		select {
		case <-s.switchCh: // another display: open it (a new started, a key frame)
			p.close()
			p = nil
			continue
		default:
		}
		changed, err := p.src.Next(timeout)
		if err != nil {
			p.close()
			p = nil
			continue
		}
		if err := s.sendCursor(p, &lastCursor); err != nil {
			return err
		}
		keyframe := false
		select {
		case <-s.kfCh:
			keyframe = true
		default:
		}
		switch {
		case changed:
			refresh = refreshes
		case keyframe:
		case refresh > 0 && p.codec == "h264" && p.es == nil:
			refresh--
		default:
			continue
		}
		if err := s.sendFrame(p, keyframe); err != nil {
			return err
		}
		// Only time with frames to send says what the link carries (a
		// still screen waits for nothing).
		now := time.Now()
		if !lastSent.IsZero() && s.observe(min(now.Sub(lastSent), time.Second), min(waited, time.Second)) {
			p.close()
			p = nil // the next level's picture
			continue
		}
		lastSent, waited = now, 0
	}
	return nil
}

func (s *session) sendCursor(p *pipeline, last *screen.Cursor) error {
	c := p.src.Cursor()
	if c.X == last.X && c.Y == last.Y && c.Visible == last.Visible && c.ShapeID == last.ShapeID {
		return nil
	}
	m := &pb.DesktopCursor{X: int32(c.X * p.w / p.sw), Y: int32(c.Y * p.h / p.sh), Visible: c.Visible, ShapeId: c.ShapeID}
	if c.ShapeID != last.ShapeID && c.BGRA != nil {
		m.Width, m.Height, m.HotX, m.HotY, m.Bgra = int32(c.W), int32(c.H), int32(c.HotX), int32(c.HotY), c.BGRA
		// a smaller picture: a smaller shape too
		if cw, ch := c.W*p.w/p.sw, c.H*p.h/p.sh; p.sc != nil && cw > 0 && ch > 0 && len(c.BGRA) >= c.W*c.H*4 {
			if p.cursor == nil || p.cursor.sw != c.W || p.cursor.sh != c.H {
				p.cursor = newScaler(c.W, c.H, cw, ch)
			}
			m.Width, m.Height = int32(cw), int32(ch)
			m.HotX, m.HotY = int32(c.HotX*p.w/p.sw), int32(c.HotY*p.h/p.sh)
			m.Bgra = slices.Clone(p.cursor.scale(c.BGRA))
		}
	}
	*last = c
	last.BGRA = nil
	return s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_Cursor{Cursor: m}})
}

func (s *session) sendFrame(p *pipeline, keyframe bool) error {
	captured := time.Now()
	if p.es != nil {
		if keyframe {
			p.es.ForceKeyframe()
		}
		au := p.es.AU()
		if len(au) == 0 {
			return nil
		}
		f := &pb.DesktopFrame{Captured: timestamppb.New(captured), Data: au, Key: isIDR(au), Seq: s.sent.Add(1)}
		p.sentAt = time.Now()
		return s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_Frame{Frame: f}})
	}
	frame := p.src.Frame()
	if w, _ := p.src.Size(); w != p.sw {
		// Odd width: drop the last column (H.264 wants even sizes).
		if p.crop == nil {
			p.crop = make([]byte, p.sw*p.sh*4)
		}
		for y := 0; y < p.sh; y++ {
			copy(p.crop[y*p.sw*4:(y+1)*p.sw*4], frame[y*w*4:])
		}
		frame = p.crop
	}
	if p.sc != nil {
		frame = p.sc.scale(frame)
	}
	f := &pb.DesktopFrame{Captured: timestamppb.New(captured)}
	switch p.codec {
	case "h264":
		if keyframe {
			p.enc.ForceKeyframe()
		}
		au, err := p.enc.Encode(frame[:p.w*p.h*4])
		if err != nil {
			return fmt.Errorf("encode: %w", err)
		}
		if len(au) == 0 {
			return nil
		}
		f.Data, f.Key = au, isIDR(au)
	case "jpeg":
		if keyframe || p.prev == nil {
			p.prev = nil
			f.Key = true
		}
		var rects []screen.Rect
		if p.prev == nil {
			p.prev = slices.Clone(frame[:p.w*p.h*4])
			rects = []screen.Rect{{W: p.w, H: p.h}}
		} else {
			rects = screen.ChangedTiles(frame[:p.w*p.h*4], p.prev, p.w, p.h)
		}
		if len(rects) == 0 {
			return nil
		}
		for _, t := range screen.EncodeTiles(frame, p.w, rects, jpegQuality) {
			f.Tiles = append(f.Tiles, &pb.DesktopTile{X: int32(t.X), Y: int32(t.Y), Width: int32(t.W), Height: int32(t.H), Jpeg: t.JPEG})
		}
	}
	f.Seq = s.sent.Add(1)
	p.sentAt = time.Now()
	return s.send(&pb.DesktopServerMessage{Msg: &pb.DesktopServerMessage_Frame{Frame: f}})
}

// isIDR: the access unit holds an IDR picture (NAL type 5).
func isIDR(au []byte) bool {
	for i := 0; i+3 < len(au); i++ {
		if au[i] == 0 && au[i+1] == 0 && au[i+2] == 1 && au[i+3]&0x1F == 5 {
			return true
		}
	}
	return false
}

// Host is this process's desktop for longarmd's RemoteDesktop service
// (server.DesktopHost).
type Host struct{ Log *slog.Logger }

func (Host) Available() string { return available() }

// available: screen.Available, but a machine without a screen that can
// make one for the viewer (Serve) can be shown.
func available() string {
	r := screen.Available()
	if r != "" && VirtualDisplays && vdisplay.Supported() {
		if vdisplay.Attached() != "" {
			return screen.Available() // one an earlier longarmd left on: taken over now, its display set
		}
		if vdisplay.Headless() {
			return ""
		}
	}
	return r
}

// Displays lists the displays and the codecs (DesktopDisplaysResponse).
func (Host) Displays() *pb.DesktopDisplaysResponse {
	out := &pb.DesktopDisplaysResponse{NativeReason: available(), Codecs: Codecs()}
	if out.NativeReason != "" {
		return out
	}
	ds, err := screen.Displays()
	if err != nil {
		out.NativeReason = err.Error()
	}
	for _, d := range ds {
		out.Displays = append(out.Displays, &pb.DesktopDisplay{Index: int32(d.Index), Name: d.Name,
			X: int32(d.X), Y: int32(d.Y), Width: int32(d.W), Height: int32(d.H)})
	}
	return out
}

// Serve is Serve with gRPC status errors.
func (h Host) Serve(st Stream, start *pb.DesktopStart) error {
	err := Serve(st, start, h.Log)
	if errors.Is(err, screen.ErrUnsupported) {
		return status.Error(codes.Unimplemented, err.Error())
	}
	return err
}

func (s *session) send(m *pb.DesktopServerMessage) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	return s.st.Send(m)
}

// displays: the displays for DesktopStarted (a viewer's picker).
func displays() []*pb.DesktopDisplay {
	ds, _ := screen.Displays()
	out := make([]*pb.DesktopDisplay, 0, len(ds))
	for _, d := range ds {
		out = append(out, &pb.DesktopDisplay{Index: int32(d.Index), Name: d.Name, X: int32(d.X), Y: int32(d.Y), Width: int32(d.W), Height: int32(d.H)})
	}
	return out
}
