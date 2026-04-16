# how_many_tokens

Personal LLM usage tracker for **flat-rate subscription** coding plans — Claude Max, Codex (ChatGPT Plus/Pro), Minimax. Not built for metered-API billing. The question it answers isn't "how much did I spend?" but "am I using each plan enough to justify it, and am I about to hit a cap?"

## Install

```sh
go install ./cmd/hmt
```

(Or `go build ./cmd/hmt` to get a local `./hmt` binary.)

## Use

```sh
hmt           # ingest new events, print today's glance
hmt -v        # show per-collector scan/insert counts
hmt -no-ingest  # render from existing DB only
```

Typical output:

```
Claude     152 msgs today (no cap data)
Codex      ████░░░░░░  31%  (5h resets in 2h14m)
Minimax    —                                 (no data)
today: 152 msgs — heaviest: Claude (how_many_tokens)
```

State lives at `~/.how_many_tokens/events.db` (single SQLite file). Delete it to re-backfill from scratch.

## How it works

On each run, `hmt` walks per-provider logs from disk, resumes each file from the last byte offset, and inserts new events into SQLite. It's idempotent — re-running a minute later inserts only what's new.

| Provider | Source | Gives us |
|---|---|---|
| Claude Code | `~/.claude/projects/**/*.jsonl` | per-message token usage, model, session, cwd |
| Codex CLI | `~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl` | per-turn message events, **cap utilization %** (5h + weekly) |
| Minimax | stub | nothing yet — v0.2 |

## Known caveats

- **Claude extended-thinking tokens are undercounted.** The JSONL's `message.usage` doesn't include thinking tokens the way Anthropic's dashboard does. Treat the numbers as local-observed trends, not billing truth.
- **Codex cap data goes stale.** Cap % only updates when you actually run Codex. If the last snapshot is older than its reset window, the glance shows "last cap snapshot: Nd ago" instead of a bar — because the data is no longer meaningful.
- **Codex log format drift.** The `codex_cli_rs` rollout format has changed across versions. The collector skips unknown record types rather than failing.
- **Minimax is deferred.** No clean local log source; no collector in v0.1.

## Explicit non-goals for v0.1

Dollar-equivalent cost math. TUI / web dashboard. Multi-machine sync. IDE integrations. Notifications. Providers other than Claude Code and Codex.

The plan file is at `~/.claude/plans/mellow-bubbling-pebble.md`.
