// Package kpistream makes a recorded stream of this service's own events, as a topic would hold it, and recomputes the KPIs
// from the stream the plain way: no use case, no store, no query of the projection, only the JSON of the messages and a few
// maps. A test replays the stream through the real consumer into a store and compares what the reports answer with
// Expected: if the projection and the recomputation ever differ, one of them is wrong, and the recomputation is short enough
// to read.
package kpistream

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"time"
)

// Type prefixes of the events this service publishes.
const (
	typePrefix   = "com.warehouse.wms.workforce-scheduling."
	schemaPrefix = "urn:warehouse:workforce-scheduling:events:"
)

// Sites the stream is made for, and the window and instant the recomputation is asked over.
const (
	SiteA = "WH1"
	SiteB = "WH2"
)

var (
	// From and To are the window the reports are compared over: January 2027.
	From = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	To   = time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)
	// AsOf is the instant the adherence reads as now: half the month has started.
	AsOf = time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
)

// Associates is how many associates the stream draws on, and their ids; a test looks for none of them in a report.
const Associates = 12

// AssociateID is the id of the nth associate of the stream.
func AssociateID(n int) string { return fmt.Sprintf("EMP-%04d", n) }

type builder struct {
	rng  *rand.Rand
	seed int64
	msgs [][]byte
	seq  int
}

func (b *builder) emit(entity, name, subject string, at time.Time, data map[string]any) {
	b.seq++
	m := map[string]any{
		"specversion": "1.0", "id": fmt.Sprintf("%08d-0000-4000-8000-%012d", b.seed, b.seq), "source": "/warehouse/workforce-scheduling",
		"type": typePrefix + entity + "." + name, "subject": subject, "datacontenttype": "application/json",
		"dataschema": schemaPrefix + name + ":v1", "time": at.Format(time.RFC3339), "data": data,
	}
	raw, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	b.msgs = append(b.msgs, raw)
}

func day(n int) time.Time { return From.AddDate(0, 0, n) }

// shiftID is the id of the nth shift of a stream: the streams of two seeds share no shift, so a topic that holds both reads as two
// independent rosters.
func shiftID(seed int64, n int) string {
	return fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-%012d", seed*100000+int64(n))
}

// Generate returns the messages of a stream of n scheduled shifts over January 2027 at two sites, every kind of event the KPIs are
// folded from, in an order a broker could deliver them in: each key's events in any order (a close before its acceptances), some
// delivered twice, and events of types the projection ignores in between. The same seed gives the same stream.
func Generate(seed int64, n int) [][]byte {
	b := &builder{rng: rand.New(rand.NewSource(seed)), seed: seed} //nolint:gosec // a seeded generator of test streams: the same seed must give the same stream, and nothing here is secret
	for _, site := range []string{SiteA, SiteB} {
		b.policies(site)
	}
	for i := 1; i <= n; i++ {
		b.shift(i)
	}
	// a type of this service no figure is folded from, and a type that does not exist yet
	b.emit("schedule", "SchedulePublished", "WH1/2027-01-01/2027-01-28", From, map[string]any{"site": SiteA, "from": "2027-01-01", "to": "2027-01-28", "version": 1, "assignment_count": 3, "occurred_at": From.Format(time.RFC3339)})
	b.emit("timeoff", "TimeOffApproved", "x", From, map[string]any{"site": SiteA})
	b.rng.Shuffle(len(b.msgs), func(i, j int) { b.msgs[i], b.msgs[j] = b.msgs[j], b.msgs[i] })
	for i := 0; i < len(b.msgs)/8; i++ {
		b.msgs = append(b.msgs, b.msgs[b.rng.Intn(len(b.msgs))])
	}
	b.rng.Shuffle(len(b.msgs), func(i, j int) { b.msgs[i], b.msgs[j] = b.msgs[j], b.msgs[i] })
	return b.msgs
}

func (b *builder) shift(i int) {
	site := SiteA
	if i%3 == 0 {
		site = SiteB
	}
	d, code, id := b.rng.Intn(31), fmt.Sprintf("S%d", b.rng.Intn(3)), shiftID(b.seed, i)
	at := day(d)
	shiftData := func(date time.Time, version int) map[string]any {
		return map[string]any{"scheduled_shift_id": id, "site": site, "shift_date": date.Format("2006-01-02"), "shift_code": code,
			"starts_at": date.Add(6 * time.Hour).Format(time.RFC3339), "ends_at": date.Add(14 * time.Hour).Format(time.RFC3339), "breaks": []any{}, "pattern_version": 1, "version": version}
	}
	b.emit("shift", "ShiftScheduled", id, at, shiftData(at, 1))
	version := 1
	if b.rng.Intn(5) == 0 { // rescheduled to another day: the highest version names the day
		version++
		d = b.rng.Intn(31)
		at = day(d)
		b.emit("shift", "ShiftScheduled", id, at, shiftData(at, version))
	}
	if b.rng.Intn(6) == 0 {
		version++
		data := shiftData(at, version)
		delete(data, "starts_at")
		delete(data, "ends_at")
		delete(data, "breaks")
		delete(data, "pattern_version")
		data["reason_code"] = "OTHER"
		b.emit("shift", "ShiftCancelled", id, at, data)
	}
	for _, path := range []string{"PICK", "PACK"} {
		if b.rng.Intn(4) == 0 {
			continue
		}
		for v := 1; v <= 1+b.rng.Intn(3); v++ {
			req, pub := b.rng.Intn(12), b.rng.Intn(14)
			b.emit("coverage", "CoverageEvaluated", site+"/"+id+"/"+path, at, map[string]any{"site": site, "scheduled_shift_id": id, "path_id": path,
				"required_heads": req, "scheduled_heads": pub, "counted_heads": min(req, pub), "version": v, "occurred_at": at.Format(time.RFC3339)})
			if b.rng.Intn(2) == 0 { // the alert is raised when the gap changes, so not at every version
				b.emit("coverage", "CoverageGapDetected", site+"/"+id+"/"+path, at, map[string]any{"site": site, "scheduled_shift_id": id, "path_id": path,
					"required_heads": req, "published_heads": pub, "gap_heads": max(0, req-pub), "required_version": v, "version": v, "occurred_at": at.Format(time.RFC3339)})
			}
		}
	}
	for a := 1; a <= b.rng.Intn(5); a++ {
		b.assignment(site, id, AssociateID(1+(i+a*5)%Associates), at)
	}
	for o := 0; o < b.rng.Intn(3); o++ {
		b.offer(site, id, fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5f-%06d%06d", b.seed*1000+int64(i), o), at)
	}
}

func (b *builder) assignment(site, shift, associate string, at time.Time) {
	start := at.Add(6 * time.Hour)
	events := 1 + b.rng.Intn(3)
	for v := 1; v <= events; v++ {
		name, present := "AssociateScheduled", v%2 == 1
		if !present {
			name = "AssociateUnscheduled"
		}
		// the length of the shift moves with the version: only the highest one is the assignment
		length := time.Duration(6+b.rng.Intn(7)) * time.Hour
		b.emit("schedule", name, site+"/2027-01-01/2027-01-31/"+associate, at, map[string]any{"site": site, "from": "2027-01-01", "to": "2027-01-31", "associate_id": associate,
			"scheduled_shift_id": shift, "shift_start": start.Format(time.RFC3339), "shift_end": start.Add(length).Format(time.RFC3339), "late": b.rng.Intn(3) == 0, "version": v, "occurred_at": at.Format(time.RFC3339)})
	}
	if b.rng.Intn(3) == 0 {
		for v := 1; v <= 1+b.rng.Intn(2); v++ {
			outcome := []string{"late", "no_show"}[b.rng.Intn(2)]
			b.emit("adherence", "ScheduleAdherenceMissed", site+"/"+shift+"/"+associate, at, map[string]any{"site": site, "scheduled_shift_id": shift, "associate_id": associate,
				"outcome": outcome, "scheduled_start": start.Format(time.RFC3339), "minutes_late": 7, "version": v, "occurred_at": at.Format(time.RFC3339)})
		}
	}
}

func (b *builder) offer(site, shift, offer string, at time.Time) {
	kind, offered, path := []string{"VET", "VTO"}[b.rng.Intn(2)], 1+b.rng.Intn(5), []string{"PICK", "PACK"}[b.rng.Intn(2)]
	accepted := b.rng.Intn(offered + 1)
	emit := func(name string, version, heads int, reason string) {
		data := map[string]any{"site": site, "flex_offer_id": offer, "scheduled_shift_id": shift, "path": path, "kind": kind, "heads_offered": offered,
			"heads_accepted": heads, "version": version, "occurred_at": at.Format(time.RFC3339)}
		if reason != "" {
			data["reason"] = reason
		}
		b.emit("flexoffer", name, site+"/"+shift+"/"+path, at, data)
	}
	emit("FlexOfferOpened", 1, 0, "")
	for h := 1; h <= accepted; h++ {
		emit("FlexOfferAccepted", 1+h, h, "")
	}
	switch {
	case accepted == offered:
		emit("FlexOfferClosed", accepted+2, accepted, "FILLED")
	case b.rng.Intn(2) == 0:
		emit("FlexOfferClosed", accepted+2, accepted, "GAP_CLOSED")
	}
}

// policies emits the versions of the work rules of a site, each with or without a regular shift: an assignment is read under the
// policy the projection held when the assignment arrived, so the order of the stream decides which assignments are counted.
func (b *builder) policies(site string) {
	for v := 1; v <= 1+b.rng.Intn(3); v++ {
		data := map[string]any{"site": site, "max_shift_minutes": 720, "min_rest_minutes": 660, "max_weekly_minutes": 2880, "max_consecutive_days": 6,
			"publish_notice_days": 7, "version": v, "occurred_at": From.Format(time.RFC3339)}
		if regular := []int{0, 360, 420, 480, 600}[b.rng.Intn(5)]; regular > 0 {
			data["regular_shift_minutes"] = regular
		}
		b.emit("workrulepolicy", "WorkRulePolicyChanged", site, From, data)
	}
}
