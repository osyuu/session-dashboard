# Coding standards

Judgement calls for review. Mechanical checks (gofmt, go vet, tests) run in `.github/workflows/ci.yml` and are not repeated here.

## Docs follow the screen

`README.md`'s 畫面 section describes every panel and key. A change to what a panel shows, or to a key, updates that section in the same change. A spec's "only the TUI model changes" scopes the code, not this README section.

## TUI fixtures use real shapes

Hand-built Snapshots in `internal/tui` tests use names and values in the shapes the Collector produces: subagent Sources are `sub: worker N` or `sub: ticket NN`, Projects are directory names that can be long and share a prefix. A test whose fixture names are shorter than real ones can pass while real data is cut or misaligned. Behaviour that depends on name length or format also gets a case built from `collected(t)`, the Collector's own fixture output.

## Terminal width, not runes

Anything that measures or slices screen text uses display width (`ansi.StringWidth`, `ansi.Cut`), in code and tests alike: labels such as 里程碑 and 其他 are two columns per rune. Panel positions in tests come from the layout (`chartWidth`, `progressWidth`), not literal column numbers.
