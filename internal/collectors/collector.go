package collectors

import (
	"context"

	"github.com/icZsh/how-many-tokens/internal/event"
)

// Watermark is an opaque cursor a Collector persists between runs.
// For JSONL collectors it's typically a map of file-path -> byte-offset.
type Watermark map[string]int64

type Collector interface {
	Name() string
	Scan(ctx context.Context, wm Watermark) (events []event.Event, next Watermark, err error)
}
