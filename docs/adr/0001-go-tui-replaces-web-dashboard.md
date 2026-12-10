---
status: accepted
---

# Go TUI replaces the web dashboard

The dashboard is meant to sit beside the Claude Code sessions it compares, so it moves from a Python server plus browser page to a single Go binary with a terminal UI (Bubble Tea). That gives us a terminal pane instead of a browser tab, a binary with no `uv`/Python install, and incremental transcript reads in place of a full re-read every 5 seconds. The web version is deleted rather than kept alongside it, so that transcript parsing has one implementation instead of two drifting copies.

## Considered Options

- **C++ (FTXUI)**: workable, but building and distributing a single binary across platforms costs far more than in Go, with no speed gain that matters (the bottleneck is file I/O).
- **Keep the web UI**: a Python copy would drift from the Go one. If a browser view is wanted again, re-add it as a Go `serve` subcommand with the page embedded in the binary.

## Consequences

- Hovering the chart to read values is replaced by a keyboard cursor.
- Windows is unsupported: its transcript folder naming has never been handled.
