# Session Dashboard

Live side-by-side comparison of how two or three Claude Code efforts spend tokens and what they decide along the way.

## Language

**Project**:
One directory under comparison; it is one line on the chart. Holds every Session recorded for that directory.
_Avoid_: Session (for the compared unit), worktree, arm

**Session**:
One Claude Code conversation, recorded as one transcript file. A Project holds many.
_Avoid_: Run, conversation

**Source**:
Where a share of token usage came from within a Project: the main agent or one particular subagent.
_Avoid_: Actor, worker
