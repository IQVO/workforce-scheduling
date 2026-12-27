// Package proposal generates a proposed roster: given the coverage gaps of a window, the work schedule they are to be put
// in and the facts the roster judges an assignment by, it answers which associates to put on which shift and path, and the
// gaps it could not fill with the reason for each. It is a read-only computation: it stores nothing and raises no event.
//
// The generator is a deterministic greedy, not a solver. It asks the roster itself: every candidate is tried with
// schedule.WorkSchedule.Assign on a private copy of the schedule, so a proposed assignment is accepted by exactly the rules
// the roster applies when a planner adds it by hand (home site, qualification and its expiry, the windows an associate
// cannot work, approved time off at any site, double booking, rest, weekly minutes, consecutive days, the cap of a
// schedule) and never by a copy of them. Pure Go, no I/O and no clock: the application layer hands in the facts and the
// instant.
//
// What orders the candidates is explainable and nothing else: the minutes the associate already has in the window (fewer
// first), then the shifts the associate already has on the day of the shift (fewer first), then the associate id in byte
// order. No performance, adherence, wage or cost is an input (ADR 0001, decision 6a).
package proposal
