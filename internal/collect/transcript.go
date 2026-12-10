package collect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// transcript is one Session or subagent transcript file, read incrementally.
// Extraction state (seen message ids, open questions) lives here too, so that
// appending lines and reading again gives the same result as reading the whole file once.
type transcript struct {
	path string
	main bool

	info      os.FileInfo
	offset    int64
	tail      []byte // the last bytes consumed, to notice a file rewritten in place
	seen      map[string]bool
	pending   map[string]bool
	firstUser *string
	rows      []Row
	events    []agentEvent
}

// agentEvent is an Event whose actor is filled in at snapshot time when it came from the agent,
// because a subagent's label can change as its file grows.
type agentEvent struct {
	Event
	byAgent bool
}

func newTranscript(path string, main bool) *transcript {
	t := &transcript{path: path, main: main}
	t.reset()
	return t
}

func (t *transcript) reset() {
	t.info, t.offset, t.tail, t.firstUser = nil, 0, nil, nil
	t.seen, t.pending = map[string]bool{}, map[string]bool{}
	t.rows, t.events = nil, nil
}

// refresh reads the lines appended since the last call. A file that shrank or
// was replaced is read again from the start.
func (t *transcript) refresh() {
	fi, err := os.Stat(t.path)
	if err != nil {
		t.reset()
		return
	}
	// Writers only append, so a changed file that did not grow was rewritten.
	rewritten := t.info != nil && fi.Size() == t.offset && !fi.ModTime().Equal(t.info.ModTime())
	if t.info != nil && (!os.SameFile(t.info, fi) || fi.Size() < t.offset || rewritten) {
		t.reset()
	}
	f, err := os.Open(t.path)
	if err != nil {
		return
	}
	defer f.Close()
	if len(t.tail) > 0 {
		seen := make([]byte, len(t.tail))
		if _, err := f.ReadAt(seen, t.offset-int64(len(t.tail))); err != nil || !bytes.Equal(seen, t.tail) {
			t.reset()
		}
	}
	t.info = fi
	if fi.Size() == t.offset {
		return
	}
	if _, err := f.Seek(t.offset, io.SeekStart); err != nil {
		return
	}
	buf, err := io.ReadAll(f)
	if err != nil {
		return
	}
	end := bytes.LastIndexByte(buf, '\n') + 1
	// A last line without its newline is taken only once it is a whole JSON value;
	// otherwise the writer is mid-line and the rest arrives next time.
	if rest := buf[end:]; len(bytes.TrimSpace(rest)) > 0 && json.Valid(rest) {
		end = len(buf)
	}
	for _, line := range bytes.Split(buf[:end], []byte("\n")) {
		var o map[string]any
		if json.Unmarshal(line, &o) == nil && o != nil {
			t.ingest(o)
		}
	}
	t.offset += int64(end)
	if end > 0 {
		t.tail = append(t.tail[:0], buf[max(0, end-tailSize):end]...)
	}
}

const tailSize = 64

func (t *transcript) rowsAs(source string) []Row {
	out := make([]Row, len(t.rows))
	for i, r := range t.rows {
		r.Source = source
		out[i] = r
	}
	return out
}

func (t *transcript) eventsAs(agent string, kinds map[string]bool) []Event {
	var out []Event
	for _, e := range t.events {
		if kinds != nil && !kinds[e.Kind] {
			continue
		}
		ev := e.Event
		if e.byAgent {
			ev.Actor = agent
		}
		out = append(out, ev)
	}
	return out
}

var ticketRef = regexp.MustCompile(`issues/(\d+)-`)

// label names a subagent after the ticket its first prompt names, else by its position.
func (t *transcript) label(index int) string {
	if t.firstUser != nil {
		if m := ticketRef.FindStringSubmatch(*t.firstUser); m != nil {
			return "ticket " + m[1]
		}
	}
	return fmt.Sprintf("worker %d", index)
}

var decisionHint = regexp.MustCompile(`(?i)(跳過|改成|改為|決定|不推薦|考慮過|偏離|取代|instead|skip|deviat|I chose|chose to|rather than|trade-?off)`)

var (
	paragraphBreak = regexp.MustCompile(`\n` + pySpace + `*\n`)
	answerPrefix   = regexp.MustCompile(`(?s)^.*?have been answered:` + pySpace + `*`)
	answerSuffix   = regexp.MustCompile(`(?s)\.?` + pySpace + `*You can now continue.*$`)
)

// pySpace is Python's Unicode \s; Go's \s is ASCII only, which would split
// Chinese paragraphs differently from the dashboard this replaces.
const pySpace = `[\t-\r\x{1c}-\x{20}\x{85}\p{Z}]`

func isPySpace(r rune) bool {
	return (r >= '\t' && r <= '\r') || (r >= 0x1c && r <= 0x20) || r == 0x85 || unicode.Is(unicode.Z, r)
}

var systemPrefixes = []string{"Base directory", "<system-reminder>", "Another Claude session", "[Request interrupted", "<local-command", "<task-notification"}

const you = "你"

func (t *transcript) ingest(o map[string]any) {
	ts := str(o["timestamp"])
	msg, _ := o["message"].(map[string]any)
	content := msg["content"]
	switch o["type"] {
	case "user":
		txt := userText(content)
		if t.firstUser == nil {
			t.firstUser = &txt
		}
		if strings.Contains(txt, "<command-name>") {
			name := strings.SplitN(strings.SplitN(txt, "<command-name>", 2)[1], "<", 2)[0]
			args := ""
			if strings.Contains(txt, "<command-args>") {
				args = strings.SplitN(strings.SplitN(txt, "<command-args>", 2)[1], "</command-args>", 2)[0]
			}
			t.add(ts, "command", false, short(name+" "+args, 300))
		} else if txt != "" && t.main && !hasAnyPrefix(txt, systemPrefixes) {
			t.add(ts, "directive", false, short(txt, 400))
		}
		blocks, _ := content.([]any)
		for _, x := range blocks {
			b, _ := x.(map[string]any)
			id, _ := b["tool_use_id"].(string)
			if b["type"] != "tool_result" || !t.pending[id] {
				continue
			}
			delete(t.pending, id)
			body := answerText(b["content"])
			body = answerPrefix.ReplaceAllString(body, "")
			body = answerSuffix.ReplaceAllString(body, "")
			t.add(ts, "answer", false, short(body, 500))
		}
	case "assistant":
		t.usage(ts, msg)
		blocks, ok := content.([]any)
		if !ok {
			return
		}
		for _, x := range blocks {
			b, _ := x.(map[string]any)
			switch b["type"] {
			case "tool_use":
				t.toolUse(ts, b)
			case "text":
				for _, para := range paragraphBreak.Split(str(b["text"]), -1) {
					if !strings.HasPrefix(strings.TrimLeftFunc(para, isPySpace), "❓") && decisionHint.MatchString(para) {
						t.add(ts, "judgement", true, short(para, 500))
					}
				}
			}
		}
	}
}

func (t *transcript) usage(ts string, msg map[string]any) {
	u, _ := msg["usage"].(map[string]any)
	if len(u) == 0 {
		return
	}
	// A message without an id is keyed by a value no real id can take, so only the first one counts.
	id := "\x00none"
	if v, ok := msg["id"]; ok && v != nil {
		id = fmt.Sprint(v)
	}
	if t.seen[id] {
		return
	}
	t.seen[id] = true
	t.rows = append(t.rows, Row{TS: ts, Usage: Usage{
		Input:      count(u["input_tokens"]),
		CacheWrite: count(u["cache_creation_input_tokens"]),
		CacheRead:  count(u["cache_read_input_tokens"]),
		Output:     count(u["output_tokens"]),
	}})
}

func (t *transcript) toolUse(ts string, b map[string]any) {
	in, _ := b["input"].(map[string]any)
	switch b["name"] {
	case "AskUserQuestion":
		qs, _ := in["questions"].([]any)
		var parts []string
		for _, q := range qs {
			qm, _ := q.(map[string]any)
			parts = append(parts, str(qm["question"]))
		}
		if id, ok := b["id"].(string); ok {
			t.pending[id] = true
		}
		t.add(ts, "question", true, short(strings.Join(parts, "；"), 600))
	case "Agent":
		var meta []string
		for _, k := range []string{"subagent_type", "model", "effort"} {
			if v := in[k]; truthy(v) {
				meta = append(meta, pyStr(v))
			}
		}
		m := strings.Join(meta, "/")
		if m == "" {
			m = "default"
		}
		t.add(ts, "delegate", true, short("["+m+"] "+pyGet(in, "description", ""), 300))
	case "SendMessage":
		what := in["summary"]
		if !truthy(what) {
			what = in["message"]
			if _, ok := in["message"]; !ok {
				what = ""
			}
		}
		t.add(ts, "delegate", true, short("→ worker: "+pyStr(what), 300))
	case "Skill":
		t.add(ts, "skill", true, short(pyGet(in, "skill", nil)+" "+pyGet(in, "args", ""), 200))
	}
}

func (t *transcript) add(ts, kind string, byAgent bool, text string) {
	actor := ""
	if !byAgent {
		actor = you
	}
	t.events = append(t.events, agentEvent{Event{TS: ts, Kind: kind, Actor: actor, Text: text}, byAgent})
}

func userText(c any) string {
	switch v := c.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, x := range v {
			if b, ok := x.(map[string]any); ok && b["type"] == "text" {
				parts = append(parts, str(b["text"]))
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func answerText(body any) string {
	if list, ok := body.([]any); ok {
		var parts []string
		for _, x := range list {
			if b, ok := x.(map[string]any); ok {
				parts = append(parts, str(b["text"]))
			}
		}
		return strings.Join(parts, " ")
	}
	return pyStr(body)
}

// short keeps line breaks, collapses whitespace runs within each line, drops
// empty lines, and cuts to n characters, ending with "…" when cut.
func short(text string, n int) string {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.Join(strings.FieldsFunc(l, isPySpace), " "); l != "" {
			lines = append(lines, l)
		}
	}
	text = strings.Join(lines, "\n")
	r := []rune(text)
	if len(r) <= n {
		return text
	}
	return string(r[:n-1]) + "…"
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func count(v any) int64 {
	f, _ := v.(float64)
	return int64(f)
}

// truthy, pyStr and pyGet mirror the Python dashboard's handling of tool inputs,
// whose field values are not guaranteed to be strings.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case float64:
		return x != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

func pyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'g', -1, 64)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func pyGet(m map[string]any, key string, def any) string {
	if v, ok := m[key]; ok {
		return pyStr(v)
	}
	return pyStr(def)
}
