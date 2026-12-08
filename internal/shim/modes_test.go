package shim

import (
	"bytes"
	"strings"
	"testing"

	"longarm/internal/attach"
)

const mark = attach.ModesMark

func TestModes(t *testing.T) {
	for _, tc := range []struct{ name, out, want string }{
		{"none", "hello \x1b[1;31mred\x1b[0m\r\n", ""},
		{"claude code", "\x1b[?2004h\x1b[?1004h\x1b[?1002h\x1b[?1006h\x1b[?25l", "\x1b[?25l\x1b[?1002h\x1b[?1006h\x1b[?1004h\x1b[?2004h"},
		{"several in one", "\x1b[?1049;1;1000;1006h\x1b=", "\x1b[?1049h\x1b[?1h\x1b=\x1b[?1000h\x1b[?1006h"},
		{"set then reset", "\x1b[?1003h\x1b[?1006h\x1b[?2004h\x1b[?1003l\x1b[?1006l\x1b[?2004l", ""},
		{"one mouse mode at a time", "\x1b[?1000h\x1b[?1003h", "\x1b[?1003h"},
		{"resetting another ends it", "\x1b[?1002h\x1b[?1000l", ""},
		{"alt screen left", "\x1b[?1049h\x1b[?1049l\x1b[?7l", "\x1b[?7l"},
		{"full reset", "\x1b[?1000h\x1b[?1h\x1bc", ""},
		// DECSTR as xterm.js's: the mouse and the screen stay
		{"soft reset", "\x1b[?1049h\x1b[?1h\x1b=\x1b[?1000h\x1b[?1004h\x1b[?2004h\x1b[?25l\x1b[!p", "\x1b[?1049h\x1b[?1000h"},
		{"not private", "\x1b[4h\x1b[20h", ""},
		{"an intermediate: not DECSET", "\x1b[?1002;1006$h\x1b[?2004$h", ""},
		{"a sub-parameter: not DECSET", "\x1b[?1002:1h", ""},
		// xterm.js has no 1005 / 1015 encodings
		{"unsupported encodings", "\x1b[?1006h\x1b[?1015l\x1b[?1005h", "\x1b[?1006h"},
		{"inside a title", "\x1b]0;[?1000h\x07\x1b]2;[?2004h\x1b\\", ""},
		{"after a title", "\x1b]0;t\x1b\\\x1b[?2004h", "\x1b[?2004h"},
		{"BEL doesn't end a DCS", "\x1bPq\x07[?1000h\x1b\\\x1b[?2004h", "\x1b[?2004h"},
		{"a long list", "\x1b[?" + strings.Repeat("1;", 40) + "1000h", "\x1b[?1h\x1b[?1000h"},
		{"aborted", "\x1b[?10\x1800h", ""},
		{"charset", "\x1b(0q\x1b(B\x1b[?1000h", "\x1b[?1000h"},
	} {
		// in one piece and byte by byte (a sequence split across reads)
		var whole, split modes
		whole.write([]byte(tc.out))
		for i := range len(tc.out) {
			split.write([]byte{tc.out[i]})
		}
		if got := string(whole.prefix()); got != mark+tc.want {
			t.Errorf("%s: prefix %q, want %q", tc.name, got, mark+tc.want)
		}
		if got := string(split.prefix()); got != mark+tc.want {
			t.Errorf("%s (byte by byte): prefix %q, want %q", tc.name, got, mark+tc.want)
		}
	}
}

// replay attaches a client to h with the replay: what it gets first.
func replay(t *testing.T, h *hub) string {
	t.Helper()
	c := &client{out: make(chan frame, 4)}
	if !h.add(c, true) {
		t.Fatal("not added")
	}
	f := <-c.out
	if f.typ != attach.Output {
		t.Fatalf("frame %q", f.typ)
	}
	return string(f.data)
}

// Modes set once, by output that has left the ring since, are restored
// at the replay's start (Claude Code's mouse reporting).
func TestReplayRestoresModes(t *testing.T) {
	h := &hub{clients: map[*client]struct{}{}}
	if got := replay(t, h); got != mark { // nothing yet: the mark all the same
		t.Fatalf("replay %q", got)
	}
	h.output([]byte("\x1b[?1049h\x1b[?1002h\x1b[?1006h"))
	if got := replay(t, h); got != mark+"\x1b[?1049h\x1b[?1002h\x1b[?1006h" { // still in the ring: as it was
		t.Fatalf("replay %q", got)
	}
	line := bytes.Repeat([]byte("x"), 1000)
	for range Scrollback/len(line) + 2 {
		h.output(line)
	}
	modes := mark + "\x1b[?1049h\x1b[?1002h\x1b[?1006h"
	got := replay(t, h)
	if !strings.HasPrefix(got, modes+"xxx") || len(got) != Scrollback+len(modes) {
		t.Fatalf("replay starts %q (%d bytes)", got[:min(len(got), 60)], len(got))
	}
	// the program turns the mouse off; then that leaves the ring too
	h.output([]byte("\x1b[?1002l"))
	for range Scrollback/len(line) + 2 {
		h.output(line)
	}
	if got := replay(t, h); !strings.HasPrefix(got, mark+"\x1b[?1049h\x1b[?1006hxxx") { // the encoding stays set
		t.Fatalf("replay starts %q", got[:60])
	}
}

// A sequence the ring's start cuts goes with it: the replay starts with
// text, not the tail of a sequence; and its mode counts.
func TestReplayCutSequence(t *testing.T) {
	h := &hub{clients: map[*client]struct{}{}}
	h.output([]byte("\x1b[?2004h"))
	h.output(bytes.Repeat([]byte("y"), Scrollback-len("\x1b[?2004h")-4)) // the ring is full but 4 bytes
	// 4 bytes leave: "\x1b[?2", the rest of that sequence with them
	h.output([]byte("\x1b[?1000h"))
	h.output([]byte("\x1b[?1006hz"))
	got := replay(t, h)
	if !strings.HasPrefix(got, mark+"\x1b[?2004hyyy") {
		t.Fatalf("replay starts %q", got[:40])
	}
	if !strings.HasSuffix(got, "y\x1b[?1000h\x1b[?1006hz") {
		t.Fatalf("replay ends %q", got[len(got)-30:])
	}
	// one write bigger than the ring, cutting a sequence
	h.output(append([]byte("\x1b[?1004h\x1b[?1h"), bytes.Repeat([]byte("w"), Scrollback-9)...))
	got = replay(t, h)
	modes := mark + "\x1b[?1000h\x1b[?1006h\x1b[?1004h\x1b[?2004h"
	if !strings.HasPrefix(got, modes+"\x1b[?1hwww") || len(got) != len(modes)+Scrollback-4 {
		t.Fatalf("replay %q ... %q", got[:60], got[len(got)-20:])
	}
	// a long OSC 52 (a copy) cut: none of its payload shows as text
	h = &hub{clients: map[*client]struct{}{}}
	h.output([]byte("\x1b[?2004h\x1b]52;c;"))
	h.output(bytes.Repeat([]byte("A"), Scrollback-100))
	h.output([]byte("\x07after"))
	h.output(bytes.Repeat([]byte("v"), 200)) // the OSC's start leaves the ring
	if got = replay(t, h); got != mark+"\x1b[?2004hafter"+strings.Repeat("v", 200) {
		t.Fatalf("replay starts %q", got[:60])
	}
}
