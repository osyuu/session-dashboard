package collect

import (
	"context"
	"os/exec"
	"sort"
	"strings"
	"time"
)

const gitTimeout = 5 * time.Second

func git(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	return string(out), err
}

// gitHistory is the commits in base..HEAD, or the latest 50 when base does not
// exist in dir, as timeline events, and the tags pointing at those commits.
func gitHistory(dir, base string) ([]Event, []Tag) {
	revs := []string{base + "..HEAD"}
	if _, err := git(dir, "rev-parse", "--verify", "--quiet", base); err != nil {
		revs = []string{"-n", "50"}
	}
	tags := []Tag{}
	out, err := git(dir, append([]string{"log", "--format=%H%x1f%cI%x1f%h%x1f%s"}, revs...)...)
	if err != nil {
		return nil, tags
	}
	var ev []Event
	when := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(line, "\x1f")
		if len(parts) == 4 {
			when[parts[0]] = parts[1]
			ev = append(ev, Event{TS: parts[1], Kind: "commit", Actor: "git", Text: parts[2] + " " + parts[3]})
		}
	}
	// An annotated tag is its own object; %(*objectname) is the commit it peels to.
	refs, _ := git(dir, "for-each-ref", "refs/tags", "--format=%(refname:lstrip=2)%1f%(objectname)%1f%(*objectname)")
	for _, line := range strings.Split(refs, "\n") {
		parts := strings.Split(line, "\x1f")
		if len(parts) != 3 {
			continue
		}
		commit := parts[1]
		if parts[2] != "" {
			commit = parts[2]
		}
		if ts, ok := when[commit]; ok {
			tags = append(tags, Tag{Name: parts[0], TS: ts})
		}
	}
	sort.SliceStable(tags, func(i, j int) bool { return tags[i].TS < tags[j].TS })
	return ev, tags
}
