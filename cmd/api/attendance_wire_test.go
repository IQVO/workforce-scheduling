package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
	"github.com/claudioed/workforce-scheduling/internal/application/housekeeping"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

var baseEnv = map[string]string{"DATABASE_URL": "postgres://db", "KAFKA_BROKERS": "k:9092"}

func envWith(extra map[string]string) func(string) string {
	m := map[string]string{}
	for k, v := range baseEnv {
		m[k] = v
	}
	for k, v := range extra {
		m[k] = v
	}
	return env(m)
}

// The attendance consumer is off unless a group is set (trimmed), the sweeper runs every minute unless told otherwise, and
// the three tolerances are the defaults of the domain.
func TestLoadConfigDefaultsOfTheAdherence(t *testing.T) {
	cfg, err := loadConfig(env(baseEnv))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.attendanceGroup != "" || cfg.sweepInterval != time.Minute || cfg.adherence != adherence.DefaultConfig() {
		t.Fatalf("defaults = group %q, sweep %v, adherence %+v", cfg.attendanceGroup, cfg.sweepInterval, cfg.adherence)
	}
}

func TestLoadConfigReadsTheAttendanceVariables(t *testing.T) {
	for raw, want := range map[string]string{" workforce-scheduling-attendance ": "workforce-scheduling-attendance", "": "", "   ": ""} {
		cfg, err := loadConfig(envWith(map[string]string{"ATTENDANCE_CONSUMER_GROUP": raw}))
		if err != nil || cfg.attendanceGroup != want {
			t.Errorf("group %q = %q, %v; want %q", raw, cfg.attendanceGroup, err, want)
		}
	}
	cfg, err := loadConfig(envWith(map[string]string{
		"ATTENDANCE_SWEEP_INTERVAL": "30s", "ATTENDANCE_LATE_GRACE": "5m", "ATTENDANCE_NO_SHOW_AFTER": "90m", "ATTENDANCE_EARLY_LEAVE_TOLERANCE": "20m",
	}))
	if err != nil || cfg.sweepInterval != 30*time.Second || cfg.adherence.LateGrace != 5*time.Minute || cfg.adherence.NoShowAfter != 90*time.Minute || cfg.adherence.EarlyLeaveTolerance != 20*time.Minute {
		t.Fatalf("config = %+v, %v", cfg, err)
	}
}

func TestTheSweepIntervalBounds(t *testing.T) {
	for raw, ok := range map[string]bool{"": true, "0s": true, "1s": true, "1m": true, "999ms": false, "1ms": false, "1ns": false, "24h": true, "24h1s": false, "-1s": false, "60": false, "x": false} {
		_, err := loadConfig(envWith(map[string]string{"ATTENDANCE_SWEEP_INTERVAL": raw}))
		if (err == nil) != ok {
			t.Errorf("ATTENDANCE_SWEEP_INTERVAL=%q: %v, ok want %v", raw, err, ok)
		}
		if err != nil && !strings.Contains(err.Error(), "ATTENDANCE_SWEEP_INTERVAL") {
			t.Errorf("%q: the error does not name the variable: %v", raw, err)
		}
	}
	cfg, _ := loadConfig(envWith(map[string]string{"ATTENDANCE_SWEEP_INTERVAL": "0s"}))
	if cfg.sweepInterval != 0 {
		t.Fatalf("0s must switch the sweeper off, got %v", cfg.sweepInterval)
	}
}

func TestTheToleranceVariablesAreNamedWhenTheyBreak(t *testing.T) {
	_, err := loadConfig(envWith(map[string]string{"ATTENDANCE_LATE_GRACE": "x", "ATTENDANCE_NO_SHOW_AFTER": "y", "ATTENDANCE_EARLY_LEAVE_TOLERANCE": "z", "ATTENDANCE_SWEEP_INTERVAL": "w"}))
	for _, name := range []string{"ATTENDANCE_LATE_GRACE", "ATTENDANCE_NO_SHOW_AFTER", "ATTENDANCE_EARLY_LEAVE_TOLERANCE", "ATTENDANCE_SWEEP_INTERVAL"} {
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("error = %v, want %s named", err, name)
		}
	}
}

func TestTheAttendanceConsumerIsOffUnlessAGroupIsSet(t *testing.T) {
	if c := newAttendanceConsumer(config{kafkaBrokers: []string{"k:9092"}}, &usecases.RecordAttendance{}, nil, nil); c != nil {
		t.Fatal("a consumer was built without ATTENDANCE_CONSUMER_GROUP")
	}
	c := newAttendanceConsumer(config{kafkaBrokers: []string{"k:9092"}, attendanceGroup: "g"}, &usecases.RecordAttendance{}, nil, nil)
	if c == nil || c.Group() != "g" {
		t.Fatalf("consumer = %v, want one in group g", c)
	}
}

// The sweeper exists only beside the consumer: with no group and an interval it would judge every published assignment a no
// show, and with a group and an interval of 0 it is off by choice.
func TestTheSweeperIsBuiltOnlyWhenTheGroupIsSetAndTheIntervalIsNotZero(t *testing.T) {
	metrics, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		cfg  config
		want bool
	}{
		"no group, the default interval": {config{sweepInterval: time.Minute}, false},
		"no group, an hour":              {config{sweepInterval: time.Hour}, false},
		"a group, an interval of 0":      {config{attendanceGroup: "g"}, false},
		"a group and an interval":        {config{attendanceGroup: "g", sweepInterval: time.Minute}, true},
	} {
		s := newSweeper(c.cfg, &passHeld{}, metrics, nil)
		if (s != nil) != c.want {
			t.Errorf("%s: sweeper built = %v, want %v", name, s != nil, c.want)
		}
		if s != nil && s.Bound == nil {
			t.Errorf("%s: the sweeper logs the text of an error nothing bounds", name)
		}
	}
	// and through the whole configuration of a process that sets nothing
	cfg, err := loadConfig(env(baseEnv))
	if err != nil || newSweeper(cfg, &passHeld{}, metrics, nil) != nil || cfg.adherence.FactsCollected {
		t.Fatalf("a process with no attendance variable builds a sweeper or judges absences: %+v %v", cfg.adherence, err)
	}
	cfg, err = loadConfig(envWith(map[string]string{"ATTENDANCE_CONSUMER_GROUP": "g"}))
	if err != nil || newSweeper(cfg, &passHeld{}, metrics, nil) == nil || !cfg.adherence.FactsCollected {
		t.Fatalf("a group builds the sweeper and the flag: %+v %v", cfg.adherence, err)
	}
}

// A pass drains for half of the interval: the next one is not due before it ends.
func TestAPassMayDrainForHalfTheInterval(t *testing.T) {
	for in, want := range map[time.Duration]time.Duration{time.Minute: 30 * time.Second, time.Second: 500 * time.Millisecond, 24 * time.Hour: 12 * time.Hour, 0: 0} {
		if got := sweepBudget(config{sweepInterval: in}); got != want {
			t.Errorf("interval %s: budget %s, want %s", in, got, want)
		}
	}
}

// The group is a name: anything else is a boot error naming the variable (a line break would forge a log line, a blank would
// join a group nobody meant).
func TestTheAttendanceGroupMustBeAName(t *testing.T) {
	for raw, ok := range map[string]bool{"g": true, "workforce-scheduling-attendance": true, "a.b_c-D9": true, "a b": false, "g\nx": false, "g\rx": false, " g\r\n": true, "a/b": false, "é": false, "a,b": false} {
		_, err := loadConfig(envWith(map[string]string{"ATTENDANCE_CONSUMER_GROUP": raw}))
		if (err == nil) != ok || (err != nil && !strings.Contains(err.Error(), "ATTENDANCE_CONSUMER_GROUP")) {
			t.Errorf("group %q: %v, ok want %v", raw, err, ok)
		}
	}
}

type passHeld struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *passHeld) Pass(context.Context) (int, error) {
	if p.started == nil {
		return 0, nil
	}
	p.once.Do(func() { close(p.started) })
	<-p.release
	return 0, nil
}

// Stopping the sweeper waits for the pass in flight: the pool must not close under it.
func TestStoppingTheSweeperWaitsForThePassInFlight(t *testing.T) {
	p := &passHeld{started: make(chan struct{}), release: make(chan struct{})}
	stop := startSweeper(context.Background(), &housekeeping.AdherenceSweeper{Sweep: p}, time.Hour)
	<-p.started
	returned := make(chan struct{})
	go func() { stop(); close(returned) }()
	select {
	case <-returned:
		t.Fatal("stop returned while a pass was still in flight")
	case <-time.After(100 * time.Millisecond): // the same bound the purger's test gives the negative
	}
	close(p.release)
	select {
	case <-returned:
	case <-time.After(10 * time.Second):
		t.Fatal("stop did not return after the pass ended")
	}
}

// The attendance consumer is counted on a series of its own and says which consumer ended.
func TestTheAttendanceSupervisionCountsLogsAndExitsForReal(t *testing.T) {
	metrics, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	sup := superviseAttendance(logger, metrics)
	sup.stopped()
	rec := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "workforce_scheduling_attendance_consumer_stopped_total 1\n") || !strings.Contains(body, "workforce_scheduling_labour_plan_consumer_stopped_total 0\n") {
		t.Fatalf("the stop did not reach its own series:\n%.400s", body)
	}
	if sup.logger != logger || reflect.ValueOf(sup.exit).Pointer() != reflect.ValueOf(os.Exit).Pointer() || sup.name != "attendance" {
		t.Fatal("the supervision does not log through the process logger, leave through os.Exit and name its consumer")
	}
	if got := superviseConsumer(logger, metrics).name; got != "labour plan" {
		t.Fatalf("the labour plan supervision names itself %q", got)
	}
}
