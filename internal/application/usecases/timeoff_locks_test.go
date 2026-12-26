package usecases_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// logRoster records, in order, the calls of a command to the roster facts that matter to the one order between an approval
// and an assignment: the lock of the associates, and the two reads that rest on it.
type logRoster struct {
	ports.RosterFacts
	log *[]string
}

func (l logRoster) LockAssociates(ctx context.Context, who []shared.AssociateId) error {
	names := make([]string, 0, len(who))
	for _, w := range who {
		names = append(names, w.String())
	}
	slices.Sort(names)
	*l.log = append(*l.log, "lock:"+strings.Join(names, ","))
	return l.RosterFacts.LockAssociates(ctx, who)
}

func (l logRoster) LockForPublication(ctx context.Context) error {
	*l.log = append(*l.log, "lock:decisions-shared")
	return l.RosterFacts.LockForPublication(ctx)
}

func (l logRoster) LockForApproval(ctx context.Context) error {
	*l.log = append(*l.log, "lock:decisions-exclusive")
	return l.RosterFacts.LockForApproval(ctx)
}

func (l logRoster) ApprovedTimeOff(ctx context.Context, who []shared.AssociateId, from, to time.Time) (map[shared.AssociateId][]schedule.Window, error) {
	*l.log = append(*l.log, "approved-time-off")
	return l.RosterFacts.ApprovedTimeOff(ctx, who, from, to)
}

func (l logRoster) PublishedAssignments(ctx context.Context, who shared.AssociateId, w timeoff.Window, limit int) ([]timeoff.AssignmentRef, int, error) {
	*l.log = append(*l.log, "published-assignments")
	return l.RosterFacts.PublishedAssignments(ctx, who, w, limit)
}

// An approval takes the lock of the associate, then the lock of the decisions exclusively, before it reads the published
// assignments, in that order always (it is the order the deadlock argument of ADR 0018 rests on), and a decision that the
// state refuses takes no lock at all.
func TestAnApprovalLocksTheAssociateBeforeItReadsThePublishedAssignments(t *testing.T) {
	e, _ := ready(t)
	var log []string
	off := usecases.NewTimeOffService(usecases.TimeOffDeps{
		Requests: e.store.TimeOff(), Roster: logRoster{e.store.Roster(), &log}, UoW: e.store, Clock: e.clock, Ids: memory.NewSeqIds(), Events: e.store,
	})
	v, err := off.RequestTimeOff(context.Background(), dayOff("A1"))
	must(t, err)
	if len(log) != 0 {
		t.Fatalf("a request called the roster: %v", log)
	}
	if _, err := off.ApproveTimeOff(context.Background(), v.Id); err != nil {
		t.Fatal(err)
	}
	if want := []string{"lock:A1", "lock:decisions-exclusive", "published-assignments"}; !slices.Equal(log, want) {
		t.Fatalf("an approval called %v, want %v", log, want)
	}
	log = nil
	if _, err := off.ApproveTimeOff(context.Background(), v.Id); err == nil {
		t.Fatal("a second approval was accepted")
	}
	if len(log) != 0 {
		t.Fatalf("an approval the state refuses took the lock and read the roster: %v", log)
	}
}

// An assignment locks its associate before it reads the facts, and a publication takes the one shared lock of the decisions,
// and no lock for each associate, before it does, so each reads what an approval that went first wrote.
func TestAnAssignmentAndAPublicationLockTheirAssociatesBeforeTheyReadTheTimeOff(t *testing.T) {
	var log []string
	e := newSchedEnvWith(t, func(d *usecases.ScheduleDeps) { d.Roster = logRoster{d.Roster, &log} })
	e.person("A1", "WH1")
	e.person("A2", "WH1")
	e.policy(func(*usecases.SetWorkRulesCmd) {})
	e.open(ref)
	mon, tue := e.shift("WH1", "MON", "2026-12-28", "08:00", "16:00"), e.shift("WH1", "TUE", "2026-12-29", "08:00", "16:00")
	log = nil
	e.mustAssign(ref, "A1", mon)
	if lock, read := slices.Index(log, "lock:A1"), slices.Index(log, "approved-time-off"); lock != 0 || read < 1 {
		t.Fatalf("an assignment called %v: the lock must come first, and the time off must be read", log)
	}
	e.mustAssign(ref, "A2", tue)
	log = nil
	if _, err := e.publish(ref); err != nil {
		t.Fatal(err)
	}
	if lock, read := slices.Index(log, "lock:decisions-shared"), slices.Index(log, "approved-time-off"); lock != 0 || read < 1 {
		t.Fatalf("a publication called %v: it must take the shared lock of the decisions before it reads the time off", log)
	}
	if n := slices.IndexFunc(log, func(call string) bool { return strings.HasPrefix(call, "lock:A") || call == "lock:decisions-exclusive" }); n >= 0 {
		t.Fatalf("a publication called %v: it takes the shared lock only, no lock for an associate and none exclusive", log)
	}
}
