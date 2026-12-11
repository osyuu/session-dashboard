// Package tui is the terminal dashboard: five always-visible panels in the style
// of btop. The Gap panel leads, then the Gap over Elapsed time beside the
// Progress heatmap and the per-Source breakdown, then one timeline column per
// Project. The chart cursor, the heatmap's highlighted cell and every timeline
// column follow one shared Elapsed time point. With exactly one Project there is
// nothing to compare, so the Gap panel lists every Metric, the chart plots the
// main agent's Context size, and the heatmap has a row per Source.
package tui

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	tslc "github.com/NimbleMarkets/ntcharts/linechart/timeserieslinechart"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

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

// One colour per Project, shared by its bar, chart line, heatmap row, Sources group
// and timeline name; everything else is grey.
// Three slots because the dashboard compares at most three Projects.
var slots = []lipgloss.Color{"39", "208", "170"}

var (
	bold   = lipgloss.NewStyle().Bold(true)
	muted  = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	edge   = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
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

	snap  *collect.Snapshot
	names []string // display names, in Project order
	at    time.Time

	width, height int
	metric        int
	point         time.Duration // the shared time point, as Elapsed time
	follow        bool          // point tracks the newest stop as data arrives
	hidden        map[string]bool

	now func() time.Time // wall clock for the Burn rate
}

func New(collect func() collect.Snapshot) Model {
	return Model{collect: collect, follow: true, hidden: map[string]bool{}, now: time.Now}
}

func (m Model) Init() tea.Cmd { return m.fetch() }

func (m Model) fetch() tea.Cmd {
	c := m.collect
	return func() tea.Msg { return snapshotMsg{snap: c(), at: time.Now()} }
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) { return m.update(msg) }

func (m Model) update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.point = m.clamp(m.point)
	case snapshotMsg:
		m.snap, m.at = &msg.snap, msg.at
		m.names = displayNames(msg.snap.Order)
		if m.follow {
			m.point = m.newest()
		}
		m.point = m.clamp(m.point)
		return m, tea.Tick(refreshEvery, func(time.Time) tea.Msg { return tickMsg{} })
	case tickMsg:
		return m, m.fetch()
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m Model) key(k tea.KeyMsg) (Model, tea.Cmd) {
	switch s := k.String(); s {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "m":
		m.metric = (m.metric + 1) % len(metrics)
	case "left", "h":
		m = m.moveTo(before(m.callStops(), m.point))
	case "right", "l":
		m = m.moveTo(after(m.callStops(), m.point))
	case "up", "k":
		m = m.moveTo(after(m.eventStops(), m.point))
	case "down", "j":
		m = m.moveTo(before(m.eventStops(), m.point))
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
	l := m.layout()
	cw, pw := m.chartWidth(), m.progressWidth()
	return lipgloss.JoinVertical(lipgloss.Left,
		m.header(),
		m.gapPanel(),
		lipgloss.JoinHorizontal(lipgloss.Top, m.chartPanel(cw, l.middle), m.progressPanel(pw, l.middle),
			m.sourcesPanel(m.width-cw-pw, l.middle)),
		m.timelinePanel(m.width, l.bottom),
	)
}

func (m Model) header() string {
	return ansi.Truncate(bold.Render("Session dashboard")+muted.Render(fmt.Sprintf(
		"   更新於 %s · 每 5 秒更新 · m 切換指標 · ←/→ 呼叫 · ↑/↓ 事件 · q 離開 · base %s",
		m.at.Local().Format("15:04:05"), m.snap.Base)), m.width, "…")
}

func (m Model) color(i int) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(slots[i%len(slots)])
}

const chartTitle = "2 走勢 · "

func (m Model) chartPanel(w, h int) string {
	title := chartTitle + metrics[m.metric].label
	if m.single() {
		title = "2 Context"
	}
	foot := ""
	if m.disclaimerOnChart() {
		foot = disclaimer
	}
	if len(m.callStops()) == 0 {
		return panel(w, h, title, "", foot, []string{muted.Render("還沒有 token 用量")})
	}
	if m.single() {
		return panel(w, h, title, m.contextReadout(), foot, strings.Split(m.contextChart(w-4, h-2), "\n"))
	}
	budget := w - 4 - (ansi.StringWidth(title) + 2) - 2 // what the title leaves on the top border
	return panel(w, h, title, m.readout(budget), foot, strings.Split(m.chart(w-4, h-2), "\n"))
}

// contextSize is the tokens sent to the model in one call.
func contextSize(u collect.Usage) float64 { return float64(u.Input + u.CacheRead + u.CacheWrite) }

// mainCalls are the one Project's main-agent calls in Elapsed time order, every
// main Session on one line. Subagents have contexts of their own and are left out.
func (m Model) mainCalls() []call {
	var out []call
	for _, c := range m.calls(0) {
		if c.source == collect.MainSource {
			out = append(out, c)
		}
	}
	return out
}

// contextReadout is the time point and the Context size of the latest main call at
// or before it, or a dash before the first.
func (m Model) contextReadout() string {
	v := "—"
	for _, c := range m.mainCalls() {
		if c.at > m.point {
			break
		}
		v = human(contextSize(c.usage))
	}
	return muted.Render(elapsed(m.point)) + "  " + m.color(0).Render(v)
}

// contextChart plots the Context size of each main call over Elapsed time from zero
// to the largest, so growth, resets and jumps show; the Metric does not apply.
func (m Model) contextChart(w, h int) string {
	lo, hi := m.span()
	top := 1.0
	calls := m.mainCalls()
	for _, c := range calls {
		top = math.Max(top, contextSize(c.usage))
	}
	c := newChart(w, h, lo, hi, 0, top)
	const name = "context"
	for _, x := range calls {
		c.PushDataSet(name, tslc.TimePoint{Time: epoch.Add(x.at), Value: contextSize(x.usage)})
	}
	c.SetDataSetStyle(name, m.color(0))
	return m.drawChart(c)
}

// disclaimer keeps the Weighted total from being read as a bill.
const disclaimer = "加權 = 輸入×1 + 寫入快取×1.25 + 讀取快取×0.1 + 輸出×5 · 依 Opus 價格比例估算，不是帳單"

// disclaimerOnChart is whether the disclaimer fits the chart's bottom border;
// otherwise it goes on the Gap panel's.
func (m Model) disclaimerOnChart() bool {
	return ansi.StringWidth(disclaimer)+2 <= m.chartWidth()-4
}

// epoch places Elapsed time on the chart's time axis.
var epoch = time.Unix(0, 0)

// chart plots each non-Baseline Project's cumulative total minus the Baseline's,
// read at the same Elapsed time. With two or more Projects and a call to plot,
// there is always a Baseline.
func (m Model) chart(w, h int) string {
	metric := metrics[m.metric].key
	lo, hi := m.span()
	base := m.baseline()
	series := map[string][]tslc.TimePoint{}
	bottom, top := 0.0, 0.0
	for i, name := range m.snap.Order {
		calls := m.calls(i)
		if calls == nil || i == base {
			continue
		}
		at := []time.Duration{lo}
		for _, c := range calls {
			at = append(at, c.at)
		}
		for _, c := range m.calls(base) {
			at = append(at, c.at)
		}
		at = append(at, hi)
		sort.Slice(at, func(a, b int) bool { return at[a] < at[b] })
		var pts []tslc.TimePoint
		for _, e := range at {
			v := upTo(calls, metric, e) - upTo(m.calls(base), metric, e)
			bottom, top = math.Min(bottom, v), math.Max(top, v)
			pts = append(pts, tslc.TimePoint{Time: epoch.Add(e), Value: v})
		}
		series[name] = pts
	}
	if top <= bottom {
		top = bottom + 1
	}
	c := newChart(w, h, lo, hi, bottom, top)
	// Data sets draw in name order, so the zero line sorts first and the Projects draw over it.
	// It is the Baseline's own line, so it takes the Baseline's colour.
	const zero = "\x00zero"
	c.PushDataSet(zero, tslc.TimePoint{Time: epoch.Add(lo), Value: 0})
	c.PushDataSet(zero, tslc.TimePoint{Time: epoch.Add(hi), Value: 0})
	c.SetDataSetStyle(zero, m.color(base))
	for i, name := range m.snap.Order {
		for _, p := range series[name] {
			c.PushDataSet(name, p)
		}
		c.SetDataSetStyle(name, m.color(i))
	}
	return m.drawChart(c)
}

// newChart is a chart over Elapsed time lo to hi and values bottom to top.
func newChart(w, h int, lo, hi time.Duration, bottom, top float64) tslc.Model {
	return tslc.New(w, h,
		tslc.WithTimeRange(epoch.Add(lo), epoch.Add(hi)),
		tslc.WithYRange(bottom, top),
		tslc.WithXLabelFormatter(func(_ int, v float64) string { return elapsed(time.Duration(v) * time.Second) }),
		tslc.WithYLabelFormatter(func(_ int, v float64) string { return human(v) }),
	)
}

// drawChart draws c's data sets with the cursor at the time point.
func (m Model) drawChart(c tslc.Model) string {
	c.DrawBrailleAll()
	c.SetColumnBackgroundStyle(epoch.Add(m.point), cursor)
	return c.View()
}

// readout is the time point and, at it, each non-Baseline Project's difference
// from the Baseline, cut to width.
func (m Model) readout(width int) string {
	metric := metrics[m.metric].key
	base := m.baseline()
	var names, values []string
	var colors []int
	for i := range m.snap.Order {
		calls := m.calls(i)
		if calls == nil {
			continue
		}
		if i == base {
			values = append(values, "基準")
		} else {
			values = append(values, signed(upTo(calls, metric, m.point)-upTo(m.calls(base), metric, m.point)))
		}
		names = append(names, m.name(i))
		colors = append(colors, i)
	}
	at := elapsed(m.point)
	rest := width - ansi.StringWidth(at)
	for _, v := range values {
		rest -= 2 + ansi.StringWidth(v) + 1 // the spaces before each part and before its value
	}
	parts := []string{muted.Render(at)}
	for j, name := range fit(names, rest) {
		parts = append(parts, m.color(colors[j]).Render(name+" "+values[j]))
	}
	return strings.Join(parts, "  ")
}

// fit shortens names to share width between them, letting short names keep their
// length so the long ones get what is left.
func fit(names []string, width int) []string {
	order := make([]int, len(names))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return ansi.StringWidth(names[order[a]]) < ansi.StringWidth(names[order[b]]) })
	out := make([]string, len(names))
	for k, i := range order {
		share := max(1, width/(len(names)-k))
		out[i] = ansi.Truncate(names[i], min(16, share), "…")
		width -= ansi.StringWidth(out[i])
	}
	return out
}

// layout is the height of each panel row; every panel fills the width it is given.
type layout struct{ gap, middle, bottom int }

func (m Model) layout() layout {
	gap := len(m.snap.Order) + 2
	rest := m.height - 1 - gap // the header line
	// The timeline keeps its borders and a row, so the screen never grows past the terminal.
	middle := min(max(rest/2, m.progressHeight()), rest-3)
	return layout{gap: gap, middle: middle, bottom: rest - middle}
}

// chartWidth and progressWidth are the chart's and Progress panel's shares of
// the middle row; Sources take the rest.
func (m Model) chartWidth() int    { return m.width * 40 / 100 }
func (m Model) progressWidth() int { return m.width * 30 / 100 }

func (m Model) sourcesPanel(w, h int) string {
	metric := metrics[m.metric].key
	inner := w - 4
	const numW = 7
	nameW := min(14, inner*2/5)
	barW := max(1, inner-nameW-numW-2)
	var body []string
	for i, name := range m.snap.Order {
		p := m.snap.Projects[name]
		sum := total(p, metric)
		body = append(body, m.color(i).Bold(true).Render(short(m.name(i)))+muted.Render(" "+human(sum)))
		for _, r := range sourceRows(p.Sources, metric) {
			body = append(body, muted.Render(pad(r.label, nameW, false))+" "+
				m.color(i).Render(pad(blocks(r.value, sum, barW), barW, false))+" "+pad(share(r.value, sum), numW, true))
		}
	}
	return panel(w, h, "4 來源 · "+metrics[m.metric].label, "", "", body)
}

// milestone is one Milestone and the Elapsed time each Project reached it.
type milestone struct {
	name  string
	at    []time.Duration
	seen  []bool // whether the Project at the same index reached it
	first time.Duration
}

// milestones matches tags by the part of their name after the last "/", keeping
// each Project's earliest, newest first by the earliest time any Project reached
// them. A Project without calls has no Elapsed time and reaches none.
func (m Model) milestones() []milestone {
	n := len(m.snap.Order)
	index := map[string]int{}
	var out []milestone
	for i, name := range m.snap.Order {
		p := m.snap.Projects[name]
		o, ok := origin(p)
		if !ok {
			continue
		}
		for _, tag := range p.Tags {
			t, err := time.Parse(time.RFC3339Nano, tag.TS)
			if err != nil {
				continue
			}
			key := tag.Name[strings.LastIndex(tag.Name, "/")+1:]
			k, ok := index[key]
			if !ok {
				k = len(out)
				index[key] = k
				out = append(out, milestone{name: key, at: make([]time.Duration, n), seen: make([]bool, n)})
			}
			if e := t.Sub(o); !out[k].seen[i] || e < out[k].at[i] {
				out[k].at[i], out[k].seen[i] = e, true
			}
		}
	}
	for k := range out {
		first := true
		for i, ok := range out[k].seen {
			if ok && (first || out[k].at[i] < out[k].first) {
				out[k].first, first = out[k].at[i], false
			}
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].first != out[b].first {
			return out[a].first > out[b].first
		}
		return out[a].name < out[b].name
	})
	return out
}

// heatRow is one row of the Progress heatmap: usage per cell, and the cells where a Milestone was reached.
type heatRow struct {
	label  string
	style  lipgloss.Style
	values []float64
	marks  []bool
	empty  bool // no calls, so no Elapsed time to place anything on
}

// maxSourceLabelW is the widest Source label the heatmap keeps, enough for
// "ticket 12"; any wider and the cells get too few to read.
const maxSourceLabelW = 9

// sourceLabel is a Source's heatmap label: every row but main is a subagent, so
// the "sub: " prefix is dropped to leave room for what tells them apart.
func sourceLabel(r sourceRow) string {
	if len(r.sources) > 1 {
		return "其他"
	}
	return strings.TrimPrefix(r.label, "sub: ")
}

const milestoneLabel = "里程碑"

// progressPanel is a heatmap of usage over Elapsed time with Milestones marked,
// above the Leg table. Projects are compared on a grid, a block of four rows
// each; one Project alone gets a Milestone row above a row per Source, a cell
// per column.
func (m Model) progressPanel(w, h int) string {
	ms := m.milestones()
	body, step := m.heatmap(w-4, ms)
	table := m.legTable(ms)
	body = append(body, table[:min(len(table), max(0, h-2-len(body)))]...)
	return panel(w, h, "3 進度 · "+metrics[m.metric].label, "", muted.Render("每格 "+cellLabel(step)), body)
}

// heatmap is the Progress panel's heatmap and its axis at inner width, and its cell length.
func (m Model) heatmap(inner int, ms []milestone) ([]string, time.Duration) {
	if m.single() && m.calls(0) != nil {
		return m.sourceHeatmap(inner, ms)
	}
	return m.projectGrid(inner, ms)
}

// progressHeight is what the Progress panel needs: its borders, the heatmap and
// its axis, and two rows of the table under it.
func (m Model) progressHeight() int {
	body, _ := m.heatmap(m.progressWidth()-4, m.milestones())
	return 2 + len(body) + 2
}

// pointRow heads the Leg table: the Leg each Project has under way at the time point.
const pointRow = "→ 時間點"

// legs is every Project's Leg usage in the current Metric.
type legs struct {
	called   []bool      // by Project: whether it has calls, and so any Legs
	shared   []bool      // by Milestone: whether it ends a Leg
	usage    [][]float64 // by Milestone, then Project: the Leg it ended
	underway []float64   // by Project: since its last shared Milestone at or before the time point
	top      float64     // the largest of them, the top of the shading scale
}

// legsOf cuts each Project's calls at the shared Milestones in ms: those every
// Project with calls reached, judged over all the data so rows don't come and go
// while the time point moves.
func (m Model) legsOf(ms []milestone) legs {
	metric := metrics[m.metric].key
	n := len(m.snap.Order)
	calls := make([][]call, n)
	l := legs{called: make([]bool, n), shared: make([]bool, len(ms)), usage: make([][]float64, len(ms)), underway: make([]float64, n)}
	for i := range n {
		calls[i] = m.calls(i)
		l.called[i] = calls[i] != nil
	}
	var ends []int
	for k, x := range ms {
		l.usage[k] = make([]float64, n)
		l.shared[k] = true
		for i := range n {
			if l.called[i] && !x.seen[i] {
				l.shared[k] = false
			}
		}
		if l.shared[k] {
			ends = append(ends, k)
		}
	}
	for i := range n {
		if !l.called[i] {
			continue
		}
		// Cut in this Project's own order of reaching them, so no Leg is negative.
		// A Milestone before the first call cuts nothing: no call is at or before it.
		order := slices.Clone(ends)
		sort.SliceStable(order, func(a, b int) bool { return ms[order[a]].at[i] < ms[order[b]].at[i] })
		spent, since := 0.0, 0.0
		for _, k := range order {
			reached := upTo(calls[i], metric, ms[k].at[i])
			l.usage[k][i], spent = reached-spent, reached
			if ms[k].at[i] <= m.point {
				since = reached
			}
			l.top = math.Max(l.top, l.usage[k][i])
		}
		l.underway[i] = upTo(calls[i], metric, m.point) - since
		l.top = math.Max(l.top, l.underway[i])
	}
	return l
}

// legTable is the pointRow, then a row per Milestone newest first: each Project's
// Elapsed time at it and, for a shared Milestone, the usage of the Leg it ended,
// shaded on one scale. A Project dims where it reached the Milestone after the
// time point; a Leg's usage is always the whole Leg, so rows keep their values
// while the time point moves.
func (m Model) legTable(ms []milestone) []string {
	l := m.legsOf(ms)
	usage := func(v float64) string { return shade(v, l.top) + human(v) }

	line := pointRow
	for i, called := range l.called {
		if called {
			line += " " + m.color(i).Render(usage(l.underway[i]))
		} else {
			line += " —"
		}
	}
	out := []string{line}
	for k, x := range ms {
		line := x.name
		for i, seen := range x.seen {
			if !seen {
				line += " —"
				continue
			}
			entry := elapsed(x.at[i])
			if l.shared[k] {
				entry += " " + usage(l.usage[k][i])
			}
			style := m.color(i)
			if x.at[i] > m.point {
				style = muted
			}
			line += " " + style.Render(entry)
		}
		out = append(out, line)
	}
	return out
}

// heatSpan is the Elapsed time the heatmap covers from 0: every call and event,
// shown or not, so hiding a kind never rescales the grid.
func (m Model) heatSpan() time.Duration {
	span := time.Duration(0)
	for _, e := range append(m.callStops(), m.eventTimes(false)...) {
		span = max(span, e)
	}
	return span
}

// fitCells fits the heatmap's span into at most capacity cells: the cell length,
// how many cells it takes, and the cell an Elapsed time falls in.
func (m Model) fitCells(capacity int) (time.Duration, int, func(time.Duration) (int, bool)) {
	span := m.heatSpan()
	step := cellLength(span, max(1, capacity))
	n := int(span/step) + 1
	return step, n, func(e time.Duration) (int, bool) {
		if e < 0 || int(e/step) >= n {
			return 0, false
		}
		return int(e / step), true
	}
}

// cellPainter draws cell k of a row, shaded on the scale every one of rows shares:
// a ◆ where a Milestone was reached, highlighted when it holds the time point and
// dimmed when it starts after it.
func (m Model) cellPainter(rows []heatRow, step time.Duration) func(heatRow, int) string {
	top := 0.0
	for _, r := range rows {
		for _, v := range r.values {
			top = math.Max(top, v)
		}
	}
	// Before Elapsed time 0 every cell is after the time point.
	at := -1
	if m.point >= 0 {
		at = int(m.point / step)
	}
	return func(r heatRow, k int) string {
		c := shade(r.values[k], top)
		if r.marks[k] {
			c = "◆"
		}
		style := r.style
		if k > at {
			style = muted
		}
		if k == at {
			style = style.Background(cursor.GetBackground())
		}
		return style.Render(c)
	}
}

// axisLine is the Elapsed time from under the first of w columns to under the last.
func axisLine(indent, w int, first, last string) string {
	axis := first
	if gap := w - ansi.StringWidth(first) - ansi.StringWidth(last); gap >= 1 {
		axis += strings.Repeat(" ", gap) + last
	}
	return strings.Repeat(" ", indent) + muted.Render(axis)
}

// gridRows is the cells in each column of the comparison grid.
const gridRows = 4

// projectGrid is a contribution graph per Project: each column a stretch of four
// cells read top to bottom, columns left to right, one block of four rows per Project.
func (m Model) projectGrid(inner int, ms []milestone) ([]string, time.Duration) {
	labelW := 1
	for i := range m.snap.Order {
		labelW = max(labelW, min(6, ansi.StringWidth(m.name(i))))
	}
	step, n, cell := m.fitCells(gridRows * (inner - labelW - 1))
	cols := (n + gridRows - 1) / gridRows
	rows := m.projectHeatRows(metrics[m.metric].key, n, cell, ms)
	paint := m.cellPainter(rows, step)

	var body []string
	for _, r := range rows {
		label := r.style.Bold(true).Render(pad(r.label, labelW, false)) + " "
		if r.empty {
			body = append(body, label+muted.Render("還沒有資料"))
			continue
		}
		for y := range gridRows {
			var b strings.Builder
			for x := range cols {
				if k := x*gridRows + y; k < n {
					b.WriteString(paint(r, k))
				}
			}
			if y > 0 {
				label = strings.Repeat(" ", labelW+1)
			}
			body = append(body, label+b.String())
		}
	}
	body = append(body, axisLine(labelW+1, cols, elapsed(0), elapsed(time.Duration((cols-1)*gridRows)*step)))
	return body, step
}

// sourceHeatmap is the one Project's Milestone row above a row per Source, a cell per column.
func (m Model) sourceHeatmap(inner int, ms []milestone) ([]string, time.Duration) {
	metric := metrics[m.metric].key
	labelW := ansi.StringWidth(milestoneLabel)
	for _, r := range sourceRows(m.snap.Projects[m.snap.Order[0]].Sources, metric) {
		labelW = max(labelW, min(maxSourceLabelW, ansi.StringWidth(sourceLabel(r))))
	}
	step, n, cell := m.fitCells(inner - labelW - 1)
	rows := m.sourceHeatRows(metric, n, cell, ms)
	paint := m.cellPainter(rows, step)

	var body []string
	for _, r := range rows {
		var b strings.Builder
		for k := range n {
			b.WriteString(paint(r, k))
		}
		body = append(body, r.style.Bold(true).Render(pad(r.label, labelW, false))+" "+b.String())
	}
	body = append(body, axisLine(labelW+1, n, elapsed(0), elapsed(m.heatSpan())))
	return body, step
}

// projectHeatRows is a row per Project with its usage and its Milestones in the same cells.
func (m Model) projectHeatRows(metric string, n int, cell func(time.Duration) (int, bool), ms []milestone) []heatRow {
	var rows []heatRow
	for i := range m.snap.Order {
		r := heatRow{label: m.name(i), style: m.color(i), values: make([]float64, n), marks: make([]bool, n), empty: m.calls(i) == nil}
		for _, c := range m.calls(i) {
			if k, ok := cell(c.at); ok {
				r.values[k] += value(c.usage, metric)
			}
		}
		for _, x := range ms {
			if k, ok := cell(x.at[i]); ok && x.seen[i] {
				r.marks[k] = true
			}
		}
		rows = append(rows, r)
	}
	return rows
}

// sourceHeatRows is the one Project's Milestones on a row of their own, then a row
// per Source chosen and ordered as in the Sources panel.
func (m Model) sourceHeatRows(metric string, n int, cell func(time.Duration) (int, bool), ms []milestone) []heatRow {
	style := m.color(0)
	marks := make([]bool, n)
	for _, x := range ms {
		if k, ok := cell(x.at[0]); ok && x.seen[0] {
			marks[k] = true
		}
	}
	rows := []heatRow{{label: milestoneLabel, style: style, values: make([]float64, n), marks: marks}}
	row := map[string]int{}
	for _, s := range sourceRows(m.snap.Projects[m.snap.Order[0]].Sources, metric) {
		for _, name := range s.sources {
			row[name] = len(rows)
		}
		rows = append(rows, heatRow{label: sourceLabel(s), style: style, values: make([]float64, n), marks: make([]bool, n)})
	}
	for _, c := range m.calls(0) {
		r, listed := row[c.source]
		if k, ok := cell(c.at); ok && listed {
			rows[r].values[k] += value(c.usage, metric)
		}
	}
	return rows
}

// cellSteps are the heatmap's cell lengths, smallest first; past the last it takes whole hours.
var cellSteps = []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute,
	15 * time.Minute, 30 * time.Minute, time.Hour}

// cellLength is the smallest cell length that fits Elapsed time 0 to span into n cells.
func cellLength(span time.Duration, n int) time.Duration {
	fits := func(step time.Duration) bool { return int(span/step)+1 <= n }
	for _, step := range cellSteps {
		if fits(step) {
			return step
		}
	}
	step := 2 * time.Hour
	for !fits(step) {
		step += time.Hour
	}
	return step
}

func cellLabel(step time.Duration) string {
	if step < time.Hour {
		return fmt.Sprintf("%d 分", int(step/time.Minute))
	}
	return fmt.Sprintf("%d 小時", int(step/time.Hour))
}

// shade is one of four shades for v against the largest cell top, or blank for zero.
func shade(v, top float64) string {
	if v <= 0 || top <= 0 {
		return " "
	}
	shades := []string{"░", "▒", "▓", "█"}
	return shades[min(len(shades)-1, max(0, int(math.Ceil(v/top*float64(len(shades))))-1))]
}

// listedSubagents is how many subagents the Sources panel lists per Project
// before folding the rest, so three heavily delegating Projects still fit.
const listedSubagents = 4

type sourceRow struct {
	label   string
	value   float64
	sources []string // the Sources it covers: one, or several when folded
}

// sourceRows is main first, then subagents largest first in metric, with more
// than one left over after listedSubagents folded into one row.
func sourceRows(sources []collect.SourceTotal, metric string) []sourceRow {
	var main, subs []sourceRow
	for _, s := range sources {
		r := sourceRow{s.Source, value(s.Usage, metric), []string{s.Source}}
		if s.Source == collect.MainSource {
			main = append(main, r)
		} else {
			subs = append(subs, r)
		}
	}
	sort.SliceStable(subs, func(a, b int) bool { return subs[a].value > subs[b].value })
	if len(subs) > listedSubagents+1 {
		rest := sourceRow{label: fmt.Sprintf("其他 %d 個", len(subs)-listedSubagents)}
		for _, r := range subs[listedSubagents:] {
			rest.value += r.value
			rest.sources = append(rest.sources, r.sources...)
		}
		subs = append(subs[:listedSubagents], rest)
	}
	return append(main, subs...)
}

// share is v as a percentage of sum, 0.0% when sum is zero.
func share(v, sum float64) string {
	if sum <= 0 {
		return "0.0%"
	}
	return fmt.Sprintf("%.1f%%", v/sum*100)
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
	return strings.Join(chips, " ")
}

// timelinePanel is one column per Project, each listing its shown events at or
// before the time point, newest first, so every column's top row is the same moment.
func (m Model) timelinePanel(w, h int) string {
	const sep = " │ "
	n := len(m.snap.Order)
	colW := max(1, (w-4-ansi.StringWidth(sep)*(n-1))/n)
	cols := make([][]string, n)
	for i := range m.snap.Order {
		cols[i] = append([]string{m.color(i).Bold(true).Render(m.name(i))}, m.column(i, colW)...)
	}
	var body []string
	for r := range max(0, h-2) {
		var cells []string
		for _, col := range cols {
			cell := ""
			if r < len(col) {
				cell = ansi.Truncate(col[r], colW, "…")
			}
			cells = append(cells, cell+strings.Repeat(" ", max(0, colW-ansi.StringWidth(cell))))
		}
		body = append(body, strings.Join(cells, edge.Render(sep)))
	}
	return panel(w, h, "5 時間線", muted.Render(m.chips()), muted.Render("←/→ 呼叫 · ↑/↓ 事件 · 1–8 篩選"), body)
}

// column is the i-th Project's timeline lines at width w.
func (m Model) column(i, w int) []string {
	if m.calls(i) == nil {
		return []string{muted.Render("還沒有 transcript 資料")}
	}
	var lines []string
	for _, p := range m.events(i, true) {
		if p.at > m.point {
			continue
		}
		label := p.e.Kind
		for _, k := range kinds {
			if k.key == p.e.Kind {
				label = k.label
			}
		}
		lines = append(lines, muted.Render(elapsed(p.at)+" "+label+" · "+p.e.Actor))
		for _, l := range entryLines(p.e.Text, max(1, w-2)) {
			lines = append(lines, "  "+l)
		}
	}
	return lines
}

// tableSeparator is a Markdown table's `| --- | :---: |` row.
var tableSeparator = regexp.MustCompile(`^[|:\- ]*-[|:\- ]*$`)

// maxEntryLines keeps one long event from pushing the others out of its column.
const maxEntryLines = 6

// entryLines wraps each line of an event's text to width w on its own, leaving
// out table separator rows. A multi-line event keeps at most maxEntryLines, the
// last ending in "…" when cut; a single-line event wraps in full.
func entryLines(text string, w int) []string {
	wrap := lipgloss.NewStyle().Width(w)
	lines := strings.Split(text, "\n")
	var out []string
	for _, line := range lines {
		if tableSeparator.MatchString(line) {
			continue
		}
		out = append(out, strings.Split(wrap.Render(line), "\n")...)
	}
	if len(lines) > 1 && len(out) > maxEntryLines {
		out = out[:maxEntryLines]
		last := strings.TrimRight(out[maxEntryLines-1], " ")
		out[maxEntryLines-1] = ansi.Truncate(last, w-1, "") + "…"
	}
	return out
}

// call is one API call placed on its Project's Elapsed time.
type call struct {
	at     time.Duration
	usage  collect.Usage
	source string
}

// origin is a Project's first API call, the zero of its Elapsed time.
func origin(p collect.ProjectData) (time.Time, bool) {
	var first time.Time
	ok := false
	for _, r := range p.Rows {
		t, err := time.Parse(time.RFC3339Nano, r.TS)
		if err == nil && (!ok || t.Before(first)) {
			first, ok = t, true
		}
	}
	return first, ok
}

// calls is the i-th Project's API calls in Elapsed time order, or nil without any.
func (m Model) calls(i int) []call {
	p := m.snap.Projects[m.snap.Order[i]]
	o, ok := origin(p)
	if !ok {
		return nil
	}
	var out []call
	for _, r := range p.Rows {
		if t, err := time.Parse(time.RFC3339Nano, r.TS); err == nil {
			out = append(out, call{t.Sub(o), r.Usage, r.Source})
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].at < out[b].at })
	return out
}

// upTo is the cumulative total in metric of the calls at or before e.
func upTo(calls []call, metric string, e time.Duration) float64 {
	v := 0.0
	for _, c := range calls {
		if c.at > e {
			break
		}
		v += value(c.usage, metric)
	}
	return v
}

// placed is one timeline event on its Project's Elapsed time.
type placed struct {
	at time.Duration
	e  collect.Event
}

// events is the i-th Project's events on its Elapsed time, newest first, with
// hidden kinds left out when shownOnly. A Project without calls has none placed.
func (m Model) events(i int, shownOnly bool) []placed {
	p := m.snap.Projects[m.snap.Order[i]]
	o, ok := origin(p)
	if !ok {
		return nil
	}
	var out []placed
	for _, e := range p.Events {
		t, err := time.Parse(time.RFC3339Nano, e.TS)
		if err != nil || (shownOnly && m.hidden[e.Kind]) {
			continue
		}
		out = append(out, placed{t.Sub(o), e})
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].at > out[b].at })
	return out
}

// callStops are the time point's stops for ←/→: every distinct Elapsed time of any call.
func (m Model) callStops() []time.Duration {
	var at []time.Duration
	for i := range m.snap.Order {
		for _, c := range m.calls(i) {
			at = append(at, c.at)
		}
	}
	return distinct(at)
}

// eventStops are the time point's stops for ↑/↓: every distinct Elapsed time of any shown event.
func (m Model) eventStops() []time.Duration { return m.eventTimes(true) }

func (m Model) eventTimes(shownOnly bool) []time.Duration {
	var at []time.Duration
	for i := range m.snap.Order {
		for _, e := range m.events(i, shownOnly) {
			at = append(at, e.at)
		}
	}
	return distinct(at)
}

func distinct(at []time.Duration) []time.Duration {
	sort.Slice(at, func(a, b int) bool { return at[a] < at[b] })
	out := at[:0]
	for i, e := range at {
		if i == 0 || e != at[i-1] {
			out = append(out, e)
		}
	}
	return out
}

// newest is the latest stop of either kind, where a following time point sits.
func (m Model) newest() time.Duration {
	if m.snap == nil {
		return 0
	}
	all := append(m.callStops(), m.eventStops()...)
	if len(all) == 0 {
		return 0
	}
	return slices.Max(all)
}

// clamp keeps the time point within the range of stops.
func (m Model) clamp(e time.Duration) time.Duration {
	if m.snap == nil {
		return e
	}
	all := append(m.callStops(), m.eventStops()...)
	if len(all) == 0 {
		return 0
	}
	return min(max(e, slices.Min(all)), slices.Max(all))
}

// span is the chart's Elapsed time range: every call and event, shown or not,
// so hiding kinds never rescales the chart.
func (m Model) span() (lo, hi time.Duration) {
	all := append(m.callStops(), m.eventTimes(false)...)
	all = append(all, m.point)
	lo, hi = slices.Min(all), slices.Max(all)
	if hi-lo < time.Second {
		hi = lo + time.Second
	}
	return lo, hi
}

// moveTo puts the time point at e when there is a stop to move to. Reaching the
// newest stop resumes following.
func (m Model) moveTo(e time.Duration, ok bool) Model {
	if ok {
		m.point = e
		m.follow = e == m.newest()
	}
	return m
}

// before is the latest stop earlier than e.
func before(stops []time.Duration, e time.Duration) (time.Duration, bool) {
	for i := len(stops) - 1; i >= 0; i-- {
		if stops[i] < e {
			return stops[i], true
		}
	}
	return 0, false
}

// after is the earliest stop later than e.
func after(stops []time.Duration, e time.Duration) (time.Duration, bool) {
	for _, s := range stops {
		if s > e {
			return s, true
		}
	}
	return 0, false
}

// baseline is the index of the Project with the lowest total in the current
// Metric among those with a call (the earliest on a tie), or -1 without one or
// with fewer than two Projects.
func (m Model) baseline() int {
	totals, called := m.totals()
	return baselineOf(totals, called)
}

func (m Model) totals() (totals []float64, called []bool) {
	metric := metrics[m.metric].key
	for i, name := range m.snap.Order {
		totals = append(totals, total(m.snap.Projects[name], metric))
		called = append(called, m.calls(i) != nil)
	}
	return totals, called
}

func baselineOf(totals []float64, called []bool) int {
	if len(totals) < 2 {
		return -1
	}
	base := -1
	for i, t := range totals {
		if called[i] && (base < 0 || t < totals[base]) {
			base = i
		}
	}
	return base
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
	if n < 0 {
		return "-" + human(-n)
	}
	switch {
	case n >= 1e6:
		return fmt.Sprintf("%.2fM", n/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1fk", n/1e3)
	}
	return fmt.Sprint(math.Round(n))
}

// signed is a difference with its sign, so a Baseline ahead reads as negative.
func signed(n float64) string {
	if n < 0 {
		return human(n)
	}
	return "+" + human(n)
}

// elapsed formats Elapsed time as +m:ss, or +h:mm:ss from an hour on.
func elapsed(d time.Duration) string {
	sign := "+"
	if d < 0 {
		sign, d = "-", -d
	}
	s := int(d / time.Second)
	if s >= 3600 {
		return fmt.Sprintf("%s%d:%02d:%02d", sign, s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%s%d:%02d", sign, s/60, s%60)
}

// displayNames are the Project names in order with the prefix every one of them
// shares dropped, cut back to just after its last "-", "_" or ".". Names stay
// whole when there is one Project, no such prefix, or dropping it would empty a name.
func displayNames(names []string) []string {
	out := append([]string(nil), names...)
	if len(names) < 2 {
		return out
	}
	prefix := []rune(names[0])
	for _, n := range names[1:] {
		r := []rune(n)
		k := 0
		for k < len(prefix) && k < len(r) && prefix[k] == r[k] {
			k++
		}
		prefix = prefix[:k]
	}
	cut := strings.LastIndexAny(string(prefix), "-_.")
	if cut < 0 {
		return out
	}
	drop := cut + 1
	for _, n := range names {
		if len(n) == drop {
			return out
		}
	}
	for i, n := range names {
		out[i] = n[drop:]
	}
	return out
}

// name is the i-th Project's display name.
func (m Model) name(i int) string { return m.names[i] }

// short cuts a Project name where it shares a line with other text.
func short(name string) string { return ansi.Truncate(name, 16, "…") }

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

// panel draws a rounded grey box exactly w×h with title and right written into
// its top border and bottom into its bottom border. Body lines are cut to fit,
// so nothing a panel holds can widen or lengthen the screen.
func panel(w, h int, title, right, bottom string, body []string) string {
	inner := w - 4
	border := func(l, r, left, right string) string {
		avail := w - 4 // corners and the dash after each corner
		if left != "" {
			left = " " + ansi.Truncate(left, avail-2, "…") + " "
		}
		if right != "" {
			right = " " + ansi.Truncate(right, max(0, avail-ansi.StringWidth(left)-2), "…") + " "
			if ansi.StringWidth(right) <= 2 {
				right = ""
			}
		}
		fill := max(0, avail-ansi.StringWidth(left)-ansi.StringWidth(right))
		return edge.Render(l+"─") + left + edge.Render(strings.Repeat("─", fill)) + right + edge.Render("─"+r)
	}
	lines := []string{border("╭", "╮", title, right)}
	for i := range max(0, h-2) {
		line := ""
		if i < len(body) {
			line = ansi.Truncate(body[i], inner, "…")
		}
		lines = append(lines, edge.Render("│")+" "+line+strings.Repeat(" ", max(0, inner-ansi.StringWidth(line)))+" "+edge.Render("│"))
	}
	lines = append(lines, border("╰", "╯", bottom, ""))
	return strings.Join(lines, "\n")
}

// total is a Project's whole usage in the given Metric.
func total(p collect.ProjectData, metric string) float64 {
	t := 0.0
	for _, r := range p.Rows {
		t += value(r.Usage, metric)
	}
	return t
}

// gapLabels is each Project's Gap against the Baseline. A Project without calls,
// or every Project when there is no Baseline, gets none.
func gapLabels(totals []float64, called []bool) []string {
	out := make([]string, len(totals))
	base := baselineOf(totals, called)
	if base < 0 {
		return out
	}
	for i, t := range totals {
		switch {
		case !called[i]:
		case i == base:
			out[i] = "基準"
		case totals[base] == 0:
			out[i] = "+" + human(t-totals[base])
		default:
			out[i] = fmt.Sprintf("×%.1f +%s", t/totals[base], human(t-totals[base]))
		}
	}
	return out
}

// single is whether exactly one Project is given, which swaps comparison for a
// view of that Project alone in the Gap, chart and Progress panels.
func (m Model) single() bool { return len(m.snap.Order) == 1 }

func (m Model) gapPanel() string {
	if m.single() {
		return m.singleGapPanel()
	}
	totals, called := m.totals()
	largest := slices.Max(append([]float64{0}, totals...))
	gaps := gapLabels(totals, called)

	const nameW, numW, gapW, burnW = 16, 8, 14, 10
	barW := max(10, m.width-4-nameW-numW-gapW-burnW-4)
	now := m.now()
	var body []string
	for i, name := range m.snap.Order {
		p := m.snap.Projects[name]
		var bar string
		if len(p.Rows) == 0 {
			bar = muted.Render(pad("還沒有 transcript 資料", barW, false))
		} else {
			bar = m.color(i).Render(pad(blocks(totals[i], largest, barW), barW, false))
		}
		body = append(body, m.color(i).Bold(true).Render(pad(m.name(i), nameW, false))+" "+bar+" "+
			pad(human(totals[i]), numW, true)+" "+pad(gaps[i], gapW, false)+" "+pad(m.burnRate(i, now), burnW, true))
	}
	return panel(m.width, len(body)+2, "1 差距 · "+metrics[m.metric].label, "", m.gapFoot(), body)
}

func (m Model) gapFoot() string {
	if m.disclaimerOnChart() {
		return ""
	}
	return disclaimer
}

// singleGapPanel is the one Project's totals in every Metric, in the order m
// cycles them with the current one bold, then its Burn rate.
func (m Model) singleGapPanel() string {
	const nameW, numW = 12, 6
	p := m.snap.Projects[m.snap.Order[0]]
	line := m.color(0).Bold(true).Render(pad(m.name(0), nameW, false))
	used := nameW
	for k, x := range metrics {
		num := pad(human(total(p, x.key)), numW, true)
		if k == m.metric {
			num = bold.Render(num)
		}
		part := "  " + muted.Render(x.label) + " " + num
		line += part
		used += ansi.StringWidth(part)
	}
	burn := m.burnRate(0, m.now())
	if len(p.Rows) == 0 {
		burn = "還沒有資料" // the five totals leave no room for the comparison row's longer wording
	}
	line += pad(burn, max(ansi.StringWidth(burn)+1, m.width-4-used), true)
	return panel(m.width, 3, "1 差距 · "+metrics[m.metric].label, "", m.gapFoot(), []string{line})
}

// blocks is a bar of v ÷ top of w cells, with eighth blocks for the last partial cell.
func blocks(v, top float64, w int) string {
	if top <= 0 || v <= 0 {
		return ""
	}
	eighths := int(math.Round(v / top * float64(w*8)))
	return strings.Repeat("█", eighths/8) + []string{"", "▏", "▎", "▍", "▌", "▋", "▊", "▉"}[eighths%8]
}

// burnWindow is how far back the Burn rate looks.
const burnWindow = 5 * time.Minute

// burnRate is the i-th Project's Burn rate: over the burnWindow of wall-clock
// time before now while the time point follows new data, else over the
// burnWindow of the Project's own Elapsed time before the time point.
func (m Model) burnRate(i int, now time.Time) string {
	metric := metrics[m.metric].key
	sum, calls := 0.0, 0
	if m.follow {
		from := now.Add(-burnWindow)
		for _, r := range m.snap.Projects[m.snap.Order[i]].Rows {
			t, err := time.Parse(time.RFC3339Nano, r.TS)
			if err != nil || t.Before(from) || t.After(now) {
				continue
			}
			sum += value(r.Usage, metric)
			calls++
		}
	} else {
		for _, c := range m.calls(i) {
			if c.at >= m.point-burnWindow && c.at <= m.point {
				sum += value(c.usage, metric)
				calls++
			}
		}
	}
	if calls == 0 {
		return "閒置"
	}
	return human(sum/burnWindow.Minutes()) + "/分"
}
