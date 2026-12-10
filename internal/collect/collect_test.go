package collect

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type world struct {
	root     string
	claude   string
	projects []Project
}

// buildWorld lays out the parity fixtures with the same script gen_golden.py uses.
func buildWorld(t *testing.T) world {
	t.Helper()
	root := t.TempDir()
	out, err := exec.Command("sh", "testdata/mkworld.sh", root).CombinedOutput()
	if err != nil {
		t.Fatalf("mkworld: %v\n%s", err, out)
	}
	w := world{root: root, claude: filepath.Join(root, "claude")}
	for _, name := range []string{"alpha", "beta"} {
		p, err := Locate(filepath.Join(root, "repos", name), w.claude)
		if err != nil {
			t.Fatal(err)
		}
		w.projects = append(w.projects, p)
	}
	return w
}

func (w world) transcript(t *testing.T, project string, parts ...string) string {
	t.Helper()
	for _, p := range w.projects {
		if p.Name == project {
			return filepath.Join(append([]string{p.TranscriptDir}, parts...)...)
		}
	}
	t.Fatalf("no project %q", project)
	return ""
}

func normalise(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertSameSnapshot(t *testing.T, got, want any) {
	t.Helper()
	g, w := normalise(t, got), normalise(t, want)
	if reflect.DeepEqual(g, w) {
		return
	}
	gb, _ := json.MarshalIndent(g, "", " ")
	wb, _ := json.MarshalIndent(w, "", " ")
	gl, wl := strings.Split(string(gb), "\n"), strings.Split(string(wb), "\n")
	for i := 0; i < len(gl) || i < len(wl); i++ {
		var a, b string
		if i < len(gl) {
			a = gl[i]
		}
		if i < len(wl) {
			b = wl[i]
		}
		if a != b {
			t.Fatalf("snapshots differ at line %d:\n got: %s\nwant: %s", i+1, a, b)
		}
	}
}

func TestCollectMatchesPythonDashboard(t *testing.T) {
	w := buildWorld(t)
	golden, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var want any
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}

	got := New(w.projects, "main").Collect()

	assertSameSnapshot(t, got, want)
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

const (
	askLine    = `{"type":"assistant","timestamp":"2026-01-01T11:00:00.000Z","message":{"id":"m9","usage":{"input_tokens":7,"cache_creation_input_tokens":0,"cache_read_input_tokens":100,"output_tokens":9},"content":[{"type":"tool_use","id":"late","name":"AskUserQuestion","input":{"questions":[{"question":"Ship it?"}]}}]}}` + "\n"
	repeatLine = `{"type":"assistant","timestamp":"2026-01-01T11:00:01.000Z","message":{"id":"m9","usage":{"input_tokens":7,"cache_creation_input_tokens":0,"cache_read_input_tokens":100,"output_tokens":9},"content":[]}}` + "\n"
	answerLine = `{"type":"user","timestamp":"2026-01-01T11:00:02.000Z","message":{"content":[{"type":"tool_result","tool_use_id":"late","content":"Your questions have been answered: \"Ship it?\"=\"yes\""}]}}` + "\n"
)

func TestCollectAfterAppendsEqualsFreshRead(t *testing.T) {
	w := buildWorld(t)
	main := w.transcript(t, "alpha", "s1.jsonl")
	c := New(w.projects, "main")
	c.Collect()

	appendTo(t, main, askLine+repeatLine[:40])
	assertSameSnapshot(t, c.Collect(), New(w.projects, "main").Collect())

	appendTo(t, main, repeatLine[40:]+answerLine)
	got := c.Collect()
	assertSameSnapshot(t, got, New(w.projects, "main").Collect())

	events := got.Projects["alpha"].Events
	if last := events[len(events)-1]; last.Kind != "answer" || last.Text != `"Ship it?"="yes"` {
		t.Fatalf("answer to a question asked in an earlier read was not matched: %+v", last)
	}
	if n := len(got.Projects["alpha"].Rows); n != 7 {
		t.Fatalf("want 7 rows after one new message repeated across reads, got %d", n)
	}
}

func TestCollectRereadsShrunkOrReplacedTranscript(t *testing.T) {
	w := buildWorld(t)
	main := w.transcript(t, "beta", "s2.jsonl")
	c := New(w.projects, "main")
	c.Collect()

	original, err := os.ReadFile(main)
	if err != nil {
		t.Fatal(err)
	}
	firstLine := original[:strings.IndexByte(string(original), '\n')+1]
	if err := os.WriteFile(main, firstLine, 0o644); err != nil {
		t.Fatal(err)
	}
	assertSameSnapshot(t, c.Collect(), New(w.projects, "main").Collect())

	replacement := main + ".new"
	if err := os.WriteFile(replacement, append(original, []byte(askLine)...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, main); err != nil {
		t.Fatal(err)
	}
	assertSameSnapshot(t, c.Collect(), New(w.projects, "main").Collect())
}

func TestCollectPicksUpNewSessionsAndSubagents(t *testing.T) {
	w := buildWorld(t)
	c := New(w.projects, "main")
	before := c.Collect()

	sub := w.transcript(t, "beta", "s2", "subagents", "agent-z.jsonl")
	if err := os.MkdirAll(filepath.Dir(sub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sub, []byte(askLine), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.transcript(t, "beta", "s3.jsonl"), []byte(repeatLine), 0o644); err != nil {
		t.Fatal(err)
	}
	after := c.Collect()

	got := after.Projects["beta"].Sources
	names := map[string]bool{}
	for _, s := range got {
		names[s.Source] = true
	}
	if len(before.Projects["beta"].Sources) != 1 || len(got) != 2 || !names["sub: worker 1"] {
		t.Fatalf("new subagent not picked up as its own Source: %+v", got)
	}
	if n := len(after.Projects["beta"].Rows); n != 3 {
		t.Fatalf("want rows from the original Session, the new Session and the new subagent, got %d", n)
	}
}

func TestCollectProjectWithoutTranscripts(t *testing.T) {
	dir := t.TempDir()
	p, err := Locate(dir, filepath.Join(t.TempDir(), "claude"))
	if err != nil {
		t.Fatal(err)
	}

	got := New([]Project{p}, "main").Collect()

	d := got.Projects[p.Name]
	if d.Rows == nil || d.Sources == nil || d.Events == nil || d.Tags == nil {
		t.Fatalf("empty Project must serialise as empty lists, not null: %+v", d)
	}
	if len(d.Rows)+len(d.Events)+len(d.Tags) != 0 {
		t.Fatalf("want an empty Project, got %+v", d)
	}
}

func TestCollectRereadsTranscriptRewrittenInPlace(t *testing.T) {
	w := buildWorld(t)
	main := w.transcript(t, "beta", "s2.jsonl")
	c := New(w.projects, "main")
	c.Collect()

	original, err := os.ReadFile(main)
	if err != nil {
		t.Fatal(err)
	}
	// Same inode, same length, different content: only the usage numbers change.
	rewritten := strings.Replace(string(original), `"input_tokens":20`, `"input_tokens":99`, 1)
	f, err := os.OpenFile(main, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte(rewritten), 0); err != nil {
		t.Fatal(err)
	}
	f.Close()

	assertSameSnapshot(t, c.Collect(), New(w.projects, "main").Collect())
}

func TestJudgementParagraphsSplitOnUnicodeBlankLines(t *testing.T) {
	w := buildWorld(t)
	// The blank line between the paragraphs holds an ideographic space (U+3000),
	// which Python's \s treats as whitespace: two judgement paragraphs, not one.
	line := `{"type":"assistant","timestamp":"2026-01-02T09:30:00.000Z","message":{"id":"u1","content":[{"type":"text","text":"決定先跳過快取\n　\n改成每 5 秒輪詢"}]}}` + "\n"
	appendTo(t, w.transcript(t, "beta", "s2.jsonl"), line)

	var got []string
	for _, e := range New(w.projects, "main").Collect().Projects["beta"].Events {
		if e.Kind == "judgement" && strings.HasPrefix(e.TS, "2026-01-02T09:30") {
			got = append(got, e.Text)
		}
	}
	if len(got) != 2 || got[0] != "決定先跳過快取" || got[1] != "改成每 5 秒輪詢" {
		t.Fatalf("want two judgement paragraphs, got %q", got)
	}
}

func TestCollectIgnoresHiddenTranscripts(t *testing.T) {
	w := buildWorld(t)
	if err := os.WriteFile(w.transcript(t, "beta", ".hidden.jsonl"), []byte(askLine), 0o644); err != nil {
		t.Fatal(err)
	}

	got := New(w.projects, "main").Collect()

	if n := len(got.Projects["beta"].Rows); n != 1 {
		t.Fatalf("a dot-file transcript must not count, got %d rows", n)
	}
}

func eventsAt(t *testing.T, w world, kind, tsPrefix string) []string {
	t.Helper()
	var got []string
	for _, e := range New(w.projects, "main").Collect().Projects["beta"].Events {
		if e.Kind == kind && strings.HasPrefix(e.TS, tsPrefix) {
			got = append(got, e.Text)
		}
	}
	return got
}

func TestJudgementKeepsMarkdownLineBreaks(t *testing.T) {
	w := buildWorld(t)
	text := `I chose  to keep the table:\n| Bug I put in  | Caught? |\n| --- | --- |\n|  Quickening   records | yes |  \n- first\t item\n  - second`
	line := `{"type":"assistant","timestamp":"2026-01-02T09:30:00.000Z","message":{"id":"u1","content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
	appendTo(t, w.transcript(t, "beta", "s2.jsonl"), line)

	got := eventsAt(t, w, "judgement", "2026-01-02T09:30")

	want := "I chose to keep the table:\n| Bug I put in | Caught? |\n| --- | --- |\n| Quickening records | yes |\n- first item\n- second"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("want one judgement keeping its lines, got %q", got)
	}
}

func TestLongMultiLineDirectiveIsCutAtItsLimit(t *testing.T) {
	w := buildWorld(t)
	// 50 lines of "abcde  fg", each 8 characters once collapsed plus its line break.
	text := strings.TrimSuffix(strings.Repeat(`abcde  fg\n`, 50), `\n`)
	line := `{"type":"user","timestamp":"2026-01-02T09:31:00.000Z","message":{"content":"` + text + `"}}` + "\n"
	appendTo(t, w.transcript(t, "beta", "s2.jsonl"), line)

	got := eventsAt(t, w, "directive", "2026-01-02T09:31")

	// 400 characters: 44 whole lines of 9 (396), then "abc" and "…".
	want := strings.Repeat("abcde fg\n", 44) + "abc…"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("want the directive cut at 400 characters, got %q", got)
	}
}

// gitAt runs git in dir as the fixture does, with the tagging and committing time set to when.
func gitAt(t *testing.T, dir, when string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
		"-c", "tag.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+when, "GIT_AUTHOR_DATE="+when)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (w world) dir(t *testing.T, project string) string {
	t.Helper()
	for _, p := range w.projects {
		if p.Name == project {
			return p.Dir
		}
	}
	t.Fatalf("no project %q", project)
	return ""
}

func TestTagsCarryTheirCommitTime(t *testing.T) {
	w := buildWorld(t)
	alpha := w.dir(t, "alpha")
	// HEAD~1 is "feat: add reader", committed at 10:00:15; the annotated tag is made a day later.
	gitAt(t, alpha, "2026-01-02T12:00:00+00:00", "tag", "-a", "-m", "stage one", "matt/cr-1", "HEAD~1")

	got := New(w.projects, "main").Collect().Projects["alpha"].Tags

	want := []Tag{{Name: "matt/cr-1", TS: "2026-01-01T10:00:15Z"}, {Name: "v0.1", TS: "2026-01-01T10:00:25Z"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("want each tag with its commit's time, got %+v", got)
	}
}

func TestTagsOutsideTheTimelineRangeAreIgnored(t *testing.T) {
	w := buildWorld(t)
	// alpha's main holds only "chore: initial", which main..HEAD leaves out.
	gitAt(t, w.dir(t, "alpha"), "2026-01-02T12:00:00+00:00", "tag", "base-only", "main")
	// beta has no main, so its latest commits count: "chore: start" at 08:00:00.
	gitAt(t, w.dir(t, "beta"), "2026-01-02T12:00:00+00:00", "tag", "poteto/cr-0", "HEAD~1")

	got := New(w.projects, "main").Collect()

	if tags := got.Projects["alpha"].Tags; len(tags) != 1 || tags[0].Name != "v0.1" {
		t.Fatalf("a tag on a commit only on main should not be reported, got %+v", tags)
	}
	want := []Tag{{Name: "poteto/cr-0", TS: "2026-01-02T08:00:00Z"}}
	if tags := got.Projects["beta"].Tags; !reflect.DeepEqual(tags, want) {
		t.Fatalf("without main, a tag in the latest commits should be reported: got %+v", tags)
	}
}
