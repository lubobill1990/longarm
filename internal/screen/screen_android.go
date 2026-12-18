//go:build android

package screen

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// Android: the picture comes from screenrecord, which encodes H.264 with
// the phone's own encoder (an EncodedSource), the input goes into the
// touchscreen's evdev device and a uhid keyboard (input_android.go). Both
// need the shell user's rights (longarmd started through adb or wireless
// debugging): an app's process may do neither.

const screenrecord = "/system/bin/screenrecord"

func available() string {
	if _, err := os.Stat(screenrecord); err != nil {
		return "this Android has no screenrecord"
	}
	if u := os.Getuid(); u != 0 && u != 2000 {
		return "the screen of an Android phone can be shown only by a longarmd started as the shell user (adb or wireless debugging), not by an app"
	}
	return ""
}

// androidDisplay is the screen as the phone shows it now: its size in the
// current rotation, the rotation (0-3, quarter turns), and the panel's own
// size (unturned): larger when the display size is set lower (wm size, a
// "screen resolution" setting).
type androidDisplay struct{ w, h, rot, pw, ph int }

var (
	dispMu   sync.Mutex
	dispLast androidDisplay
	dispAt   time.Time
	curRe    = regexp.MustCompile(`cur=(\d+)x(\d+)`)
	initRe   = regexp.MustCompile(`init=(\d+)x(\d+)`)
	rotRe    = regexp.MustCompile(`mRotation=(\d)`)
)

// currentDisplay asks the window manager (dumpsys, ~20 ms) at most once a
// maxAge.
func currentDisplay(maxAge time.Duration) (androidDisplay, error) {
	dispMu.Lock()
	defer dispMu.Unlock()
	if !dispAt.IsZero() && time.Since(dispAt) < maxAge {
		return dispLast, nil
	}
	out, err := exec.Command("dumpsys", "window", "displays").Output()
	if err != nil {
		return androidDisplay{}, fmt.Errorf("dumpsys window: %w", err)
	}
	m := curRe.FindSubmatch(out)
	if m == nil {
		return androidDisplay{}, errors.New("dumpsys window: no display size")
	}
	var d androidDisplay
	d.w, _ = strconv.Atoi(string(m[1]))
	d.h, _ = strconv.Atoi(string(m[2]))
	if r := rotRe.FindSubmatch(out); r != nil {
		d.rot = int(r[1][0] - '0')
	}
	if i := initRe.FindSubmatch(out); i != nil {
		d.pw, _ = strconv.Atoi(string(i[1]))
		d.ph, _ = strconv.Atoi(string(i[2]))
	}
	dispLast, dispAt = d, time.Now()
	return d, nil
}

// Displays lists the phone's built-in display.
func Displays() ([]Display, error) {
	d, err := currentDisplay(time.Second)
	if err != nil {
		return nil, err
	}
	return []Display{{Name: "Screen", W: d.w, H: d.h}}, nil
}

func openSource(display int) (Source, error) {
	if why := available(); why != "" {
		return nil, errors.New(why)
	}
	if display != 0 {
		return nil, fmt.Errorf("no display %d", display)
	}
	d, err := currentDisplay(0)
	if err != nil {
		return nil, err
	}
	s := &recordSource{disp: d, chunks: make(chan []byte, 16), ended: make(chan struct{}, 1), done: make(chan struct{})}
	return s, nil
}

// recordSource runs screenrecord (again when it stops: it records 3
// minutes at most, and a key frame is a new recording) and cuts its
// output into access units.
type recordSource struct {
	disp       androidDisplay
	w, h, rate int
	chunks     chan []byte   // screenrecord's output; nil: a new recording begins
	ended      chan struct{} // a recording ended
	done       chan struct{}
	closeOnce  sync.Once

	mu     sync.Mutex
	proc   *exec.Cmd
	asked  bool  // ForceKeyframe ended the recording
	failed error // how the last recording ended
	lost   bool  // the source is lost (rotation, screenrecord fails)
	split  auSplitter
	cur    []byte // what AU returns
}

func (s *recordSource) Display() Display { return Display{Name: "Screen", W: s.disp.w, H: s.disp.h} }
func (s *recordSource) Size() (int, int) { return s.disp.w, s.disp.h }
func (s *recordSource) Frame() []byte    { return nil }
func (s *recordSource) Cursor() Cursor   { return Cursor{} }

func (s *recordSource) Start(w, h, bitrate int) error {
	s.w, s.h, s.rate = w, h, bitrate
	if err := s.record(); err != nil {
		return err
	}
	go s.run()
	return nil
}

// record starts one screenrecord.
func (s *recordSource) record() error {
	c := exec.Command(screenrecord, "--output-format=h264",
		"--size", fmt.Sprintf("%dx%d", s.w, s.h), "--bit-rate", strconv.Itoa(s.rate), "-")
	out, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	c.Stderr = &stderr
	if err := c.Start(); err != nil {
		return fmt.Errorf("screenrecord: %w", err)
	}
	s.mu.Lock()
	s.proc = c
	s.mu.Unlock()
	select {
	case s.chunks <- nil:
	case <-s.done:
	}
	go func() {
		for {
			b := make([]byte, 64<<10)
			n, err := out.Read(b)
			if n > 0 {
				select {
				case s.chunks <- b[:n]:
				case <-s.done:
				}
			}
			if err != nil {
				break
			}
		}
		err := c.Wait()
		if err != nil && stderr.Len() > 0 {
			err = fmt.Errorf("%v: %s", err, bytes.TrimSpace(stderr.Bytes()))
		}
		s.mu.Lock()
		if s.proc == c {
			s.proc, s.failed = nil, err
		}
		s.mu.Unlock()
		select {
		case s.ended <- struct{}{}:
		default:
		}
	}()
	return nil
}

// run starts the next recording when one ends and watches the rotation
// (a turned phone is a new picture: the source is lost).
func (s *recordSource) run() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	fast := 0
	started := time.Now()
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
		case <-s.ended:
		}
		if d, err := currentDisplay(0); err == nil && d != s.disp {
			s.lose()
			return
		}
		s.mu.Lock()
		running, asked, failed := s.proc != nil, s.asked, s.failed
		s.asked = false
		s.mu.Unlock()
		if running {
			continue
		}
		// Ended: a key frame asked for, the time limit, or a failure (one
		// that ends at once, again and again, loses the source).
		if !asked && time.Since(started) < 3*time.Second {
			if fast++; fast >= 3 {
				s.mu.Lock()
				s.failed = fmt.Errorf("screenrecord keeps stopping: %v", failed)
				s.mu.Unlock()
				s.lose()
				return
			}
		} else {
			fast = 0
		}
		started = time.Now()
		if err := s.record(); err != nil {
			s.lose()
			return
		}
	}
}

func (s *recordSource) lose() {
	s.mu.Lock()
	s.lost = true
	s.mu.Unlock()
}

func (s *recordSource) ForceKeyframe() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != nil && s.proc.Process != nil && !s.asked {
		s.asked = true
		s.proc.Process.Kill() // run starts a new recording: SPS, PPS, IDR
	}
}

func (s *recordSource) AU() []byte {
	au := s.cur
	s.cur = nil
	return au
}

// idle is how long the output pauses before what came is taken as whole
// (screenrecord writes each access unit at once).
const idle = 4 * time.Millisecond

func (s *recordSource) Next(timeout time.Duration) (bool, error) {
	s.mu.Lock()
	lost := s.lost
	s.mu.Unlock()
	if lost {
		return false, ErrAccessLost
	}
	if au, ok := s.split.next(); ok {
		s.cur = au
		return true, nil
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	var pause <-chan time.Time
	for {
		select {
		case b := <-s.chunks:
			if b == nil { // a new recording
				s.split.reset()
				continue
			}
			s.split.write(b)
			pause = time.After(idle)
			continue
		case <-pause:
			s.split.flush()
			pause = nil
		case <-deadline.C:
			deadline.Reset(idle) // a pause still to wait for
			if pause == nil {
				return false, nil
			}
			continue
		}
		if au, ok := s.split.next(); ok {
			s.cur = au
			return true, nil
		}
	}
}

func (s *recordSource) Close() {
	s.closeOnce.Do(func() {
		close(s.done)
		s.mu.Lock()
		if s.proc != nil && s.proc.Process != nil {
			s.proc.Process.Kill()
		}
		s.proc = nil
		s.mu.Unlock()
	})
}

func newH264Encoder(EncoderOptions) (VideoEncoder, error) { return nil, ErrUnsupported }
func newH264Decoder(int, int) (VideoDecoder, error)       { return nil, ErrUnsupported }
func runViewer(ViewerOptions) error                       { return ErrUnsupported }

const canView = false
