package loopguard

import "testing"

// The table holds every owner's accounts; an owner's removal keeps the rest.
func TestMergeOwners(t *testing.T) {
	dir := t.TempDir()
	all, err := mergeOwners(dir, "", []User{{"la-alice", 2001}}, false)
	if err != nil || len(all) != 1 {
		t.Fatalf("%v %v", all, err)
	}
	all, _ = mergeOwners(dir, "work", []User{{"lawork-bob", 2002}, {"lawork-alice", 2003}}, false)
	if len(all) != 3 {
		t.Fatalf("union: %v", all)
	}
	all, _ = mergeOwners(dir, "work", []User{{"lawork-bob", 2002}}, false) // replaced, not added
	if len(all) != 2 {
		t.Fatalf("replace: %v", all)
	}
	all, _ = mergeOwners(dir, "", nil, true)
	if len(all) != 1 || all[0].Name != "lawork-bob" {
		t.Fatalf("after the primary left: %v", all)
	}
	all, _ = mergeOwners(dir, "work", nil, true)
	if len(all) != 0 {
		t.Fatalf("none left: %v", all)
	}
}
