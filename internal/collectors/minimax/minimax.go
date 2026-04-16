package minimax

import (
	"context"

	"github.com/icZsh/how-many-tokens/internal/collectors"
	"github.com/icZsh/how-many-tokens/internal/event"
)

// Collector is a v0.1 stub. Minimax has no confirmed local log we can tail, and
// their dashboard is web-only. The intended v0.2 paths are (a) authenticated
// poll of platform.minimax.io's Token Plan endpoint using an API key, or (b) a
// manual `hmt import minimax <csv>` command. Neither is built yet.
type Collector struct{}

func New() *Collector { return &Collector{} }

func (c *Collector) Name() string { return "minimax" }

func (c *Collector) Scan(_ context.Context, wm collectors.Watermark) ([]event.Event, collectors.Watermark, error) {
	return nil, wm, nil
}
