package event

import "time"

type Kind string

const (
	KindMessage       Kind = "message"
	KindLimitSnapshot Kind = "limit_snapshot"
)

type Event struct {
	Provider     string
	TS           time.Time
	SessionID    string
	Project      *string
	Model        *string
	Kind         Kind
	InputTokens  *int
	OutputTokens *int
	CacheRead    *int
	CacheWrite   *int
	PlanTier     *string
	UsedPercent  *float64
	WindowKey    *string
	ResetsAt     *time.Time
	RawRef       string
	DedupKey     string
}

func StrPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func IntPtr(i int) *int         { return &i }
func F64Ptr(f float64) *float64 { return &f }
func TimePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
