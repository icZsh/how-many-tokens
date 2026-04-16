package claudecode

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
	Root string // defaults to ~/.claude/projects
}

func New() *Collector {
	home, _ := os.UserHomeDir()
	return &Collector{Root: filepath.Join(home, ".claude", "projects")}
}

func (c *Collector) Name() string { return "claude_code" }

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
			return nil // skip unreadable entries, don't abort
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
			// file was truncated/rotated; restart from 0
			startAt = 0
		}
		if startAt >= fi.Size() {
			next[path] = fi.Size()
			return nil
		}
		fileEvents, newOff, err := parseFile(path, startAt)
		if err != nil {
			// record partial progress but don't fail the whole scan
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

type line struct {
	Type      string `json:"type"`
	UUID      string `json:"uuid"`
	SessionID string `json:"sessionId"`
	Timestamp string `json:"timestamp"`
	CWD       string `json:"cwd"`
	Message   *struct {
		Model string `json:"model"`
		Usage *struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

func parseFile(path string, startAt int64) ([]event.Event, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, startAt, err
	}
	defer f.Close()
	if _, err := f.Seek(startAt, 0); err != nil {
		return nil, startAt, err
	}

	var out []event.Event
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1<<20), 16<<20) // allow big lines
	off := startAt
	for scanner.Scan() {
		raw := scanner.Bytes()
		lineLen := int64(len(raw)) + 1 // include newline
		off += lineLen
		if len(raw) == 0 {
			continue
		}
		var l line
		if err := json.Unmarshal(raw, &l); err != nil {
			continue // skip malformed
		}
		if l.Type != "assistant" || l.Message == nil || l.Message.Usage == nil {
			continue
		}
		ts, err := time.Parse(time.RFC3339Nano, l.Timestamp)
		if err != nil {
			continue
		}
		u := l.Message.Usage
		e := event.Event{
			Provider:     "claude_code",
			TS:           ts,
			SessionID:    l.SessionID,
			Project:      event.StrPtr(l.CWD),
			Model:        event.StrPtr(l.Message.Model),
			Kind:         event.KindMessage,
			InputTokens:  event.IntPtr(u.InputTokens),
			OutputTokens: event.IntPtr(u.OutputTokens),
			CacheRead:    event.IntPtr(u.CacheReadInputTokens),
			CacheWrite:   event.IntPtr(u.CacheCreationInputTokens),
			RawRef:       fmt.Sprintf("%s:%d", path, off-lineLen),
			DedupKey:     "claude_code:" + l.SessionID + ":" + l.UUID,
		}
		out = append(out, e)
	}
	if err := scanner.Err(); err != nil {
		// truncate off to last good position on scanner error
		return out, off, err
	}
	return out, off, nil
}
