package task

import "testing"

func TestTransitionMatrixAllowsIntendedMoves(t *testing.T) {
	cases := []struct {
		from, to string
		want     bool
	}{
		{"BACKLOG", "AVAILABLE", true},
		{"AVAILABLE", "CLAIMED", true},
		{"CLAIMED", "IN_PROGRESS", true},
		{"IN_PROGRESS", "REVIEW", true},
		{"REVIEW", "COMPLETED", true},
		{"BLOCKED", "IN_PROGRESS", true},
		{"COMPLETED", "IN_PROGRESS", false},
		{"CANCELLED", "AVAILABLE", false},
		{"BACKLOG", "COMPLETED", false},
		{"AVAILABLE", "REVIEW", false},
	}
	for _, c := range cases {
		if got := allowed(c.from, c.to); got != c.want {
			t.Errorf("allowed(%s,%s)=%v want %v", c.from, c.to, got, c.want)
		}
	}
	if !statuses["BLOCKED"] || statuses["DONE"] {
		t.Fatal("status set must match the documented lifecycle")
	}
}
