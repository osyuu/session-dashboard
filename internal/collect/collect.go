// Package collect turns each Project's Claude Code transcripts and git history
// into a Snapshot: usage rows, per-Source totals, timeline events and tags.
package collect

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Weights are relative token prices (input = 1), from Anthropic's published Opus price ratios.
var Weights = map[string]float64{"input": 1.0, "cache_write": 1.25, "cache_read": 0.1, "output": 5.0}

// Usage is a token count per kind of token.
type Usage struct {
	Input      int64 `json:"input"`
	CacheWrite int64 `json:"cache_write"`
	CacheRead  int64 `json:"cache_read"`
	Output     int64 `json:"output"`
}

// Weighted is the usage in input-equivalent tokens under Weights.
func (u Usage) Weighted() float64 {
	return float64(u.Input)*Weights["input"] + float64(u.CacheWrite)*Weights["cache_write"] +
		float64(u.CacheRead)*Weights["cache_read"] + float64(u.Output)*Weights["output"]
}

func (u *Usage) add(o Usage) {
	u.Input += o.Input
	u.CacheWrite += o.CacheWrite
	u.CacheRead += o.CacheRead
	u.Output += o.Output
}

// Row is the usage of one API call.
type Row struct {
	TS     string `json:"ts"`
	Source string `json:"source"`
	Usage
}

// SourceTotal is the summed usage of one Source.
type SourceTotal struct {
	Source string `json:"source"`
	Calls  int    `json:"calls"`
	Usage
}

// Event is one entry on the decision timeline.
type Event struct {
	TS    string `json:"ts"`
	Kind  string `json:"kind"`
	Actor string `json:"actor"`
	Text  string `json:"text"`
}

// Tag is a git tag on a commit in the timeline's commit range, with that commit's time.
type Tag struct {
	Name string `json:"name"`
	TS   string `json:"ts"`
}

// ProjectData is everything the dashboard shows for one Project.
type ProjectData struct {
	Rows    []Row         `json:"rows"`
	Sources []SourceTotal `json:"sources"`
	Events  []Event       `json:"events"`
	Tags    []Tag         `json:"tags"`
}

// Snapshot is the state of every Project at one refresh.
type Snapshot struct {
	Weights  map[string]float64     `json:"weights"`
	Order    []string               `json:"order"`
	Base     string                 `json:"base"`
	Projects map[string]ProjectData `json:"projects"`
}

// Project is one directory under comparison.
type Project struct {
	Name          string
	Dir           string
	TranscriptDir string
}

var pathPunct = regexp.MustCompile(`[/.]`)

// Locate resolves a Project directory and the folder under claudeRoot where
// Claude Code keeps its transcripts: the real path with "/" and "." turned into "-".
func Locate(dir, claudeRoot string) (Project, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Project{}, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		real = abs
	}
	return Project{
		Name:          filepath.Base(strings.TrimRight(abs, "/")),
		Dir:           abs,
		TranscriptDir: filepath.Join(claudeRoot, pathPunct.ReplaceAllString(real, "-")),
	}, nil
}

// MainSource is the Source of the main agent's calls; subagents are "sub: <label>".
const MainSource = "main"

// Collector builds Snapshots, reading each transcript incrementally across calls.
type Collector struct {
	projects []Project
	base     string
	files    map[string]*transcript
}

func New(projects []Project, base string) *Collector {
	return &Collector{projects: projects, base: base, files: map[string]*transcript{}}
}

var subagentKinds = map[string]bool{"question": true, "delegate": true, "judgement": true}

// Collect reads whatever was appended since the last call and returns the full Snapshot.
func (c *Collector) Collect() Snapshot {
	s := Snapshot{Weights: Weights, Order: []string{}, Base: c.base, Projects: map[string]ProjectData{}}
	live := map[string]bool{}
	for _, p := range c.projects {
		s.Order = append(s.Order, p.Name)
		rows, events := []Row{}, []Event{}
		mains := transcripts(p.TranscriptDir)
		sortByTime(mains, modTime)
		for _, mp := range mains {
			t := c.file(mp, true)
			live[mp] = true
			rows = append(rows, t.rowsAs(MainSource)...)
			events = append(events, t.eventsAs("主 agent", nil)...)
			subs := transcripts(filepath.Join(strings.TrimSuffix(mp, ".jsonl"), "subagents"))
			sortByTime(subs, changeTime)
			for i, sp := range subs {
				st := c.file(sp, false)
				live[sp] = true
				label := "sub: " + st.label(i+1)
				rows = append(rows, st.rowsAs(label)...)
				events = append(events, st.eventsAs(label, subagentKinds)...)
			}
		}
		commits, tags := gitHistory(p.Dir, c.base)
		events = append(events, commits...)
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].TS < rows[j].TS })
		sort.SliceStable(events, func(i, j int) bool { return events[i].TS < events[j].TS })
		s.Projects[p.Name] = ProjectData{Rows: rows, Sources: totals(rows), Events: events, Tags: tags}
	}
	for path := range c.files {
		if !live[path] {
			delete(c.files, path)
		}
	}
	return s
}

func (c *Collector) file(path string, main bool) *transcript {
	t, ok := c.files[path]
	if !ok {
		t = newTranscript(path, main)
		c.files[path] = t
	}
	t.refresh()
	return t
}

func totals(rows []Row) []SourceTotal {
	out := []SourceTotal{}
	index := map[string]int{}
	for _, r := range rows {
		i, ok := index[r.Source]
		if !ok {
			i = len(out)
			index[r.Source] = i
			out = append(out, SourceTotal{Source: r.Source})
		}
		out[i].Calls++
		out[i].add(r.Usage)
	}
	return out
}

// transcripts lists the *.jsonl files in dir, skipping dot-files as Python's glob does.
func transcripts(dir string) []string {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	out := paths[:0]
	for _, p := range paths {
		if !strings.HasPrefix(filepath.Base(p), ".") {
			out = append(out, p)
		}
	}
	return out
}

func sortByTime(paths []string, key func(os.FileInfo) int64) {
	keys := map[string]int64{}
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil {
			keys[p] = key(fi)
		}
	}
	sort.SliceStable(paths, func(i, j int) bool { return keys[paths[i]] < keys[paths[j]] })
}

func modTime(fi os.FileInfo) int64 { return fi.ModTime().UnixNano() }
