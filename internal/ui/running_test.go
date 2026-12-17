package ui_test

import (
	"net/http"
	"testing"
	"time"
)

// A schema change while rows are being written is refused, and the refusal
// lives only in the handler: the page hides the control, but the page is not
// the guard. Nothing exercised it before this.
//
// The run is started for real rather than faked, because `s.running` is set by
// the seed handler and there is no other way into that state from outside the
// package.
func TestSchemaApplyIsRefusedWhileARunIsInFlight(t *testing.T) {
	h := newServer(t, usersDDL)

	// A dry run: it writes every row inside a transaction and rolls it back, so
	// the database this test leaves behind is the one it was given. The row
	// count only has to outlast one in-process request, which is microseconds —
	// it is kept small so that the wait at the end of this test is short under
	// the race detector, where every write costs several times what it does
	// without it.
	code, body := do(t, h, "POST", "/api/seed", map[string]any{
		"rows":    20000,
		"dry_run": true,
	})
	if code != http.StatusAccepted {
		t.Fatalf("starting the run: want 202, got %d: %v", code, body)
	}

	code, body = do(t, h, "POST", "/api/schema/apply", map[string]any{
		"changes": []map[string]any{{
			"kind":  "create_table",
			"table": "orders",
			"columns": []map[string]any{
				{"name": "id", "type": "INTEGER", "pk": true},
			},
		}},
	})
	if code != http.StatusConflict {
		t.Fatalf("want 409 while a run is in flight, got %d: %v", code, body)
	}
	if msg, _ := body["error"].(string); msg == "" {
		t.Errorf("the refusal says nothing about why: %v", body)
	}

	// Nothing was applied. A guard that returns the right status and creates
	// the table anyway is worse than no guard.
	_, st := do(t, h, "GET", "/api/state", nil)
	if tableNames(st)["orders"] {
		t.Fatal("the refused change was applied")
	}

	// The run outlives the request that started it, so it is waited out rather
	// than left writing into a database the test is about to delete. A second
	// seed is accepted only once the first has finished, which is the same
	// question this test just asked, read the other way round.
	waitForTheRunToFinish(t, h)
}

// waitForTheRunToFinish polls the one signal available from outside the
// package: /api/seed refuses while a run is in flight and accepts once it is
// not.
func waitForTheRunToFinish(t *testing.T, h http.Handler) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		code, _ := do(t, h, "POST", "/api/seed", map[string]any{"rows": 1, "dry_run": true})
		if code == http.StatusAccepted {
			// That second run is one row and finishes at once; give it the
			// moment it needs so the driver is idle when the test returns.
			time.Sleep(200 * time.Millisecond)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the run never finished")
}
