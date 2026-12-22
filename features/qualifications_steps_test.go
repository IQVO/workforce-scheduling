package features_test

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cucumber/godog"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
)

// refusals names the domain refusals a scenario may expect.
var refusals = map[string]error{
	"qualification-expired":    profile.ErrQualificationExpired,
	"qualification-not-held":   profile.ErrQualificationNotHeld,
	"no-change":                profile.ErrNoChange,
	"engagement-end-required":  profile.ErrEngagementEndRequired,
	"engagement-end-forbidden": profile.ErrEngagementEndForbidden,
}

func (w *world) register(id, site, employment, end string) {
	w.profile, w.err = w.profiles.RegisterProfile(context.Background(), usecases.RegisterProfileCmd{
		AssociateId: id, ProfileContractSpec: usecases.ProfileContractSpec{
			HomeSite: site, Employment: employment, ContractedWeeklyMinutes: 2400, EngagementEndsOn: end,
		},
	})
}

func (w *world) grant(name, id, from, until string) {
	w.profile, w.err = w.profiles.GrantQualification(context.Background(), usecases.GrantQualificationCmd{
		AssociateId: id, Qualification: name, ValidFrom: from, ValidUntil: until,
	})
}

// mustSucceed fails a Given step whose command was refused.
func (w *world) mustSucceed() error {
	if w.err != nil {
		return fmt.Errorf("the setup command was refused: %w", w.err)
	}
	return nil
}

func registerProfileSetup(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^"([^"]*)" is registered as an employee of site "([^"]*)"$`, func(id, site string) error {
		w.register(id, site, "EMPLOYEE", "")
		return w.mustSucceed()
	})
	sc.Step(`^"([^"]*)" is granted to "([^"]*)" from "([^"]*)" to "([^"]*)"$`, func(name, id, from, until string) error {
		w.grant(name, id, from, until)
		return nil
	})
	sc.Step(`^"([^"]*)" is granted to "([^"]*)" from "([^"]*)" with no end$`, func(name, id, from string) error {
		w.grant(name, id, from, "")
		return nil
	})
}

func registerProfileWhen(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^"([^"]*)" is revoked from "([^"]*)"$`, func(name, id string) error {
		w.profile, w.err = w.profiles.RevokeQualification(context.Background(), id, name)
		return nil
	})
	sc.Step(`^"([^"]*)" is registered as an agency worker of site "([^"]*)" with no end date$`, func(id, site string) error {
		w.register(id, site, "AGENCY", "")
		return nil
	})
	sc.Step(`^"([^"]*)" is registered as an agency worker of site "([^"]*)" until "([^"]*)"$`, func(id, site, end string) error {
		w.register(id, site, "AGENCY", end)
		return w.mustSucceed()
	})
}

// qualifiedIds lists the associates holding the qualification on the day, as the use case serves them.
func (w *world) qualifiedIds(name, on string) ([]string, error) {
	page, err := w.profiles.ListQualified(context.Background(), usecases.QualifiedQuery{Qualification: name, On: on})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(page.Items))
	for _, v := range page.Items {
		ids = append(ids, v.AssociateId)
	}
	return ids, nil
}

func registerProfileThen(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^"([^"]*)" (does not hold|holds) "([^"]*)" on "([^"]*)"$`, func(id, verb, name, on string) error {
		ids, err := w.qualifiedIds(name, on)
		if err != nil {
			return err
		}
		held := false
		for _, got := range ids {
			held = held || got == id
		}
		if held != (verb == "holds") {
			return fmt.Errorf("%s %s %s on %s: qualified associates are %v", id, verb, name, on, ids)
		}
		return nil
	})
	sc.Step(`^the associates qualified for "([^"]*)" on "([^"]*)" are "([^"]*)"$`, func(name, on, want string) error {
		ids, err := w.qualifiedIds(name, on)
		if err != nil {
			return err
		}
		if got := strings.Join(ids, ", "); got != want {
			return fmt.Errorf("qualified on %s = %q, want %q", on, got, want)
		}
		return nil
	})
	sc.Step(`^the command is refused as "([^"]*)"$`, func(slug string) error {
		want, ok := refusals[slug]
		if !ok {
			return fmt.Errorf("unknown refusal %q", slug)
		}
		if !errors.Is(w.err, want) {
			return fmt.Errorf("error = %v, want %v", w.err, want)
		}
		return nil
	})
}

func registerProfileReads(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the profile of "([^"]*)" is at version (\d+)$`, func(id string, version int) error {
		v, err := w.profiles.GetProfile(context.Background(), id)
		if err != nil {
			return err
		}
		if v.Version != int64(version) {
			return fmt.Errorf("version = %d, want %d", v.Version, version)
		}
		return nil
	})
	sc.Step(`^the profile of "([^"]*)" still lists "([^"]*)"$`, func(id, name string) error {
		v, err := w.profiles.GetProfile(context.Background(), id)
		if err != nil {
			return err
		}
		for _, q := range v.Qualifications {
			if q.Name == name {
				return nil
			}
		}
		return fmt.Errorf("the profile lists %+v", v.Qualifications)
	})
	sc.Step(`^the profile of "([^"]*)" lists (\d+) qualifications?$`, func(id string, n int) error {
		v, err := w.profiles.GetProfile(context.Background(), id)
		if err != nil {
			return err
		}
		if len(v.Qualifications) != n {
			return fmt.Errorf("%d qualifications, want %d", len(v.Qualifications), n)
		}
		return nil
	})
	sc.Step(`^no profile exists for "([^"]*)"$`, func(id string) error {
		if _, err := w.profiles.GetProfile(context.Background(), id); err == nil {
			return fmt.Errorf("a profile exists for %s", id)
		}
		return nil
	})
}

func registerProfiles(sc *godog.ScenarioContext, w *world) {
	registerProfileSetup(sc, w)
	registerProfileWhen(sc, w)
	registerProfileThen(sc, w)
	registerProfileReads(sc, w)
}
