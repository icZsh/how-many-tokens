package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/icZsh/how-many-tokens/internal/collectors"
	"github.com/icZsh/how-many-tokens/internal/event"
)

type Collector struct {
	Root string // defaults to ~/.codex/sessions
}

func New() *Collector {
	home, _ := os.UserHomeDir()
	return &Collector{Root: filepath.Join(home, ".codex", "sessions")}
}

func (c *Collector) Name() string { return "codex" }

func (c *Collector) Scan(_ context.Context, wm collectors.Watermark) ([]event.Event, collectors.Watermark, error) {
	if wm == nil {
		wm = collectors.Watermark{}
	}
	next := collectors.Watermark{}
	for k, v := range wm {
		next[k] = v
	}

	var events []event.Event
	err := filepath.WalkDir(c.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		fi, err := os.Stat(path)
		if err != nil {
			return nil
		}
		startAt := wm[path]
		if startAt > fi.Size() {
			startAt = 0
		}
		if startAt >= fi.Size() {
			next[path] = fi.Size()
			return nil
		}
		fileEvents, newOff, err := parseFile(path, startAt)
		if err != nil {
			next[path] = newOff
			return nil
		}
		events = append(events, fileEvents...)
		next[path] = newOff
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return events, next, err
	}
	return events, next, nil
}

type rolloutLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type sessionMetaPayload struct {
	ID  string `json:"id"`
	CWD string `json:"cwd"`
}

type turnContextPayload struct {
	Model string `json:"model"`
	CWD   string `json:"cwd"`
}

type eventMsgEnvelope struct {
	Type string `json:"type"`
}

type tokenCountPayload struct {
	Type       string `json:"type"`
	RateLimits *struct {
		Primary   *windowStats `json:"primary"`
		Secondary *windowStats `json:"secondary"`
		PlanType  string       `json:"plan_type"`
	} `json:"rate_limits"`
}

type windowStats struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

type taskCompletePayload struct {
	Type   string `json:"type"`
	TurnID string `json:"turn_id"`
}

func parseFile(path string, startAt int64) ([]event.Event, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, startAt, err
	}
	defer f.Close()

	// State carried across the file (meta/context appears before the events that need it).
	// If we resume mid-file, we'll miss the session_meta — fall back to deriving
	// session_id from the filename and cwd from preceding turn_context if seen.
	var sessionID, cwd, model string
	if startAt > 0 {
		// Best-effort: pre-scan from 0 to pick up session_meta, then seek to startAt.
		// Rollouts are small; this is cheap.
		if sid, c, err := preScanMeta(path); err == nil {
			sessionID, cwd = sid, c
		}
	}
	if sessionID == "" {
		sessionID = sessionIDFromFilename(path)
	}

	if _, err := f.Seek(startAt, 0); err != nil {
		return nil, startAt, err
	}

	var out []event.Event
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1<<20), 16<<20)
	off := startAt
	for scanner.Scan() {
		raw := scanner.Bytes()
		lineLen := int64(len(raw)) + 1
		off += lineLen
		if len(raw) == 0 {
			continue
		}
		var rl rolloutLine
		if err := json.Unmarshal(raw, &rl); err != nil {
			continue
		}
		ts, err := time.Parse(time.RFC3339Nano, rl.Timestamp)
		if err != nil {
			continue
		}

		switch rl.Type {
		case "session_meta":
			var p sessionMetaPayload
			if err := json.Unmarshal(rl.Payload, &p); err == nil {
				if p.ID != "" {
					sessionID = p.ID
				}
				if p.CWD != "" {
					cwd = p.CWD
				}
			}
		case "turn_context":
			var p turnContextPayload
			if err := json.Unmarshal(rl.Payload, &p); err == nil {
				if p.Model != "" {
					model = p.Model
				}
				if p.CWD != "" {
					cwd = p.CWD
				}
			}
		case "event_msg":
			var env eventMsgEnvelope
			if err := json.Unmarshal(rl.Payload, &env); err != nil {
				continue
			}
			switch env.Type {
			case "task_complete":
				var p taskCompletePayload
				if err := json.Unmarshal(rl.Payload, &p); err != nil {
					continue
				}
				out = append(out, event.Event{
					Provider:  "codex",
					TS:        ts,
					SessionID: sessionID,
					Project:   event.StrPtr(cwd),
					Model:     event.StrPtr(model),
					Kind:      event.KindMessage,
					RawRef:    fmt.Sprintf("%s:%d", path, off-lineLen),
					DedupKey:  "codex:msg:" + sessionID + ":" + p.TurnID,
				})
			case "token_count":
				var p tokenCountPayload
				if err := json.Unmarshal(rl.Payload, &p); err != nil {
					continue
				}
				if p.RateLimits == nil {
					continue
				}
				plan := event.StrPtr(p.RateLimits.PlanType)
				for _, w := range []struct {
					key   string
					stats *windowStats
				}{{"5h", p.RateLimits.Primary}, {"weekly", p.RateLimits.Secondary}} {
					if w.stats == nil {
						continue
					}
					var resetsAt *time.Time
					if w.stats.ResetsAt > 0 {
						t := time.Unix(w.stats.ResetsAt, 0).UTC()
						resetsAt = &t
					}
					key := w.key
					up := w.stats.UsedPercent
					out = append(out, event.Event{
						Provider:    "codex",
						TS:          ts,
						SessionID:   sessionID,
						Project:     event.StrPtr(cwd),
						Kind:        event.KindLimitSnapshot,
						PlanTier:    plan,
						UsedPercent: &up,
						WindowKey:   &key,
						ResetsAt:    resetsAt,
						RawRef:      fmt.Sprintf("%s:%d", path, off-lineLen),
						DedupKey:    "codex:limit:" + sessionID + ":" + key + ":" + ts.UTC().Format(time.RFC3339Nano),
					})
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return out, off, err
	}
	return out, off, nil
}

func preScanMeta(path string) (sessionID, cwd string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1<<20), 16<<20)
	for scanner.Scan() {
		var rl rolloutLine
		if err := json.Unmarshal(scanner.Bytes(), &rl); err != nil {
			continue
		}
		if rl.Type != "session_meta" {
			continue
		}
		var p sessionMetaPayload
		if err := json.Unmarshal(rl.Payload, &p); err != nil {
			continue
		}
		return p.ID, p.CWD, nil
	}
	return "", "", scanner.Err()
}

// sessionIDFromFilename extracts the UUID-ish segment from a rollout filename
// like rollout-2026-03-24T08-39-13-019d2080-043f-7e12-8cf7-1a6d89a6ed61.jsonl.
// Used as a fallback session_id when we resume a file mid-stream.
func sessionIDFromFilename(path string) string {
	base := filepath.Base(path)
	base = strings.TrimSuffix(base, ".jsonl")
	const prefix = "rollout-"
	if !strings.HasPrefix(base, prefix) {
		return base
	}
	// Timestamp "YYYY-MM-DDTHH-MM-SS" contributes 5 dashes before the UUID.
	// Split into 6 parts so the 6th chunk is the full UUID.
	rest := base[len(prefix):]
	parts := strings.SplitN(rest, "-", 6)
	if len(parts) < 6 {
		return base
	}
	return parts[5]
}
