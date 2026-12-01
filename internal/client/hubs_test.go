package client

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestHubs(t *testing.T) {
	base := t.TempDir()
	if got := CurrentHub(base); got != DefaultHubName {
		t.Fatalf("CurrentHub of a fresh dir = %q", got)
	}
	if HubDir(base, DefaultHubName) != base || HubDir(base, "") != base {
		t.Fatal("the default hub is the base dir")
	}
	if _, err := AddHub(base, "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := AddHub(base, "work"); err == nil {
		t.Fatal("adding a hub twice works")
	}
	for _, bad := range []string{"Work", "a.b", "a:b", "-x", "", "a@b"} {
		if _, err := AddHub(base, bad); err == nil {
			t.Fatalf("hub name %q accepted", bad)
		}
	}
	if _, err := AddHub(base, "home"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(base, HubsDir, "home", "hub.toml"), []byte("address = \"hub.example.com:7443\"\n"), 0o600)
	if got := HubNames(base); !reflect.DeepEqual(got, []string{"default", "home", "work"}) {
		t.Fatalf("HubNames = %v", got)
	}
	if err := SetCurrentHub(base, "nope"); err == nil {
		t.Fatal("SetCurrentHub of an unknown hub works")
	}
	if err := SetCurrentHub(base, "home"); err != nil {
		t.Fatal(err)
	}
	hs := ListHubs(base)
	if !hs[1].Current || hs[1].Address != "hub.example.com:7443" || hs[0].Current {
		t.Fatalf("ListHubs = %+v", hs)
	}
	// a current hub whose dir is gone: default
	os.RemoveAll(HubDir(base, "home"))
	if got := CurrentHub(base); got != DefaultHubName {
		t.Fatalf("CurrentHub after removal = %q", got)
	}
	if err := SetCurrentHub(base, DefaultHubName); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, CurrentHubFile)); !os.IsNotExist(err) {
		t.Fatal("default as the current hub keeps current-hub")
	}
}

func TestSplitHubTarget(t *testing.T) {
	base := t.TempDir()
	AddHub(base, "work")
	for _, c := range []struct {
		arg, target, hub string
		ok               bool
	}{
		{"w1@work", "w1", "work", true},
		{"w1@default", "w1", "default", true},
		{"id:62c4faf0@work", "id:62c4faf0", "work", true},
		{"w1@home", "", "", false},             // no such hub
		{"w1@127.0.0.1:7701", "", "", false},   // ad hoc
		{"w1@work.example.com", "", "", false}, // a host
		{"w1", "", "", false},
		{"@work", "", "", false},
		{"w1@", "", "", false},
	} {
		target, hub, ok := SplitHubTarget(base, c.arg)
		if target != c.target || hub != c.hub || ok != c.ok {
			t.Errorf("SplitHubTarget(%q) = %q, %q, %v", c.arg, target, hub, ok)
		}
	}
}
