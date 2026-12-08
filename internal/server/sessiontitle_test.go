package server

import (
	"context"
	"os"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"longarm/internal/pki"
	pb "longarm/proto/longarm/v1"
)

// A session's title: set, shown by Get and List, cleaned (one line, 80
// characters), cleared with ""; another user can't set one.
func TestSessionTitle(t *testing.T) {
	e := newAuthzEnv(t)
	exe, _ := os.Executable()
	sess := pb.NewSessionsClient(e.alice)
	if _, err := sess.Start(cctx(t), &pb.StartSessionRequest{Name: "work", Argv: []string{exe}, Env: map[string]string{"LONGARM_TEST_SLEEP": "1"}}); err != nil {
		t.Fatal(err)
	}
	s, err := sess.SetTitle(cctx(t), &pb.SetSessionTitleRequest{Name: "work", Title: "  build\nwatch  "})
	if err != nil || s.Title != "build watch" {
		t.Fatalf("set: %q %v", s.GetTitle(), err)
	}
	if g, err := sess.Get(cctx(t), &pb.GetSessionRequest{Name: "work"}); err != nil || g.Title != "build watch" {
		t.Fatalf("get: %q %v", g.GetTitle(), err)
	}
	l, err := sess.List(cctx(t), &pb.ListSessionsRequest{})
	if err != nil || len(l.Sessions) != 1 || l.Sessions[0].Title != "build watch" {
		t.Fatalf("list: %v %v", l, err)
	}
	if s, _ := sess.SetTitle(cctx(t), &pb.SetSessionTitleRequest{Name: "work", Title: strings.Repeat("é", 100)}); len([]rune(s.GetTitle())) != 80 {
		t.Fatalf("long title: %d", len([]rune(s.GetTitle())))
	}
	if s, err := sess.SetTitle(cctx(t), &pb.SetSessionTitleRequest{Name: "work", Title: " "}); err != nil || s.Title != "" {
		t.Fatalf("clear: %q %v", s.GetTitle(), err)
	}
	if _, err := sess.SetTitle(cctx(t), &pb.SetSessionTitleRequest{Name: "nope", Title: "x"}); status.Code(err) != codes.NotFound {
		t.Fatalf("no session: %v", err)
	}
	ss := &sessionsServer{s: e.srv}
	bob := context.WithValue(context.Background(), idKey{}, pki.Identity{Role: pki.RoleClient, Name: "bob-laptop", User: "bob"})
	if _, err := ss.SetTitle(bob, &pb.SetSessionTitleRequest{Name: "work", Title: "mine"}); err == nil {
		t.Fatal("bob titled alice's session")
	}
}
