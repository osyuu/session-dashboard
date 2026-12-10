// Package tui is the terminal dashboard: four always-visible panels in the style
// of btop. The Gap panel leads, then the cumulative usage chart with a cursor,
// then the per-Source breakdown beside one merged decision timeline.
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

// One colour per Project, shared by its bar, sparkline, chart line, Sources group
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

	snap    *collect.Snapshot
	at      time.Time
	moments []time.Time

	width, height int
	metric        int
	cursor        int
	follow        bool // cursor tracks the newest moment as data arrives
	hidden        map[string]bool
	scroll        int

	now func() time.Time // wall clock for the Burn rate and sparklines
}

func New(collect func() collect.Snapshot) Model {
	return Model{collect: collect, follow: true, hidden: map[string]bool{}, now: time.Now}
}

func (m Model) Init() tea.Cmd { return m.fetch() }

func (m Model) fetch() tea.Cmd {
	c := m.collect
	return func() tea.Msg { return snapshotMsg{snap: c(), at: time.Now()} }
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	// Filters, new snapshots and resizes all change how far the timeline can scroll.
	next.scroll = min(next.scroll, next.maxScroll())
	return next, cmd
}

func (m Model) update(msg tea.Msg) (Model, tea.Cmd) {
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

func (m Model) key(k tea.KeyMsg) (Model, tea.Cmd) {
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
	l := m.layout()
	sw := m.sourcesWidth()
	return lipgloss.JoinVertical(lipgloss.Left,
		m.header(),
		m.gapPanel(),
		m.chartPanel(l.chart),
		lipgloss.JoinHorizontal(lipgloss.Top, m.sourcesPanel(sw, l.bottom), m.timelinePanel(m.width-sw, l.bottom)),
	)
}

func (m Model) header() string {
	return ansi.Truncate(bold.Render("Session dashboard")+muted.Render(fmt.Sprintf(
		"   base %s · 更新於 %s · 每 5 秒更新 · m 切換指標 · ←/→ 游標 · q 離開",
		m.snap.Base, m.at.Local().Format("15:04:05"))), m.width, "…")
}

func (m Model) color(i int) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(slots[i%len(slots)])
}

func (m Model) chartPanel(h int) string {
	title := "2 累計 · " + metrics[m.metric].label
	if len(m.moments) == 0 {
		return panel(m.width, h, title, "", disclaimer, []string{muted.Render("還沒有 token 用量")})
	}
	return panel(m.width, h, title, m.readout(), disclaimer, strings.Split(m.chart(m.width-4, h-2), "\n"))
}

// disclaimer keeps the Weighted total from being read as a bill.
const disclaimer = "加權 = 輸入×1 + 寫入快取×1.25 + 讀取快取×0.1 + 輸出×5 · 依 Opus 價格比例估算，不是帳單"

func (m Model) chart(w, h int) string {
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
	c := tslc.New(w, h,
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
	parts := []string{muted.Render("游標 " + at.Local().Format("15:04:05"))}
	for i, name := range m.snap.Order {
		v := 0.0
		for _, p := range cumulative(m.snap.Projects[name].Rows, metrics[m.metric].key) {
			if p.Time.After(at) {
				break
			}
			v = p.Value
		}
		parts = append(parts, m.color(i).Render(short(name)+" "+human(v)))
	}
	return strings.Join(parts, "  ")
}

// layout is the height of each panel row; every panel fills the width it is given.
type layout struct{ gap, chart, bottom int }

func (m Model) layout() layout {
	gap := len(m.snap.Order) + 2
	rest := m.height - 1 - gap // the header line
	return layout{gap: gap, chart: rest / 2, bottom: rest - rest/2}
}

// sourcesWidth is the Sources panel's share of the bottom row; the timeline takes the rest.
func (m Model) sourcesWidth() int { return m.width * 2 / 5 }

func (m Model) sourcesPanel(w, h int) string {
	metric := metrics[m.metric].key
	inner := w - 4
	const numW = 7
	nameW := min(14, inner/3)
	barW := max(1, inner-nameW-numW-2)
	var body []string
	for i, name := range m.snap.Order {
		p := m.snap.Projects[name]
		sum := total(p, metric)
		body = append(body, m.color(i).Bold(true).Render(short(name))+muted.Render(" "+human(sum)))
		sources := append([]collect.SourceTotal(nil), p.Sources...)
		sort.SliceStable(sources, func(a, b int) bool {
			return value(sources[a].Usage, metric) > value(sources[b].Usage, metric)
		})
		for _, s := range sources {
			v := value(s.Usage, metric)
			body = append(body, muted.Render(pad(s.Source, nameW, false))+" "+
				m.color(i).Render(pad(blocks(v, sum, barW), barW, false))+" "+pad(human(v), numW, true))
		}
	}
	return panel(w, h, "3 來源 · "+metrics[m.metric].label, "", "", body)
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

// timelineSize is the timeline panel's text width and the rows its chips leave for entries.
func (m Model) timelineSize() (w, chipRows, entryRows int) {
	w = m.width - m.sourcesWidth() - 4
	chipRows = lipgloss.Height(lipgloss.NewStyle().Width(w).Render(m.chips()))
	return w, chipRows, max(0, m.layout().bottom-2-chipRows)
}

// maxScroll stops the timeline once its oldest line reaches the bottom of the panel.
func (m Model) maxScroll() int {
	if m.snap == nil {
		return 0
	}
	w, _, rows := m.timelineSize()
	return max(0, len(m.timelineLines(w))-rows)
}

func (m Model) timelinePanel(w, h int) string {
	inner, _, rows := m.timelineSize()
	body := strings.Split(muted.Width(inner).Render(m.chips()), "\n")
	lines := m.timelineLines(inner)
	lines = lines[min(m.scroll, len(lines)):]
	body = append(body, lines[:min(rows, len(lines))]...)
	return panel(w, h, "4 時間線", "", muted.Render("↑/↓ 捲動 · 1–8 篩選"), body)
}

// timelineLines merges every Project's shown events, newest first, wrapped to w.
func (m Model) timelineLines(w int) []string {
	type entry struct {
		at      time.Time
		project int
		e       collect.Event
	}
	var entries []entry
	for i, name := range m.snap.Order {
		for _, e := range m.snap.Projects[name].Events {
			if m.hidden[e.Kind] {
				continue
			}
			at, _ := time.Parse(time.RFC3339Nano, e.TS) // unparseable times sort as oldest
			entries = append(entries, entry{at, i, e})
		}
	}
	sort.SliceStable(entries, func(a, b int) bool { return entries[a].at.After(entries[b].at) })

	var lines []string
	wrap := lipgloss.NewStyle().Width(w - 2)
	for _, en := range entries {
		label := en.e.Kind
		for _, k := range kinds {
			if k.key == en.e.Kind {
				label = k.label
			}
		}
		lines = append(lines, muted.Render(clock(en.e.TS)+" ")+m.color(en.project).Render(short(m.snap.Order[en.project]))+
			muted.Render(" "+label+" · "+en.e.Actor))
		for _, l := range strings.Split(wrap.Render(en.e.Text), "\n") {
			lines = append(lines, "  "+l)
		}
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

// gapLabels is each Project's Gap against the Baseline, the Project with the
// lowest total (the earliest on a tie). With one Project there is no Baseline.
func gapLabels(totals []float64) []string {
	out := make([]string, len(totals))
	if len(totals) < 2 {
		return out
	}
	base := 0
	for i, t := range totals {
		if t < totals[base] {
			base = i
		}
	}
	for i, t := range totals {
		switch {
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

func (m Model) gapPanel() string {
	metric := metrics[m.metric].key
	totals := make([]float64, len(m.snap.Order))
	largest := 0.0
	for i, name := range m.snap.Order {
		totals[i] = total(m.snap.Projects[name], metric)
		largest = math.Max(largest, totals[i])
	}
	gaps := gapLabels(totals)

	const nameW, numW, gapW, burnW = 16, 8, 14, 10
	barW := max(10, m.width-4-nameW-numW-gapW-sparkCells-burnW-5)
	now := m.now()
	var body []string
	for i, name := range m.snap.Order {
		p := m.snap.Projects[name]
		label := name
		if len(p.Tags) > 0 {
			label += " " + strings.Join(p.Tags, " ")
		}
		var bar string
		if len(p.Rows) == 0 {
			bar = muted.Render(pad("還沒有 transcript 資料", barW, false))
		} else {
			bar = m.color(i).Render(pad(blocks(totals[i], largest, barW), barW, false))
		}
		body = append(body, m.color(i).Bold(true).Render(pad(label, nameW, false))+" "+bar+" "+
			pad(human(totals[i]), numW, true)+" "+pad(gaps[i], gapW, false)+" "+
			m.color(i).Render(spark(p.Rows, metric, now))+" "+pad(burn(p.Rows, metric, now), burnW, true))
	}
	return panel(m.width, len(body)+2, "1 差距 · "+metrics[m.metric].label, "", "", body)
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

// burn is the usage per minute in metric over the burnWindow before now, or idle without calls.
func burn(rows []collect.Row, metric string, now time.Time) string {
	from := now.Add(-burnWindow)
	sum, calls := 0.0, 0
	for _, r := range rows {
		t, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil || t.Before(from) || t.After(now) {
			continue
		}
		sum += value(r.Usage, metric)
		calls++
	}
	if calls == 0 {
		return "閒置"
	}
	return human(sum/burnWindow.Minutes()) + "/分"
}

// sparkCells is the sparkline's length: one cell a minute, the current minute rightmost.
const sparkCells = 15

// spark draws a Project's usage per minute in metric, scaled to its own busiest minute.
func spark(rows []collect.Row, metric string, now time.Time) string {
	var cells [sparkCells]float64
	current := now.Truncate(time.Minute)
	for _, r := range rows {
		t, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil || t.After(now) {
			continue
		}
		back := int(current.Sub(t.Truncate(time.Minute)) / time.Minute)
		if back < sparkCells {
			cells[sparkCells-1-back] += value(r.Usage, metric)
		}
	}
	top := 0.0
	for _, v := range cells {
		top = math.Max(top, v)
	}
	levels := []rune("▁▂▃▄▅▆▇█")
	var b strings.Builder
	for _, v := range cells {
		if v <= 0 {
			b.WriteRune(' ')
			continue
		}
		b.WriteRune(levels[min(len(levels)-1, int(math.Ceil(v/top*float64(len(levels))))-1)])
	}
	return b.String()
}
