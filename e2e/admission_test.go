package e2e

import (
	"strings"
	"testing"

	"longarm/internal/jobs"
)

// TestWorkerAdmission: a drained or full worker refuses new work that
// reaches it directly (a pinned run, exec), not only what the hub places:
// exit 75 with the reason. Running jobs go on, and a retried submit of an
// existing id still finds its job.
func TestWorkerAdmission(t *testing.T) {
	e := newEnv(t)
	e.startLongarmd()
	running := e.run("--id", "admission-1", "--", bins.helper, "sleep", "120")

	if r := longarmdCmd(t, "drain", "--data-dir", e.dataDir, "--reason", "in use"); r.code != 0 {
		t.Fatalf("longarmd drain: %+v", r)
	}
	r := e.longarm(e.client, "run", "w1", "--", bins.helper, "sleep", "1")
	if r.code != 75 || !strings.Contains(r.stderr, "drained locally (in use)") {
		t.Fatalf("run on a drained worker: %+v", r)
	}
	r = e.longarm(e.client, "exec", "w1", "--", bins.helper, "print", "1", "0", "0")
	if r.code != 75 || !strings.Contains(r.stderr, "takes no new work") {
		t.Fatalf("exec on a drained worker: %+v", r)
	}
	// idempotent resubmit: the job exists, so it is no new work
	r = e.longarm(e.client, "run", "w1", "--id", "admission-1", "--", bins.helper, "sleep", "120")
	if r.code != 0 || strings.TrimSpace(r.stdout) != running {
		t.Fatalf("retried submit on a drained worker: %+v", r)
	}
	if st := e.status(running); st.State != jobs.Running {
		t.Fatalf("running job after drain: %s", st.State)
	}
	if r := longarmdCmd(t, "undrain", "--data-dir", e.dataDir); r.code != 0 {
		t.Fatalf("longarmd undrain: %+v", r)
	}

	// --max-jobs: one is running, so a second one is refused, until the limit allows it
	if r := longarmdCmd(t, "limits", "--data-dir", e.dataDir, "--max-jobs", "1"); r.code != 0 {
		t.Fatalf("longarmd limits: %+v", r)
	}
	r = e.longarm(e.client, "run", "w1", "--", bins.helper, "sleep", "1")
	if r.code != 75 || !strings.Contains(r.stderr, "1 active jobs, longarmd limits --max-jobs 1") {
		t.Fatalf("run over --max-jobs: %+v", r)
	}
	if r := longarmdCmd(t, "limits", "--data-dir", e.dataDir, "--max-jobs", "2"); r.code != 0 {
		t.Fatalf("longarmd limits: %+v", r)
	}
	e.run("--", bins.helper, "sleep", "1")
}
