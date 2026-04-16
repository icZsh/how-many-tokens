package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"github.com/icZsh/how-many-tokens/internal/event"
)

type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS events (
	dedup_key       TEXT PRIMARY KEY,
	provider        TEXT NOT NULL,
	ts              TEXT NOT NULL,
	session_id      TEXT,
	project         TEXT,
	model           TEXT,
	kind            TEXT NOT NULL,
	input_tokens    INTEGER,
	output_tokens   INTEGER,
	cache_read      INTEGER,
	cache_write     INTEGER,
	plan_tier       TEXT,
	used_percent    REAL,
	window_key      TEXT,
	resets_at       TEXT,
	raw_ref         TEXT
);
CREATE INDEX IF NOT EXISTS idx_events_provider_ts ON events(provider, ts);
CREATE INDEX IF NOT EXISTS idx_events_kind_ts     ON events(kind, ts);

CREATE TABLE IF NOT EXISTS watermarks (
	source TEXT PRIMARY KEY,
	cursor TEXT NOT NULL
);
`

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) InsertEvents(events []event.Event) (inserted int, err error) {
	if len(events) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO events
		(dedup_key, provider, ts, session_id, project, model, kind,
		 input_tokens, output_tokens, cache_read, cache_write,
		 plan_tier, used_percent, window_key, resets_at, raw_ref)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	for _, e := range events {
		var resetsAt any
		if e.ResetsAt != nil {
			resetsAt = e.ResetsAt.UTC().Format(time.RFC3339)
		}
		res, err2 := stmt.Exec(
			e.DedupKey, e.Provider, e.TS.UTC().Format(time.RFC3339Nano),
			nullStr(e.SessionID), ptrToAny(e.Project), ptrToAny(e.Model), string(e.Kind),
			ptrToAny(e.InputTokens), ptrToAny(e.OutputTokens),
			ptrToAny(e.CacheRead), ptrToAny(e.CacheWrite),
			ptrToAny(e.PlanTier), ptrToAny(e.UsedPercent), ptrToAny(e.WindowKey),
			resetsAt, e.RawRef,
		)
		if err2 != nil {
			err = err2
			return inserted, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			inserted++
		}
	}
	if err = tx.Commit(); err != nil {
		return inserted, err
	}
	return inserted, nil
}

func (s *Store) GetWatermark(source string) (map[string]int64, error) {
	var raw string
	err := s.db.QueryRow(`SELECT cursor FROM watermarks WHERE source = ?`, source).Scan(&raw)
	if err == sql.ErrNoRows {
		return map[string]int64{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) SetWatermark(source string, cursor map[string]int64) error {
	b, err := json.Marshal(cursor)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO watermarks(source, cursor) VALUES(?, ?)
		ON CONFLICT(source) DO UPDATE SET cursor = excluded.cursor`, source, string(b))
	return err
}

type LimitRow struct {
	Provider    string
	WindowKey   string
	UsedPercent float64
	ResetsAt    *time.Time
	TS          time.Time
	PlanTier    string
}

// LatestLimits returns the most recent limit_snapshot per (provider, window_key).
func (s *Store) LatestLimits() ([]LimitRow, error) {
	rows, err := s.db.Query(`
		SELECT provider, window_key, used_percent, resets_at, ts, COALESCE(plan_tier, '')
		FROM events e
		WHERE kind = 'limit_snapshot'
		  AND ts = (
		      SELECT MAX(ts) FROM events
		      WHERE kind = 'limit_snapshot'
		        AND provider = e.provider
		        AND window_key = e.window_key
		  )
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LimitRow
	for rows.Next() {
		var r LimitRow
		var resetsAt sql.NullString
		var tsStr string
		if err := rows.Scan(&r.Provider, &r.WindowKey, &r.UsedPercent, &resetsAt, &tsStr, &r.PlanTier); err != nil {
			return nil, err
		}
		if resetsAt.Valid {
			t, err := time.Parse(time.RFC3339, resetsAt.String)
			if err == nil {
				r.ResetsAt = &t
			}
		}
		if t, err := time.Parse(time.RFC3339Nano, tsStr); err == nil {
			r.TS = t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type TodayRow struct {
	Provider        string
	MessageCount    int
	InputTokens     int64
	OutputTokens    int64
	HeaviestProject string
}

// TodayCounts returns per-provider message counts, token sums, and the
// most-used project (by message count) for the current local day.
func (s *Store) TodayCounts(now time.Time) ([]TodayRow, error) {
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UTC()
	end := start.Add(24 * time.Hour)
	startStr := start.Format(time.RFC3339Nano)
	endStr := end.Format(time.RFC3339Nano)

	rows, err := s.db.Query(`
		SELECT provider,
		       COUNT(*)                            AS msgs,
		       COALESCE(SUM(input_tokens),  0)     AS input_toks,
		       COALESCE(SUM(output_tokens), 0)     AS output_toks
		FROM events
		WHERE kind = 'message' AND ts >= ? AND ts < ?
		GROUP BY provider
	`, startStr, endStr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byProvider := map[string]*TodayRow{}
	var out []TodayRow
	for rows.Next() {
		var r TodayRow
		if err := rows.Scan(&r.Provider, &r.MessageCount, &r.InputTokens, &r.OutputTokens); err != nil {
			return nil, err
		}
		out = append(out, r)
		byProvider[r.Provider] = &out[len(out)-1]
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Heaviest project per provider today
	prows, err := s.db.Query(`
		SELECT provider, COALESCE(project, ''), COUNT(*) as n
		FROM events
		WHERE kind = 'message' AND ts >= ? AND ts < ?
		GROUP BY provider, project
		ORDER BY n DESC
	`, startStr, endStr)
	if err != nil {
		return out, nil
	}
	defer prows.Close()
	for prows.Next() {
		var provider, project string
		var n int
		if err := prows.Scan(&provider, &project, &n); err != nil {
			continue
		}
		if tr, ok := byProvider[provider]; ok && tr.HeaviestProject == "" && project != "" {
			tr.HeaviestProject = project
		}
	}
	return out, nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func ptrToAny[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}
