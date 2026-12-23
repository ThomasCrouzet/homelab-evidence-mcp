package httpx

import (
	"testing"
	"time"
)

// TestSnapshotAgeIsZeroWithoutACollectionTime detects an age computed from the
// zero time when no response carried a collection time.
func TestSnapshotAgeIsZeroWithoutACollectionTime(t *testing.T) {
	tests := []struct {
		name   string
		record func(*RequestInfo)
		state  string
	}{
		{"miss", func(i *RequestInfo) { i.recordMiss() }, "miss"},
		{"hit", func(i *RequestInfo) { i.recordHit(time.Time{}) }, "hit"},
		{"coalesced", func(i *RequestInfo) { i.recordCoalesced(time.Time{}) }, "coalesced"},
		{"mixed", func(i *RequestInfo) { i.recordHit(time.Time{}); i.recordMiss() }, "mixed"},
		{"disabled", func(i *RequestInfo) { i.recordDisabled() }, "disabled"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			info := &RequestInfo{}
			tc.record(info)
			state, age := info.Snapshot()
			if state != tc.state {
				t.Fatalf("state = %q, want %q", state, tc.state)
			}
			if age != 0 {
				t.Fatalf("age = %d, want 0 without a collection time", age)
			}
		})
	}
}

// TestSnapshotAgeUsesTheOldestCollection keeps the real age.
func TestSnapshotAgeUsesTheOldestCollection(t *testing.T) {
	info := &RequestInfo{}
	info.recordHit(time.Now().Add(-2 * time.Minute))
	info.recordHit(time.Now().Add(-30 * time.Second))
	state, age := info.Snapshot()
	if state != "hit" {
		t.Fatalf("state = %q, want hit", state)
	}
	if age < 119 || age > 121 {
		t.Fatalf("age = %d, want about 120", age)
	}
}

// TestSnapshotAgeKeepsTheOldestRealCollection detects a zero collection time
// that replaces a real one.
func TestSnapshotAgeKeepsTheOldestRealCollection(t *testing.T) {
	real := time.Now().Add(-2 * time.Minute)
	tests := []struct {
		name   string
		record func(*RequestInfo)
		state  string
	}{
		{"hit", func(i *RequestInfo) {
			i.recordHit(real)
			i.recordHit(time.Time{})
		}, "hit"},
		{"coalesced", func(i *RequestInfo) {
			i.recordCoalesced(real)
			i.recordCoalesced(time.Time{})
		}, "coalesced"},
		{"mixed", func(i *RequestInfo) {
			i.recordMissTime(real)
			i.recordHit(time.Time{})
			i.recordMiss()
		}, "mixed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			info := &RequestInfo{}
			tc.record(info)
			state, age := info.Snapshot()
			if state != tc.state {
				t.Fatalf("state = %q, want %q", state, tc.state)
			}
			if age < 119 || age > 121 {
				t.Fatalf("age = %d, want about 120", age)
			}
		})
	}
}
