package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"

	"longarm/internal/client"
	"longarm/internal/rdesk/quality"
	"longarm/internal/screen"
	pb "longarm/proto/longarm/v1"
)

// nativeOpts: `longarm desktop` with Longarm's own remote desktop
// (docs/remote-desktop.md).
type nativeOpts struct {
	display    int
	viewOnly   bool
	codec      string // "" = h264, else jpeg
	screenshot string // save the screen as this PNG and exit (no window)
	input      string // --input: events to send first (tests, scripts)
	fps        int
	privacy    bool   // start in privacy mode (the worker's own screen black)
	lockLeave  bool   // lock the worker when the viewer goes
	screenOff  bool   // the worker's monitors off (a virtual display alone)
	noSound    bool   // the worker's sound stays there
	microphone bool   // start with your microphone on the worker
	virtual    string // --virtual-display WxH: add one and show it; off: turn the worker's off
	quality    string // --quality: a preset (internal/rdesk/quality)
}

// startOptions: the options asked for on the command line (nil: none).
// The window plays the worker's sound unless told not to.
func startOptions(o nativeOpts) *pb.DesktopOptions {
	sound := o.screenshot == "" && !o.noSound
	mic := o.screenshot == "" && o.microphone && !o.viewOnly
	if !o.privacy && !o.lockLeave && !o.screenOff && !sound && !mic {
		return nil
	}
	out := &pb.DesktopOptions{}
	if o.screenOff && !o.viewOnly {
		out.ScreenOff = &o.screenOff
	}
	if sound {
		out.Sound = &sound
	}
	if mic {
		out.Microphone = &mic
	}
	if o.privacy {
		out.Privacy = &o.privacy
	}
	if o.lockLeave {
		out.LockOnLeave = &o.lockLeave
	}
	return out
}

// canViewNatively: this client can open the viewer window.
func canViewNatively() bool { return screen.CanView() }

func hasFeature(info *pb.InfoResponse, f string) bool { return slices.Contains(info.GetFeatures(), f) }

// nativeDesktop shows worker's desktop in a window (or takes a screenshot).
func nativeDesktop(ctx context.Context, conn *client.Conn, worker string, o nativeOpts) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	screenshotPath := o.screenshot // o is shadowed by the options in force below
	// The privacy options in force are remembered for the next connect
	// (desktopStore.Viewers) - not those of a scripted or view-only run,
	// which does not take them.
	remember := o.screenshot == "" && o.input == "" && !o.viewOnly
	var workerCan []string             // DesktopStarted.can (the receiving goroutine's)
	var canKnown bool                  // a Started came
	var pendingOpts *pb.DesktopOptions // options reported before it
	// this screen: a worker without one of its own shows a virtual display
	// of its size (asked before the stream: it may take a moment)
	sw, sh := screen.LocalScreenSize()
	st, err := conn.RemoteDesktop().Stream(ctx, grpc.WaitForReady(true))
	if err != nil {
		return err
	}
	codecs := []string{"h264", "jpeg"}
	if o.codec != "" {
		codecs = []string{o.codec}
	}
	fps := o.fps
	if fps <= 0 {
		fps = 60
	}
	// The stream is replaced when the worker switches sessions (the agent
	// moves to the new console session): send goes to the current one.
	var sendMu sync.Mutex
	send := func(m *pb.DesktopClientMessage) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return st.Send(m)
	}
	// inForce: the options as the worker last said (a new stream starts
	// with them).
	var optMu sync.Mutex
	inForce := startOptions(o)
	if err := quality.Valid(o.quality); err != nil {
		return usagef("--quality: %v", err)
	}
	preset := o.quality // the quality asked for last (a new stream starts with it)
	// --virtual-display off: turn the worker's off (one left on, a Linux
	// worker's that stays after its viewer) - no window, no new one
	vdOff := o.virtual == "off"
	startMsg := func() *pb.DesktopClientMessage {
		optMu.Lock()
		defer optMu.Unlock()
		start := &pb.DesktopStart{Display: int32(o.display), Codecs: codecs, MaxFps: int32(fps), ViewOnly: o.viewOnly, Options: inForce,
			ScreenWidth: int32(sw), ScreenHeight: int32(sh), NoVirtualDisplay: vdOff}
		if preset != "" {
			start.Quality = &pb.DesktopQuality{Preset: preset}
		}
		return &pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Start{Start: start}}
	}
	var vdMode *pb.DesktopVirtualDisplay
	if vdOff {
		vdMode = &pb.DesktopVirtualDisplay{On: false}
	} else if o.virtual != "" {
		var w, h int
		if _, err := fmt.Sscanf(o.virtual, "%dx%d", &w, &h); err != nil || w <= 0 || h <= 0 {
			return usagef("--virtual-display: want WIDTHxHEIGHT (1920x1080), not %q", o.virtual)
		}
		vdMode = &pb.DesktopVirtualDisplay{On: true, Width: int32(w), Height: int32(h)}
	}
	if err := send(startMsg()); err != nil {
		if errors.Is(err, io.EOF) {
			// the worker ended the stream before it read the start (it
			// refused it: not the owner, no desktop): its status says why
			if _, rerr := st.Recv(); rerr != nil && !errors.Is(rerr, io.EOF) {
				return rerr
			}
		}
		return err
	}
	if vdMode != nil {
		if err := send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_VirtualDisplay{VirtualDisplay: vdMode}}); err != nil {
			return err
		}
	}
	// reconnect: a new stream after a session switch (the agent takes a
	// moment to come up in the new session).
	var switching atomic.Bool
	reconnect := func() bool {
		for i := 0; i < 30 && ctx.Err() == nil; i++ {
			time.Sleep(time.Second)
			ns, err := conn.RemoteDesktop().Stream(ctx, grpc.WaitForReady(true))
			if err != nil {
				continue
			}
			sendMu.Lock()
			st = ns
			sendMu.Unlock()
			if send(startMsg()) == nil {
				switching.Store(false)
				return true
			}
		}
		return false
	}
	events, err := parseInputScript(o.input)
	if err != nil {
		return usagef("--input: %v", err)
	}

	// The clipboard both ways in the window (not for a screenshot): what
	// is copied here goes to the worker unless only watching.
	var clip screen.Clipboard
	if o.screenshot == "" {
		if c, err := screen.OpenClipboard(); err == nil {
			clip = c
			defer c.Close()
			if !o.viewOnly {
				go func() {
					for text := range c.Changes() {
						if ctx.Err() != nil {
							return
						}
						send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Clipboard{Clipboard: text}})
					}
				}()
			}
		}
	}
	player := &soundPlayer{}
	defer player.close()
	// Your microphone, while the worker says it's on (never for a screenshot).
	mic := &micSender{send: send}
	defer mic.set(false)
	packets := make(chan screen.VideoPacket, 8)
	var received atomic.Int64
	var frames atomic.Int64
	var info atomic.Value // string: codec, encoder, size
	recvErr := make(chan error, 1)
	go func() {
		defer close(packets)
		for {
			sendMu.Lock()
			cur := st
			sendMu.Unlock()
			m, err := cur.Recv()
			if err != nil && switching.Load() && ctx.Err() == nil && reconnect() {
				continue // the session it switched to
			}
			if err != nil {
				if errors.Is(err, io.EOF) || ctx.Err() != nil {
					err = nil
				}
				recvErr <- err
				return
			}
			received.Add(int64(len(m.String()))) // close enough; frames dominate
			var p screen.VideoPacket
			switch v := m.Msg.(type) {
			case *pb.DesktopServerMessage_Started:
				s := v.Started
				// What the worker can do: only those options are kept
				// (its first report of them came before this).
				workerCan, canKnown = s.Can, true
				if remember && pendingOpts != nil {
					rememberViewer(worker, supportedPrivacy(pendingOpts, workerCan))
					pendingOpts = nil
				}
				p = screen.VideoPacket{Config: true, Width: int(s.Width), Height: int(s.Height), Codec: s.Codec,
					Display: int(s.GetDisplay().GetIndex()), Can: s.Can, Quality: s.Quality, QualityLevel: s.QualityLevel}
				for _, d := range s.Displays {
					p.Displays = append(p.Displays, screen.Display{Index: int(d.Index), Name: d.Name, X: int(d.X), Y: int(d.Y), W: int(d.Width), H: int(d.Height)})
				}
				for _, x := range s.Sessions {
					p.Sessions = append(p.Sessions, screen.Session{ID: x.Id, User: x.User, State: x.State, Station: x.Station, Console: x.Console})
				}
				desc := fmt.Sprintf("%s (%s) %dx%d", s.Codec, s.Encoder, s.Width, s.Height)
				switch {
				case s.Quality == quality.Auto:
					desc += " auto: " + s.QualityLevel
				case s.QualityLevel != "":
					desc += " " + s.QualityLevel
				}
				info.Store(desc)
			case *pb.DesktopServerMessage_Frame:
				f := v.Frame
				received.Add(int64(len(f.Data)))
				frames.Add(1)
				p = screen.VideoPacket{Data: f.Data, Key: f.Key, Seq: f.Seq, Captured: f.Captured.AsTime()}
				for _, t := range f.Tiles {
					received.Add(int64(len(t.Jpeg)))
					p.Tiles = append(p.Tiles, screen.Tile{X: int(t.X), Y: int(t.Y), W: int(t.Width), H: int(t.Height), JPEG: t.Jpeg})
				}
			case *pb.DesktopServerMessage_Cursor:
				c := v.Cursor
				p.Cursor = &screen.Cursor{X: int(c.X), Y: int(c.Y), Visible: c.Visible, ShapeID: c.ShapeId,
					W: int(c.Width), H: int(c.Height), HotX: int(c.HotX), HotY: int(c.HotY), BGRA: c.Bgra}
			case *pb.DesktopServerMessage_Sound:
				received.Add(int64(len(v.Sound.Data)))
				player.play(v.Sound)
				continue
			case *pb.DesktopServerMessage_Clipboard:
				// Copied on the worker: paste-able here.
				if clip != nil {
					if err := clip.Set(v.Clipboard); err != nil {
						fmt.Fprintf(os.Stderr, "longarm: clipboard: %v\n", err)
					}
				}
				continue
			case *pb.DesktopServerMessage_State:
				if v.State.SwitchingSession {
					// the stream ends in a moment; Recv's error reconnects
					switching.Store(true)
					fmt.Fprintf(os.Stderr, "longarm: %s: %s\n", worker, v.State.Note)
					continue
				}
				if v.State.GetOptions() == nil && v.State.Note != "" && !v.State.SecureHidden {
					fmt.Fprintf(os.Stderr, "longarm: %s: %s\n", worker, v.State.Note)
					continue
				}
				if o := v.State.GetOptions(); o != nil {
					optMu.Lock()
					inForce = o
					optMu.Unlock()
					if remember {
						if canKnown {
							rememberViewer(worker, supportedPrivacy(o, workerCan))
						} else {
							pendingOpts = o
						}
					}
					// The options in force (an answer to ours): nothing else.
					p.Options = map[string]bool{}
					for name, on := range map[string]*bool{"privacy": o.Privacy, "lock_on_leave": o.LockOnLeave, "sound": o.Sound, "microphone": o.Microphone, "virtual_display": o.VirtualDisplay, "screen_off": o.ScreenOff} {
						if on != nil {
							p.Options[name] = *on
						}
					}
					if o.Microphone != nil && screenshotPath == "" {
						mic.set(*o.Microphone)
					}
					if o.Privacy != nil {
						state := "off"
						if *o.Privacy {
							state = "on"
						}
						fmt.Fprintf(os.Stderr, "longarm: %s: privacy mode %s\n", worker, state)
					}
					if o.ScreenOff != nil && *o.ScreenOff {
						fmt.Fprintf(os.Stderr, "longarm: %s: its monitors are off\n", worker)
					}
					break
				}
				p.SecureHidden, p.SecureHiddenOK = v.State.SecureHidden, true
				if v.State.SecureHidden {
					fmt.Fprintf(os.Stderr, "longarm: %s shows a secure screen (UAC prompt or lock screen) that cannot be captured without the Longarm Desktop service\n", worker)
				}
			default:
				continue
			}
			select {
			case packets <- p:
			case <-ctx.Done():
				return
			}
		}
	}()
	ack := func(seq uint64) { send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Ack{Ack: seq}}) }
	input := func(e screen.InputEvent) {
		if m := inputMessage(e); m != nil {
			send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Input{Input: m}})
		}
	}

	if vdOff {
		err := virtualOff(ctx, packets, recvErr, ack)
		cancel()
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "longarm: %s: virtual display off\n", worker)
		return nil
	}
	if o.screenshot != "" {
		keyframe := func() { send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Keyframe{Keyframe: true}}) }
		err := screenshot(ctx, packets, recvErr, ack, keyframe, input, events, o.screenshot, vdMode != nil && vdMode.On, o.screenOff)
		cancel()
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "longarm: saved %s's screen to %s\n", worker, o.screenshot)
		return nil
	}
	for _, e := range events {
		input(e)
	}
	start := time.Now()
	var lastBytes, lastFrames int64
	var lastAt = start
	vo := screen.ViewerOptions{
		Title:   "Longarm - " + worker,
		Packets: packets,
		Shown:   ack,
		NeedKeyframe: func() {
			send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Keyframe{Keyframe: true}})
		},
		Status: func() string {
			now := time.Now()
			s := now.Sub(lastAt).Seconds()
			b, f := received.Load(), frames.Load()
			out := ""
			if v, ok := info.Load().(string); ok {
				out = v + " - "
			}
			out += fmt.Sprintf("%.0f fps, %.2f Mbit/s", float64(f-lastFrames)/s, float64(b-lastBytes)*8/1e6/s)
			lastBytes, lastFrames, lastAt = b, f, now
			return out
		},
	}
	// The title bar: how the worker is reached, its options and displays.
	vo.Chrome = &screen.Chrome{
		Security: func() string { return string(conn.Path().Kind) + " · end-to-end TLS · owner only" },
		Path:     func() string { return string(conn.Path().Kind) },
		SetOption: func(name string, on bool) {
			opt := &pb.DesktopOptions{}
			switch name {
			case "privacy":
				opt.Privacy = &on
			case "lock_on_leave":
				opt.LockOnLeave = &on
			case "sound":
				opt.Sound = &on
			case "microphone":
				opt.Microphone = &on
			case "screen_off":
				opt.ScreenOff = &on
			}
			send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Options{Options: opt}})
		},
		SwitchDisplay: func(i int) {
			send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_SwitchDisplay{SwitchDisplay: int32(i)}})
		},
		SwitchSession: func(id uint32) {
			send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_SwitchSession{SwitchSession: id}})
		},
		SetVirtualDisplay: func(on bool, w, h int) {
			send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_VirtualDisplay{VirtualDisplay: &pb.DesktopVirtualDisplay{On: on, Width: int32(w), Height: int32(h)}}})
		},
		SetQuality: func(p string) {
			optMu.Lock()
			preset = p
			optMu.Unlock()
			send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Quality{Quality: &pb.DesktopQuality{Preset: p}}})
		},
		Lock: func() {
			send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Input{Input: &pb.DesktopInput{Event: &pb.DesktopInput_Lock{Lock: true}}}})
		},
	}
	if !o.viewOnly {
		vo.Input = input
	}
	verr := screen.RunViewer(vo)
	cancel()
	if verr != nil {
		return verr
	}
	select {
	case err := <-recvErr:
		return err
	default:
		return nil
	}
}

// virtualOff waits for the worker to say its virtual display is off (the
// off asked for: sent after the start).
func virtualOff(ctx context.Context, packets <-chan screen.VideoPacket, recvErr <-chan error, ack func(uint64)) error {
	deadline := time.After(60 * time.Second)
	for {
		select {
		case p, ok := <-packets:
			if !ok {
				if err := <-recvErr; err != nil {
					return err
				}
				return errors.New("the worker ended the stream before it said its virtual display was off")
			}
			if p.Seq > 0 {
				ack(p.Seq)
			}
			if p.Config && !slices.Contains(p.Can, "virtual_display") {
				return errors.New("this worker has no virtual display to turn off")
			}
			if on, ok := p.Options["virtual_display"]; ok && !on {
				return nil
			}
		case <-deadline:
			return errors.New("the worker did not say its virtual display was off in 60 s")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// screenshot decodes the first full picture (after events, when given)
// and saves it as a PNG.
func screenshot(ctx context.Context, packets <-chan screen.VideoPacket, recvErr <-chan error, ack func(uint64), keyframe func(), input func(screen.InputEvent), events []screen.InputEvent, path string, waitVirtual, waitDark bool) error {
	var cfg screen.VideoPacket
	var vdOn, darkOn, ready bool
	var dec screen.VideoDecoder
	defer func() {
		if dec != nil {
			dec.Close()
		}
	}()
	var img []byte
	sentInput := len(events) == 0
	var after time.Time // the picture to save is the first one decoded after this
	deadline := time.After(60 * time.Second)
	// Until a picture is out, a key frame a second: a still screen sends a
	// few frames only, and a decoder that holds some back (one without low
	// latency) would never give one out.
	nudge := time.NewTicker(time.Second)
	defer nudge.Stop()
	pictured := false
	for {
		var p screen.VideoPacket
		var ok bool
		select {
		case p, ok = <-packets:
		case <-nudge.C:
			if !pictured {
				keyframe()
			}
			continue
		case <-deadline:
			return errors.New("no picture from the worker in 60 s")
		case <-ctx.Done():
			return ctx.Err()
		}
		if !ok {
			select {
			case err := <-recvErr:
				if err != nil {
					return err // the stream's error (refused, unavailable) came before the close
				}
			default:
			}
			return errors.New("the worker ended the stream before a picture came")
		}
		// --virtual-display: the picture is of it, so once the worker says it
		// is on, from the next start (the capture switched to it). One the
		// worker made by itself (no screen there) is on from the start.
		if p.Options["virtual_display"] {
			vdOn = true
		}
		// --screen-off: the picture once the monitors are off (the worker
		// says so after it shows the virtual display), as drawn there
		if waitDark && p.Options["screen_off"] && !darkOn {
			darkOn = true
			after = time.Now().Add(4 * time.Second)
			time.AfterFunc(4100*time.Millisecond, keyframe)
			ready = img != nil && (!waitVirtual || vdOn)
		}
		switch {
		case p.Config:
			if waitDark && !darkOn && !slices.Contains(p.Can, "screen_off") {
				waitDark = false // it can't (no monitors of its own): the picture as it is
			}
			if vdOn && !ready && !waitDark {
				// Windows draws the desktop on a new display a moment after
				// it is up (black, then a fade in as its mode is set): the picture
				// from 4 s on
				after = time.Now().Add(4 * time.Second)
				time.AfterFunc(4100*time.Millisecond, keyframe)
			}
			ready = (!waitVirtual || vdOn) && (!waitDark || darkOn)
			cfg = p
			img = make([]byte, p.Width*p.Height*4)
			if dec != nil {
				dec.Close()
				dec = nil
			}
			if p.Codec == "h264" {
				var err error
				if dec, err = screen.NewH264Decoder(p.Width, p.Height); err != nil {
					return fmt.Errorf("H.264 decoder: %w", err)
				}
			}
			continue
		case p.Cursor != nil || p.SecureHiddenOK || p.Options != nil:
			continue
		}
		if img == nil {
			continue
		}
		if !ready {
			ack(p.Seq) // not the display wanted: on to the next
			continue
		}
		got := false
		switch cfg.Codec {
		case "h264":
			out, _, _, err := dec.Decode(p.Data)
			if err != nil {
				return fmt.Errorf("decode: %w", err)
			}
			if out != nil {
				copy(img, out)
				got = true
			}
		case "jpeg":
			screen.DrawTiles(img, cfg.Width, cfg.Height, p.Tiles)
			got = true
		}
		ack(p.Seq)
		if !got {
			continue
		}
		pictured = true
		if !sentInput {
			// The screen is up: type and click, then wait for the result.
			for _, e := range events {
				input(e)
			}
			sentInput, after = true, time.Now().Add(time.Second)
			// A still screen sends nothing: ask for a fresh picture then.
			time.AfterFunc(1100*time.Millisecond, keyframe)
			continue
		}
		if time.Now().Before(after) {
			continue
		}
		return savePNG(path, img, cfg.Width, cfg.Height)
	}
}

func savePNG(path string, bgra []byte, w, h int) error {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i+3 < len(bgra) && i+3 < len(m.Pix); i += 4 {
		m.Pix[i], m.Pix[i+1], m.Pix[i+2], m.Pix[i+3] = bgra[i+2], bgra[i+1], bgra[i], 255
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, m); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func inputMessage(e screen.InputEvent) *pb.DesktopInput {
	switch {
	case e.Mouse != nil:
		m := e.Mouse
		return &pb.DesktopInput{Event: &pb.DesktopInput_Mouse{Mouse: &pb.DesktopMouse{X: int32(m.X), Y: int32(m.Y),
			Button: int32(m.Button), Down: m.Down, WheelX: int32(m.WheelX), WheelY: int32(m.WheelY)}}}
	case e.Key != nil:
		return &pb.DesktopInput{Event: &pb.DesktopInput_Key{Key: &pb.DesktopKey{Scan: uint32(e.Key.Scan), Down: e.Key.Down}}}
	case e.Text != "":
		return &pb.DesktopInput{Event: &pb.DesktopInput_Text{Text: e.Text}}
	case e.SAS:
		return &pb.DesktopInput{Event: &pb.DesktopInput_SecureAttention{SecureAttention: true}}
	}
	return nil
}

// parseInputScript reads --input: events separated by ";":
//
//	click:X,Y        left click at the remote display's X,Y
//	move:X,Y
//	key:SCAN[,SCAN]  press the scan codes in order, release them in reverse
//	text:TEXT        type Unicode text
//	sas              Ctrl+Alt+Del
func parseInputScript(s string) ([]screen.InputEvent, error) {
	var out []screen.InputEvent
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kind, arg, _ := strings.Cut(part, ":")
		switch kind {
		case "click", "move":
			var x, y int
			if _, err := fmt.Sscanf(arg, "%d,%d", &x, &y); err != nil {
				return nil, fmt.Errorf("%s: want X,Y", part)
			}
			out = append(out, screen.InputEvent{Mouse: &screen.MouseEvent{X: x, Y: y}})
			if kind == "click" {
				out = append(out,
					screen.InputEvent{Mouse: &screen.MouseEvent{X: x, Y: y, Button: screen.ButtonLeft, Down: true}},
					screen.InputEvent{Mouse: &screen.MouseEvent{X: x, Y: y, Button: screen.ButtonLeft}})
			}
		case "key":
			var scans []uint16
			for _, f := range strings.Split(arg, ",") {
				v, err := strconv.ParseUint(strings.TrimSpace(f), 0, 16)
				if err != nil {
					return nil, fmt.Errorf("%s: %v", part, err)
				}
				scans = append(scans, uint16(v))
			}
			for _, c := range scans {
				out = append(out, screen.InputEvent{Key: &screen.KeyEvent{Scan: c, Down: true}})
			}
			for i := len(scans) - 1; i >= 0; i-- {
				out = append(out, screen.InputEvent{Key: &screen.KeyEvent{Scan: scans[i]}})
			}
		case "text":
			out = append(out, screen.InputEvent{Text: arg})
		case "sas":
			out = append(out, screen.InputEvent{SAS: true})
		default:
			return nil, fmt.Errorf("unknown event %q", part)
		}
	}
	return out, nil
}
