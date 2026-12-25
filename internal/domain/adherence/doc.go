// Package adherence judges, for every assignment of a published roster, whether the associate came to work as
// scheduled: on time, late, a no show or an early leave. It is a read model beside the schedule, fed by the
// attendance facts workforce-management publishes (the associate's shift started, ended) and by the passing of
// time. Everything here is pure: facts in, decision out, no clock read (the instant to judge at is a parameter),
// no repository, no I/O. Adherence is a report and an alert for the planner and never an input of the schedule
// rules, the generator or any assignment decision (ADR 0016); the schedule and rules packages do not import this
// one, and an architecture test keeps it so.
package adherence
