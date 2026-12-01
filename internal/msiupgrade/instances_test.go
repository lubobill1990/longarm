package msiupgrade

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The worker instances' services from the registry: installed as services
// only, valid names, never the admin worker's.
func TestInstanceServices(t *testing.T) {
	p := filepath.Join(t.TempDir(), "instances.json")
	if InstanceServices(p) != nil {
		t.Fatal("no registry: services")
	}
	os.WriteFile(p, []byte(`[
  {"name": "work", "run_mode": "service", "service": "longarmd-work"},
  {"name": "home", "run_mode": "session", "task": "LongarmWorker-S-1-5-21-1-home"},
  {"name": "x", "run_mode": "service", "service": "bad name"},
  {"name": "admin", "run_mode": "service", "service": "longarmd-admin"}
]`), 0o600)
	if got := InstanceServices(p); !slices.Equal(got, []string{"longarmd-work"}) {
		t.Fatalf("services: %v", got)
	}
}
