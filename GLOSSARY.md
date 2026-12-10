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

## Comparing spend

**Metric**:
The kind of token count being compared: weighted, cache read, cache write, output or input. Every comparison is made in one Metric at a time.
_Avoid_: Measure, dimension

**Weighted total**:
Token usage converted to input-equivalent tokens by relative price, an estimate of cost rather than a bill.
_Avoid_: Cost, price, spend (as a number)

**Baseline**:
The Project with the lowest total in the current Metric; the others are compared against it.
_Avoid_: Control, reference

**Gap**:
How far a Project's total exceeds the Baseline's in the current Metric, as both a ratio and a difference.
_Avoid_: Delta, overhead

**Burn rate**:
A Project's usage per minute in the current Metric over the last five minutes; a Project with no calls in that window is idle.
_Avoid_: Speed, throughput
