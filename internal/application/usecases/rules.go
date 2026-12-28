package usecases

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RulesDeps are the ports a RulesService drives.
type RulesDeps struct {
	Rules  ports.RulePolicyRepo
	UoW    ports.UnitOfWork
	Clock  ports.Clock
	Events ports.EventSink
}

// RulesService holds the use cases of the work rule policy of a site: set it (define it the first
// time, replace it after), read it and list the policies. A command reads the clock once, runs in
// one unit of work, loads the policy under lock, calls the aggregate, saves it and appends the
// event it raised in the same unit; a command the aggregate refuses saves nothing and appends
// nothing. A policy is replaced, never removed. Queries return views, never domain types.
type RulesService struct{ d RulesDeps }

// NewRulesService returns a RulesService over the ports.
func NewRulesService(d RulesDeps) *RulesService { return &RulesService{d: d} }

// SetWorkRulesCmd sets the five values of a site's policy.
type SetWorkRulesCmd struct {
	Site               string
	MaxShiftMinutes    int
	MinRestMinutes     int
	MaxWeeklyMinutes   int
	MaxConsecutiveDays int
	PublishNoticeDays  int
	// RegularShiftMinutes is optional: zero leaves the site without a regular shift.
	RegularShiftMinutes int
}

func (c SetWorkRulesCmd) rules() rules.Rules {
	return rules.Rules{
		MaxShiftMinutes: c.MaxShiftMinutes, MinRestMinutes: c.MinRestMinutes, MaxWeeklyMinutes: c.MaxWeeklyMinutes,
		MaxConsecutiveDays: c.MaxConsecutiveDays, PublishNoticeDays: c.PublishNoticeDays,
		RegularShiftMinutes: c.RegularShiftMinutes,
	}
}

// RulesQuery pages the listing of policies: Limit is 1..MaxListLimit (0 means DefaultListLimit) and
// Cursor is the NextCursor of the previous page.
type RulesQuery struct {
	Limit  int
	Cursor string
}

// ErrRulesNotFound is the miss of a work rule policy. It is also ports.ErrNotFound (errors.Is is
// true for both), so a caller that must tell a policy from a pattern, a shift or a profile, as the
// REST adapter does, can.
var ErrRulesNotFound = errors.New("no such work rule policy")

type rulesMissing struct{ site shared.SiteCode }

func (e rulesMissing) Error() string {
	return "work rules of site " + e.site.String() + " were not found"
}

// Unwrap lets errors.Is find both sentinels.
func (e rulesMissing) Unwrap() []error { return []error{ErrRulesNotFound, ports.ErrNotFound} }

// SetWorkRules defines the policy of a site when it has none and replaces it when it has one, in
// one unit of work. created says which of the two happened. Rules equal to the stored ones are
// rules.ErrNoChange. A first definition that loses the race to another one (the row appears between
// its read and its insert) is applied once more as a change: a request is a full replacement, so
// running after the winner is a valid order, and its answer is 200 or ErrNoChange. Only when that
// second unit also loses is the answer shared.ErrConcurrentUpdate.
func (s *RulesService) SetWorkRules(ctx context.Context, cmd SetWorkRulesCmd) (views.WorkRulesView, bool, error) {
	site, err := shared.NewSiteCode(cmd.Site)
	if err != nil {
		return views.WorkRulesView{}, false, err
	}
	now := s.d.Clock.Now()
	v, created, err := s.setOnce(ctx, site, cmd, now)
	if errors.Is(err, rules.ErrPolicyExists) {
		v, created, err = s.setOnce(ctx, site, cmd, now)
		if errors.Is(err, rules.ErrPolicyExists) {
			err = rules.ErrConcurrentUpdate
		}
	}
	if err != nil {
		return views.WorkRulesView{}, false, err
	}
	return v, created, nil
}

// setOnce is one unit of work of SetWorkRules. A lost first definition ends it in rules.ErrPolicyExists,
// with nothing saved or appended.
func (s *RulesService) setOnce(ctx context.Context, site shared.SiteCode, cmd SetWorkRulesCmd, now time.Time) (v views.WorkRulesView, created bool, err error) {
	err = s.d.UoW.Do(ctx, func(ctx context.Context) error {
		created = false // a retried unit starts over
		p, err := s.d.Rules.GetForUpdate(ctx, site)
		var loaded int64
		switch {
		case errors.Is(err, ports.ErrNotFound):
			created = true
			p, err = rules.Define(site, cmd.rules(), now)
		case err != nil:
			return err
		default:
			loaded = int64(p.Version())
			err = p.Change(cmd.rules(), now)
		}
		if err != nil {
			return err
		}
		v = toRulesView(p)
		return s.save(ctx, p, loaded)
	})
	return v, created, err
}

// save saves the policy over the version the caller loaded (0 for a new one) and appends the event
// it raised, both inside the caller's unit of work. rules.ErrPolicyExists, the lost first definition,
// is returned as it is for SetWorkRules to decide.
func (s *RulesService) save(ctx context.Context, p *rules.WorkRulePolicy, loaded int64) error {
	if err := s.d.Rules.Save(ctx, p, loaded); err != nil {
		return err
	}
	evs := make([]calendar.Event, 0, 1)
	for _, ev := range p.PullEvents() {
		evs = append(evs, ev)
	}
	return s.d.Events.Append(ctx, evs...)
}

// GetWorkRules returns the policy of a site, or ErrRulesNotFound.
func (s *RulesService) GetWorkRules(ctx context.Context, site string) (views.WorkRulesView, error) {
	st, err := shared.NewSiteCode(site)
	if err != nil {
		return views.WorkRulesView{}, err
	}
	p, err := s.d.Rules.Get(ctx, st)
	if errors.Is(err, ports.ErrNotFound) {
		return views.WorkRulesView{}, rulesMissing{site: st}
	}
	if err != nil {
		return views.WorkRulesView{}, err
	}
	return toRulesView(p), nil
}

// ListWorkRules serves one keyset page ordered by site (bytewise) ascending, strictly after the
// opaque cursor of the query.
func (s *RulesService) ListWorkRules(ctx context.Context, q RulesQuery) (views.WorkRulesPage, error) {
	n, err := listLimit(q.Limit)
	if err != nil {
		return views.WorkRulesPage{}, err
	}
	after, err := decodeRulesCursor(q.Cursor)
	if err != nil {
		return views.WorkRulesPage{}, err
	}
	rows, err := s.d.Rules.List(ctx, repository.RulePolicyFilter{After: after, Limit: n + 1})
	if err != nil {
		return views.WorkRulesPage{}, err
	}
	page := views.WorkRulesPage{Items: make([]views.WorkRulesView, 0, min(n, len(rows)))}
	for i, p := range rows {
		if i == n {
			page.NextCursor = encodeRulesCursor(rows[n-1].Site())
			break
		}
		page.Items = append(page.Items, toRulesView(p))
	}
	return page, nil
}

func toRulesView(p *rules.WorkRulePolicy) views.WorkRulesView {
	r := p.Rules()
	return views.WorkRulesView{
		Site: p.Site().String(), MaxShiftMinutes: r.MaxShiftMinutes, MinRestMinutes: r.MinRestMinutes,
		MaxWeeklyMinutes: r.MaxWeeklyMinutes, MaxConsecutiveDays: r.MaxConsecutiveDays, PublishNoticeDays: r.PublishNoticeDays,
		RegularShiftMinutes: r.RegularShiftMinutes, Version: int64(p.Version()), DefinedAt: p.DefinedAt().UTC().Format(time.RFC3339), UpdatedAt: p.UpdatedAt().UTC().Format(time.RFC3339),
	}
}

type rulesCursorToken struct {
	Site string `json:"s"`
}

func encodeRulesCursor(site shared.SiteCode) string {
	raw, _ := json.Marshal(rulesCursorToken{Site: site.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeRulesCursor(cursor string) (shared.SiteCode, error) {
	if cursor == "" {
		return "", nil
	}
	bad := fmt.Errorf("%w: cursor is not a valid page token", ErrInvalidListQuery)
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", bad
	}
	var tok rulesCursorToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return "", bad
	}
	site := shared.SiteCode(tok.Site)
	if !site.Valid() {
		return "", bad
	}
	return site, nil
}
