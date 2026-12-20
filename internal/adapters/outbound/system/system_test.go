package system_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
)

var (
	_ ports.Clock       = system.Clock{}
	_ ports.IdGenerator = (*system.IdGenerator)(nil)
)

func TestClockReadsTheWallClockInUTC(t *testing.T) {
	before := time.Now()
	got := system.Clock{}.Now()
	after := time.Now()
	if got.Before(before) || got.After(after) {
		t.Fatalf("Now() = %v, outside [%v, %v]", got, before, after)
	}
	if got.Location() != time.UTC {
		t.Fatalf("Now() is in %v, want UTC", got.Location())
	}
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

// A fixed clock and fixed random bytes give the one id the layout of RFC 9562 prescribes.
func TestIdLayoutFollowsRFC9562(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	random := bytes.NewReader([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	got := system.NewIdGeneratorFrom(fixedClock{at}, random).NewScheduledShiftId()
	ms := at.UnixMilli()
	wantPrefix := formatMillis(ms)
	if want := wantPrefix + "-7fff-bfff-ffffffffffff"; got.String() != want {
		t.Fatalf("id = %s, want %s", got, want)
	}
	zeros := system.NewIdGeneratorFrom(fixedClock{time.UnixMilli(0)}, bytes.NewReader(make([]byte, 10))).NewScheduledShiftId()
	if want := "00000000-0000-7000-8000-000000000000"; zeros.String() != want {
		t.Fatalf("id = %s, want %s", zeros, want)
	}
}

// formatMillis writes 48 bits as the first two groups of a UUID.
func formatMillis(ms int64) string {
	const hex = "0123456789abcdef"
	var sb strings.Builder
	for i := 11; i >= 0; i-- {
		sb.WriteByte(hex[(ms>>(4*i))&0xf])
		if i == 4 {
			sb.WriteByte('-')
		}
	}
	return sb.String()
}

// Real ids are canonical version 7 UUIDs and do not repeat. Ids minted inside one millisecond have
// no order among themselves; only ids of different milliseconds sort by time (next test).
func TestRealIdsAreValidAndUnique(t *testing.T) {
	g := system.NewIdGenerator()
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		id := g.NewScheduledShiftId()
		if !id.Valid() {
			t.Fatalf("%q is not a canonical lower-case version 7 uuid", id)
		}
		if seen[id.String()] {
			t.Fatalf("%s was minted twice", id)
		}
		seen[id.String()] = true
	}
}

func TestIdsOfLaterMillisecondsSortLater(t *testing.T) {
	var clock fixedClock
	g := system.NewIdGeneratorFrom(&clock, bytes.NewReader(bytes.Repeat([]byte{0}, 30)))
	clock.t = time.UnixMilli(1_800_000_000_000)
	first := g.NewScheduledShiftId()
	clock = fixedClock{t: time.UnixMilli(1_800_000_000_001)}
	second := g.NewScheduledShiftId()
	if first.String() >= second.String() {
		t.Fatalf("%s must sort before %s", first, second)
	}
}

func TestAnIdGeneratorWithoutEntropyPanics(t *testing.T) {
	g := system.NewIdGeneratorFrom(fixedClock{time.Now()}, iotest.ErrReader(errors.New("no entropy")))
	defer func() {
		r := recover()
		msg, _ := r.(string)
		if want := "system: no entropy for a scheduled shift id: no entropy"; msg != want {
			t.Fatalf("panic = %v, want %q", r, want)
		}
	}()
	g.NewScheduledShiftId()
	t.Fatal("NewScheduledShiftId did not panic")
}
