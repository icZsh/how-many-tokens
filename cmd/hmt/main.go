package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/icZsh/how-many-tokens/internal/collectors"
	"github.com/icZsh/how-many-tokens/internal/collectors/claudecode"
	"github.com/icZsh/how-many-tokens/internal/collectors/codex"
	"github.com/icZsh/how-many-tokens/internal/collectors/minimax"
	"github.com/icZsh/how-many-tokens/internal/store"
	"github.com/icZsh/how-many-tokens/internal/view"
)

func main() {
	var (
		noIngest = flag.Bool("no-ingest", false, "skip ingest, render from existing DB only")
		verbose  = flag.Bool("v", false, "verbose ingest output")
	)
	flag.Parse()

	if err := run(*noIngest, *verbose); err != nil {
		fmt.Fprintln(os.Stderr, "hmt:", err)
		os.Exit(1)
	}
}

func run(noIngest, verbose bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dbPath := filepath.Join(home, ".how_many_tokens", "events.db")
	s, err := store.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer s.Close()

	if !noIngest {
		ctx := context.Background()
		coll := []collectors.Collector{
			claudecode.New(),
			codex.New(),
			minimax.New(),
		}
		for _, c := range coll {
			wm, err := s.GetWatermark(c.Name())
			if err != nil {
				fmt.Fprintf(os.Stderr, "watermark %s: %v\n", c.Name(), err)
				continue
			}
			events, next, err := c.Scan(ctx, wm)
			if err != nil {
				fmt.Fprintf(os.Stderr, "scan %s: %v\n", c.Name(), err)
			}
			n, err := s.InsertEvents(events)
			if err != nil {
				fmt.Fprintf(os.Stderr, "insert %s: %v\n", c.Name(), err)
				continue
			}
			if err := s.SetWatermark(c.Name(), next); err != nil {
				fmt.Fprintf(os.Stderr, "save watermark %s: %v\n", c.Name(), err)
			}
			if verbose {
				fmt.Fprintf(os.Stderr, "ingest %-12s  scanned=%d inserted=%d\n", c.Name(), len(events), n)
			}
		}
	}

	return view.Render(os.Stdout, s, time.Now())
}
