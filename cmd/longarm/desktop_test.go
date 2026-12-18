package main

import (
	"io"
	"strings"
	"testing"
	"time"

	"longarm/internal/devbox"
	pb "longarm/proto/longarm/v1"
)

var testBoxes = []devbox.DevBox{
	{Name: "arm1", ProjectName: "Proj1", PowerState: "Running"},
	{Name: "arm2", ProjectName: "Proj1", PowerState: "Running"},
	{Name: "arm1", ProjectName: "Other", PowerState: "Stopped"},
}

func TestChooseDevBox(t *testing.T) {
	st := &desktopStore{Workers: map[string]desktopLink{
		"w-a": {DevCenter: "dc1", Project: "Proj1", DevBox: "arm1", URL: "ms-avd:connect?a"},
		"w-b": {DevCenter: "dc1", Project: "Other", DevBox: "arm1", URL: "ms-avd:connect?b"},
	}}
	pick := func(worker, want string, pick bool, input string, tty bool) (devbox.DevBox, error) {
		return chooseDevBox(testBoxes, st, worker, "dc1", want, pick, devbox.Facts{}, strings.NewReader(input), io.Discard, tty)
	}
	// The only Dev Box no other worker has.
	if b, err := pick("w-c", "", false, "", false); err != nil || b.Name != "arm2" {
		t.Fatalf("only free: %+v, %v", b, err)
	}
	// --pick asks even then; without a terminal it can't.
	if _, err := pick("w-c", "", true, "", false); err == nil || !strings.Contains(err.Error(), "--devbox") {
		t.Fatalf("no tty: %v", err)
	}
	if b, err := pick("w-c", "", true, "3\n", true); err != nil || b.ProjectName != "Other" {
		t.Fatalf("chosen: %+v, %v", b, err)
	}
	for _, in := range []string{"0\n", "4\n", "x\n", ""} {
		if _, err := pick("w-c", "", true, in, true); err == nil {
			t.Errorf("input %q accepted", in)
		}
	}
	// --devbox: by name, ambiguous names need the project.
	if b, err := pick("w-c", "ARM2", false, "", false); err != nil || b.Name != "arm2" {
		t.Fatalf("by name: %+v, %v", b, err)
	}
	if _, err := pick("w-c", "arm1", false, "", false); err == nil || !strings.Contains(err.Error(), "several projects") {
		t.Fatalf("ambiguous: %v", err)
	}
	if b, err := pick("w-c", "other/arm1", false, "", false); err != nil || b.ProjectName != "Other" {
		t.Fatalf("project/name: %+v, %v", b, err)
	}
	if _, err := pick("w-c", "nope", false, "", false); err == nil || !strings.Contains(err.Error(), "Proj1/arm2") {
		t.Fatalf("unknown: %v", err)
	}
	// A worker's own Dev Box does not count as taken.
	st.Workers["w-c"] = desktopLink{DevCenter: "dc1", Project: "Proj1", DevBox: "arm2"}
	if b, err := pick("w-c", "", false, "", false); err != nil || b.Name != "arm2" {
		t.Fatalf("own: %+v, %v", b, err)
	}
}

func TestRDPFile(t *testing.T) {
	c := rdpFileContent("127.0.0.1:53389")
	if !strings.HasPrefix(c, "full address:s:127.0.0.1:53389\r\n") {
		t.Fatalf("got %q", c)
	}
	if got := sanitizeFileName(`w1/..\x y`); got != "w1____x_y" {
		t.Fatalf("got %q", got)
	}
}

func TestDesktopStore(t *testing.T) {
	old := configDir
	defer func() { configDir = old }()
	configDir = t.TempDir()
	st := loadDesktopStore()
	st.Workers["w1"] = desktopLink{DevBox: "arm1", URL: "ms-avd:connect?x"}
	st.Endpoints["t/dc"] = "https://t-dc.westus3.devcenter.azure.com"
	if err := st.save(); err != nil {
		t.Fatal(err)
	}
	got := loadDesktopStore()
	if got.Workers["w1"].DevBox != "arm1" || got.Endpoints["t/dc"] == "" {
		t.Fatalf("got %+v", got)
	}
}

// TestChooseDevBoxMatched: with the worker's facts the Dev Box is picked
// without a question; --pick asks, the likeliest first and marked.
func TestChooseDevBoxMatched(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	box := func(name, created string) devbox.DevBox {
		return devbox.DevBox{Name: name, ProjectName: "Proj1", CreatedTime: at(created)}
	}
	boxes := []devbox.DevBox{box("bot1", "2026-07-09T03:03:57Z"), box("arm3", "2026-10-27T06:43:42Z"), box("arm4", "2026-10-30T14:19:10Z")}
	st := &desktopStore{Workers: map[string]desktopLink{}}
	facts := devbox.Facts{Installed: at("2026-10-27T06:51:55Z")}
	var out strings.Builder
	b, err := chooseDevBox(boxes, st, "cpc-alice-252m5", "dc1", "", false, facts, strings.NewReader(""), &out, false)
	if err != nil || b.Name != "arm3" || !strings.Contains(out.String(), "created 8m0s before Windows was installed on it") {
		t.Fatalf("matched: %+v %v %q", b, err, out.String())
	}
	out.Reset()
	b, err = chooseDevBox(boxes, st, "cpc-alice-252m5", "dc1", "", true, facts, strings.NewReader("1\n"), &out, true)
	if err != nil || b.Name != "arm3" || !strings.Contains(out.String(), "1) Proj1/arm3  -, ? (likely)") {
		t.Fatalf("--pick: %+v %v %q", b, err, out.String())
	}
}

// TestRememberViewer: the privacy options in force are kept per worker and
// fill the next connect's unless a flag sets them; scripted runs take none.
func TestRememberViewer(t *testing.T) {
	old := configDir
	defer func() { configDir = old }()
	configDir = t.TempDir()
	on, off := true, false
	rememberViewer("w1", &pb.DesktopOptions{Privacy: &on, LockOnLeave: &on})
	rememberViewer("w1", &pb.DesktopOptions{Sound: &on}) // no privacy news: kept
	v := loadDesktopStore().Viewers["w1"]
	if v.Privacy == nil || !*v.Privacy || v.LockOnLeave == nil || !*v.LockOnLeave {
		t.Fatalf("remembered %+v", v)
	}
	if o := withSavedViewer(nativeOpts{}, v, false, false, false); !o.privacy || !o.lockLeave {
		t.Fatalf("not applied: %+v", o)
	}
	// --privacy=false (a flag given) wins over the remembered on
	if o := withSavedViewer(nativeOpts{}, v, true, false, false); o.privacy || !o.lockLeave {
		t.Fatalf("flag lost: %+v", o)
	}
	if o := withSavedViewer(nativeOpts{screenshot: "x.png"}, v, false, false, false); o.privacy || o.lockLeave {
		t.Fatalf("a screenshot took them: %+v", o)
	}
	rememberViewer("w1", &pb.DesktopOptions{Privacy: &off})
	if v := loadDesktopStore().Viewers["w1"]; *v.Privacy || !*v.LockOnLeave {
		t.Fatalf("after turning privacy off: %+v", v)
	}
	// --forget forgets the Dev Box link, not the viewer's choices
	st := loadDesktopStore()
	st.Workers["w1"] = desktopLink{DevBox: "arm1"}
	delete(st.Workers, "w1")
	st.save()
	if _, ok := loadDesktopStore().Viewers["w1"]; !ok {
		t.Fatal("the viewer's choices went with the Dev Box")
	}
}

// A view-only run takes no remembered option (watching must not lock the
// worker); a worker that can't do privacy doesn't overwrite what was kept.
func TestRememberViewerGuards(t *testing.T) {
	old := configDir
	defer func() { configDir = old }()
	configDir = t.TempDir()
	on, off := true, false
	v := desktopViewer{Privacy: &on, LockOnLeave: &on}
	if o := withSavedViewer(nativeOpts{viewOnly: true}, v, false, false, false); o.privacy || o.lockLeave {
		t.Fatalf("a view-only run took them: %+v", o)
	}
	rememberViewer("w1", &pb.DesktopOptions{Privacy: &on, LockOnLeave: &on})
	// a macOS worker: no "privacy" in can, reports it off
	rememberViewer("w1", supportedPrivacy(&pb.DesktopOptions{Privacy: &off, LockOnLeave: &off}, []string{"quality", "sound"}))
	if got := loadDesktopStore().Viewers["w1"]; !*got.Privacy || !*got.LockOnLeave {
		t.Fatalf("an unsupported report overwrote them: %+v", got)
	}
	rememberViewer("w1", supportedPrivacy(&pb.DesktopOptions{Privacy: &off}, []string{"privacy", "lock_on_leave"}))
	if got := loadDesktopStore().Viewers["w1"]; *got.Privacy {
		t.Fatalf("a supported report did not: %+v", got)
	}
	// screen off: kept like privacy, not from a worker without monitors to
	// turn off (a Cloud PC reports it off)
	rememberViewer("w1", supportedPrivacy(&pb.DesktopOptions{ScreenOff: &on}, []string{"screen_off"}))
	rememberViewer("w1", supportedPrivacy(&pb.DesktopOptions{ScreenOff: &off}, []string{"privacy"}))
	got := loadDesktopStore().Viewers["w1"]
	if got.ScreenOff == nil || !*got.ScreenOff {
		t.Fatalf("screen off not kept: %+v", got)
	}
	if o := withSavedViewer(nativeOpts{}, got, false, false, false); !o.screenOff {
		t.Fatalf("screen off not applied: %+v", o)
	}
	if o := withSavedViewer(nativeOpts{}, got, false, false, true); o.screenOff {
		t.Fatalf("--screen-off=false lost: %+v", o)
	}
	if startOptions(nativeOpts{screenOff: true, viewOnly: true}).GetScreenOff() {
		t.Fatal("a view-only run asked for the monitors off")
	}
}
