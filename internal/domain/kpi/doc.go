// Package kpi holds the figures of the workforce KPIs of this context and the facts they are folded from: pure Go, no I/O,
// no clock (ADR 0021). The facts are what the context's own events say, one per aggregate key, each carrying the version
// the producer stamped on it (a consumer keeps the highest). The rows and totals are the aggregates a report serves and
// the formulas that turn counts into rates; a rate over nothing is undefined, never zero.
//
// Everything here is an aggregate: no row names an associate, and no formula ranks, scores or compares individuals
// (decision 6a). The only trace of an associate is AssociateRef, a one-way reference that lets a projection hold one row per
// assignment without holding the id.
package kpi
