package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Two worker instances on one machine (docs/multi-hub.md section 6), each
// signed in to another hub with `longarmd --instance NAME join`: their
// own data dirs, ports and names, both run commands for their hub. The
// "machine" is a home dir of its own (and a system dir: an elevated or root
// test run), and LONGARM_DATA_DIR names the primary's dir as the MSI does -
// an instance must not use it.
func TestWorkerInstances(t *testing.T) {
	t.Parallel()
	ha, hb := newHubEnv(t, ""), newHubEnv(t, "")
	home := filepath.Join(ha.root, "machine")
	env := []string{"HOME=" + home, "USERPROFILE=" + home,
		"LONGARM_TEST_SYSTEM_DATA_DIR=" + filepath.Join(home, "sys", "longarmd"),
		"LONGARM_DATA_DIR=" + filepath.Join(home, "primary")}
	run := func(args ...string) result {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bins.longarmd, args...)
		cmd.Env = append(os.Environ(), env...)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return result{out.String(), errb.String(), code}
	}
	dataDirRE := regexp.MustCompile(`data dir (.+)`)
	join := func(h *hubEnv, inst, name string) *hubWorker {
		t.Helper()
		code := strings.TrimSpace(h.mustLongarm(h.admin, "admin", "join-code", "--role", "worker", "--labels", "pool=e2e"))
		args := []string{"--instance", inst, "join", h.addr(), code, "--ca-fingerprint", h.fp, "--no-wait"}
		if name != "" {
			args = append(args, "--name", name)
		}
		r := run(args...)
		m := dataDirRE.FindStringSubmatch(r.stdout)
		if r.code != 0 || m == nil {
			t.Fatalf("longarmd --instance %s join: %+v", inst, r)
		}
		dir := strings.TrimSpace(m[1])
		if !strings.HasSuffix(dir, "-"+inst) || strings.Contains(dir, "primary") {
			t.Fatalf("instance %s's data dir: %s", inst, dir)
		}
		if name == "" { // <host>-NAME
			n := h.nodes(t)
			for _, x := range n {
				if s, _ := x["name"].(string); strings.HasSuffix(s, "-"+inst) {
					name = s
				}
			}
			if name == "" {
				t.Fatalf("no worker named <host>-%s: %v", inst, n)
			}
		}
		h.mustLongarm(h.admin, "admin", "approve", name)
		w := &hubWorker{name: name, dataDir: dir, env: env, logPath: filepath.Join(h.root, "longarmd-"+inst+".log")}
		h.hmu.Lock()
		h.workers = append(h.workers, w)
		h.hmu.Unlock()
		return w
	}
	wa := join(ha, "work", "")
	wb := join(hb, "home", "box-home")
	wa.start(t, true)
	wb.start(t, true)
	ha.waitNode(t, wa.name, "online", func(n map[string]any) bool { return isTrue(n["online"]) })
	hb.waitNode(t, wb.name, "online", func(n map[string]any) bool { return isTrue(n["online"]) })
	for _, c := range []struct {
		h *hubEnv
		w *hubWorker
	}{{ha, wa}, {hb, wb}} {
		if r := c.h.longarm(c.h.client, "exec", c.w.name, "--", bins.helper, "print", "1", "0", "0"); r.code != 0 {
			t.Fatalf("exec on %s: %+v", c.w.name, r)
		}
	}
	// the registry: both, apart
	r := run("instance", "ls", "--json")
	var rows []struct {
		Name     string `json:"name"`
		Port     int    `json:"port"`
		Enrolled bool   `json:"enrolled"`
		Prefix   string `json:"account_prefix"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("instance ls: %+v %v", r, err)
	}
	if rows[0].Port == rows[1].Port || rows[0].Prefix == rows[1].Prefix || !rows[0].Enrolled || !rows[1].Enrolled {
		t.Fatalf("instances not apart: %+v", rows)
	}
	// signed in: rm refuses
	if r := run("instance", "rm", "work"); r.code == 0 || !strings.Contains(r.stderr, "leave first") {
		t.Fatalf("rm of a signed-in instance: %+v", r)
	}
}
