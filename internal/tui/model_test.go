package tui

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/osyuu/session-dashboard/internal/collect"
)

func TestMain(m *testing.M) {
	time.Local = time.UTC
	os.Exit(m.Run())
}

func row(ts string, u collect.Usage) collect.Row {
	return collect.Row{TS: ts, Source: "main", Usage: u}
}

// Weighted cumulative values, worked out by hand:
// alpha 10:00:03 = 10 + 2000×1.25 + 50×5 = 2760; 10:00:06 adds 5 + 3000×0.1 = 305 (3065);
// 10:00:08 adds 1 + 4000×0.1 + 300×5 = 1901 (4966). beta 10:00:05 = 20 + 1000×1.25 + 80×5 = 1670.
func fixedSnapshot() collect.Snapshot {
	alpha := []collect.Row{
		row("2026-01-01T10:00:03.000Z", collect.Usage{Input: 10, CacheWrite: 2000, Output: 50}),
		row("2026-01-01T10:00:06.000Z", collect.Usage{Input: 5, CacheRead: 3000}),
		row("2026-01-01T10:00:08.000Z", collect.Usage{Input: 1, CacheRead: 4000, Output: 300}),
	}
	beta := []collect.Row{
		row("2026-01-01T10:00:05.000Z", collect.Usage{Input: 20, CacheWrite: 1000, Output: 80}),
	}
	return collect.Snapshot{
		Weights: collect.Weights,
		Order:   []string{"alpha", "beta"},
		Base:    "main",
		Projects: map[string]collect.ProjectData{
			"alpha": {
				Rows:    alpha,
				Sources: []collect.SourceTotal{{Source: "main", Calls: 3, Usage: collect.Usage{Input: 16, CacheWrite: 2000, CacheRead: 7000, Output: 350}}},
				Events: []collect.Event{
					{TS: "2026-01-01T10:00:03.000Z", Kind: "judgement", Actor: "主 agent", Text: "I chose Go instead of C++"},
					{TS: "2026-01-01T10:00:04.000Z", Kind: "delegate", Actor: "主 agent", Text: "[Explore] explore the repo"},
					{TS: "2026-01-01T10:00:15Z", Kind: "commit", Actor: "git", Text: "8fac28f feat: add reader"},
				},
				Tags: []string{"v0.1"},
			},
			"beta": {
				Rows:    beta,
				Sources: []collect.SourceTotal{{Source: "main", Calls: 1, Usage: collect.Usage{Input: 20, CacheWrite: 1000, Output: 80}}},
				Events:  []collect.Event{{TS: "2026-01-01T10:00:05.000Z", Kind: "directive", Actor: "你", Text: "Do the same task the other way"}},
				Tags:    []string{},
			},
		},
	}
}

var refreshedAt = time.Date(2026, 1, 1, 10, 0, 20, 0, time.UTC)

func send(m tea.Model, msgs ...tea.Msg) tea.Model {
	for _, msg := range msgs {
		m, _ = m.Update(msg)
	}
	return m
}

func key(s string) tea.Msg {
	switch s {
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// showing renders snap on a 100×30 terminal with the wall clock fixed at now.
func showing(snap collect.Snapshot, now time.Time) tea.Model {
	m := New(nil)
	m.now = func() time.Time { return now }
	return send(m, tea.WindowSizeMsg{Width: 100, Height: 30}, snapshotMsg{snap: snap, at: refreshedAt})
}

func ready() tea.Model { return showing(fixedSnapshot(), refreshedAt) }

func screen(m tea.Model) string { return ansi.Strip(m.View()) }

// lineWith is the first screen line containing every one of want; the Gap panel
// is the first panel, so a Project name alone finds its Gap row.
func lineWith(t *testing.T, s string, want ...string) string {
	t.Helper()
next:
	for _, line := range strings.Split(s, "\n") {
		for _, w := range want {
			if !strings.Contains(line, w) {
				continue next
			}
		}
		return line
	}
	t.Fatalf("no line contains all of %q:\n%s", want, s)
	return ""
}

func TestBaselineIsTheLowestTotalAndOthersShowTheirGap(t *testing.T) {
	s := screen(ready())

	// Weighted: alpha 4966, beta 1670. 4966 ÷ 1670 ≈ 2.97, 4966 − 1670 = 3296.
	if r := lineWith(t, s, "beta"); !strings.Contains(r, "基準") || !strings.Contains(r, "1.7k") {
		t.Fatalf("beta has the lowest total and should be marked as Baseline with its total: %q", r)
	}
	if r := lineWith(t, s, "alpha"); !strings.Contains(r, "×3.0 +3.3k") || !strings.Contains(r, "5.0k") || strings.Contains(r, "基準") {
		t.Fatalf("alpha should show its total and Gap ×3.0 +3.3k: %q", r)
	}
}

func TestQuitKeys(t *testing.T) {
	for _, k := range []tea.Msg{key("q"), tea.KeyMsg{Type: tea.KeyCtrlC}} {
		_, cmd := ready().Update(k)
		if cmd == nil {
			t.Fatalf("%v should quit", k)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatalf("%v should quit", k)
		}
	}
}

func TestMetricKeyCanMoveTheBaseline(t *testing.T) {
	// Input is the fifth Metric: alpha 10 + 5 + 1 = 16, beta 20, so alpha becomes the Baseline.
	s := screen(send(ready(), key("m"), key("m"), key("m"), key("m")))

	if r := lineWith(t, s, "1 差距"); !strings.Contains(r, "輸入") {
		t.Fatalf("the Gap panel border should name the input Metric: %q", r)
	}
	if r := lineWith(t, s, "alpha"); !strings.Contains(r, "基準") {
		t.Fatalf("alpha has the lowest input total and should be the Baseline: %q", r)
	}
	if r := lineWith(t, s, "beta"); strings.Contains(r, "基準") || !strings.Contains(r, "+4") {
		t.Fatalf("beta should show a Gap of +4 input tokens: %q", r)
	}
}

func TestSingleProjectHasNoBaseline(t *testing.T) {
	snap := fixedSnapshot()
	snap.Order = []string{"alpha"}

	if s := screen(showing(snap, refreshedAt)); strings.Contains(s, "基準") || strings.Contains(lineWith(t, s, "alpha"), "×") {
		t.Fatalf("a single Project has nothing to compare against:\n%s", s)
	}
}

func TestZeroBaselineShowsOnlyTheDifference(t *testing.T) {
	// Cache read: alpha 3000 + 4000 = 7000, beta 0.
	s := screen(send(ready(), key("m")))

	r := lineWith(t, s, "alpha")
	if !strings.Contains(r, "+7.0k") || strings.Contains(r, "×") {
		t.Fatalf("against a zero Baseline alpha should show only +7.0k: %q", r)
	}
}

func TestBurnRateCoversTheLastFiveMinutes(t *testing.T) {
	// Window 10:00:04–10:05:04 drops alpha's 10:00:03 call (2760):
	// alpha (305 + 1901) ÷ 5 = 441.2 a minute, beta 1670 ÷ 5 = 334.
	s := screen(showing(fixedSnapshot(), time.Date(2026, 1, 1, 10, 5, 4, 0, time.UTC)))

	if r := lineWith(t, s, "alpha"); !strings.Contains(r, "441/分") {
		t.Fatalf("alpha should burn 441 a minute: %q", r)
	}
	if r := lineWith(t, s, "beta"); !strings.Contains(r, "334/分") {
		t.Fatalf("beta should burn 334 a minute: %q", r)
	}
}

func TestProjectWithoutRecentCallsIsIdle(t *testing.T) {
	// Every call is more than five minutes before 10:10.
	s := screen(showing(fixedSnapshot(), time.Date(2026, 1, 1, 10, 10, 0, 0, time.UTC)))

	for _, name := range []string{"alpha", "beta"} {
		if r := lineWith(t, s, name); !strings.Contains(r, "閒置") || strings.Contains(r, "/分") {
			t.Fatalf("%s made no call in the last five minutes and should be idle: %q", name, r)
		}
	}
}

func TestSparklinePutsTheCurrentMinuteOnTheRight(t *testing.T) {
	// At 10:00:30 the current minute is 10:00 and 09:46 is fourteen minutes back, the
	// leftmost cell. Weighted 50 at 09:46 against 5000 now is the lowest step.
	snap := fixedSnapshot()
	snap.Order = []string{"alpha"}
	snap.Projects["alpha"] = collect.ProjectData{Rows: []collect.Row{
		row("2026-01-01T09:46:10.000Z", collect.Usage{Output: 10}),
		row("2026-01-01T10:00:10.000Z", collect.Usage{Output: 1000}),
	}}

	r := lineWith(t, screen(showing(snap, time.Date(2026, 1, 1, 10, 0, 30, 0, time.UTC))), "alpha")

	if want := "▁" + strings.Repeat(" ", 13) + "█"; !strings.Contains(r, want) {
		t.Fatalf("sparkline should run from ▁ fourteen minutes ago to █ this minute: %q", r)
	}
}

func TestCursorReadoutSitsOnTheChartBorder(t *testing.T) {
	m := ready()
	if r := lineWith(t, screen(m), "2 累計"); !strings.HasPrefix(r, "╭") || !strings.Contains(r, "10:00:08") ||
		!strings.Contains(r, "alpha 5.0k") || !strings.Contains(r, "beta 1.7k") {
		t.Fatalf("chart border should read the latest moment 10:00:08, alpha 5.0k, beta 1.7k: %q", r)
	}

	r := lineWith(t, screen(send(m, key("left"))), "2 累計")
	if !strings.Contains(r, "10:00:06") || !strings.Contains(r, "alpha 3.1k") || !strings.Contains(r, "beta 1.7k") {
		t.Fatalf("one step back should read 10:00:06, alpha 3.1k, beta 1.7k: %q", r)
	}
	r = lineWith(t, screen(send(m, key("left"), key("right"))), "2 累計")
	if !strings.Contains(r, "10:00:08") {
		t.Fatalf("→ should bring the cursor back to 10:00:08: %q", r)
	}

	// Cache read at 10:00:06: alpha 3000, beta 0.
	r = lineWith(t, screen(send(m, key("left"), key("m"))), "2 累計")
	if !strings.Contains(r, "讀取快取") || !strings.Contains(r, "alpha 3.0k") || !strings.Contains(r, "beta 0") {
		t.Fatalf("the readout should follow the Metric: %q", r)
	}
}

func TestTimelineMergesEveryProjectNewestFirst(t *testing.T) {
	s := screen(ready())

	order := []string{"8fac28f feat: add reader", "Do the same task the other way", "explore the repo", "I chose Go instead of C++"}
	last := -1
	for _, text := range order {
		i := strings.Index(s, text)
		if i < 0 || i < last {
			t.Fatalf("timeline should list %q newest first, without a tab switch:\n%s", order, s)
		}
		last = i
	}
	if r := lineWith(t, s, "10:00:05"); !strings.Contains(r, "beta") {
		t.Fatalf("beta's directive should be prefixed with its Project name: %q", r)
	}
	if r := lineWith(t, s, "10:00:15"); !strings.Contains(r, "alpha") {
		t.Fatalf("alpha's commit should be prefixed with its Project name: %q", r)
	}
}

func TestTimelineScrollStopsAtTheOldestEvent(t *testing.T) {
	// Thirty one-minute-apart events overflow the timeline panel at 100×30.
	snap := fixedSnapshot()
	beta := snap.Projects["beta"]
	beta.Events = nil
	for i := range 30 {
		beta.Events = append(beta.Events, collect.Event{
			TS: time.Date(2026, 1, 1, 9, i, 0, 0, time.UTC).Format(time.RFC3339), Kind: "directive", Actor: "你", Text: fmt.Sprintf("step %02d", i),
		})
	}
	snap.Projects["beta"] = beta
	m := showing(snap, refreshedAt)
	if s := screen(m); strings.Contains(s, "step 00") {
		t.Fatalf("the oldest event should start out of view:\n%s", s)
	}
	for range 200 {
		m = send(m, key("down"))
	}

	if s := screen(m); !strings.Contains(s, "step 00") || !strings.Contains(s, "step 01") {
		t.Fatalf("scrolling down should stop with the oldest event in view:\n%s", s)
	}
	if s := screen(send(m, key("up"))); !strings.Contains(s, "step 01") {
		t.Fatalf("one step up from the end should move one line, not jump back:\n%s", s)
	}
}

func TestHidingKindsWhileScrolledKeepsTheOldestEventInView(t *testing.T) {
	snap := fixedSnapshot()
	beta := snap.Projects["beta"]
	for i := range 30 {
		beta.Events = append(beta.Events, collect.Event{
			TS: time.Date(2026, 1, 1, 9, i, 0, 0, time.UTC).Format(time.RFC3339), Kind: "directive", Actor: "你", Text: fmt.Sprintf("step %02d", i),
		})
	}
	snap.Projects["beta"] = beta
	m := showing(snap, refreshedAt)
	for range 200 {
		m = send(m, key("down"))
	}

	// Hiding directives leaves alpha's three events, which fit without scrolling.
	s := screen(send(m, key("2")))

	for _, want := range []string{"8fac28f feat: add reader", "I chose Go instead of C++"} {
		if !strings.Contains(s, want) {
			t.Fatalf("after hiding directives every remaining event should be in view, %q missing:\n%s", want, s)
		}
	}
}

func TestNumberKeyTogglesEventKind(t *testing.T) {
	s := screen(send(ready(), key("7")))

	if strings.Contains(s, "I chose Go instead of C++") || !strings.Contains(s, "7○判斷") {
		t.Fatalf("7 should hide judgements and show its chip as off:\n%s", s)
	}
	if !strings.Contains(s, "explore the repo") {
		t.Fatalf("other kinds should stay:\n%s", s)
	}
	if s := screen(send(ready(), key("7"), key("7"))); !strings.Contains(s, "I chose Go instead of C++") || !strings.Contains(s, "7●判斷") {
		t.Fatalf("7 again should bring judgements back:\n%s", s)
	}
}

func TestLayoutFitsTheSmallestTerminal(t *testing.T) {
	snap := fixedSnapshot()
	long := strings.Repeat("very-long-project-name-", 6)
	snap.Order = []string{long, "beta", "gamma"}
	snap.Projects[long] = snap.Projects["alpha"]
	snap.Projects["gamma"] = snap.Projects["beta"]

	for _, m := range []tea.Model{showing(snap, refreshedAt), send(showing(snap, refreshedAt), key("m"), key("m"))} {
		s := screen(m)
		lines := strings.Split(s, "\n")
		for _, line := range lines {
			if w := ansi.StringWidth(line); w > 100 {
				t.Fatalf("line is %d columns wide, the terminal cuts it at 100: %q", w, line)
			}
		}
		if len(lines) > 30 {
			t.Fatalf("view is %d lines, taller than the 30-line terminal:\n%s", len(lines), s)
		}
		for _, want := range []string{"1 差距", "2 累計", "3 來源", "4 時間線", "8●commit", "不是帳單", "更新於 10:00:20"} {
			if !strings.Contains(s, want) {
				t.Fatalf("%q should be visible at 100×30:\n%s", want, s)
			}
		}
		if r := lineWith(t, s, "2 累計"); !strings.Contains(r, "beta") || !strings.Contains(r, "gamma") {
			t.Fatalf("a long name should not push the other Projects off the cursor readout: %q", r)
		}
		if r := lineWith(t, s, "10:00:15"); !strings.Contains(r, "commit · git") {
			t.Fatalf("a long name should not push the kind and actor off a timeline entry: %q", r)
		}
	}
}

func TestMetricIsNamedOnEveryPanel(t *testing.T) {
	s := screen(send(ready(), key("m")))

	for _, title := range []string{"1 差距 · 讀取快取", "2 累計 · 讀取快取", "3 來源 · 讀取快取"} {
		if !strings.Contains(s, title) {
			t.Fatalf("border should read %q after m:\n%s", title, s)
		}
	}
	// alpha's only Source took all 7000 cache read tokens.
	if r := lineWith(t, s, "main", "7.0k"); !strings.Contains(r, "█") {
		t.Fatalf("alpha's main Source should show a full share bar and 7.0k: %q", r)
	}
}

func TestSmallTerminalAsksToEnlarge(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{{Width: 99, Height: 40}, {Width: 140, Height: 29}} {
		s := screen(send(ready(), size))

		if !strings.Contains(s, "100×30") || strings.Contains(s, "差距") {
			t.Fatalf("below 100×30 only the resize message should show:\n%s", s)
		}
	}
}

func TestProjectWithoutUsageSaysSo(t *testing.T) {
	snap := fixedSnapshot()
	snap.Projects["beta"] = collect.ProjectData{Rows: []collect.Row{}, Sources: []collect.SourceTotal{}, Events: []collect.Event{}, Tags: []string{}}

	if r := lineWith(t, screen(showing(snap, refreshedAt)), "beta"); !strings.Contains(r, "還沒有 transcript 資料") || !strings.Contains(r, "閒置") {
		t.Fatalf("a Project with no usage should say so in its Gap row: %q", r)
	}
}
