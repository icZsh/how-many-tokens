package codex

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/icZsh/how-many-tokens/internal/event"
)

func testdataDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := wd
	for range 6 {
		cand := filepath.Join(dir, "testdata")
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatalf("testdata not found from %s", wd)
	return ""
}

func stageFixture(t *testing.T, name string) string {
	t.Helper()
	src := filepath.Join(testdataDir(t), name)
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dayDir := filepath.Join(root, "2026", "04", "14")
	if err := os.MkdirAll(dayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dayDir, "rollout-2026-04-14T01-00-00-019d-session-uuid.jsonl")
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func countKind(events []event.Event, kind event.Kind) int {
	n := 0
	for _, e := range events {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

func TestScan_EmitsMessagesAndLimitSnapshots(t *testing.T) {
	root := stageFixture(t, "codex_sample.jsonl")
	c := &Collector{Root: root}

	events, wm, err := c.Scan(context.Background(), nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	// 2 task_complete -> 2 messages; 2 token_count -> 4 limit snapshots (primary+secondary each)
	if got := countKind(events, event.KindMessage); got != 2 {
		t.Errorf("message events = %d, want 2", got)
	}
	if got := countKind(events, event.KindLimitSnapshot); got != 4 {
		t.Errorf("limit_snapshot events = %d, want 4", got)
	}

	// Session ID should come from session_meta, not the filename fallback.
	for _, e := range events {
		if e.SessionID != "019d-session-uuid" {
			t.Errorf("session id = %q, want 019d-session-uuid", e.SessionID)
		}
		if e.Provider != "codex" {
			t.Errorf("provider = %q", e.Provider)
		}
	}

	// Model should be picked up from turn_context.
	foundModel := false
	for _, e := range events {
		if e.Kind == event.KindMessage && e.Model != nil && *e.Model == "gpt-5.4" {
			foundModel = true
			break
		}
	}
	if !foundModel {
		t.Errorf("no message event with model gpt-5.4")
	}

	// Limit snapshots: window_keys should be 5h and weekly, used_percent populated.
	windowHits := map[string]int{}
	for _, e := range events {
		if e.Kind == event.KindLimitSnapshot && e.WindowKey != nil {
			windowHits[*e.WindowKey]++
		}
	}
	if windowHits["5h"] != 2 {
		t.Errorf("5h snapshots = %d, want 2", windowHits["5h"])
	}
	if windowHits["weekly"] != 2 {
		t.Errorf("weekly snapshots = %d, want 2", windowHits["weekly"])
	}

	// Watermark populated for the staged file.
	if len(wm) != 1 {
		t.Errorf("watermark entries = %d, want 1", len(wm))
	}
}

func TestScan_DedupKeysAreStable(t *testing.T) {
	root := stageFixture(t, "codex_sample.jsonl")
	c := &Collector{Root: root}

	events1, _, err := c.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	events2, _, err := c.Scan(context.Background(), nil) // scan from scratch again
	if err != nil {
		t.Fatal(err)
	}
	if len(events1) != len(events2) {
		t.Fatalf("run1=%d run2=%d", len(events1), len(events2))
	}
	for i := range events1 {
		if events1[i].DedupKey != events2[i].DedupKey {
			t.Errorf("dedup key drifted at %d: %q vs %q", i, events1[i].DedupKey, events2[i].DedupKey)
		}
	}
}

func TestScan_IsIdempotentViaWatermark(t *testing.T) {
	root := stageFixture(t, "codex_sample.jsonl")
	c := &Collector{Root: root}

	_, wm1, err := c.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	events2, _, err := c.Scan(context.Background(), wm1)
	if err != nil {
		t.Fatal(err)
	}
	if len(events2) != 0 {
		t.Errorf("resumed scan emitted %d events, want 0", len(events2))
	}
}

func TestSessionIDFromFilename(t *testing.T) {
	got := sessionIDFromFilename("/x/rollout-2026-03-24T08-39-13-019d2080-043f-7e12-8cf7-1a6d89a6ed61.jsonl")
	want := "019d2080-043f-7e12-8cf7-1a6d89a6ed61"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
