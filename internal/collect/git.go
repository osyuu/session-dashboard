package collect

import (
	"context"
	"os/exec"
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

// gitCommits lists base..HEAD, or the latest 50 commits when base does not exist in dir.
func gitCommits(dir, base string) []Event {
	revs := []string{base + "..HEAD"}
	if _, err := git(dir, "rev-parse", "--verify", "--quiet", base); err != nil {
		revs = []string{"-n", "50"}
	}
	out, err := git(dir, append([]string{"log", "--format=%cI%x1f%h%x1f%s"}, revs...)...)
	if err != nil {
		return nil
	}
	var ev []Event
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(line, "\x1f")
		if len(parts) == 3 {
			ev = append(ev, Event{TS: parts[0], Kind: "commit", Actor: "git", Text: parts[1] + " " + parts[2]})
		}
	}
	return ev
}

func gitTags(dir string) []string {
	out, _ := git(dir, "tag", "--points-at", "HEAD")
	tags := strings.Fields(out)
	if tags == nil {
		tags = []string{}
	}
	return tags
}
