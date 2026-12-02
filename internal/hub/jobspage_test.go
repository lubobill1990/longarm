package hub

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"longarm/internal/hub/store"
	pb "longarm/proto/longarm/v1"
)

// TestJobsPages: lists come a page of summaries at a time (10 by
// default), the cursor walks every job once, newest first; whole jobs
// only when asked for, in smaller pages; a bad cursor is refused.
func TestJobsPages(t *testing.T) {
	th := newTenancyHub(t)
	h := th.h
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var js []*pb.Job
	for i := range 25 {
		js = append(js, &pb.Job{Spec: &pb.JobSpec{Id: fmt.Sprintf("P%02d", i), Owner: "alice", SubmittedBy: "client/alice",
			Argv: []string{"claude", "-p", strings.Repeat("prompt ", 100)}, Env: map[string]string{"K": "v"}},
			State: pb.JobState_JOB_STATE_DONE, CreatedAt: timestamppb.New(t0.Add(time.Duration(i) * time.Minute))})
	}
	h.mu.Lock()
	h.applyJobsLocked(h.nodeLocked("w1"), &pb.JobsReport{Jobs: js})
	h.mu.Unlock()
	fleet := pb.NewFleetClient(th.alice)

	seen := map[string]bool{}
	var order []string
	before := ""
	for page := 0; ; page++ {
		r, err := fleet.ListJobs(tctx(t), &pb.FleetJobsRequest{SubmittedBy: "client/alice", Before: before})
		if err != nil {
			t.Fatal(err)
		}
		if page == 0 && (len(r.Jobs) != 10 || r.Next == "") {
			t.Fatalf("first page: %d jobs, next %q", len(r.Jobs), r.Next)
		}
		for _, fj := range r.Jobs {
			id := fj.Job.Spec.Id
			if seen[id] {
				t.Fatalf("%s twice", id)
			}
			seen[id] = true
			order = append(order, id)
			if len(fj.Job.Spec.Env) != 0 || len([]rune(fj.Job.Spec.Argv[2])) != summaryArgLen+1 {
				t.Fatalf("not a summary: %+v", fj.Job.Spec)
			}
		}
		if r.Next == "" {
			break
		}
		before = r.Next
	}
	if len(order) != 25 || order[0] != "P24" || order[24] != "P00" {
		t.Fatalf("pages gave %v", order)
	}

	full, err := fleet.ListJobs(tctx(t), &pb.FleetJobsRequest{SubmittedBy: "client/alice", Full: true, Limit: 1000})
	if err != nil || len(full.Jobs) != 25 || full.Jobs[0].Job.Spec.Env["K"] != "v" || len(full.Jobs[0].Job.Spec.Argv[2]) != len(js[0].Spec.Argv[2]) {
		t.Fatalf("full: %v %d", err, len(full.Jobs))
	}
	if r, err := fleet.ListJobs(tctx(t), &pb.FleetJobsRequest{Limit: 1000}); err != nil || len(r.Jobs) != 27 || r.Next != "" { // and JA, JS of the fixture
		t.Fatalf("a large page: %v %d %q", err, len(r.Jobs), r.Next)
	}
	if _, err := fleet.ListJobs(tctx(t), &pb.FleetJobsRequest{Before: "nonsense"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("bad cursor: %v", err)
	}

	// job events: summaries, unless whole jobs are asked for
	for _, full := range []bool{false, true} {
		st, err := fleet.Events(tctx(t), &pb.EventsRequest{Kinds: []string{"job"}, Full: full})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond) // subscribed
		h.mu.Lock()
		j := proto.Clone(js[3]).(*pb.Job) // a new job each time: an event
		j.Spec.Id = fmt.Sprintf("E%v", full)
		j.State = pb.JobState_JOB_STATE_RUNNING
		h.applyJobsLocked(h.nodeLocked("w1"), &pb.JobsReport{Jobs: []*pb.Job{j}})
		h.mu.Unlock()
		ev, err := st.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if got := len(ev.Job.Job.Spec.Env) != 0; got != full {
			t.Errorf("full %v: event job with env %v", full, ev.Job.Job.Spec.Env)
		}
	}
}

// TestListNodesOwnedSummary: the phone app's machines - only the caller's
// own workers, without the process lists - and the hub's own copy intact.
func TestListNodesOwnedSummary(t *testing.T) {
	th := newTenancyHub(t)
	h := th.h
	mine := &node{rec: &store.Node{Name: "alice-box", Role: "worker", State: stateApproved, Owner: "alice"},
		metrics: &pb.MetricsSnapshot{CpuPercent: 12, TopCpu: []*pb.ProcGroup{{Name: "build"}}}}
	h.mu.Lock()
	h.putTestNode(mine)
	h.putTestNode(&node{rec: &store.Node{Name: "bob-box", Role: "worker", State: stateApproved, Owner: "bob"}})
	h.mu.Unlock()
	r, err := pb.NewFleetClient(th.alice).ListNodes(tctx(t), &pb.ListNodesRequest{NodeIds: true, Owned: true, Summary: true})
	if err != nil || len(r.Nodes) != 1 || r.Nodes[0].Name != "alice-box" {
		t.Fatalf("%v %v", err, r)
	}
	if m := r.Nodes[0].Metrics; m.GetCpuPercent() != 12 || len(m.GetTopCpu()) != 0 {
		t.Fatalf("summary metrics %+v", m)
	}
	if len(mine.metrics.TopCpu) != 1 {
		t.Fatal("the hub's metrics lost their process list")
	}
}
