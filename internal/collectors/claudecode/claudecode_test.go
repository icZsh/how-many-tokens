package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Locate the repo-root testdata directory by walking up from this package.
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

// stageFixture copies the named testdata file into a fresh temp dir shaped
// like ~/.claude/projects/<slug>/<file>.
func stageFixture(t *testing.T, name string) string {
	t.Helper()
	src := filepath.Join(testdataDir(t), name)
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	root := t.TempDir()
	projDir := filepath.Join(root, "-tmp-proj-A")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(projDir, "session.jsonl")
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestScan_EmitsOnlyAssistantLinesWithUsage(t *testing.T) {
	root := stageFixture(t, "claude_sample.jsonl")
	c := &Collector{Root: root}

	events, wm, err := c.Scan(context.Background(), nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if got, want := len(events), 2; got != want {
		t.Fatalf("events len = %d, want %d", got, want)
	}
	// First event: a-1 with usage
	e := events[0]
	if e.Provider != "claude_code" {
		t.Errorf("provider = %q", e.Provider)
	}
	if e.DedupKey != "claude_code:sess-A:a-1" {
		t.Errorf("dedupKey = %q", e.DedupKey)
	}
	if e.InputTokens == nil || *e.InputTokens != 10 {
		t.Errorf("input_tokens = %v, want 10", e.InputTokens)
	}
	if e.OutputTokens == nil || *e.OutputTokens != 20 {
		t.Errorf("output_tokens = %v, want 20", e.OutputTokens)
	}
	if e.CacheWrite == nil || *e.CacheWrite != 5 {
		t.Errorf("cache_write = %v, want 5", e.CacheWrite)
	}
	if e.Model == nil || *e.Model != "claude-opus-4-6" {
		t.Errorf("model = %v", e.Model)
	}
	if e.Project == nil || *e.Project != "/tmp/proj-A" {
		t.Errorf("project = %v", e.Project)
	}
	// Second event should be a-3 (a-2 has no usage and must be skipped)
	if events[1].DedupKey != "claude_code:sess-A:a-3" {
		t.Errorf("second event dedupKey = %q, want claude_code:sess-A:a-3", events[1].DedupKey)
	}
	// Watermark should be populated for the staged file
	if len(wm) != 1 {
		t.Errorf("watermark entries = %d, want 1", len(wm))
	}
}

func TestScan_IsIdempotentViaWatermark(t *testing.T) {
	root := stageFixture(t, "claude_sample.jsonl")
	c := &Collector{Root: root}

	_, wm1, err := c.Scan(context.Background(), nil)
	if err != nil {
		t.Fatalf("Scan #1: %v", err)
	}
	events2, wm2, err := c.Scan(context.Background(), wm1)
	if err != nil {
		t.Fatalf("Scan #2: %v", err)
	}
	if len(events2) != 0 {
		t.Errorf("resumed scan emitted %d events, want 0", len(events2))
	}
	// Watermark should be unchanged.
	for k, v := range wm1 {
		if wm2[k] != v {
			t.Errorf("watermark for %s drifted: %d -> %d", k, v, wm2[k])
		}
	}
}
