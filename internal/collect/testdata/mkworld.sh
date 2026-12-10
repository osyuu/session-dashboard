#!/bin/sh
# Build the parity fixture world under $1: two git repos (alpha, beta) and a
# Claude projects root holding their transcripts. Both the Go tests and
# gen_golden.py build from this one script, so commit hashes, transcript folder
# names and file creation order stay identical between them.
set -eu

root=$1
here=$(cd "$(dirname "$0")" && pwd -P)
mkdir -p "$root/repos/alpha" "$root/repos/beta" "$root/claude"
root=$(cd "$root" && pwd -P)

g() {
	repo=$1; shift
	git -C "$repo" -c user.name=Fixture -c user.email=fixture@example.invalid \
		-c commit.gpgsign=false -c tag.gpgsign=false -c core.hooksPath=/dev/null "$@"
}

commit() {
	repo=$1 when=$2 msg=$3
	echo "$msg" >>"$repo/log.txt"
	g "$repo" add log.txt
	GIT_AUTHOR_DATE=$when GIT_COMMITTER_DATE=$when g "$repo" commit -q -m "$msg"
}

a=$root/repos/alpha
g "$a" init -q -b main
commit "$a" 2026-01-01T09:00:00+00:00 "chore: initial"
g "$a" switch -q -c feat
commit "$a" 2026-01-01T10:00:15+00:00 "feat: add reader"
commit "$a" 2026-01-01T10:00:25+00:00 "fix: handle partial lines"
g "$a" tag v0.1

# beta has no main branch, so the timeline falls back to its latest commits.
b=$root/repos/beta
g "$b" init -q -b trunk
commit "$b" 2026-01-02T08:00:00+00:00 "chore: start"
commit "$b" 2026-01-02T09:00:30+00:00 "feat: other way"

# Transcript folders are named after the project's real path with "/" and "." turned into "-".
ta=$root/claude/$(printf %s "$a" | tr '/.' '--')
tb=$root/claude/$(printf %s "$b" | tr '/.' '--')
mkdir -p "$ta/s1/subagents" "$tb"
cp "$here/fixture/alpha/s1.jsonl" "$ta/"
cp "$here/fixture/beta/s2.jsonl" "$tb/"
# Subagent labels number files by creation order: agent-a must exist before agent-b.
cp "$here/fixture/alpha/s1/subagents/agent-a.jsonl" "$ta/s1/subagents/"
sleep 0.05
cp "$here/fixture/alpha/s1/subagents/agent-b.jsonl" "$ta/s1/subagents/"
