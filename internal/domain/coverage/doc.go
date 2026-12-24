// Package coverage models how well a roster covers the labour a plan requires. A Requirement is the local,
// version-guarded copy of one LabourPlanCommitted of warehouse-planning (the heads a process path needs for one
// shift). A Row is the coverage of one (scheduled shift, path): the required heads against the heads of the
// PUBLISHED schedules whose assignments name that path as their intended path, with the heads of the drafts
// beside them for the planner. The gap is a flag, never a decision. Pure Go, no I/O and no clock: the
// application layer hands in what was measured and the time.
package coverage
