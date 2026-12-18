package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"longarm/internal/rdesk/quality"
	pb "longarm/proto/longarm/v1"
)

// The desktop for the native viewer (docs/mobile.md "the remote desktop:
// native"): RemoteDesktop.Stream as `longarm desktop` uses it, with the
// frames handed to the app's decoder (VideoToolbox, MediaCodec) as they
// come - H.264 access units, Annex B - and its input sent on. The viewer
// acks each frame it showed (the worker's flow control); a session switch
// on the worker (its agent moves to another console session) is followed
// by a new stream.

// DesktopEvents is the viewer's side: called on the stream's goroutine.
type DesktopEvents interface {
	// Started: a new picture (size, codec "h264"): the next frame is a key
	// frame. displays: how many the worker has.
	Started(width, height int, codec string, displays int)
	Frame(data []byte, key bool, seq uint64)
	// Cursor moved or changed; shape (BGRA, w×h, hot spot) when it changed.
	Cursor(x, y int, visible bool, shapeID uint64, w, h, hotX, hotY int, bgra []byte)
	// Quality: the picture quality in force, after Started (the worker's
	// DesktopStarted: the preset asked for, auto's level now, the frame
	// rate and bitrate); preset "" from a worker without quality presets.
	Quality(preset, level string, fps, kbps int)
	// Info: the desktop's settings as JSON (DesktopInfo), after Started and
	// when an option changed - for the viewer's settings sheet.
	Info(json string)
	// Stats: every second while the stream runs - bytes per second, bytes in
	// all since it opened, seconds since then, frames in the last second
	// (the stream's own messages: what the network adds isn't counted).
	Stats(bytesPerSec, totalBytes int64, seconds, fps int)
	// Note: something to show for a while ("UAC prompt…", a session switch).
	Note(text string)
	// Ended: the stream is over ("" when closed by Close).
	Ended(err string)
}

// DesktopOptions: what the viewer asks for.
type DesktopOptions struct {
	Display     int
	MaxFPS      int    // 0: 30
	BitrateKbps int    // 0: the worker's choice
	Quality     string // a preset (internal/rdesk/quality): "auto" follows the link
	ViewOnly    bool
}

// Desktop is an open desktop stream.
type Desktop struct {
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	st     pb.RemoteDesktop_StreamClient
	closed atomic.Bool
	preset string // the quality asked for last (a new stream starts with it); under mu
	maxH   int    // the limits over it (prefs deskHeight, deskKbps; 0: none); under mu
	kbps   int
	worker string
	info   DesktopInfo // the settings as last told (Info); under mu
	// opts: the privacy options last in force (a reconnect starts with
	// them, not with a re-read of the prefs); under mu
	opts *pb.DesktopOptions
}

// DesktopInfo: what the viewer's settings sheet shows (Info's JSON).
type DesktopInfo struct {
	Displays []DesktopDisplayInfo `json:"displays"`
	Display  int                  `json:"display"` // the index shown
	Can      []string             `json:"can"`     // what the worker can ("quality", "privacy", ...)
	Options  map[string]bool      `json:"options"` // privacy, lock_on_leave
	Quality  string               `json:"quality"` // the preset asked for
	Level    string               `json:"level"`   // auto's level now
	Presets  [][2]string          `json:"presets"` // name, label
	OS       string               `json:"os"`      // the worker's (NodeInfo.os): the bar's system shortcuts
	// the limits asked for, over the quality: lines, kbit/s (0: none; the
	// worker can "limits")
	MaxHeight int `json:"maxHeight"`
	MaxKbps   int `json:"maxKbps"`
}

type DesktopDisplayInfo struct {
	Index  int    `json:"index"`
	Name   string `json:"name"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// tell changes the settings under mu and sends them (Info).
func (d *Desktop) tell(ev DesktopEvents, change func(*DesktopInfo)) {
	d.mu.Lock()
	if d.info.Options == nil {
		d.info.Options = map[string]bool{}
	}
	change(&d.info)
	d.info.Presets = d.info.Presets[:0]
	for _, p := range quality.Presets() {
		d.info.Presets = append(d.info.Presets, [2]string{p, quality.Label(p)})
	}
	b, _ := json.Marshal(d.info)
	d.mu.Unlock()
	ev.Info(string(b))
}

// options copies the options set in o into the names' map.
func options(o *pb.DesktopOptions, into map[string]bool) {
	if o.Privacy != nil {
		into["privacy"] = o.GetPrivacy()
	}
	if o.LockOnLeave != nil {
		into["lock_on_leave"] = o.GetLockOnLeave()
	}
	if o.VirtualDisplay != nil {
		into["virtual_display"] = o.GetVirtualDisplay()
	}
	if o.ScreenOff != nil {
		into["screen_off"] = o.GetScreenOff()
	}
	if o.Sound != nil {
		into["sound"] = o.GetSound()
	}
}

// OpenDesktop opens a worker's desktop (one of the user's own, on the
// selected hub - and on that hub when it reconnects, whatever is selected
// by then).
func (c *Core) OpenDesktop(worker string, o DesktopOptions, ev DesktopEvents) (*Desktop, error) {
	hub := c.selected()
	ctx, cancel := context.WithCancel(context.Background())
	if o.MaxFPS <= 0 {
		o.MaxFPS = 30
	}
	if err := quality.Valid(o.Quality); err != nil {
		cancel()
		return nil, err
	}
	d := &Desktop{ctx: ctx, cancel: cancel, preset: o.Quality, worker: worker}
	d.maxH, d.kbps = c.limits()
	d.info.OS, d.info.MaxHeight, d.info.MaxKbps = c.workerOS(hub, worker), d.maxH, d.kbps
	var total, frames atomic.Int64 // what the stream brought, for Stats
	go func() {
		start := time.Now()
		t := time.NewTicker(time.Second)
		defer t.Stop()
		var lastTotal, lastFrames int64
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				tt, ff := total.Load(), frames.Load()
				ev.Stats(tt-lastTotal, tt, int(time.Since(start).Seconds()), int(ff-lastFrames))
				lastTotal, lastFrames = tt, ff
			}
		}
	}()
	// The privacy options last in force there (prefs, read once): the first
	// session starts with them - on before the first picture, as the worker
	// applies them before it captures - a reconnect with those in force.
	var saved *pb.DesktopOptions
	if !o.ViewOnly {
		saved = c.savedDesktopOptions(hub, worker)
	}
	var workerCan []string             // DesktopStarted.can (the receiving goroutine's)
	var canKnown bool                  // a Started came
	var pendingOpts *pb.DesktopOptions // options reported before it
	open := func() (pb.RemoteDesktop_StreamClient, error) {
		d.mu.Lock()
		start := &pb.DesktopStart{Display: int32(o.Display), Codecs: []string{"h264"}, MaxFps: int32(o.MaxFPS),
			BitrateKbps: int32(o.BitrateKbps), ViewOnly: o.ViewOnly}
		if !o.ViewOnly {
			start.Options = d.opts
			if start.Options == nil {
				start.Options = saved
			}
		}
		start.Quality = d.qualityLocked()
		d.mu.Unlock()
		cn, err := c.conn(ctx, hub, worker) // a new one after Reconnect or a lost link
		if err != nil {
			return nil, err
		}
		st, err := cn.RemoteDesktop().Stream(ctx, grpc.WaitForReady(true))
		if err == nil {
			err = st.Send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Start{Start: start}})
		}
		return st, err
	}
	st, err := open()
	if err != nil {
		cancel()
		c.forget(hub, worker, err)
		return nil, err
	}
	d.st = st
	c.desks.Store(d, ev)
	go func() {
		defer c.desks.Delete(d)
		var switching bool
		for {
			d.mu.Lock()
			cur := d.st
			d.mu.Unlock()
			m, err := cur.Recv()
			if err == nil {
				total.Add(int64(proto.Size(m)))
				if _, ok := m.Msg.(*pb.DesktopServerMessage_Frame); ok {
					frames.Add(1)
				}
			}
			if err != nil && ctx.Err() == nil && (switching || lost(err)) {
				// A session switch (the agent comes up in the new session),
				// or the connection went (the phone locked, another network,
				// Reconnect): a new stream, for a couple of minutes.
				if !switching {
					ev.Note("reconnecting to " + worker + "…")
				}
				c.forget(hub, worker, err)
				ok := false
				for i := 0; i < 60 && ctx.Err() == nil && !ok; i++ {
					time.Sleep(min(time.Duration(i+1)*time.Second, 3*time.Second))
					ns, oerr := open()
					if oerr != nil {
						err = oerr
						c.forget(hub, worker, oerr)
						continue
					}
					d.mu.Lock()
					d.st = ns
					d.mu.Unlock()
					ok = true
				}
				switching = false
				if ok {
					continue
				}
			}
			if err != nil {
				msg := ""
				if !errors.Is(err, io.EOF) && ctx.Err() == nil {
					msg = err.Error()
					c.forget(hub, worker, err)
				}
				ev.Ended(msg)
				return
			}
			switch v := m.Msg.(type) {
			case *pb.DesktopServerMessage_Started:
				s := v.Started
				ev.Started(int(s.Width), int(s.Height), s.Codec, len(s.Displays))
				ev.Quality(s.Quality, s.QualityLevel, int(s.Fps), int(s.BitrateKbps))
				d.tell(ev, func(i *DesktopInfo) {
					i.Displays = i.Displays[:0]
					for _, x := range s.Displays {
						i.Displays = append(i.Displays, DesktopDisplayInfo{int(x.Index), x.Name, int(x.Width), int(x.Height)})
					}
					i.Display = int(s.GetDisplay().GetIndex())
					i.Can = s.Can
					i.Quality, i.Level = s.Quality, s.QualityLevel
				})
				// What the worker can do: only those options are kept (its
				// first report of them came before this).
				workerCan, canKnown = s.Can, true
				if pendingOpts != nil {
					c.rememberDesktopOptions(hub, worker, supportedPrivacy(pendingOpts, workerCan))
					pendingOpts = nil
				}
			case *pb.DesktopServerMessage_Frame:
				f := v.Frame
				if len(f.Data) > 0 {
					ev.Frame(f.Data, f.Key, f.Seq)
				} else {
					d.Ack(f.Seq) // a JPEG tile frame (not asked for): nothing to show
				}
			case *pb.DesktopServerMessage_Cursor:
				k := v.Cursor
				ev.Cursor(int(k.X), int(k.Y), k.Visible, k.ShapeId, int(k.Width), int(k.Height), int(k.HotX), int(k.HotY), k.Bgra)
			case *pb.DesktopServerMessage_State:
				s := v.State
				if s.GetOptions() != nil {
					d.tell(ev, func(i *DesktopInfo) { options(s.GetOptions(), i.Options) })
					if !o.ViewOnly {
						in := s.GetOptions()
						d.mu.Lock()
						if d.opts == nil {
							d.opts = &pb.DesktopOptions{}
						}
						if in.Privacy != nil {
							d.opts.Privacy = in.Privacy
						}
						if in.LockOnLeave != nil {
							d.opts.LockOnLeave = in.LockOnLeave
						}
						if in.ScreenOff != nil {
							d.opts.ScreenOff = in.ScreenOff
						}
						d.mu.Unlock()
						if canKnown {
							c.rememberDesktopOptions(hub, worker, supportedPrivacy(in, workerCan))
						} else {
							pendingOpts = in
						}
					}
				}
				switch {
				case s.SwitchingSession:
					switching = true
					ev.Note(s.Note)
				case s.SecureHidden:
					ev.Note("the worker shows a secure screen (UAC prompt or lock screen) this connection can't see")
				case s.Note != "" && s.GetOptions() == nil:
					ev.Note(s.Note)
				}
			}
		}
	}()
	return d, nil
}

// lost: the stream ended with its connection (not refused, not ended by
// the worker): worth a new one.
func lost(err error) bool {
	switch status.Code(err) {
	case codes.Unavailable, codes.Canceled, codes.DeadlineExceeded, codes.Aborted, codes.Unknown, codes.Internal:
		return true
	}
	return false
}

func (d *Desktop) send(m *pb.DesktopClientMessage) {
	if d.closed.Load() {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.st.Send(m)
}

// Ack: the frame seq is on the screen.
func (d *Desktop) Ack(seq uint64) {
	d.send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Ack{Ack: seq}})
}

// Keyframe asks for a key frame (the decoder lost its state).
func (d *Desktop) Keyframe() {
	d.send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Keyframe{Keyframe: true}})
}

func (d *Desktop) input(in *pb.DesktopInput) {
	d.send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Input{Input: in}})
}

// Mouse: the pointer at x, y (the display's pixels); button 0 a move, 1
// left, 2 middle, 3 right, pressed or released.
func (d *Desktop) Mouse(x, y, button int, down bool) {
	d.input(&pb.DesktopInput{Event: &pb.DesktopInput_Mouse{Mouse: &pb.DesktopMouse{X: int32(x), Y: int32(y), Button: int32(button), Down: down}}})
}

// Wheel scrolls: notches × 120, positive up / right.
func (d *Desktop) Wheel(dx, dy int) {
	d.input(&pb.DesktopInput{Event: &pb.DesktopInput_Mouse{Mouse: &pb.DesktopMouse{WheelX: int32(dx), WheelY: int32(dy)}}})
}

// Key presses or releases a PC/AT set-1 scan code (0xE0xx: extended).
func (d *Desktop) Key(scan int, down bool) {
	d.input(&pb.DesktopInput{Event: &pb.DesktopInput_Key{Key: &pb.DesktopKey{Scan: uint32(scan), Down: down}}})
}

// Text types Unicode text (the soft keyboard, IMEs, paste).
func (d *Desktop) Text(s string) {
	d.input(&pb.DesktopInput{Event: &pb.DesktopInput_Text{Text: s}})
}

// SetQuality asks for another picture quality (a preset; the worker
// starts a new picture: Started, Quality).
func (d *Desktop) SetQuality(preset string) error {
	if err := quality.Valid(preset); err != nil {
		return err
	}
	d.mu.Lock()
	d.preset = preset
	q := d.qualityLocked()
	d.mu.Unlock()
	d.send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Quality{Quality: q}})
	return nil
}

// qualityLocked is what the worker is asked for: the preset and the
// limits (each message sets both). nil: neither.
func (d *Desktop) qualityLocked() *pb.DesktopQuality {
	if d.preset == "" && d.maxH == 0 && d.kbps == 0 {
		return nil
	}
	return &pb.DesktopQuality{Preset: d.preset, MaxHeight: int32(d.maxH), MaxKbps: int32(d.kbps)}
}

// setLimits asks for other limits (a new picture follows: Started).
func (d *Desktop) setLimits(ev DesktopEvents, maxH, kbps int) {
	d.mu.Lock()
	if d.maxH == maxH && d.kbps == kbps {
		d.mu.Unlock()
		return
	}
	d.maxH, d.kbps = maxH, kbps
	q := d.qualityLocked()
	d.mu.Unlock()
	if q == nil {
		q = &pb.DesktopQuality{}
	}
	d.send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Quality{Quality: q}})
	d.tell(ev, func(i *DesktopInfo) { i.MaxHeight, i.MaxKbps = maxH, kbps })
}

// The limits' prefs: the picture's lines at most, kbit/s at most (none:
// no limit). The page's settings sheet sets them; they're kept for every
// desktop.
const (
	prefDeskHeight = "deskHeight"
	prefDeskKbps   = "deskKbps"
)

// limits are the prefs' (0: none).
func (c *Core) limits() (maxH, kbps int) {
	c.prefsMu.Lock()
	p := c.loadPrefs()
	c.prefsMu.Unlock()
	return limitsOf(p)
}

func limitsOf(p map[string]string) (maxH, kbps int) {
	maxH, _ = strconv.Atoi(p[prefDeskHeight])
	kbps, _ = strconv.Atoi(p[prefDeskKbps])
	return max(maxH, 0), max(kbps, 0)
}

// limitsChanged: the prefs p changed them; to the open desktops.
func (c *Core) limitsChanged(p map[string]string) {
	maxH, kbps := limitsOf(p)
	c.desks.Range(func(k, v any) bool {
		go k.(*Desktop).setLimits(v.(DesktopEvents), maxH, kbps)
		return true
	})
}

// SetOption turns a desktop option on or off: "privacy" (the worker's own
// screen shows black), "lock_on_leave" (it locks when this viewer leaves),
// "screen_off" (its monitors off: a virtual display alone there).
func (d *Desktop) SetOption(name string, on bool) error {
	o := &pb.DesktopOptions{}
	switch name {
	case "privacy":
		o.Privacy = &on
	case "lock_on_leave":
		o.LockOnLeave = &on
	case "screen_off":
		o.ScreenOff = &on
	default:
		return fmt.Errorf("no option %q", name)
	}
	d.send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Options{Options: o}})
	return nil
}

// SetVirtualDisplay adds a virtual display of w×h physical pixels to the
// worker and shows it (the worker can "virtual_display": the Longarm
// Desktop service on Windows 10 2004+), another size when it has one (at
// once when that's its size turned sideways), or takes it away (on
// false). It goes when the viewer leaves.
func (d *Desktop) SetVirtualDisplay(on bool, w, h int) {
	d.send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_VirtualDisplay{VirtualDisplay: &pb.DesktopVirtualDisplay{On: on, Width: int32(w), Height: int32(h)}}})
}

// virtualDisplay: POST /mapi/desktop/vdisplay?worker=W {on, width, height}
// - the bar's Screen page: to the worker's open desktop (the native viewer
// has it; the page asks the core, as for the limits).
func (c *Core) virtualDisplay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On     bool `json:"on"`
		Width  int  `json:"width"`
		Height int  `json:"height"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	worker := r.URL.Query().Get("worker")
	n := 0
	c.desks.Range(func(k, _ any) bool {
		if d := k.(*Desktop); d.worker == worker {
			d.SetVirtualDisplay(req.On, req.Width, req.Height)
			n++
		}
		return true
	})
	if n == 0 {
		http.Error(w, "no open desktop of "+worker, http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// SwitchDisplay shows another of the worker's displays (DesktopInfo's
// index; a new picture follows: Started).
func (d *Desktop) SwitchDisplay(index int) {
	d.send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_SwitchDisplay{SwitchDisplay: int32(index)}})
}

// Lock locks the worker's session (Windows: Win+L can't be pressed from
// here; the worker can "lock").
func (d *Desktop) Lock() error {
	if d.closed.Load() {
		return errors.New("the desktop is closed")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st.Send(&pb.DesktopClientMessage{Msg: &pb.DesktopClientMessage_Input{Input: &pb.DesktopInput{Event: &pb.DesktopInput_Lock{Lock: true}}}})
}

// lockDesktop: POST /mapi/desktop/lock?worker=W - the bar's Lock, to the
// worker's open desktop (as the virtual display: no native message).
func (c *Core) lockDesktop(w http.ResponseWriter, r *http.Request) {
	worker := r.URL.Query().Get("worker")
	n := 0
	var err error
	c.desks.Range(func(k, _ any) bool {
		if d := k.(*Desktop); d.worker == worker {
			n++
			if e := d.Lock(); e != nil { // not sent (reconnecting): say so, not "locked"
				err = e
			}
		}
		return true
	})
	if n == 0 {
		http.Error(w, "no open desktop of "+worker, http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "not sent: "+err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// SecureAttention sends Ctrl+Alt+Del.
func (d *Desktop) SecureAttention() {
	d.input(&pb.DesktopInput{Event: &pb.DesktopInput_SecureAttention{SecureAttention: true}})
}

// Close ends the stream (Ended("") follows).
func (d *Desktop) Close() {
	if d.closed.Swap(true) {
		return
	}
	d.cancel()
}

// workerOS: the worker's OS as its hub lists it ("" before the list came).
func (c *Core) workerOS(hub, worker string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range c.stateLocked(hub).nodes {
		if n.GetName() == worker {
			return n.GetOs()
		}
	}
	return ""
}
