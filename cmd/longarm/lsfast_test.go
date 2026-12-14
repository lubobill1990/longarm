package main

import (
	"context"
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

// Short commands leave the telemetry queue to a pusher that beat within
// three beats, and push it themselves otherwise.
func TestPusherAlive(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if pusherAlive(dir, now) || pusherAlive("", now) {
		t.Fatal("no pusher.alive: alive")
	}
	p := filepath.Join(dir, pusherAliveFile)
	os.WriteFile(p, []byte("1\n"), 0o600)
	if !pusherAlive(dir, time.Now()) {
		t.Fatal("fresh beat: not alive")
	}
	old := now.Add(-4 * pusherBeat)
	os.Chtimes(p, old, old)
	if pusherAlive(dir, now) {
		t.Fatal("stale beat: alive")
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { beatPusher(ctx, dir); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for !pusherAlive(dir, time.Now()) {
		if time.Now().After(deadline) {
			t.Fatal("beatPusher did not beat")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("pusher.alive kept after the pusher stopped: %v", err)
	}

	// Another pusher beat last: its marker stays.
	ctx, cancel = context.WithCancel(context.Background())
	done = make(chan struct{})
	go func() { beatPusher(ctx, dir); close(done) }()
	for !pusherAlive(dir, time.Now()) {
		time.Sleep(10 * time.Millisecond)
	}
	os.WriteFile(p, []byte("999999\n"), 0o600)
	cancel()
	<-done
	if !pusherAlive(dir, time.Now()) {
		t.Fatal("another pusher's pusher.alive removed")
	}
}
