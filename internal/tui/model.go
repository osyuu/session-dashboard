// Package tui is the terminal dashboard: stat cards, a cumulative usage chart
// with a cursor, and a lower pane switching between the per-Source breakdown
// and the decision timeline.
package tui

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	tslc "github.com/NimbleMarkets/ntcharts/linechart/timeserieslinechart"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/osyuu/session-dashboard/internal/collect"
)

const (
	refreshEvery = 5 * time.Second
	minWidth     = 100
	minHeight    = 30
)

type item struct{ key, label string }

var metrics = []item{
	{"weighted", "加權"}, {"cache_read", "讀取快取"}, {"cache_write", "寫入快取"}, {"output", "輸出"}, {"input", "輸入"},
}

var kinds = []item{
	{"command", "指令"}, {"directive", "你的指示"}, {"question", "提問"}, {"answer", "回答"},
	{"delegate", "派工"}, {"skill", "skill"}, {"judgement", "判斷"}, {"commit", "commit"},
}

// One colour per Project, shared by its card, chart line, readout and columns.
// Three slots because the dashboard compares at most three Projects.
var slots = []lipgloss.Color{"39", "208", "170"}

var (
	bold   = lipgloss.NewStyle().Bold(true)
	muted  = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	box    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("240")).Padding(0, 1)
	cursor = lipgloss.NewStyle().Background(lipgloss.Color("238"))
)

type snapshotMsg struct {
	snap collect.Snapshot
	at   time.Time
}

type tickMsg struct{}

// Model is the Bubble Tea model. Collect is called off the UI goroutine, one call at a time.
type Model struct {
	collect func() collect.Snapshot

	snap    *collect.Snapshot
	at      time.Time
	moments []time.Time

	width, height int
	metric        int
	cursor        int
	follow        bool // cursor tracks the newest moment as data arrives
	timeline      bool
	hidden        map[string]bool
	scroll        int
}

func New(collect func() collect.Snapshot) Model {
	return Model{collect: collect, follow: true, hidden: map[string]bool{}}
}

func (m Model) Init() tea.Cmd { return m.fetch() }

func (m Model) fetch() tea.Cmd {
	c := m.collect
	return func() tea.Msg { return snapshotMsg{snap: c(), at: time.Now()} }
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case snapshotMsg:
		m.snap, m.at = &msg.snap, msg.at
		m.moments = momentsOf(msg.snap)
		if m.follow || m.cursor >= len(m.moments) {
			m.cursor = len(m.moments) - 1
		}
		return m, tea.Tick(refreshEvery, func(time.Time) tea.Msg { return tickMsg{} })
	case tickMsg:
		return m, m.fetch()
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m Model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch s := k.String(); s {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "m":
		m.metric = (m.metric + 1) % len(metrics)
	case "left", "h":
		if m.cursor > 0 {
			m.cursor--
		}
		m.follow = false
	case "right", "l":
		if m.cursor < len(m.moments)-1 {
			m.cursor++
		}
		m.follow = m.cursor == len(m.moments)-1
	case "tab":
		m.timeline = !m.timeline
		m.scroll = 0
	case "up", "k":
		if m.scroll > 0 {
			m.scroll--
		}
	case "down", "j":
		if m.scroll < m.maxScroll() {
			m.scroll++
		}
	default:
		if len(s) == 1 && s[0] >= '1' && int(s[0]-'1') < len(kinds) {
			// Copy, so earlier Model values handed out by Update keep their own filter.
			hidden := map[string]bool{}
			for k, v := range m.hidden {
				hidden[k] = v
			}
			kind := kinds[s[0]-'1'].key
			hidden[kind] = !hidden[kind]
			m.hidden = hidden
		}
	}
	return m, nil
}

func (m Model) View() string {
	if m.width < minWidth || m.height < minHeight {
		return fmt.Sprintf("視窗太小（目前 %d×%d），請放大到至少 %d×%d。按 q 離開。", m.width, m.height, minWidth, minHeight)
	}
	if m.snap == nil {
		return "載入中…"
	}
	fixed := 14
	chartH := max(8, (m.height-fixed)*2/5)
	lowerH := m.height - fixed - chartH
	return lipgloss.JoinVertical(lipgloss.Left,
		m.header(),
		m.cards(),
		bold.Render("累計 token 用量："+metrics[m.metric].label)+muted.Render("   m 切換指標 · ←/→ 移動游標"),
		m.chart(chartH),
		m.readout(),
		muted.Render("加權 = 輸入×1 + 寫入快取×1.25 + 讀取快取×0.1 + 輸出×5（依 Opus 價格比例估算，不是帳單）"),
		m.tabs(),
		m.lower(lowerH),
	)
}

func (m Model) header() string {
	return bold.Render("Session dashboard") + muted.Render(fmt.Sprintf("   base %s · 更新於 %s · 每 5 秒更新 · q 離開",
		m.snap.Base, m.at.Local().Format("15:04:05")))
}

func (m Model) colWidth() int { return m.width / max(1, len(m.snap.Order)) }

func (m Model) color(i int) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(slots[i%len(slots)])
}

func (m Model) cards() string {
	var cols []string
	w := m.colWidth() - 4 // border and padding
	for i, name := range m.snap.Order {
		p := m.snap.Projects[name]
		var t collect.Usage
		for _, r := range p.Rows {
			t.Input += r.Input
			t.CacheWrite += r.CacheWrite
			t.CacheRead += r.CacheRead
			t.Output += r.Output
		}
		title := name
		if len(p.Tags) > 0 {
			title += " " + strings.Join(p.Tags, " ")
		}
		if len(p.Rows) == 0 {
			title += " · 還沒有 transcript 資料"
		}
		title = m.color(i).Bold(true).Render(pad(title, w, false))
		lines := []string{title,
			spread("加權（輸入等價）", human(t.Weighted()), w),
			spread("讀取快取", human(float64(t.CacheRead)), w),
			spread("寫入快取", human(float64(t.CacheWrite)), w),
			spread("輸出", human(float64(t.Output)), w),
			spread("輸入", human(float64(t.Input)), w),
			spread("API 呼叫", fmt.Sprint(len(p.Rows)), w),
		}
		cols = append(cols, box.Width(w+2).Render(strings.Join(lines, "\n")))
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, cols...)
}

func (m Model) chart(h int) string {
	if len(m.moments) == 0 {
		return lipgloss.NewStyle().Height(h).Render(muted.Render("還沒有 token 用量"))
	}
	lo, hi := m.moments[0], m.moments[len(m.moments)-1]
	if !hi.After(lo) {
		hi = lo.Add(time.Second)
	}
	top := 1.0
	series := map[string][]tslc.TimePoint{}
	for _, name := range m.snap.Order {
		pts := cumulative(m.snap.Projects[name].Rows, metrics[m.metric].key)
		if len(pts) > 0 {
			top = math.Max(top, pts[len(pts)-1].Value)
			// A running total holds between calls: start each line at zero and carry it to the right edge.
			pts = append([]tslc.TimePoint{{Time: lo, Value: 0}, {Time: pts[0].Time, Value: 0}}, pts...)
			pts = append(pts, tslc.TimePoint{Time: hi, Value: pts[len(pts)-1].Value})
		}
		series[name] = pts
	}
	c := tslc.New(m.width, h,
		tslc.WithTimeRange(lo, hi),
		tslc.WithYRange(0, top),
		tslc.WithXLabelFormatter(func(_ int, v float64) string { return time.Unix(int64(v), 0).Local().Format("15:04") }),
		tslc.WithYLabelFormatter(func(_ int, v float64) string { return human(v) }),
	)
	for i, name := range m.snap.Order {
		for _, p := range series[name] {
			c.PushDataSet(name, p)
		}
		c.SetDataSetStyle(name, m.color(i))
	}
	c.DrawBrailleAll()
	c.SetColumnBackgroundStyle(m.moments[m.cursor], cursor)
	return c.View()
}

func (m Model) readout() string {
	if len(m.moments) == 0 {
		return ""
	}
	at := m.moments[m.cursor]
	parts := []string{"游標 " + at.Local().Format("15:04:05")}
	for i, name := range m.snap.Order {
		v := 0.0
		for _, p := range cumulative(m.snap.Projects[name].Rows, metrics[m.metric].key) {
			if p.Time.After(at) {
				break
			}
			v = p.Value
		}
		parts = append(parts, m.color(i).Render(name+" "+human(v)))
	}
	return strings.Join(parts, "   ")
}

func (m Model) tabs() string {
	label := func(on bool, s string) string {
		if on {
			return bold.Render("▸ " + s)
		}
		return muted.Render("  " + s)
	}
	return label(!m.timeline, "依來源拆分") + "  " + label(m.timeline, "決策時間線") + muted.Render("   Tab 切換")
}

func (m Model) chips() string {
	var chips []string
	for i, k := range kinds {
		mark := "●"
		if m.hidden[k.key] {
			mark = "○"
		}
		chips = append(chips, fmt.Sprintf("%d%s%s", i+1, mark, k.label))
	}
	return muted.Render(strings.Join(chips, " ") + " · ↑/↓ 捲動")
}

// maxScroll lets the longest column scroll until its last line is the first one shown.
func (m Model) maxScroll() int {
	if m.snap == nil {
		return 0
	}
	most := 0
	for _, name := range m.snap.Order {
		most = max(most, len(m.timelineLines(name, m.colWidth()-2))-1)
	}
	return most
}

func (m Model) lower(h int) string {
	w := m.colWidth()
	var head []string
	if m.timeline {
		head = []string{m.chips()}
		h--
	}
	var cols []string
	for i, name := range m.snap.Order {
		var lines []string
		if m.timeline {
			lines = m.timelineLines(name, w-2)
			if m.scroll < len(lines) {
				lines = lines[m.scroll:]
			} else {
				lines = nil
			}
		} else {
			lines = sourceLines(m.snap.Projects[name].Sources, w-2)
		}
		lines = append([]string{m.color(i).Bold(true).Render(pad(name, w-2, false))}, lines...)
		if len(lines) > h {
			lines = lines[:h]
		}
		cols = append(cols, lipgloss.NewStyle().Width(w).Height(h).MaxHeight(h).Render(strings.Join(lines, "\n")))
	}
	return lipgloss.JoinVertical(lipgloss.Left, append(head, lipgloss.JoinHorizontal(lipgloss.Top, cols...))...)
}

func sourceLines(sources []collect.SourceTotal, w int) []string {
	const num = 9
	nameW := max(8, w-5*num)
	row := func(cells ...string) string {
		out := pad(cells[0], nameW, false)
		for _, c := range cells[1:] {
			out += pad(c, num, true)
		}
		return out
	}
	lines := []string{muted.Render(row("來源", "呼叫", "讀取快取", "寫入快取", "輸出", "加權"))}
	for _, s := range sources {
		lines = append(lines, row(s.Source, fmt.Sprint(s.Calls), human(float64(s.CacheRead)),
			human(float64(s.CacheWrite)), human(float64(s.Output)), human(s.Weighted())))
	}
	return lines
}

func (m Model) timelineLines(name string, w int) []string {
	var lines []string
	wrap := lipgloss.NewStyle().Width(w)
	for _, e := range m.snap.Projects[name].Events {
		if m.hidden[e.Kind] {
			continue
		}
		label := e.Kind
		for _, k := range kinds {
			if k.key == e.Kind {
				label = k.label
			}
		}
		lines = append(lines, muted.Render(clock(e.TS)+" "+label+" · "+e.Actor))
		lines = append(lines, strings.Split(wrap.Render(e.Text), "\n")...)
	}
	return lines
}

// momentsOf is every distinct time any Project made an API call, in order: the cursor's stops.
func momentsOf(s collect.Snapshot) []time.Time {
	seen := map[int64]bool{}
	var out []time.Time
	for _, name := range s.Order {
		for _, r := range s.Projects[name].Rows {
			t, err := time.Parse(time.RFC3339Nano, r.TS)
			if err != nil || seen[t.UnixNano()] {
				continue
			}
			seen[t.UnixNano()] = true
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

func cumulative(rows []collect.Row, metric string) []tslc.TimePoint {
	var out []tslc.TimePoint
	acc := 0.0
	for _, r := range rows {
		t, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil {
			continue
		}
		acc += value(r.Usage, metric)
		out = append(out, tslc.TimePoint{Time: t, Value: acc})
	}
	return out
}

func value(u collect.Usage, metric string) float64 {
	switch metric {
	case "cache_read":
		return float64(u.CacheRead)
	case "cache_write":
		return float64(u.CacheWrite)
	case "output":
		return float64(u.Output)
	case "input":
		return float64(u.Input)
	}
	return u.Weighted()
}

func human(n float64) string {
	switch {
	case n >= 1e6:
		return fmt.Sprintf("%.2fM", n/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1fk", n/1e3)
	}
	return fmt.Sprint(math.Round(n))
}

func clock(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ts
	}
	return t.Local().Format("15:04:05")
}

func spread(left, right string, w int) string {
	return left + strings.Repeat(" ", max(1, w-lipgloss.Width(left)-lipgloss.Width(right))) + right
}

func pad(s string, w int, right bool) string {
	if lipgloss.Width(s) > w {
		r := []rune(s)
		for lipgloss.Width(string(r)) > w-1 && len(r) > 0 {
			r = r[:len(r)-1]
		}
		s = string(r) + "…"
	}
	gap := strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
	if right {
		return gap + s
	}
	return s + gap
}
