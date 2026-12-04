package main

import (
	"reflect"
	"strings"
	"testing"

	"longarm/internal/client"
)

// MCP tool arguments naming another hub: stripped, the hub returned; the
// answer's workers named <worker>@<hub> again.
func TestMCPHubArgs(t *testing.T) {
	base := t.TempDir()
	client.AddHub(base, "work")
	baseConfigDir, hubName = base, client.DefaultHubName
	defer func() { baseConfigDir, hubName = "", "" }()

	in := execIn{cmdSpec: cmdSpec{Worker: "w1@work", Command: "echo me@work"}}
	if hub, err := stripHubArgs(&in); err != nil || hub != "work" || in.Worker != "w1" || in.Command != "echo me@work" {
		t.Fatalf("exec: %q %v %+v", hub, err, in)
	}
	wait := waitIn{jobRef: jobRef{Worker: "auto@work", JobID: "j1"}}
	if hub, err := stripHubArgs(&wait); err != nil || hub != "work" || wait.Worker != "auto" {
		t.Fatalf("wait: %q %v %+v", hub, err, wait)
	}
	link := linkIn{On: "a@work", Target: "b@work:8080"}
	if hub, err := stripHubArgs(&link); err != nil || hub != "work" || link.On != "a" || link.Target != "b:8080" {
		t.Fatalf("link: %q %v %+v", hub, err, link)
	}
	// the server's own hub: plain names, no routing
	own := readIn{Worker: "w1@default"}
	if hub, err := stripHubArgs(&own); err != nil || hub != "" || own.Worker != "w1" {
		t.Fatalf("own hub: %q %v %+v", hub, err, own)
	}
	// an unknown hub or an ad-hoc target stays as it is
	for _, w := range []string{"w1@nope", "w1@127.0.0.1:7701", "w1"} {
		r := readIn{Worker: w}
		if hub, err := stripHubArgs(&r); err != nil || hub != "" || r.Worker != w {
			t.Fatalf("%s: %q %v %+v", w, hub, err, r)
		}
	}
	two := speedIn{Worker: "a@work", Worker2: "b@default"}
	if _, err := stripHubArgs(&two); err == nil || !strings.Contains(err.Error(), "different hubs") {
		t.Fatalf("two hubs: %v", err)
	}

	out := forwardOut{Forwards: []forwardInfo{{Worker: "w1", Target: "8080"}, {Worker: "w2@x"}}}
	qualifyWorkers(reflect.ValueOf(&out).Elem(), "work")
	if out.Forwards[0].Worker != "w1@work" || out.Forwards[0].Target != "8080" || out.Forwards[1].Worker != "w2@x" {
		t.Fatalf("qualified: %+v", out)
	}
	jo := jobOut{Worker: "w1", JobID: "j1"}
	qualifyWorkers(reflect.ValueOf(&jo).Elem(), "work")
	if jo.Worker != "w1@work" || jo.JobID != "j1" {
		t.Fatalf("job: %+v", jo)
	}

	// --config-dir: no hubs, nothing touched
	hubName = ""
	r := readIn{Worker: "w1@work"}
	if hub, _ := stripHubArgs(&r); hub != "" || r.Worker != "w1@work" {
		t.Fatalf("--config-dir: %q %+v", hub, r)
	}
}

// A hub not signed in: the call says which hub.
func TestMCPForHubNotSignedIn(t *testing.T) {
	base := t.TempDir()
	client.AddHub(base, "work")
	baseConfigDir, hubName = base, client.DefaultHubName
	defer func() { baseConfigDir, hubName = "", "" }()
	tools := &mcpTools{hubs: &mcpHubs{}}
	defer tools.closeHubs()
	if _, err := tools.forHub("work"); err == nil || !strings.Contains(err.Error(), "hub work") {
		t.Fatalf("forHub: %v", err)
	}
}
