package refresh

import (
	"encoding/json"
	"testing"
	"time"
)

// Rewalk queues the show's walk to run now, past the response cache, and
// Walking sees it until it has run. A walk already queued for later is
// the one that runs now, past the cache.
func TestRewalk(t *testing.T) {
	t.Parallel()
	r, st, d, now := setup(t, nil)
	a := addShow(t, st, d, 201, 0)
	if walking, err := r.Walking(t.Context(), a.WorkID); err != nil || walking {
		t.Fatalf("before: walking %v, %v", walking, err)
	}
	if err := r.Queue.Enqueue(t.Context(), KindWalk, workKey(a.WorkID), walkJob{WorkID: a.WorkID}, now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := r.Rewalk(t.Context(), a.WorkID); err != nil {
		t.Fatal(err)
	}
	if walking, err := r.Walking(t.Context(), a.WorkID); err != nil || !walking {
		t.Errorf("after Rewalk: walking %v, %v", walking, err)
	}
	var payload, runAfter string
	if err := d.QueryRow(`SELECT payload, run_after FROM jobs WHERE kind = ? AND key = ?`, KindWalk, workKey(a.WorkID)).Scan(&payload, &runAfter); err != nil {
		t.Fatal(err)
	}
	var j walkJob
	if err := json.Unmarshal([]byte(payload), &j); err != nil {
		t.Fatal(err)
	}
	if j.WorkID != a.WorkID || !j.Fresh {
		t.Errorf("job %+v, want work %d, fresh", j, a.WorkID)
	}
	if at, err := time.Parse(time.RFC3339Nano, runAfter); err != nil || at.After(*now) {
		t.Errorf("runs at %s (%v), want by %s", runAfter, err, *now)
	}
}
