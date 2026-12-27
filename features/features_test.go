// Package features_test hosts the godog (Cucumber for Go) acceptance suite next to the .feature
// files it runs (no Go file lives at the repo root). It drives the REAL chi router over HTTP and the
// REAL use cases over the in-memory twin, wired the way cmd/api wires them over Postgres. The
// storage invariants the twin enforces are the ones the Postgres adapter proves in the repository
// contract suite.
package features_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"

	"github.com/cucumber/godog"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

// TestFeatures runs every Gherkin feature in this directory.
func TestFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: InitializeScenario,
		Options:             &godog.Options{Format: "pretty", Paths: []string{"."}, Strict: true, TestingT: t},
	}
	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run feature tests")
	}
}

// answer is the last HTTP answer.
type answer struct {
	status int
	header http.Header
	body   []byte
}

// world is the per-scenario state.
type world struct {
	clock   *memory.FixedClock
	handler http.Handler
	last    answer
	prev    answer
	shiftID string
	keys    int
	store   *memory.Store
	// profiles drives the work profile use cases over the same twin; err is the answer of the last
	// profile command and profile the profile it answered.
	profiles *usecases.ProfileService
	err      error
	profile  views.WorkProfileView
	// roster is the state of the roster scenarios, made on first use.
	roster *roster
	// timeOff is the state of the time off scenarios, made on first use.
	timeOff *timeOffState
	// flex is the state of the flex offer scenarios, made on first use.
	flex *flexState
	// closer closes the flex offers a labour plan leaves without support, wired as the composition wires it.
	closer *usecases.FlexCloser
	// plans is the state of the coverage scenarios, made on first use.
	plans *plans
	// attendance is the state of the adherence scenarios, made on first use.
	attendance *attendance
	// adherenceCfg is what the adherence was built with: the facts of the floor are collected unless the scenario says not.
	adherenceCfg adherence.Config
}

func newWorld(collecting bool) *world {
	cfg := adherence.DefaultConfig()
	cfg.FactsCollected = collecting
	store := memory.NewStore()
	clock := memory.NewFixedClock(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	closer := &usecases.FlexCloser{Offers: store.FlexOffers(), Events: store}
	svc := usecases.NewService(usecases.Deps{Patterns: store.Patterns(), Shifts: store.Shifts(), Rules: store.RulePolicies(), UoW: store, Clock: clock, Ids: memory.NewSeqIds(), Events: store, Flex: closer})
	profiles := usecases.NewProfileService(usecases.ProfileDeps{Profiles: store.Profiles(), UoW: store, Clock: clock, Events: store})
	ruleSvc := usecases.NewRulesService(usecases.RulesDeps{Rules: store.RulePolicies(), UoW: store, Clock: clock, Events: store})
	schedules := usecases.NewScheduleService(usecases.ScheduleDeps{
		Schedules: store.Schedules(), Roster: store.Roster(), Profiles: store.Profiles(), Rules: store.RulePolicies(), Availability: availability.NoTimeOff{},
		UoW: store, Clock: clock, Events: store, Coverage: store.Coverage(),
		Adherence: usecases.NewAdherenceProjector(store.Adherence(), store, cfg), Flex: closer,
	})
	flexOffers := usecases.NewFlexService(usecases.FlexDeps{
		Offers: store.FlexOffers(), Roster: store.Roster(), Finder: store.FlexSchedules(), Schedules: schedules, Closer: closer, UoW: store, Clock: clock, Ids: memory.NewSeqIds(),
	})
	timeOff := usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: store.TimeOff(), Roster: store.Roster(), UoW: store, Clock: clock, Ids: memory.NewSeqIds(), Events: store})
	proposals := usecases.NewProposalService(usecases.ProposalDeps{
		Snapshot: store, Reader: store.ProposalReader(), Schedules: store.Schedules(), Roster: store.Roster(), Profiles: store.Profiles(), Rules: store.RulePolicies(),
		Availability: availability.NoTimeOff{}, Strategy: usecases.GreedyStrategy{}, Clock: clock,
	})
	srv := &inboundhttp.Server{Service: svc, Profiles: profiles, Rules: ruleSvc, Schedules: schedules, TimeOff: timeOff, Flex: flexOffers, Coverage: usecases.NewCoverageService(store.CoverageReader()), Adherence: usecases.NewAdherenceService(store.AdherenceReader()), Proposals: proposals, Idempotency: store.Idempotency(), UoW: store, Now: clock.Now}
	return &world{closer: closer, clock: clock, store: store, profiles: profiles, handler: inboundhttp.NewRouter(srv), adherenceCfg: cfg}
}

func (w *world) send(method, path, key, body string) answer {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	w.handler.ServeHTTP(rec, req)
	w.prev = w.last
	w.last = answer{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes()}
	return w.last
}

// freshKey sends a request under a key no other request of the scenario used.
func (w *world) freshKey(method, path, body string) answer {
	w.keys++
	return w.send(method, path, fmt.Sprintf("scenario-key-%d", w.keys), body)
}

func (w *world) object() map[string]any {
	var m map[string]any
	if err := json.Unmarshal(w.last.body, &m); err != nil {
		return map[string]any{}
	}
	return m
}

func (w *world) problemSlug() string {
	typ, _ := w.object()["type"].(string)
	return typ[strings.LastIndex(typ, "/")+1:]
}

// InitializeScenario registers every step.
func InitializeScenario(sc *godog.ScenarioContext) {
	w := &world{}
	sc.Before(func(ctx context.Context, s *godog.Scenario) (context.Context, error) {
		collecting := true
		for _, tag := range s.Tags {
			if tag.Name == "@no-floor" { // a deployment that runs no attendance consumer
				collecting = false
			}
		}
		*w = *newWorld(collecting)
		return ctx, nil
	})
	registerSetup(sc, w)
	registerWhen(sc, w)
	registerThen(sc, w)
	registerEvents(sc, w)
	registerProfiles(sc, w)
	registerProfileEventSteps(sc, w)
	registerWorkRules(sc, w)
	registerRoster(sc, w)
	registerCoverage(sc, w)
	registerAdherence(sc, w)
	registerTimeOff(sc, w)
	registerFlexOffers(sc, w)
	registerProposal(sc, w)
}

func jsonBody(v any) string {
	b := &bytes.Buffer{}
	_ = json.NewEncoder(b).Encode(v)
	return b.String()
}
