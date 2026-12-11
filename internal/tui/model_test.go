package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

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
				Tags: []collect.Tag{{Name: "v0.1", TS: "2026-01-01T10:00:25Z"}},
			},
			"beta": {
				Rows:    beta,
				Sources: []collect.SourceTotal{{Source: "main", Calls: 1, Usage: collect.Usage{Input: 20, CacheWrite: 1000, Output: 80}}},
				Events:  []collect.Event{{TS: "2026-01-01T10:00:05.000Z", Kind: "directive", Actor: "你", Text: "Do the same task the other way"}},
				Tags:    []collect.Tag{},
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

// wide widens the terminal to 140 columns, where the chart border has room for
// every Project's whole name in its readout.
func wide(m tea.Model) tea.Model { return send(m, tea.WindowSizeMsg{Width: 140, Height: 30}) }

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

func TestGapPanelHasNoTagsOrSparkline(t *testing.T) {
	// At 10:00:30 alpha called this minute, so a sparkline would draw a block.
	s := screen(showing(fixedSnapshot(), time.Date(2026, 1, 1, 10, 0, 30, 0, time.UTC)))

	r := lineWith(t, s, "alpha")
	if strings.Contains(r, "v0.1") {
		t.Fatalf("alpha's Gap row should not carry its tag: %q", r)
	}
	if regexp.MustCompile(`[▁▂▃▄▅▆▇]`).MatchString(r) {
		t.Fatalf("alpha's Gap row should have no sparkline: %q", r)
	}
}

// Elapsed times in fixedSnapshot: alpha starts at 10:00:03 and calls at +0:00, +0:03 and +0:05;
// beta starts at 10:00:05 and calls at +0:00. alpha's commit at 10:00:15 is +0:12, the newest stop.
// beta (weighted 1670) is the Baseline.
func TestChartBorderReadsTheGapAtTheTimePoint(t *testing.T) {
	m := ready()
	if r := lineWith(t, screen(wide(m)), "2 走勢"); !strings.HasPrefix(r, "╭") || !strings.Contains(r, "+0:12") ||
		!strings.Contains(r, "alpha +3.3k") || !strings.Contains(r, "beta 基準") {
		t.Fatalf("chart border should read +0:12, alpha 4966 − 1670 = +3.3k, beta as Baseline: %q", r)
	}

	// ← steps by calls: +0:05, then +0:03 where alpha has 3065.
	r := lineWith(t, screen(wide(send(m, key("left"), key("left")))), "2 走勢")
	if !strings.Contains(r, "+0:03") || !strings.Contains(r, "alpha +1.4k") {
		t.Fatalf("two calls back should read +0:03, alpha 3065 − 1670 = +1.4k: %q", r)
	}
	r = lineWith(t, screen(wide(send(m, key("left"), key("left"), key("right")))), "2 走勢")
	if !strings.Contains(r, "+0:05") || !strings.Contains(r, "alpha +3.3k") {
		t.Fatalf("→ should step forward one call to +0:05: %q", r)
	}

	// Cache read at +0:03: alpha 3000, beta 0.
	r = lineWith(t, screen(wide(send(m, key("left"), key("left"), key("m")))), "2 走勢")
	if !strings.Contains(r, "讀取快取") || !strings.Contains(r, "alpha +3.0k") {
		t.Fatalf("the readout should follow the Metric: %q", r)
	}
}

func TestZeroLineIsDrawnInTheBaselineColour(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	// beta is the Baseline and holds the second colour slot, 208. The zero line is
	// the only braille in the chart that is not one of alpha's (slot 39).
	v := ready().View()
	if !strings.Contains(v, "\x1b[38;5;208m⣀") {
		t.Fatalf("the zero line should be drawn in beta's colour 208:\n%q", v)
	}
	if strings.Contains(v, "\x1b[38;5;240m⣀") {
		t.Fatalf("the zero line should no longer be grey:\n%q", v)
	}
}

func TestProjectsStartedAtDifferentTimesLineUpByElapsedTime(t *testing.T) {
	// At +0:00 alpha has its first call (2760) and beta its only one (1670), two
	// seconds apart on the wall clock.
	m := send(ready(), key("left"), key("left"), key("left"))

	if r := lineWith(t, screen(wide(m)), "2 走勢"); !strings.Contains(r, "+0:00") || !strings.Contains(r, "alpha +1.1k") {
		t.Fatalf("at +0:00 alpha should read 2760 − 1670 = +1.1k: %q", r)
	}
}

// topEntries is the timeline panel's first entry row: the line under the column headings.
func topEntries(t *testing.T, s string) string {
	t.Helper()
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if strings.Contains(line, "5 時間線") && i+2 < len(lines) {
			return lines[i+2]
		}
	}
	t.Fatalf("no timeline panel:\n%s", s)
	return ""
}

func TestEachTimelineColumnStartsAtTheTimePoint(t *testing.T) {
	s := screen(ready())
	if r := lineWith(t, s, "5 時間線"); !strings.HasPrefix(r, "╭") {
		t.Fatalf("the timeline should span the full width: %q", r)
	}
	heads := lineWith(t, s, "alpha", "beta")
	if strings.Index(heads, "alpha") > strings.Index(heads, "beta") {
		t.Fatalf("columns should be headed alpha then beta: %q", heads)
	}
	// At +0:12 alpha's newest is its commit; beta's only event is its directive at +0:00.
	if r := topEntries(t, s); !strings.Contains(r, "+0:12 commit · git") || !strings.Contains(r, "+0:00 你的指示 · 你") ||
		strings.Index(r, "commit") > strings.Index(r, "你的指示") {
		t.Fatalf("each column's top entry should be its newest event at or before +0:12: %q", r)
	}
	if !strings.Contains(s, "Do the same task the other way") {
		t.Fatalf("entry text should show under its heading:\n%s", s)
	}

	// Two calls back is +0:03: alpha's commit is still to come, so its delegate at +0:01 leads.
	s = screen(send(ready(), key("left"), key("left")))
	if r := topEntries(t, s); !strings.Contains(r, "+0:01 派工") || !strings.Contains(r, "+0:00 你的指示") {
		t.Fatalf("at +0:03 alpha's column should start at its delegate: %q", r)
	}
	if strings.Contains(s, "8fac28f") {
		t.Fatalf("events after the time point should not show:\n%s", s)
	}
}

func TestUpAndDownStepTheTimePointByEvents(t *testing.T) {
	// Event stops are +0:00, +0:01 and +0:12, so ↓ from +0:12 goes to +0:01.
	m := send(ready(), key("down"))
	s := screen(m)
	if r := lineWith(t, screen(wide(m)), "2 走勢"); !strings.Contains(r, "+0:01") || !strings.Contains(r, "alpha +1.1k") {
		t.Fatalf("↓ should move the chart readout to +0:01, alpha 2760 − 1670 = +1.1k: %q", r)
	}
	if r := topEntries(t, s); !strings.Contains(r, "+0:01 派工") || !strings.Contains(r, "+0:00 你的指示") {
		t.Fatalf("↓ should move every column to +0:01: %q", r)
	}
	s = screen(send(m, key("down")))
	if r := topEntries(t, s); !strings.Contains(r, "+0:00 判斷") {
		t.Fatalf("a second ↓ should reach alpha's judgement at +0:00: %q", r)
	}
	if r := lineWith(t, screen(wide(send(m, key("up")))), "2 走勢"); !strings.Contains(r, "+0:12") {
		t.Fatalf("↑ should step forward to the commit at +0:12: %q", r)
	}
}

func TestEventsBeforeTheFirstCallHaveNegativeElapsedTime(t *testing.T) {
	// beta's first call is 10:00:05, so a command at 10:00:01 is -0:04.
	snap := fixedSnapshot()
	beta := snap.Projects["beta"]
	beta.Events = append([]collect.Event{{TS: "2026-01-01T10:00:01.000Z", Kind: "command", Actor: "你", Text: "/start"}}, beta.Events...)
	snap.Projects["beta"] = beta

	if s := screen(showing(snap, refreshedAt)); !strings.Contains(s, "-0:04 指令") {
		t.Fatalf("the command before beta's first call should read -0:04:\n%s", s)
	}
}

func TestNumberKeyTogglesEventKindWithoutMovingTheTimePoint(t *testing.T) {
	m := send(ready(), key("down")) // +0:01
	s := screen(send(m, key("7")))

	if strings.Contains(s, "I chose Go instead of C++") || !strings.Contains(s, "7○判斷") {
		t.Fatalf("7 should hide judgements and show its chip as off:\n%s", s)
	}
	if !strings.Contains(s, "explore the repo") || !strings.Contains(lineWith(t, s, "2 走勢"), "+0:01") {
		t.Fatalf("other kinds and the time point +0:01 should stay:\n%s", s)
	}
	s = screen(send(m, key("7"), key("7")))
	if !strings.Contains(s, "I chose Go instead of C++") || !strings.Contains(s, "7●判斷") || !strings.Contains(lineWith(t, s, "2 走勢"), "+0:01") {
		t.Fatalf("7 again should bring judgements back at +0:01:\n%s", s)
	}

	// Hiding the commit, the newest event, still leaves the time point at +0:12.
	if r := lineWith(t, screen(send(ready(), key("8"))), "2 走勢"); !strings.Contains(r, "+0:12") {
		t.Fatalf("hiding a kind should not move the time point: %q", r)
	}
}

func TestNegativeDifferenceWhileTheBaselineWasAhead(t *testing.T) {
	// Weighted: alpha 50 at +0:00 and 5000 at +0:10 (5050 in all); beta 500 at +0:00.
	// beta is the Baseline, yet at +0:00 alpha trails it by 450.
	snap := fixedSnapshot()
	snap.Projects["alpha"] = collect.ProjectData{Rows: []collect.Row{
		row("2026-01-01T10:00:00.000Z", collect.Usage{Output: 10}),
		row("2026-01-01T10:00:10.000Z", collect.Usage{Output: 1000}),
	}}
	snap.Projects["beta"] = collect.ProjectData{Rows: []collect.Row{row("2026-01-01T10:00:02.000Z", collect.Usage{Output: 100})}}
	m := showing(snap, refreshedAt)

	if r := lineWith(t, screen(wide(m)), "2 走勢"); !strings.Contains(r, "+0:10") || !strings.Contains(r, "alpha +4.5k") {
		t.Fatalf("at +0:10 alpha should lead by 5050 − 500 = +4.5k: %q", r)
	}
	if r := lineWith(t, screen(wide(send(m, key("left")))), "2 走勢"); !strings.Contains(r, "+0:00") || !strings.Contains(r, "alpha -450") {
		t.Fatalf("at +0:00 alpha should read 50 − 500 = -450: %q", r)
	}
}

func TestNegativeAxisLabelsAreAbbreviated(t *testing.T) {
	// Weighted: beta 500k at +0:02 while alpha has 50, so the chart dips to about -500k.
	snap := fixedSnapshot()
	snap.Projects["alpha"] = collect.ProjectData{Rows: []collect.Row{
		row("2026-01-01T10:00:00.000Z", collect.Usage{Output: 10}),
		row("2026-01-01T10:00:10.000Z", collect.Usage{Output: 1_000_000}),
	}}
	snap.Projects["beta"] = collect.ProjectData{Rows: []collect.Row{row("2026-01-01T10:00:02.000Z", collect.Usage{Output: 100_000})}}
	s := screen(showing(snap, refreshedAt))

	if raw := regexp.MustCompile(`-\d{4,}`).FindString(s); raw != "" {
		t.Fatalf("negative axis label %q should be abbreviated:\n%s", raw, s)
	}
	if !regexp.MustCompile(`-\d+(\.\d)?k`).MatchString(s) {
		t.Fatalf("expected an abbreviated negative label such as -500.0k:\n%s", s)
	}
}

func TestProjectWithoutCallsIsNotTheBaseline(t *testing.T) {
	snap := fixedSnapshot()
	snap.Order = []string{"alpha", "beta", "gamma"}
	snap.Projects["gamma"] = collect.ProjectData{Events: []collect.Event{{TS: "2026-01-01T09:59:00.000Z", Kind: "command", Actor: "你", Text: "/init"}}}
	s := screen(showing(snap, refreshedAt))

	if r := lineWith(t, s, "beta"); !strings.Contains(r, "基準") {
		t.Fatalf("beta, the lowest total with calls, should be the Baseline: %q", r)
	}
	if r := lineWith(t, s, "alpha"); !strings.Contains(r, "×3.0 +3.3k") {
		t.Fatalf("alpha should still show a ratio against beta: %q", r)
	}
	if r := lineWith(t, s, "gamma"); strings.Contains(r, "基準") || strings.Contains(r, "×") {
		t.Fatalf("gamma has no calls and no Gap: %q", r)
	}
	if r := lineWith(t, screen(wide(showing(snap, refreshedAt))), "2 走勢"); !strings.Contains(r, "alpha +3.3k") || !strings.Contains(r, "beta 基準") {
		t.Fatalf("the chart should still compare alpha with beta: %q", r)
	}
	if strings.Contains(s, "/init") || !strings.Contains(topEntries(t, s), "還沒有 transcript 資料") {
		t.Fatalf("gamma's column should say it has no transcript data yet:\n%s", s)
	}
}

func TestTimePointFollowsNewDataUntilMovedBack(t *testing.T) {
	// A new alpha call at 10:00:30 is +0:27, the new newest stop.
	later := fixedSnapshot()
	alpha := later.Projects["alpha"]
	alpha.Rows = append(alpha.Rows, row("2026-01-01T10:00:30.000Z", collect.Usage{Output: 1}))
	later.Projects["alpha"] = alpha
	fresh := snapshotMsg{snap: later, at: refreshedAt}

	if r := lineWith(t, screen(send(ready(), fresh)), "2 走勢"); !strings.Contains(r, "+0:27") {
		t.Fatalf("a time point at the newest stop should follow new data to +0:27: %q", r)
	}
	if r := lineWith(t, screen(send(ready(), key("left"), fresh)), "2 走勢"); !strings.Contains(r, "+0:05") {
		t.Fatalf("a time point moved back should stay at +0:05: %q", r)
	}
	if r := lineWith(t, screen(send(ready(), key("left"), key("up"), fresh)), "2 走勢"); !strings.Contains(r, "+0:27") {
		t.Fatalf("moving back to the newest stop should resume following: %q", r)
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
		for _, want := range []string{"1 差距", "2 走勢", "4 來源", "不是帳單", "更新於 10:00:20", "q 離開"} {
			if !strings.Contains(s, want) {
				t.Fatalf("%q should be visible at 100×30:\n%s", want, s)
			}
		}
		// Names may be cut short, but every Project keeps its part of the readout.
		// At 100 columns the chart is too narrow for three readouts, so this reads at 140.
		if r := lineWith(t, screen(wide(m)), "2 走勢"); !regexp.MustCompile(`  v\S* \+[0-9.]+k  b\S* 基準  g\S* \+0 `).MatchString(r) {
			t.Fatalf("a long name should not push the other Projects off the chart readout: %q", r)
		}
		if r := lineWith(t, s, "5 時間線"); !strings.HasPrefix(r, "╭") || !strings.Contains(r, "1●指令") || !strings.Contains(r, "8●commit") {
			t.Fatalf("every kind chip should sit on the timeline's top border: %q", r)
		}
		if r := lineWith(t, s, "very-long", "beta", "gamma"); !strings.HasPrefix(r, "│") {
			t.Fatalf("every Project should head a visible timeline column: %q", r)
		}
		if r := topEntries(t, s); !strings.Contains(r, "commit · git") || strings.Count(r, "你的指示 · 你") != 2 {
			t.Fatalf("a long name should not push the kind and actor off a column's entry: %q", r)
		}
	}
}

func TestMetricIsNamedOnEveryPanel(t *testing.T) {
	s := screen(send(ready(), key("m")))

	for _, title := range []string{"1 差距 · 讀取快取", "2 走勢 · 讀取快取", "4 來源 · 讀取快取"} {
		if !strings.Contains(s, title) {
			t.Fatalf("border should read %q after m:\n%s", title, s)
		}
	}
	// alpha's only Source took all 7000 cache read tokens.
	if r := lineWith(t, s, "main", "100.0%"); !strings.Contains(r, "█") {
		t.Fatalf("alpha's main Source should show a full share bar and 100.0%%: %q", r)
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
	snap.Projects["beta"] = collect.ProjectData{Rows: []collect.Row{}, Sources: []collect.SourceTotal{}, Events: []collect.Event{}, Tags: []collect.Tag{}}

	if r := lineWith(t, screen(showing(snap, refreshedAt)), "beta"); !strings.Contains(r, "還沒有 transcript 資料") || !strings.Contains(r, "閒置") {
		t.Fatalf("a Project with no usage should say so in its Gap row: %q", r)
	}
}

// withJudgement replaces alpha's judgement text, then steps back to +0:00 so it heads alpha's column.
func withJudgement(text string) tea.Model {
	snap := fixedSnapshot()
	alpha := snap.Projects["alpha"]
	alpha.Events = append([]collect.Event{}, alpha.Events...)
	alpha.Events[0].Text = text
	snap.Projects["alpha"] = alpha
	return send(showing(snap, refreshedAt), key("down"), key("down"))
}

func TestTableEventShowsOneRowPerLineWithoutItsSeparator(t *testing.T) {
	s := screen(withJudgement("I chose a table:\n| Bug | Caught? |\n| :--- | ---: |\n| Quickening | yes |"))

	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.Contains(l, "| Bug | Caught? |") {
			if i+1 >= len(lines) || !strings.Contains(lines[i+1], "  | Quickening | yes |") {
				t.Fatalf("the row after the header should be the next table row:\n%s", s)
			}
			if !strings.Contains(lines[i-1], "  I chose a table:") {
				t.Fatalf("the line before the table should be its own line:\n%s", s)
			}
			if strings.Contains(s, "---") {
				t.Fatalf("the separator row should not show:\n%s", s)
			}
			return
		}
	}
	t.Fatalf("the table's header row should show on its own line:\n%s", s)
}

func TestLongEventShowsSixLinesEndingInAnEllipsis(t *testing.T) {
	s := screen(withJudgement("row 01\nrow 02\nrow 03\nrow 04\nrow 05\nrow 06\nrow 07\nrow 08\nrow 09\nrow 10"))

	if !strings.Contains(s, "  row 05 ") || !strings.Contains(s, "  row 06… ") {
		t.Fatalf("the sixth line should end in …:\n%s", s)
	}
	if strings.Contains(s, "row 07") {
		t.Fatalf("lines past the sixth should not show:\n%s", s)
	}
}

func TestSingleLineEventStillWrapsToTheColumn(t *testing.T) {
	s := screen(withJudgement("I chose Go instead of C++ because the binary ships as one file"))

	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.Contains(l, "  I chose Go") {
			if strings.Contains(l, "…") || i+1 >= len(lines) || !strings.Contains(lines[i+1], "one file") {
				t.Fatalf("a single-line event should wrap onto the next line, uncut:\n%s", s)
			}
			return
		}
	}
	t.Fatalf("the event text should show:\n%s", s)
}

func TestLongSingleLineEventWrapsInFull(t *testing.T) {
	var words []string
	for i := 1; i <= 70; i++ {
		words = append(words, fmt.Sprintf("w%02d", i))
	}
	s := screen(withJudgement(strings.Join(words, " ")))

	// 70 words of 3 characters wrap to seven lines of the 44-wide column.
	if !strings.Contains(s, "w70") || strings.Contains(lineWith(t, s, "w70"), "…") {
		t.Fatalf("a single-line event should wrap in full, uncut:\n%s", s)
	}
}

// withSources gives alpha one call whose usage is the sum of the given Sources',
// so each Source's share is its usage over that sum in any Metric.
func withSources(srcs ...collect.SourceTotal) collect.Snapshot {
	snap := fixedSnapshot()
	var sum collect.Usage
	for _, s := range srcs {
		sum.Input += s.Usage.Input
		sum.CacheWrite += s.Usage.CacheWrite
		sum.CacheRead += s.Usage.CacheRead
		sum.Output += s.Usage.Output
	}
	alpha := snap.Projects["alpha"]
	alpha.Rows = []collect.Row{row("2026-01-01T10:00:03.000Z", sum)}
	alpha.Sources = srcs
	snap.Projects["alpha"] = alpha
	return snap
}

func source(name string, output int64) collect.SourceTotal {
	return collect.SourceTotal{Source: name, Calls: 1, Usage: collect.Usage{Output: output}}
}

func TestSourceReadsAsItsShareOfTheProjectTotal(t *testing.T) {
	// Weighted is output × 5: alpha 1000 × 5 = 5000, main 475 of 1000, sub: a 525.
	s := screen(showing(withSources(source("main", 475), source("sub: a", 525)), refreshedAt))

	if r := lineWith(t, s, "main"); !strings.Contains(r, "47.5%") || strings.Contains(r, "2.4k") {
		t.Fatalf("main should read 47.5%%, not its absolute 2.4k: %q", r)
	}
	if r := lineWith(t, s, "sub: a"); !strings.Contains(r, "52.5%") {
		t.Fatalf("sub: a should read 52.5%%: %q", r)
	}
	if !strings.Contains(s, "alpha 5.0k") {
		t.Fatalf("alpha's heading in Sources should keep its absolute total 5.0k:\n%s", s)
	}
}

func TestSourcesListMainAndTheFourLargestSubagents(t *testing.T) {
	// Of 1000 output: sub: e 40 and sub: f 30 fold into one row of 70, 7.0%.
	six := withSources(source("sub: a", 200), source("main", 400), source("sub: f", 30), source("sub: b", 150),
		source("sub: e", 40), source("sub: c", 100), source("sub: d", 80))
	s := screen(showing(six, refreshedAt))

	order := []string{"main", "sub: a", "sub: b", "sub: c", "sub: d", "其他 2 個"}
	last := -1
	for _, name := range order {
		at := strings.Index(s, name)
		if at < last {
			t.Fatalf("Sources should list %q in that order:\n%s", order, s)
		}
		last = at
	}
	if r := lineWith(t, s, "其他 2 個"); !strings.Contains(r, "7.0%") {
		t.Fatalf("the folded row should read 40 + 30 = 70 of 1000, 7.0%%: %q", r)
	}
	if strings.Contains(s, "sub: e") || strings.Contains(s, "sub: f") {
		t.Fatalf("the two smallest subagents should be folded:\n%s", s)
	}

	// With five subagents the one left over is listed, not folded.
	five := withSources(source("main", 430), source("sub: a", 200), source("sub: b", 150),
		source("sub: c", 100), source("sub: d", 80), source("sub: e", 40))
	s = screen(showing(five, refreshedAt))
	if r := lineWith(t, s, "sub: e"); !strings.Contains(r, "4.0%") || strings.Contains(s, "其他") {
		t.Fatalf("a single remaining subagent should be listed at 4.0%%:\n%s", s)
	}
}

func TestMetricKeyReRanksTheListedSubagents(t *testing.T) {
	// Weighted, sub: e (40×5 + 20×0.1 = 202) and sub: f (30×5 + 30×0.1 = 153) are the
	// two smallest and fold. In cache read only they have any: f 30 and e 20 of 50.
	withRead := func(name string, output, read int64) collect.SourceTotal {
		return collect.SourceTotal{Source: name, Calls: 1, Usage: collect.Usage{Output: output, CacheRead: read}}
	}
	snap := withSources(source("main", 400), source("sub: a", 200), source("sub: b", 150), source("sub: c", 100),
		source("sub: d", 80), withRead("sub: e", 40, 20), withRead("sub: f", 30, 30))

	if s := screen(showing(snap, refreshedAt)); strings.Contains(s, "sub: e") || strings.Contains(s, "sub: f") {
		t.Fatalf("weighted, sub: e and sub: f should be folded:\n%s", s)
	}
	s := screen(send(showing(snap, refreshedAt), key("m")))
	if f, e := lineWith(t, s, "sub: f"), lineWith(t, s, "sub: e"); !strings.Contains(f, "60.0%") || !strings.Contains(e, "40.0%") ||
		strings.Index(s, "sub: f") > strings.Index(s, "sub: e") {
		t.Fatalf("in cache read sub: f (60.0%%) then sub: e (40.0%%) should lead the subagents:\n%s", s)
	}
	if r := lineWith(t, s, "其他 2 個"); !strings.Contains(r, "0.0%") {
		t.Fatalf("two of the subagents without cache read should fold at 0.0%%: %q", r)
	}
}

// renamed is fixedSnapshot with alpha, beta (and a third Project copied from beta) under the given names.
func renamed(names ...string) collect.Snapshot {
	snap := fixedSnapshot()
	data := []collect.ProjectData{snap.Projects["alpha"], snap.Projects["beta"], snap.Projects["beta"]}
	snap.Projects = map[string]collect.ProjectData{}
	for i, n := range names {
		snap.Projects[n] = data[i]
	}
	snap.Order = names
	return snap
}

func TestNamesDropThePrefixEveryProjectShares(t *testing.T) {
	s := screen(showing(renamed("tdd-arena-matt", "tdd-arena-poteto"), refreshedAt))

	if strings.Contains(s, "tdd-arena") {
		t.Fatalf("the shared prefix tdd-arena- should be dropped everywhere:\n%s", s)
	}
	if r := lineWith(t, s, "poteto"); !strings.Contains(r, "基準") {
		t.Fatalf("the Gap panel should name poteto, the Baseline: %q", r)
	}
	if r := lineWith(t, screen(wide(showing(renamed("tdd-arena-matt", "tdd-arena-poteto"), refreshedAt))), "2 走勢"); !strings.Contains(r, "matt +3.3k") || !strings.Contains(r, "poteto 基準") {
		t.Fatalf("the chart readout should name matt and poteto: %q", r)
	}
	if !strings.Contains(s, "matt 5.0k") || !strings.Contains(s, "poteto 1.7k") {
		t.Fatalf("the Sources headings should name matt and poteto:\n%s", s)
	}
	if !regexp.MustCompile(`(?m)^│ matt +│ poteto +│$`).MatchString(s) {
		t.Fatalf("the timeline columns should be headed matt and poteto:\n%s", s)
	}
}

func TestNamesStayWholeWithoutASharedPrefixAtASeparator(t *testing.T) {
	for _, names := range [][]string{{"app", "app2"}, {"x-", "x-y"}, {"tdd-arena-matt"}} {
		s := screen(showing(renamed(names...), refreshedAt))
		for _, n := range names {
			if !strings.Contains(s, n+" ") {
				t.Fatalf("with Projects %q, %q should stay whole:\n%s", names, n, s)
			}
		}
	}
}

func TestBurnRateFollowsTheTimePointOnceMovedBack(t *testing.T) {
	// Weighted is output × 5. alpha calls at +0:00, +6:00 (1000) and +8:00 (1500);
	// beta, started an hour later, at +0:00, +2:00 (5000) and +10:00. The newest stop is +10:00.
	snap := fixedSnapshot()
	snap.Projects["alpha"] = collect.ProjectData{Rows: []collect.Row{
		row("2026-01-01T10:00:00.000Z", collect.Usage{Output: 100}),
		row("2026-01-01T10:06:00.000Z", collect.Usage{Output: 200}),
		row("2026-01-01T10:08:00.000Z", collect.Usage{Output: 300}),
	}}
	snap.Projects["beta"] = collect.ProjectData{Rows: []collect.Row{
		row("2026-01-01T11:00:00.000Z", collect.Usage{Output: 50}),
		row("2026-01-01T11:02:00.000Z", collect.Usage{Output: 1000}),
		row("2026-01-01T11:10:00.000Z", collect.Usage{Output: 10}),
	}}
	// At 11:20 on the wall clock neither Project called in the last five minutes.
	m := showing(snap, time.Date(2026, 1, 1, 11, 20, 0, 0, time.UTC))

	// At +8:00 the window is +3:00 to +8:00: alpha (1000 + 1500) ÷ 5 = 500; beta's +2:00 is outside.
	s := screen(send(m, key("left")))
	if r := lineWith(t, s, "alpha"); !strings.Contains(r, "500/分") {
		t.Fatalf("at +8:00 alpha should burn 500 a minute: %q", r)
	}
	if r := lineWith(t, s, "beta"); !strings.Contains(r, "閒置") {
		t.Fatalf("at +8:00 beta made no call since +3:00 and should be idle: %q", r)
	}
	// At +6:00 the window is +1:00 to +6:00: alpha 1000 ÷ 5 = 200, beta 5000 ÷ 5 = 1.0k.
	s = screen(send(m, key("left"), key("left")))
	if r := lineWith(t, s, "alpha"); !strings.Contains(r, "200/分") {
		t.Fatalf("at +6:00 alpha should burn 200 a minute: %q", r)
	}
	if r := lineWith(t, s, "beta"); !strings.Contains(r, "1.0k/分") {
		t.Fatalf("at +6:00 beta, read on its own Elapsed time, should burn 1.0k a minute: %q", r)
	}
	// Back at the newest stop the wall clock returns: both idle at 11:20.
	s = screen(send(m, key("left"), key("left"), key("right"), key("right")))
	for _, name := range []string{"alpha", "beta"} {
		if r := lineWith(t, s, name); !strings.Contains(r, "閒置") {
			t.Fatalf("back at the newest stop %s should read the wall clock and be idle: %q", name, r)
		}
	}
}

func TestThreeProjectsWithManySourcesFitTheSmallestTerminal(t *testing.T) {
	srcs := []collect.SourceTotal{source("main", 100)}
	for i := 1; i <= 19; i++ {
		srcs = append(srcs, source(fmt.Sprintf("sub: worker %d", i), int64(i)))
	}
	snap := withSources(srcs...)
	alpha := snap.Projects["alpha"]
	snap.Order = []string{"alpha", "beta", "gamma"}
	snap.Projects["beta"], snap.Projects["gamma"] = alpha, alpha

	s := screen(showing(snap, refreshedAt))
	lines := strings.Split(s, "\n")
	for _, line := range lines {
		if w := ansi.StringWidth(line); w > 100 {
			t.Fatalf("line is %d columns wide, the terminal cuts it at 100: %q", w, line)
		}
	}
	if len(lines) > 30 {
		t.Fatalf("view is %d lines, taller than the 30-line terminal:\n%s", len(lines), s)
	}
}

// progressSnapshot: alpha starts at 10:00 and calls at +0:00, +12:00, +24:00 and +58:00;
// beta starts at 11:00 and calls at +0:00 and +5:00. The newest stop is +58:00.
// Milestones: cr-1 (alpha +24:00, beta +5:00), cr-2 (alpha +58:00), setup (alpha -5:00).
func progressSnapshot() collect.Snapshot {
	out := func(ts string, n int64) collect.Row { return row(ts, collect.Usage{Output: n}) }
	return collect.Snapshot{
		Weights: collect.Weights,
		Order:   []string{"alpha", "beta"},
		Base:    "main",
		Projects: map[string]collect.ProjectData{
			"alpha": {
				Rows: []collect.Row{out("2026-01-01T10:00:00Z", 1), out("2026-01-01T10:12:00Z", 1),
					out("2026-01-01T10:24:00Z", 1), out("2026-01-01T10:58:00Z", 1)},
				Sources: []collect.SourceTotal{source("main", 4)},
				Tags: []collect.Tag{{Name: "a/setup", TS: "2026-01-01T09:55:00Z"}, {Name: "a/cr-1", TS: "2026-01-01T10:24:00Z"},
					{Name: "a/cr-2", TS: "2026-01-01T10:58:00Z"}},
			},
			"beta": {
				Rows:    []collect.Row{out("2026-01-01T11:00:00Z", 1), out("2026-01-01T11:05:00Z", 1)},
				Sources: []collect.SourceTotal{source("main", 2)},
				Tags:    []collect.Tag{{Name: "b/cr-1", TS: "2026-01-01T11:05:00Z"}},
			},
		},
	}
}

// progressFrom and progressTo are the Progress panel's columns on the 100-column
// terminal that showing renders, taken from the layout so a new split moves them too.
var (
	progressFrom = Model{width: 100}.chartWidth()
	progressTo   = progressFrom + Model{width: 100}.progressWidth()
)

// progressLines is the Progress panel's slice of every screen line.
func progressLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		out = append(out, ansi.Cut(line, progressFrom, progressTo))
	}
	return out
}

func progressLine(t *testing.T, s string, want ...string) string {
	t.Helper()
	return lineWith(t, strings.Join(progressLines(s), "\n"), want...)
}

func TestProgressPanelListsMilestonesMatchedByName(t *testing.T) {
	s := screen(showing(progressSnapshot(), refreshedAt))

	for _, title := range []string{"1 差距", "2 走勢", "3 進度 · 加權", "4 來源", "5 時間線"} {
		if !strings.Contains(s, title) {
			t.Fatalf("panels should be numbered in reading order, missing %q:\n%s", title, s)
		}
	}
	// Weighted 5 a call. cr-1 is the one Milestone both reached: alpha's Leg holds its
	// calls at +0:00, +12:00 and +24:00 (15, █ as the largest), beta's +0:00 and +5:00
	// (10, ceil(10 ÷ 15 × 4) = 3, ▓). cr-2 and setup are alpha's alone.
	s = tallProgress(showing(progressSnapshot(), refreshedAt))
	for _, want := range []string{"cr-2 +58:00 —", "cr-1 +24:00 █15 +5:00 ▓10", "setup -5:00 —"} {
		if !strings.Contains(s, want) {
			t.Fatalf("a/cr-1 and b/cr-1 should be one Milestone; the table should read %q:\n%s", want, s)
		}
	}
}

// heatCells is a heatmap row's cells: what follows "│ ", a label labelW columns
// wide and a space. It cuts by display width, since labels such as 里程碑 are wide.
func heatCells(row string, labelW int) []rune {
	return []rune(ansi.Cut(row, 2+labelW+1, ansi.StringWidth(row)))
}

func TestMilestonesAreMarkedInTheCellTheyWereReached(t *testing.T) {
	// 20 columns beside the 5-wide label hold 80 cells, so +58:00 takes one-minute
	// cells: alpha's +24:00 is cell 24, +58:00 cell 58, and beta's +5:00 cell 5.
	s := screen(showing(progressSnapshot(), refreshedAt))

	if got := gridDiamonds(block(t, s, "alpha"), 5); !slices.Equal(got, []int{24, 58}) {
		t.Fatalf("alpha should reach cr-1 in cell 24 and cr-2 in cell 58, got ◆ at %v", got)
	}
	if got := gridDiamonds(block(t, s, "beta"), 5); !slices.Equal(got, []int{5}) {
		t.Fatalf("beta should reach cr-1 in cell 5, got ◆ at %v", got)
	}
}

func TestCellLengthFitsElapsedTimeIntoThePanel(t *testing.T) {
	// 80 cells: +58:00 fits in 59 one-minute cells.
	if r := progressLine(t, screen(showing(progressSnapshot(), refreshedAt)), "每格"); !strings.Contains(r, "每格 1 分") {
		t.Fatalf("+58:00 should take one-minute cells: %q", r)
	}
	// A call at +3:00:00 needs 37 five-minute cells; two-minute ones would take 91.
	snap := progressSnapshot()
	beta := snap.Projects["beta"]
	beta.Rows = append(beta.Rows, row("2026-01-01T14:00:00Z", collect.Usage{Output: 1}))
	snap.Projects["beta"] = beta
	if r := progressLine(t, screen(showing(snap, refreshedAt)), "每格"); !strings.Contains(r, "每格 5 分") {
		t.Fatalf("+3:00:00 should take 5-minute cells: %q", r)
	}
}

// styledText is a style sequence followed by the visible text it applies to.
var styledText = regexp.MustCompile(`\x1b\[[0-9;]*m[^\x1b]+`)

// rawCell is cell k of the named Project's grid block beside a labelW-wide label,
// with the style it is drawn in; ansi.Cut keeps the empty style runs around it too.
func rawCell(t *testing.T, m tea.Model, name string, labelW, k int) string {
	t.Helper()
	lines := strings.Split(m.View(), "\n")
	for i, line := range lines {
		if strings.Contains(ansi.Strip(ansi.Cut(line, progressFrom, progressTo)), "│ "+name+" ") {
			at := progressFrom + 2 + labelW + 1 + k/4
			return styledText.FindString(ansi.Cut(lines[i+k%4], at, at+1))
		}
	}
	t.Fatalf("no grid block for %s", name)
	return ""
}

func TestTimePointHighlightsItsCellAndDimsWhatComesAfter(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	const highlight, dim, alphaColour = "48;5;238", "38;5;245", "38;5;39"

	// At the newest stop, +58:00, cr-2's ◆ in cell 58 holds the time point.
	m := showing(progressSnapshot(), refreshedAt)
	if c := rawCell(t, m, "alpha", 5, 58); !strings.Contains(c, "◆") || !strings.Contains(c, highlight) || !strings.Contains(c, alphaColour) {
		t.Fatalf("cell 58 should be alpha's highlighted cr-2 ◆: %q", c)
	}

	// ← moves to +24:00, cell 24: cr-1 there is highlighted, cr-2 is now ahead and dimmed.
	m = send(m, key("left"))
	if c := rawCell(t, m, "alpha", 5, 24); !strings.Contains(c, "◆") || !strings.Contains(c, highlight) || !strings.Contains(c, alphaColour) {
		t.Fatalf("cell 24 should be alpha's highlighted cr-1 ◆: %q", c)
	}
	if c := rawCell(t, m, "alpha", 5, 58); !strings.Contains(c, "◆") || !strings.Contains(c, dim) || strings.Contains(c, highlight) {
		t.Fatalf("cr-2 after the time point should be dimmed and no longer highlighted: %q", c)
	}
	if c := rawCell(t, m, "beta", 5, 24); !strings.Contains(c, highlight) {
		t.Fatalf("the time point's cell should be highlighted in every block: %q", c)
	}
	if c := rawCell(t, m, "alpha", 5, 25); !strings.Contains(c, dim) {
		t.Fatalf("the cell after the time point, the next row down, should be dimmed: %q", c)
	}
}

func TestMetricKeyReShadesTheHeatmap(t *testing.T) {
	// alpha's +0:00 call (cell 0) is heavy in output, its +12:00 call (cell 12) in cache reads.
	snap := progressSnapshot()
	alpha := snap.Projects["alpha"]
	alpha.Rows = append([]collect.Row{}, alpha.Rows...)
	alpha.Rows[0].Usage = collect.Usage{Output: 1000, CacheRead: 10}
	alpha.Rows[1].Usage = collect.Usage{Output: 10, CacheRead: 100000}
	snap.Projects["alpha"] = alpha

	// Output is the fourth Metric: cell 0 holds 1000 of the largest 1000, cell 12 only 10.
	b := block(t, screen(send(showing(snap, refreshedAt), key("m"), key("m"), key("m"))), "alpha")
	if gridCell(b, 5, 0) != '█' || gridCell(b, 5, 12) == '█' {
		t.Fatalf("under output cell 0 should be the darkest and cell 12 not:\n%s", strings.Join(b, "\n"))
	}
	// Cache read is the second: cell 12 holds 100000, cell 0 only 10.
	b = block(t, screen(send(showing(snap, refreshedAt), key("m"))), "alpha")
	if gridCell(b, 5, 12) != '█' || gridCell(b, 5, 0) == '█' {
		t.Fatalf("under cache read cell 12 should be the darkest and cell 0 not:\n%s", strings.Join(b, "\n"))
	}
}

func TestProjectWithoutCallsHasNoHeatmapRow(t *testing.T) {
	snap := progressSnapshot()
	beta := snap.Projects["beta"]
	beta.Rows = nil
	snap.Projects["beta"] = beta

	s := screen(showing(snap, refreshedAt))
	if r := progressLine(t, s, "beta"); !strings.Contains(r, "還沒有資料") || strings.ContainsAny(r, "◆░▒▓█") {
		t.Fatalf("beta has no calls and its row should say it has no data: %q", r)
	}
	// Without calls beta has no Elapsed time and reaches no Milestone, and is left out
	// of deciding which are shared: alpha's every Milestone ends a Leg. setup, before
	// its first call, ends an empty one; cr-1 one of 15 (█); cr-2 one of 5,
	// ceil(5 ÷ 15 × 4) = 2, ▒. Since cr-2, at the time point, nothing.
	s = tallProgress(showing(snap, refreshedAt))
	for _, want := range []string{"→ 時間點  0 —", "cr-2 +58:00 ▒5 —", "cr-1 +24:00 █15 —", "setup -5:00  0 —"} {
		if !strings.Contains(s, want) {
			t.Fatalf("beta should read — and not stop cr-1 being shared; want %q:\n%s", want, s)
		}
	}
}

func TestProgressPanelFitsTheSmallestTerminal(t *testing.T) {
	snap := progressSnapshot()
	long := strings.Repeat("very-long-project-name-", 6)
	snap.Order = []string{long, "beta", "gamma"}
	alpha := snap.Projects["alpha"]
	for i := range 20 {
		alpha.Tags = append(alpha.Tags, collect.Tag{Name: fmt.Sprintf("a/a-very-long-milestone-name-%02d", i), TS: "2026-01-01T10:30:00Z"})
	}
	snap.Projects[long], snap.Projects["gamma"] = alpha, snap.Projects["beta"]

	s := screen(showing(snap, refreshedAt))
	lines := strings.Split(s, "\n")
	for _, line := range lines {
		if w := ansi.StringWidth(line); w > 100 {
			t.Fatalf("line is %d columns wide, the terminal cuts it at 100: %q", w, line)
		}
	}
	if len(lines) > 30 {
		t.Fatalf("view is %d lines, taller than the 30-line terminal:\n%s", len(lines), s)
	}
	if !strings.Contains(s, "每格") {
		t.Fatalf("the cell length should stay on the Progress panel's border:\n%s", s)
	}
	// The middle row grows to hold every block: gamma's is the last, under the other two.
	if b := block(t, s, "gamma"); !strings.HasPrefix(strings.TrimSpace(b[3]), "│") {
		t.Fatalf("all three blocks should fit:\n%s", strings.Join(progressLines(s), "\n"))
	}
}

func TestHidingAKindDoesNotRescaleTheHeatmap(t *testing.T) {
	// alpha's commit at +1:40:00 is past its last call and carries cr-3. Reaching it takes
	// 101 one-minute cells or 51 two-minute ones, and 80 fit.
	snap := progressSnapshot()
	alpha := snap.Projects["alpha"]
	alpha.Events = []collect.Event{{TS: "2026-01-01T11:40:00Z", Kind: "commit", Actor: "git", Text: "abc feat: done"}}
	alpha.Tags = append(append([]collect.Tag{}, alpha.Tags...), collect.Tag{Name: "a/cr-3", TS: "2026-01-01T11:40:00Z"})
	snap.Projects["alpha"] = alpha

	shown := screen(showing(snap, refreshedAt))
	hidden := screen(send(showing(snap, refreshedAt), key("8")))
	for _, s := range []string{shown, hidden} {
		if r := progressLine(t, s, "每格"); !strings.Contains(r, "每格 2 分") {
			t.Fatalf("+1:40:00 needs 51 two-minute cells whether commits show or not: %q", r)
		}
		if got := gridDiamonds(block(t, s, "alpha"), 5); !slices.Contains(got, 50) {
			t.Fatalf("cr-3 at +1:40:00 should stay in cell 50 with commits hidden, got ◆ at %v", got)
		}
	}
}

// singleSnapshot is fixedSnapshot with alpha alone.
func singleSnapshot() collect.Snapshot {
	snap := fixedSnapshot()
	snap.Order = []string{"alpha"}
	return snap
}

func TestSingleProjectGapPanelShowsEveryMetricAndTheBurnRate(t *testing.T) {
	// alpha: weighted 4966, cache read 7000, cache write 2000, output 350, input 16;
	// at 10:00:20 every call is in the window, 4966 ÷ 5 = 993 a minute.
	r := lineWith(t, screen(showing(singleSnapshot(), refreshedAt)), "│ alpha")
	if !regexp.MustCompile(`alpha +加權 +5\.0k +讀取快取 +7\.0k +寫入快取 +2\.0k +輸出 +350 +輸入 +16 +993/分`).MatchString(r) {
		t.Fatalf("alpha's Gap row should list all five Metric totals in m order, then the Burn rate: %q", r)
	}
}

func TestSingleProjectGapPanelEmphasisesTheCurrentMetric(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	gapRow := func(m tea.Model) string {
		for _, line := range strings.Split(m.View(), "\n") {
			if strings.Contains(ansi.Strip(line), "│ alpha") {
				return line
			}
		}
		t.Fatal("no Gap row")
		return ""
	}
	boldNum := func(r, n string) bool { return regexp.MustCompile(`\x1b\[1m *` + regexp.QuoteMeta(n)).MatchString(r) }
	if r := gapRow(showing(singleSnapshot(), refreshedAt)); !boldNum(r, "5.0k") || boldNum(r, "7.0k") {
		t.Fatalf("weighted 5.0k should be bold, cache read 7.0k not: %q", r)
	}
	if r := gapRow(send(showing(singleSnapshot(), refreshedAt), key("m"))); !boldNum(r, "7.0k") || boldNum(r, "5.0k") {
		t.Fatalf("after m cache read 7.0k should be bold, weighted 5.0k not: %q", r)
	}
}

// contextSnapshot is alpha alone with Context sizes (input + cache read + cache write)
// worked out by hand: main 1000 at +0:00, a subagent's 50000 at +0:10, main 5000 at
// +0:20, then main 200 at +0:30 after a /clear.
func contextSnapshot() collect.Snapshot {
	snap := singleSnapshot()
	alpha := snap.Projects["alpha"]
	alpha.Rows = []collect.Row{
		row("2026-01-01T10:00:00Z", collect.Usage{Input: 100, CacheRead: 900, Output: 7}),
		{TS: "2026-01-01T10:00:10Z", Source: "sub: a", Usage: collect.Usage{Input: 50000}},
		row("2026-01-01T10:00:20Z", collect.Usage{Input: 10, CacheRead: 1990, CacheWrite: 3000, Output: 9}),
		row("2026-01-01T10:00:30Z", collect.Usage{Input: 200}),
	}
	alpha.Events, alpha.Tags = nil, nil
	snap.Projects["alpha"] = alpha
	return snap
}

func TestSingleProjectChartReadsTheContextSizeAtTheTimePoint(t *testing.T) {
	m := showing(contextSnapshot(), refreshedAt)
	border := func(m tea.Model) string { return ansi.Cut(lineWith(t, screen(m), "2 Context"), 0, progressFrom) }

	if r := border(m); !strings.HasPrefix(r, "╭") || !regexp.MustCompile(`\+0:30 +200 `).MatchString(r) || strings.Contains(r, "加權") {
		t.Fatalf("the border should read +0:30 and the /clear's drop to 200, naming no Metric: %q", r)
	}
	if r := border(send(m, key("left"))); !regexp.MustCompile(`\+0:20 +5\.0k `).MatchString(r) {
		t.Fatalf("← should read the previous main call's 5.0k at +0:20: %q", r)
	}
	if r := border(send(m, key("left"), key("left"))); !regexp.MustCompile(`\+0:10 +1\.0k `).MatchString(r) {
		t.Fatalf("at the subagent's +0:10 the readout should stay at main's 1.0k: %q", r)
	}
	if r := border(send(m, key("left"), key("m"))); !regexp.MustCompile(`\+0:20 +5\.0k `).MatchString(r) {
		t.Fatalf("m should not change the Context size readout: %q", r)
	}
}

// sourcesOverTime is alpha alone with main and six subagents each calling once, a
// minute apart from 10:00, weighted output × 5: main 400, sub: a 200, sub: b 150,
// sub: c 100, sub: d 80, sub: e 40, sub: f 30. Milestone cr-1 is reached at +3:00.
func sourcesOverTime() collect.Snapshot {
	snap := singleSnapshot()
	alpha := snap.Projects["alpha"]
	alpha.Rows, alpha.Sources = nil, nil
	for k, s := range []collect.SourceTotal{source("main", 400), source("sub: a", 200), source("sub: b", 150),
		source("sub: c", 100), source("sub: d", 80), source("sub: e", 40), source("sub: f", 30)} {
		alpha.Rows = append(alpha.Rows, collect.Row{TS: fmt.Sprintf("2026-01-01T10:%02d:00Z", k), Source: s.Source, Usage: s.Usage})
		alpha.Sources = append(alpha.Sources, s)
	}
	alpha.Events = nil
	alpha.Tags = []collect.Tag{{Name: "a/cr-1", TS: "2026-01-01T10:03:00Z"}}
	snap.Projects["alpha"] = alpha
	return snap
}

// sourceCells is a single-Project heatmap row's cells, beside the 6-wide 里程碑 label.
func sourceCells(row string) []rune { return heatCells(row, 6) }

func TestSingleProjectHeatmapHasARowPerSourceUnderAMilestoneRow(t *testing.T) {
	// The panel fits 14 one-minute cells, so each call sits in the cell of its minute.
	s := screen(showing(sourcesOverTime(), refreshedAt))
	lines := progressLines(s)

	order := []string{"里程碑", "main", "a ", "b ", "c ", "d ", "其他"}
	first := -1
	for i, line := range lines {
		if strings.Contains(line, "│ "+order[0]) {
			first = i
			break
		}
	}
	if first < 0 {
		t.Fatalf("no Milestone row in the heatmap:\n%s", strings.Join(lines, "\n"))
	}
	for k, label := range order {
		if !strings.HasPrefix(strings.TrimSpace(lines[first+k]), "│ "+label) {
			t.Fatalf("heatmap row %d should be %q:\n%s", k, label, strings.Join(lines, "\n"))
		}
	}
	if strings.Contains(strings.Join(lines, "\n"), "│ e ") || strings.Contains(strings.Join(lines, "\n"), "│ f ") {
		t.Fatalf("sub: e and sub: f should fold into 其他:\n%s", strings.Join(lines, "\n"))
	}

	row := func(k int) []rune { return sourceCells(lines[first+k]) }
	if got := row(0); got[3] != '◆' || strings.ContainsAny(string(got), "░▒▓█") {
		t.Fatalf("the Milestone row should hold only cr-1's ◆ in cell 3: %q", string(got))
	}
	if got := row(1); got[0] != '█' || strings.ContainsRune(string(got), '◆') {
		t.Fatalf("main's 400 is the largest cell and carries no ◆: %q", string(got))
	}
	// Shared scale: sub: a's 200 of 400 is the second shade, not full.
	if got := row(2); got[1] != '▒' {
		t.Fatalf("sub: a's 200 against main's 400 should be ▒ in cell 1: %q", string(got))
	}
	if got := row(6); got[5] != '░' || got[6] != '░' || strings.TrimSpace(string(got[:5])) != "" {
		t.Fatalf("其他 should shade sub: e's cell 5 and sub: f's cell 6 only: %q", string(got))
	}
}

func TestTwoProjectsKeepTheComparisonPanels(t *testing.T) {
	snap := sourcesOverTime()
	snap.Order = []string{"alpha", "beta"}
	snap.Projects["beta"] = fixedSnapshot().Projects["beta"]
	s := screen(showing(snap, refreshedAt))

	for _, want := range []string{"2 走勢 · 加權", "基準"} {
		if !strings.Contains(s, want) {
			t.Fatalf("two Projects should be compared, missing %q:\n%s", want, s)
		}
	}
	for _, gone := range []string{"2 Context", "里程碑", "讀取快取 "} {
		if strings.Contains(s, gone) {
			t.Fatalf("two Projects should not show the single-Project %q:\n%s", gone, s)
		}
	}
	if r := progressLine(t, s, "beta"); !strings.HasPrefix(strings.TrimSpace(r), "│ beta") {
		t.Fatalf("the heatmap should have a row per Project: %q", r)
	}
}

func TestSingleProjectFitsTheSmallestTerminal(t *testing.T) {
	snap := sourcesOverTime()
	long := strings.Repeat("very-long-project-name-", 6)
	alpha := snap.Projects["alpha"]
	alpha.Sources = append(append([]collect.SourceTotal{}, alpha.Sources...), source("sub: a-very-long-subagent-name", 10))
	for i := range 20 {
		alpha.Tags = append(alpha.Tags, collect.Tag{Name: fmt.Sprintf("a/a-very-long-milestone-name-%02d", i), TS: "2026-01-01T10:04:00Z"})
	}
	snap.Order = []string{long}
	snap.Projects = map[string]collect.ProjectData{long: alpha}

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
		for _, want := range []string{"輸入", "/分", "2 Context", "里程碑", "每格", "不是帳單"} {
			if !strings.Contains(s, want) {
				t.Fatalf("%q should be visible at 100×30:\n%s", want, s)
			}
		}
	}
}

func TestSingleProjectHeatmapTellsSubagentsApart(t *testing.T) {
	// The Collector names subagents "sub: worker N" or "sub: ticket N", which share
	// their first six columns.
	snap := sourcesOverTime()
	alpha := snap.Projects["alpha"]
	names := map[string]string{"sub: a": "sub: ticket 12", "sub: b": "sub: worker 3", "sub: c": "sub: worker 4"}
	alpha.Rows = append([]collect.Row{}, alpha.Rows...)
	alpha.Sources = append([]collect.SourceTotal{}, alpha.Sources...)
	for k := range alpha.Rows {
		if n, ok := names[alpha.Rows[k].Source]; ok {
			alpha.Rows[k].Source, alpha.Sources[k].Source = n, n
		}
	}
	snap.Projects["alpha"] = alpha

	lines := strings.Join(progressLines(screen(showing(snap, refreshedAt))), "\n")
	for _, label := range []string{"│ ticket 12", "│ worker 3", "│ worker 4"} {
		if !strings.Contains(lines, label) {
			t.Fatalf("the heatmap should label %q in full:\n%s", label, lines)
		}
	}
}

func TestSingleProjectWithoutCallsSaysSo(t *testing.T) {
	snap := singleSnapshot()
	snap.Projects["alpha"] = collect.ProjectData{}
	s := screen(showing(snap, refreshedAt))

	if r := lineWith(t, s, "│ alpha"); !strings.Contains(r, "還沒有資料 │") {
		t.Fatalf("the Gap row should end saying there is no data yet, uncut: %q", r)
	}
	if r := lineWith(t, s, "2 Context"); !strings.HasPrefix(r, "╭") {
		t.Fatalf("the chart should still be titled 2 Context: %q", r)
	}
}

// collected is the Snapshot the Collector builds from its own fixture transcripts,
// so names and shapes are the real ones: subagents are "sub: ticket 03" and
// "sub: worker 2", not hand-picked short labels. The collect package's parity test
// keeps the file equal to the Collector's output.
func collected(t *testing.T) collect.Snapshot {
	t.Helper()
	b, err := os.ReadFile("../collect/testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var snap collect.Snapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestCollectedProjectsFitTheSmallestTerminal(t *testing.T) {
	both := collected(t)
	alone := collected(t)
	alone.Order = []string{"alpha"}

	for _, snap := range []collect.Snapshot{both, alone} {
		s := screen(showing(snap, refreshedAt))
		lines := strings.Split(s, "\n")
		for _, line := range lines {
			if w := ansi.StringWidth(line); w > 100 {
				t.Fatalf("line is %d columns wide, the terminal cuts it at 100: %q", w, line)
			}
		}
		if len(lines) > 30 {
			t.Fatalf("view is %d lines, taller than the 30-line terminal:\n%s", len(lines), s)
		}
	}
}

func TestCollectedSubagentsAreToldApartInTheSingleProjectHeatmap(t *testing.T) {
	snap := collected(t)
	snap.Order = []string{"alpha"}

	lines := strings.Join(progressLines(screen(showing(snap, refreshedAt))), "\n")
	for _, label := range []string{"│ ticket 03", "│ worker 2"} {
		if !strings.Contains(lines, label) {
			t.Fatalf("the heatmap should label %q in full:\n%s", label, lines)
		}
	}
}

// runSnapshot is a 19-hour run shaped like the real one: tdd-arena-matt calls at
// +0:00, +1:00, +2:00, +3:00 and +18:59, each weighted output × 5; tdd-arena-poteto
// calls at +0:00 and +4:00. matt reaches phase-1, cr-1…cr-4 at +1:39, +2:05, +2:23,
// +3:06 and +3:44. The newest stop is +18:59.
func runSnapshot() collect.Snapshot {
	out := func(ts string, n int64) collect.Row { return row(ts, collect.Usage{Output: n}) }
	tag := func(name, ts string) collect.Tag { return collect.Tag{Name: name, TS: ts} }
	return collect.Snapshot{
		Weights: collect.Weights,
		Order:   []string{"tdd-arena-matt", "tdd-arena-poteto"},
		Base:    "main",
		Projects: map[string]collect.ProjectData{
			"tdd-arena-matt": {
				Rows: []collect.Row{out("2026-01-01T10:00:00Z", 100), out("2026-01-01T11:00:00Z", 100),
					out("2026-01-01T12:00:00Z", 100), out("2026-01-01T13:00:00Z", 100), out("2026-01-02T04:59:00Z", 100)},
				Sources: []collect.SourceTotal{source("main", 500)},
				Tags: []collect.Tag{tag("matt/phase-1", "2026-01-01T11:39:00Z"), tag("matt/cr-1", "2026-01-01T12:05:00Z"),
					tag("matt/cr-2", "2026-01-01T12:23:00Z"), tag("matt/cr-3", "2026-01-01T13:06:00Z"), tag("matt/cr-4", "2026-01-01T13:44:00Z")},
			},
			"tdd-arena-poteto": {
				Rows:    []collect.Row{out("2026-01-01T10:00:00Z", 100), out("2026-01-01T14:00:00Z", 100)},
				Sources: []collect.SourceTotal{source("main", 200)},
			},
		},
	}
}

// block is the four Progress panel lines of the named Project's grid block, the
// first carrying its label.
func block(t *testing.T, s, name string) []string {
	t.Helper()
	lines := progressLines(s)
	for i, line := range lines {
		if strings.Contains(line, "│ "+name+" ") && i+4 <= len(lines) {
			return lines[i : i+4]
		}
	}
	t.Fatalf("no grid block for %s:\n%s", name, strings.Join(lines, "\n"))
	return nil
}

// gridCell is cell k of a grid block beside a labelW-wide label: column k ÷ 4, row k mod 4.
func gridCell(b []string, labelW, k int) rune {
	c := heatCells(b[k%4], labelW)
	if k/4 >= len(c) {
		return ' '
	}
	return c[k/4]
}

// gridDiamonds are the cells of a grid block holding a ◆, in cell order.
func gridDiamonds(b []string, labelW int) []int {
	var at []int
	for k := range 4 * len(heatCells(b[0], labelW)) {
		if gridCell(b, labelW, k) == '◆' {
			at = append(at, k)
		}
	}
	return at
}

func TestGridPutsMilestonesMinutesApartInTheirOwnCells(t *testing.T) {
	// 19 columns beside the 6-wide label hold 76 cells. +18:59 fits in 76 fifteen-minute
	// cells (cell 75) but would need 114 ten-minute ones. In 15-minute cells
	// +1:39 is cell 6 (column 1, row 2), +2:05 cell 8 (column 2, row 0), +2:23 cell 9
	// (column 2, row 1), +3:06 cell 12 (column 3, row 0) and +3:44 cell 14 (column 3, row 2).
	s := screen(showing(runSnapshot(), refreshedAt))

	if got := gridDiamonds(block(t, s, "matt"), 6); !slices.Equal(got, []int{6, 8, 9, 12, 14}) {
		t.Fatalf("matt's five Milestones should sit in cells 6, 8, 9, 12 and 14, got ◆ at %v:\n%s", got, strings.Join(block(t, s, "matt"), "\n"))
	}
	if r := progressLine(t, s, "每格"); !strings.Contains(r, "每格 15 分") {
		t.Fatalf("four cells a column should take 15-minute cells where one row would need hours: %q", r)
	}
	// Calls at +3:00 (cell 12) and +18:59 (cell 75) with the night between: cells 15 to 74 blank.
	b := block(t, s, "matt")
	for k := 15; k < 75; k++ {
		if c := gridCell(b, 6, k); c != ' ' {
			t.Fatalf("cell %d is in the overnight pause and should be blank, got %q:\n%s", k, c, strings.Join(b, "\n"))
		}
	}
	if gridCell(b, 6, 75) == ' ' {
		t.Fatalf("cell 75 holds the +18:59 call:\n%s", strings.Join(b, "\n"))
	}
	// 76 cells make 19 columns; the last starts at cell 72, +18:00:00.
	if r := progressLine(t, s, "+0:00"); !regexp.MustCompile(`\+0:00 +\+18:00:00`).MatchString(r) {
		t.Fatalf("the axis should read the first and last columns' Elapsed time: %q", r)
	}
}

// legSnapshot: tdd-arena-matt calls at +0:00, +0:30, +1:00 and +1:30, weighted
// output × 5 = 500, 1000, 2000 and 4000; tdd-arena-poteto at +0:00, +0:20, +0:40 and
// +1:20, weighted 50, 100, 200 and 400. Both reach p1 (matt +0:45, poteto +0:50) and
// p2 (matt +1:15, poteto +1:25); only poteto tags pre, at +0:10. The newest stop is +1:30.
func legSnapshot() collect.Snapshot {
	out := func(ts string, n int64) collect.Row { return row(ts, collect.Usage{Output: n}) }
	tag := func(name, ts string) collect.Tag { return collect.Tag{Name: name, TS: ts} }
	return collect.Snapshot{
		Weights: collect.Weights,
		Order:   []string{"tdd-arena-matt", "tdd-arena-poteto"},
		Base:    "main",
		Projects: map[string]collect.ProjectData{
			"tdd-arena-matt": {
				Rows: []collect.Row{out("2026-01-01T10:00:00Z", 100), out("2026-01-01T10:00:30Z", 200),
					out("2026-01-01T10:01:00Z", 400), out("2026-01-01T10:01:30Z", 800)},
				Sources: []collect.SourceTotal{source("main", 1500)},
				Tags:    []collect.Tag{tag("matt/p1", "2026-01-01T10:00:45Z"), tag("matt/p2", "2026-01-01T10:01:15Z")},
			},
			"tdd-arena-poteto": {
				Rows: []collect.Row{out("2026-01-01T11:00:00Z", 10), out("2026-01-01T11:00:20Z", 20),
					out("2026-01-01T11:00:40Z", 40), out("2026-01-01T11:01:20Z", 80)},
				Sources: []collect.SourceTotal{source("main", 150)},
				Tags: []collect.Tag{tag("poteto/pre", "2026-01-01T11:00:10Z"), tag("poteto/p1", "2026-01-01T11:00:50Z"),
					tag("poteto/p2", "2026-01-01T11:01:25Z")},
			},
		},
	}
}

// tall is a 140×40 terminal, where the Progress panel is wide enough for a Leg
// table row of two Projects and tall enough for several rows under the grid.
func tall(m tea.Model) tea.Model { return send(m, tea.WindowSizeMsg{Width: 140, Height: 40}) }

// tallProgress is the Progress panel's slice of every line of m at 140×40.
func tallProgress(m tea.Model) string {
	from := Model{width: 140}.chartWidth()
	to := from + Model{width: 140}.progressWidth()
	var out []string
	for _, line := range strings.Split(screen(tall(m)), "\n") {
		out = append(out, ansi.Cut(line, from, to))
	}
	return strings.Join(out, "\n")
}

func TestLegsAreCutOnlyAtMilestonesEverySideReached(t *testing.T) {
	// At +1:30 the table's largest usage is matt's 4000 since p2. Shades are
	// ceil(v ÷ 4000 × 4): matt's p1 Leg 500 + 1000 = 1500 is ▒, p2 2000 is ▒; poteto's
	// p1 Leg is 50 + 100 + 200 = 350 (░), its call before pre included, and p2 400 (░).
	// Since p2, at +1:30, matt has spent 4000 (█) and poteto nothing.
	s := tallProgress(showing(legSnapshot(), refreshedAt))

	for _, want := range []string{"→ 時間點 █4.0k  0", "p2 +1:15 ▒2.0k +1:25 ░400", "p1 +0:45 ▒1.5k +0:50 ░350"} {
		if !strings.Contains(s, want) {
			t.Fatalf("the Leg table should read %q:\n%s", want, s)
		}
	}
	if r := lineWith(t, s, "pre "); !strings.Contains(r, "pre — +0:10 ") || strings.ContainsAny(r, "░▒▓█") {
		t.Fatalf("pre, only poteto's, should list a time for poteto, — for matt, and no usage: %q", r)
	}
	if strings.Index(s, "→ 時間點") > strings.Index(s, "p2 ") || strings.Index(s, "p2 ") > strings.Index(s, "p1 ") ||
		strings.Index(s, "p1 ") > strings.Index(s, "pre ") {
		t.Fatalf("the table should read → 時間點, then Milestones newest first:\n%s", s)
	}
}

func TestLegUsagesFollowTheMetric(t *testing.T) {
	// Output is the fourth Metric. matt: p1 100 + 200 = 300, p2 400, since p2 800, the
	// largest; poteto: p1 10 + 20 + 40 = 70, p2 80, since p2 nothing. Shades against 800:
	// 300 and 400 are ▒, 70 and 80 ░.
	s := tallProgress(send(showing(legSnapshot(), refreshedAt), key("m"), key("m"), key("m")))

	for _, want := range []string{"→ 時間點 █800  0", "p2 +1:15 ▒400 +1:25 ░80", "p1 +0:45 ▒300 +0:50 ░70"} {
		if !strings.Contains(s, want) {
			t.Fatalf("under output the Leg table should read %q:\n%s", want, s)
		}
	}
}

func TestPointRowReadsTheLegUnderWayAtTheTimePoint(t *testing.T) {
	// ← moves to +1:20. matt passed p2 at +1:15 and has called nothing since; poteto
	// reaches p2 only at +1:25, so its Leg under way runs from p1 at +0:50: its +1:20
	// call, 400. The largest in the table is now matt's p2 Leg, 2000: 400 is ░.
	m := send(showing(legSnapshot(), refreshedAt), key("left"))
	s := tallProgress(m)

	if !strings.Contains(s, "→ 時間點  0 ░400") {
		t.Fatalf("at +1:20 the point row should read matt 0 and poteto 400:\n%s", s)
	}
	// Leg usages are whole Legs and don't change with the time point.
	if r := lineWith(t, s, "p2 "); !strings.Contains(r, "2.0k") || !strings.Contains(r, "400") {
		t.Fatalf("p2's Legs should still read 2.0k and 400 at +1:20: %q", r)
	}

	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	raw := lineWith(t, tall(m).View(), "p2", "+1:15")
	if !strings.Contains(raw, "38;5;245m+1:25") || !strings.Contains(raw, "38;5;39m+1:15") {
		t.Fatalf("at +1:20 poteto's p2 at +1:25 should be dimmed and matt's at +1:15 not: %q", raw)
	}
}

func TestLegsFollowEachProjectsOwnOrderOfMilestones(t *testing.T) {
	// poteto reaches p2 at +0:30, before p1 at +0:50: its p2 Leg is 50 + 100 = 150 and
	// its p1 Leg the +0:40 call, 200, where cutting in matt's order would leave p2 at
	// 150 − 350 = −200. matt is unchanged: p1 1500, p2 2000, since p2 4000.
	snap := legSnapshot()
	poteto := snap.Projects["tdd-arena-poteto"]
	poteto.Tags = []collect.Tag{{Name: "poteto/p1", TS: "2026-01-01T11:00:50Z"}, {Name: "poteto/p2", TS: "2026-01-01T11:00:30Z"}}
	snap.Projects["tdd-arena-poteto"] = poteto
	s := tallProgress(showing(snap, refreshedAt))

	for _, want := range []string{"p1 +0:45 ▒1.5k +0:50 ░200", "p2 +1:15 ▒2.0k +0:30 ░150"} {
		if !strings.Contains(s, want) {
			t.Fatalf("the Leg table should read %q:\n%s", want, s)
		}
	}
	if neg := regexp.MustCompile(`[ ░▒▓█]-\d`).FindString(s); neg != "" {
		t.Fatalf("no Leg should be negative, found %q:\n%s", neg, s)
	}
}

func TestSingleProjectLegTableEndsALegAtEveryMilestone(t *testing.T) {
	// Weighted output × 5: main 2000 at +0:00, sub: a 1000, sub: b 750 and sub: c 500 up
	// to cr-1 at +3:00 make its Leg 4250 (█); sub: d 400, e 200 and f 150 after it
	// make 750 under way at +6:00, ceil(750 ÷ 4250 × 4) = 1, ░.
	s := tallProgress(showing(sourcesOverTime(), refreshedAt))

	if !strings.Contains(s, "→ 時間點 ░750") || !strings.Contains(s, "cr-1 +3:00 █4.2k") {
		t.Fatalf("one Project's every Milestone should end a Leg:\n%s", s)
	}
	if !strings.Contains(s, "│ 里程碑") || !strings.Contains(s, "│ main") {
		t.Fatalf("the single-Project heatmap should keep its Milestone row and a row per Source:\n%s", s)
	}
}

func TestCollectedProjectsShowTheLegTable(t *testing.T) {
	both := collected(t)
	alone := collected(t)
	alone.Order = []string{"alpha"}

	for _, snap := range []collect.Snapshot{both, alone} {
		if s := strings.Join(progressLines(screen(showing(snap, refreshedAt))), "\n"); !strings.Contains(s, "│ → 時間點 ") {
			t.Fatalf("the Leg table should head the space under the heatmap at 100×30:\n%s", s)
		}
	}
}
