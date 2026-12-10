package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func ready() tea.Model {
	return send(New(nil), tea.WindowSizeMsg{Width: 140, Height: 50}, snapshotMsg{snap: fixedSnapshot(), at: time.Date(2026, 1, 1, 10, 0, 20, 0, time.UTC)})
}

func screen(m tea.Model) string { return ansi.Strip(m.View()) }

func TestCursorReadsEveryProjectAtTheSameMoment(t *testing.T) {
	m := ready()
	if s := screen(m); !strings.Contains(s, "10:00:08") || !strings.Contains(s, "alpha 5.0k") || !strings.Contains(s, "beta 1.7k") {
		t.Fatalf("cursor should start at the latest moment:\n%s", s)
	}

	s := screen(send(m, key("left")))

	if !strings.Contains(s, "10:00:06") || !strings.Contains(s, "alpha 3.1k") || !strings.Contains(s, "beta 1.7k") {
		t.Fatalf("cursor one step back should read 10:00:06, alpha 3.1k, beta 1.7k:\n%s", s)
	}
}

func TestMetricKeyCyclesChartMetric(t *testing.T) {
	m := ready()
	if s := screen(m); !strings.Contains(s, "累計 token 用量：加權") {
		t.Fatalf("chart should start on the weighted metric:\n%s", s)
	}

	s := screen(send(m, key("m")))

	if !strings.Contains(s, "累計 token 用量：讀取快取") {
		t.Fatalf("m should switch the chart to cache read:\n%s", s)
	}
	// alpha's cache read by 10:00:08 is 0 + 3000 + 4000.
	if !strings.Contains(s, "alpha 7.0k") {
		t.Fatalf("cursor readout should follow the metric:\n%s", s)
	}
}

func TestTabSwitchesBetweenSourcesAndTimeline(t *testing.T) {
	m := ready()
	if s := screen(m); !strings.Contains(s, "來源") || strings.Contains(s, "explore the repo") {
		t.Fatalf("lower half should start on the Source breakdown:\n%s", s)
	}

	s := screen(send(m, key("tab")))

	for _, want := range []string{"explore the repo", "Do the same task the other way", "8fac28f feat: add reader"} {
		if !strings.Contains(s, want) {
			t.Fatalf("timeline should show %q:\n%s", want, s)
		}
	}
}

func TestNumberKeyTogglesEventKind(t *testing.T) {
	m := send(ready(), key("tab"))

	s := screen(send(m, key("7")))

	if strings.Contains(s, "I chose Go instead of C++") {
		t.Fatalf("7 should hide judgements:\n%s", s)
	}
	if !strings.Contains(s, "explore the repo") {
		t.Fatalf("other kinds should stay:\n%s", s)
	}
	if s := screen(send(m, key("7"), key("7"))); !strings.Contains(s, "I chose Go instead of C++") {
		t.Fatalf("7 again should bring judgements back:\n%s", s)
	}
}

func TestSmallTerminalAsksToEnlarge(t *testing.T) {
	s := screen(send(ready(), tea.WindowSizeMsg{Width: 99, Height: 40}))

	if !strings.Contains(s, "100×30") || strings.Contains(s, "累計 token 用量") {
		t.Fatalf("below 100×30 only the resize message should show:\n%s", s)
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

func TestEventKindChipsFitTheNarrowestTerminal(t *testing.T) {
	m := send(ready(), tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"))

	s := screen(m)

	if !strings.Contains(s, "8●commit") {
		t.Fatalf("every kind chip should be visible at 100 columns:\n%s", s)
	}
	for _, line := range strings.Split(s, "\n") {
		if w := lipgloss.Width(line); w > 100 {
			t.Fatalf("line is %d columns wide, the terminal cuts it at 100: %q", w, line)
		}
	}
	if n := len(strings.Split(s, "\n")); n > 30 {
		t.Fatalf("view is %d lines, taller than the 30-line terminal", n)
	}
}

func TestTimelineScrollStopsAtTheEnd(t *testing.T) {
	m := send(ready(), key("tab"))
	for range 50 {
		m = send(m, key("down"))
	}

	s := screen(send(m, key("up")))

	if !strings.Contains(s, "8fac28f feat: add reader") {
		t.Fatalf("one step up from the bottom should show the last event again:\n%s", s)
	}
}

func TestLongProjectNameKeepsScreenHeight(t *testing.T) {
	snap := fixedSnapshot()
	long := strings.Repeat("very-long-project-name-", 6)
	snap.Order[0] = long
	snap.Projects[long] = snap.Projects["alpha"]
	m := send(New(nil), tea.WindowSizeMsg{Width: 100, Height: 30}, snapshotMsg{snap: snap, at: time.Now()})

	if n := len(strings.Split(screen(m), "\n")); n > 30 {
		t.Fatalf("view is %d lines, taller than the 30-line terminal", n)
	}
}

func TestProjectWithoutUsageSaysSo(t *testing.T) {
	snap := fixedSnapshot()
	snap.Projects["beta"] = collect.ProjectData{Rows: []collect.Row{}, Sources: []collect.SourceTotal{}, Events: []collect.Event{}, Tags: []string{}}

	s := screen(send(New(nil), tea.WindowSizeMsg{Width: 140, Height: 50}, snapshotMsg{snap: snap, at: time.Now()}))

	if !strings.Contains(s, "還沒有 transcript 資料") {
		t.Fatalf("a Project with no usage should say it has no transcripts yet:\n%s", s)
	}
}
