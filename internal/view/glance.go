package view

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/icZsh/how-many-tokens/internal/store"
)

// Providers appear in this fixed order in the glance.
var providerOrder = []struct {
	Key   string
	Label string
}{
	{"claude_code", "Claude"},
	{"codex", "Codex"},
	{"minimax", "Minimax"},
}

const barWidth = 10

var (
	labelStyle = lipgloss.NewStyle().Width(9)
	dimStyle   = lipgloss.NewStyle().Faint(true)
	warnStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	critStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	okStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
)

// Render writes the 4-line daily glance to w.
func Render(w io.Writer, s *store.Store, now time.Time) error {
	limits, err := s.LatestLimits()
	if err != nil {
		return err
	}
	today, err := s.TodayCounts(now)
	if err != nil {
		return err
	}

	// Index limits by provider, preferring the 5h ("primary") window for display.
	type limitPick struct {
		row store.LimitRow
		ok  bool
	}
	pick := map[string]limitPick{}
	for _, l := range limits {
		cur, exists := pick[l.Provider]
		// Prefer 5h, fall back to weekly.
		if !exists || (cur.row.WindowKey != "5h" && l.WindowKey == "5h") {
			pick[l.Provider] = limitPick{row: l, ok: true}
		}
	}

	todayByProv := map[string]store.TodayRow{}
	totalMsgs := 0
	var heaviestProvider string
	var heaviestCount int
	for _, t := range today {
		todayByProv[t.Provider] = t
		totalMsgs += t.MessageCount
		if t.MessageCount > heaviestCount {
			heaviestCount = t.MessageCount
			heaviestProvider = t.Provider
		}
	}

	for _, p := range providerOrder {
		line := formatProviderLine(p.Label, p.Key, pick[p.Key].ok, pick[p.Key].row, todayByProv[p.Key], now)
		fmt.Fprintln(w, line)
	}

	// Summary line
	summary := formatSummary(totalMsgs, heaviestProvider, todayByProv[heaviestProvider])
	fmt.Fprintln(w, summary)
	return nil
}

// A limit snapshot is "stale" if its ResetsAt has already passed — the window
// rolled over and we haven't seen a post-rollover snapshot from the provider.
func snapshotStale(l store.LimitRow, now time.Time) bool {
	if l.ResetsAt == nil {
		return false
	}
	return l.ResetsAt.Before(now)
}

func formatProviderLine(label, key string, haveLimit bool, l store.LimitRow, today store.TodayRow, now time.Time) string {
	lbl := labelStyle.Render(label)

	if haveLimit && !snapshotStale(l, now) {
		bar := bar(l.UsedPercent, barWidth)
		pct := fmt.Sprintf("%3.0f%%", l.UsedPercent)
		ctx := windowContext(l, now)
		return fmt.Sprintf("%s  %s  %s  %s", lbl, bar, colorPct(pct, l.UsedPercent), dimStyle.Render(ctx))
	}

	if haveLimit {
		// Stale — window has already rolled over; fall back to message count with a staleness hint.
		age := humanDur(now.Sub(l.TS))
		hint := dimStyle.Render(fmt.Sprintf("(last cap snapshot: %s ago)", age))
		if today.MessageCount > 0 {
			return fmt.Sprintf("%s  %d msgs today %s", lbl, today.MessageCount, hint)
		}
		return fmt.Sprintf("%s  %s", lbl, hint)
	}

	// No rate-limit data — show today's message count instead.
	if today.MessageCount > 0 {
		body := fmt.Sprintf("%d msgs today", today.MessageCount)
		note := dimStyle.Render("(no cap data)")
		return fmt.Sprintf("%s  %s %s", lbl, body, note)
	}
	return fmt.Sprintf("%s  %s", lbl, dimStyle.Render("—                                 (no data)"))
}

func bar(pct float64, width int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := int(pct / 100.0 * float64(width))
	if pct > 0 && filled == 0 {
		filled = 1
	}
	s := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
	switch {
	case pct >= 90:
		return critStyle.Render(s)
	case pct >= 70:
		return warnStyle.Render(s)
	default:
		return okStyle.Render(s)
	}
}

func colorPct(s string, pct float64) string {
	switch {
	case pct >= 90:
		return critStyle.Render(s)
	case pct >= 70:
		return warnStyle.Render(s)
	default:
		return s
	}
}

func windowContext(l store.LimitRow, now time.Time) string {
	var winLabel string
	switch l.WindowKey {
	case "5h":
		winLabel = "5h"
	case "weekly":
		winLabel = "weekly"
	default:
		winLabel = l.WindowKey
	}
	if l.ResetsAt == nil {
		return "(" + winLabel + ")"
	}
	d := l.ResetsAt.Sub(now).Round(time.Minute)
	if d <= 0 {
		return "(" + winLabel + " reset pending)"
	}
	return fmt.Sprintf("(%s resets in %s)", winLabel, humanDur(d))
}

func humanDur(d time.Duration) string {
	d = d.Round(time.Minute)
	h := int(d.Hours())
	m := int(d.Minutes()) - h*60
	switch {
	case h >= 24:
		days := h / 24
		remH := h - days*24
		if remH == 0 {
			return fmt.Sprintf("%dd", days)
		}
		return fmt.Sprintf("%dd%dh", days, remH)
	case h > 0:
		return fmt.Sprintf("%dh%02dm", h, m)
	default:
		return fmt.Sprintf("%dm", m)
	}
}

func formatSummary(total int, heaviest string, t store.TodayRow) string {
	if total == 0 {
		return dimStyle.Render("today: no activity yet")
	}
	providerLabel := heaviest
	for _, p := range providerOrder {
		if p.Key == heaviest {
			providerLabel = p.Label
			break
		}
	}
	parts := []string{fmt.Sprintf("today: %d msgs", total)}
	if heaviest != "" {
		proj := t.HeaviestProject
		if proj != "" {
			proj = filepath.Base(proj)
			parts = append(parts, fmt.Sprintf("heaviest: %s (%s)", providerLabel, proj))
		} else {
			parts = append(parts, fmt.Sprintf("heaviest: %s", providerLabel))
		}
	}
	return strings.Join(parts, " — ")
}
