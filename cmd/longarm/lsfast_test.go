package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"longarm/internal/fwcheck"
	pb "longarm/proto/longarm/v1"
)

// longarm ls takes the relay note's firewall verdict from the daemon's pool
// view (cached there) when the daemon runs this executable, and reads the
// rules itself otherwise.
func TestLsFirewallFromDaemon(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fw := &pb.FirewallStatus{Program: exe, Ok: false, Problem: "a block rule"}
	if got := lsFirewall(&pb.PoolView{Firewall: fw}); got != fw {
		t.Fatalf("daemon's verdict not used: %v", got)
	}
	self := fwcheck.Self()
	for name, pool := range map[string]*pb.PoolView{
		"no daemon":          nil,
		"no verdict":         {},
		"another executable": {Firewall: &pb.FirewallStatus{Program: filepath.Join(t.TempDir(), "longarm.exe"), Ok: true}},
	} {
		if got := lsFirewall(pool); !proto.Equal(got, self) {
			t.Errorf("%s: %v, want this process' %v", name, got, self)
		}
	}
}

// Short commands leave the telemetry queue to a pusher whose push got
// through within pusherFresh (any pusher: daemon and mcp side by side), and
// push it themselves otherwise; markers of processes long gone are removed.
func TestPusherAlive(t *testing.T) {
	// a config dir whose name holds glob characters, next to one it would match
	base := t.TempDir()
	dir, lookalike := filepath.Join(base, "client[1]"), filepath.Join(base, "client1")
	os.Mkdir(dir, 0o700)
	os.Mkdir(lookalike, 0o700)
	os.WriteFile(filepath.Join(lookalike, pusherMarkerPrefix+"7"+pusherMarkerSuffix), nil, 0o600)
	now := time.Now()
	if pusherAlive(dir, now) || pusherAlive("", now) {
		t.Fatal("no marker: alive")
	}
	marker := func(pid int, age time.Duration) string {
		p := filepath.Join(dir, fmt.Sprintf("%s%d%s", pusherMarkerPrefix, pid, pusherMarkerSuffix))
		os.WriteFile(p, nil, 0o600)
		at := now.Add(-age)
		os.Chtimes(p, at, at)
		return p
	}
	stale := marker(1, 2*pusherFresh)
	if pusherAlive(dir, now) {
		t.Fatal("a pusher whose pushes stopped getting through: alive")
	}
	marker(999999, time.Second) // fresh, but its process is gone (killed)
	if pusherAlive(dir, now) {
		t.Fatal("a killed pusher's fresh marker: alive")
	}
	marker(os.Getpid(), time.Second)
	if !pusherAlive(dir, now) {
		t.Fatal("one fresh pusher among others: not alive")
	}
	dead := marker(3, 2*pusherStale)
	pusherAlive(dir, now)
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Fatalf("marker of a process long gone kept: %v", err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("recent stale marker removed: %v", err)
	}
}
