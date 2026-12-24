package composition

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// The environment variables that hold the three tolerances of the adherence (ADR 0016). They are read by every binary
// that can publish or amend a roster (cmd/api and cmd/mcp), so the rows of one deployment are judged by one rule.
const (
	EnvLateGrace           = "ATTENDANCE_LATE_GRACE"
	EnvNoShowAfter         = "ATTENDANCE_NO_SHOW_AFTER"
	EnvEarlyLeaveTolerance = "ATTENDANCE_EARLY_LEAVE_TOLERANCE"
	// EnvConsumerGroup is the group of the attendance consumer. cmd/api reads it to start the consumer and the sweeper;
	// every binary that judges reads it for one thing only: whether the facts of the floor are collected at all.
	EnvConsumerGroup = "ATTENDANCE_CONSUMER_GROUP"
)

// groupName is what a consumer group may be called: the characters that are safe in a Kafka group id, in a log line and
// in a chart value.
var groupName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,255}$`)

// AdherenceConfig reads ATTENDANCE_CONSUMER_GROUP (a name of [A-Za-z0-9._-], surrounding blanks cut) for the one thing the
// judgement needs of it: with no group no attendance is collected, so the absence of a start proves nothing and no row is
// ever judged a no show (adherence.Config.FactsCollected). It reads the three tolerances, each a Go duration from 0 to 8 hours (the no show limit above 0 and not below
// the late grace), with the defaults of adherence.DefaultConfig for a variable that is empty. Every problem found is
// returned, joined, naming the variable.
func AdherenceConfig(getenv func(string) string) (adherence.Config, error) {
	cfg := adherence.DefaultConfig()
	var errs []error
	if group := strings.TrimSpace(getenv(EnvConsumerGroup)); group != "" {
		if groupName.MatchString(group) {
			cfg.FactsCollected = true
		} else {
			errs = append(errs, fmt.Errorf("%s must be 1 to 255 characters of A-Z a-z 0-9 . _ -, got %q", EnvConsumerGroup, group))
		}
	}
	for _, v := range []struct {
		name string
		into *time.Duration
	}{{EnvLateGrace, &cfg.LateGrace}, {EnvNoShowAfter, &cfg.NoShowAfter}, {EnvEarlyLeaveTolerance, &cfg.EarlyLeaveTolerance}} {
		raw := getenv(v.name)
		if raw == "" {
			continue
		}
		d, err := time.ParseDuration(raw)
		if err != nil || d < 0 || d > adherence.MaxGrace() {
			errs = append(errs, fmt.Errorf("%s must be a Go duration from 0s to %s, got %q", v.name, adherence.MaxGrace(), raw))
			continue
		}
		*v.into = d
	}
	if len(errs) == 0 && cfg.NoShowAfter <= 0 {
		errs = append(errs, fmt.Errorf("%s must be above 0s, got %s", EnvNoShowAfter, cfg.NoShowAfter))
	}
	if len(errs) == 0 && cfg.NoShowAfter < cfg.LateGrace {
		errs = append(errs, fmt.Errorf("%s (%s) must not be below %s (%s)", EnvNoShowAfter, cfg.NoShowAfter, EnvLateGrace, cfg.LateGrace))
	}
	if err := errors.Join(errs...); err != nil {
		return adherence.Config{}, err
	}
	return cfg, nil
}
