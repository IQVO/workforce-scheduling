package kafka

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	segmentio "github.com/segmentio/kafka-go"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// No line the consumer logs, whatever became of the message, carries an associate id, a shift id or the text of the database
// error (ADR 0017): a poison message, a retried failure, a rebalance.
func TestTheKPIConsumerLogsNoAssociateNoShiftAndNoDatabaseText(t *testing.T) {
	h := newKPIHarness(t)
	// what Postgres says of a refusal quotes the values of the row, the associate included
	secret := &pgconn.PgError{Code: "57014", Message: "secret-db-detail: duplicate key (associate_id)=(EMP-2001)"}
	h.build(&stubApplier{errs: []error{fmt.Errorf("apply: %w", secret)}, next: &usecases.ProjectKPI{Store: h.store}})
	poison := edited(t, golden(t, "associate_scheduled_late"), nil, func(d map[string]any) { d["shift_start"] = "EMP-2001 is not an instant" })
	err := h.run(fetchStep{msg: kpiMsg(poison)}, fetchStep{err: segmentio.RebalanceInProgress}, fetchStep{msg: kpiMsg(golden(t, "associate_scheduled_late"))})
	if err != nil {
		t.Fatal(err)
	}
	logs := h.logs.String()
	if !strings.Contains(logs, "dead-letter") || !strings.Contains(logs, "retrying") || !strings.Contains(logs, "rebalancing") {
		t.Fatalf("the flows did not all log, the test proves nothing:\n%s", logs)
	}
	for _, leak := range []string{"EMP-2001", "A-1001", string(goldenShift), "0194f3c2", "secret-db-detail", "duplicate key"} {
		if strings.Contains(logs, leak) {
			t.Errorf("the logs carry %q:\n%s", leak, logs)
		}
	}
}

// FuzzDecodeKPI feeds the decoder what a broker could hold: a message is either refused with a reason that names the contract,
// or ignored, or decoded into an id, a time and a fact the use case can judge; it never panics.
func FuzzDecodeKPI(f *testing.F) {
	for _, name := range []string{"shift_scheduled", "shift_cancelled", "associate_scheduled_late", "associate_unscheduled", "coverage_gap_opened", "coverage_evaluated_partial", "work_rules_regular_shift",
		"adherence_missed_late", "flex_offer_opened", "flex_offer_filled", "schedule_published"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "outbound", "events", "testdata", name+".golden.json"))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(bytes.TrimSpace(raw))
	}
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"specversion":"1.0"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		m, err := decodeKPI(raw)
		switch {
		case err != nil && m != nil:
			t.Fatal("a message is both refused and decoded")
		case err != nil:
			if !errors.Is(err, kpi.ErrInvalidFact) && !errors.Is(err, cloudevents.ErrNotCloudEvent) {
				t.Fatalf("a refusal that names no contract: %v", err)
			}
		case m != nil:
			if m.event.ID == "" || m.event.Time.IsZero() || m.fact == nil {
				t.Fatalf("a decoded message with no id, time or fact: %+v", m)
			}
			_ = m.fact.Validate()
		}
	})
}
