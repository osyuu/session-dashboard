// Command session-dashboard compares the Claude Code sessions of up to three
// Projects live in the terminal: token usage and key decisions.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/osyuu/session-dashboard/internal/collect"
	"github.com/osyuu/session-dashboard/internal/tui"
)

// maxProjects matches the chart's three distinguishable line colours.
const maxProjects = 3

func main() {
	fs := flag.NewFlagSet("session-dashboard", flag.ExitOnError)
	base := fs.String("base", "main", "git ref whose commits are excluded from the timeline; falls back to the latest 50 commits when missing")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: session-dashboard [--base REF] PROJECT_DIR [PROJECT_DIR ...]\n\n")
		fs.PrintDefaults()
	}

	// Flags may come before or after the Project directories.
	var dirs []string
	args := os.Args[1:]
	for {
		_ = fs.Parse(args)
		if fs.NArg() == 0 {
			break
		}
		dirs = append(dirs, fs.Arg(0))
		args = fs.Args()[1:]
	}

	switch {
	case len(dirs) == 0:
		fs.Usage()
		os.Exit(2)
	case len(dirs) > maxProjects:
		fail("at most %d projects: the chart has %d distinguishable line colours", maxProjects, maxProjects)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		fail("%v", err)
	}
	claudeRoot := filepath.Join(home, ".claude", "projects")
	var projects []collect.Project
	names := map[string]bool{}
	for _, d := range dirs {
		p, err := collect.Locate(d, claudeRoot)
		if err != nil {
			fail("%v", err)
		}
		if names[p.Name] {
			fail("two projects share the name %q", p.Name)
		}
		names[p.Name] = true
		if _, err := os.Stat(p.TranscriptDir); err != nil {
			fmt.Fprintf(os.Stderr, "warning: no transcripts yet at %s\n", p.TranscriptDir)
		}
		projects = append(projects, p)
	}

	c := collect.New(projects, *base)
	if _, err := tea.NewProgram(tui.New(c.Collect), tea.WithAltScreen()).Run(); err != nil {
		fail("%v", err)
	}
}

func fail(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "session-dashboard: "+format+"\n", a...)
	os.Exit(2)
}
