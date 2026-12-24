package events_test

import (
	"context"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
)

// The qualification schemas are not vacuous either: a payload that loses a required field, is not of the right type or length, or carries the wrong type or schema is
// refused, and a grant without valid_until (a qualification that does not expire) is accepted.
func TestTheAsyncAPISchemasRefuseABrokenQualificationPayload(t *testing.T) {
	spec := loadAsyncSpec(t)
	evs := qualificationEvents(t)
	grant, err := events.Encoder{}.Encode(context.Background(), evs[0])
	check(t, err)
	open, err := events.Encoder{}.Encode(context.Background(), evs[1])
	check(t, err)
	revoke, err := events.Encoder{}.Encode(context.Background(), evs[3])
	check(t, err)
	mutate := func(m events.Message, f func(env, data map[string]any)) any {
		v := asJSONValue(t, m.Value).(map[string]any)
		f(v, v["data"].(map[string]any))
		return v
	}
	granted, revoked := validator(t, spec, "QualificationGrantedEvent"), validator(t, spec, "QualificationRevokedEvent")
	for name, v := range map[string]any{
		"no associate":       mutate(grant, func(_, d map[string]any) { delete(d, "associate_id") }),
		"no qualification":   mutate(grant, func(_, d map[string]any) { delete(d, "qualification") }),
		"no valid_from":      mutate(grant, func(_, d map[string]any) { delete(d, "valid_from") }),
		"no version":         mutate(grant, func(_, d map[string]any) { delete(d, "version") }),
		"no occurred_at":     mutate(grant, func(_, d map[string]any) { delete(d, "occurred_at") }),
		"version as text":    mutate(grant, func(_, d map[string]any) { d["version"] = "2" }),
		"version 1":          mutate(grant, func(_, d map[string]any) { d["version"] = 1 }),
		"a name of 65 bytes": mutate(grant, func(_, d map[string]any) { d["qualification"] = strings.Repeat("n", 65) }),
		"an empty name":      mutate(grant, func(_, d map[string]any) { d["qualification"] = "" }),
		"the revoke's type": mutate(grant, func(e, _ map[string]any) {
			e["type"] = "com.warehouse.wms.workforce-scheduling.associate.QualificationRevoked"
		}),
		"the shift entity": mutate(grant, func(e, _ map[string]any) {
			e["type"] = "com.warehouse.wms.workforce-scheduling.shift.QualificationGranted"
		}),
		"foreign schema": mutate(grant, func(e, _ map[string]any) {
			e["dataschema"] = "urn:warehouse:workforce-scheduling:events:QualificationGranted:v2"
		}),
		"no subject":         mutate(grant, func(e, _ map[string]any) { delete(e, "subject") }),
		"an associate of 65": mutate(grant, func(_, d map[string]any) { d["associate_id"] = strings.Repeat("a", 65) }),
	} {
		if err := granted(v); err == nil {
			t.Errorf("grant, %s: the schema accepted a broken payload", name)
		}
	}
	for name, v := range map[string]any{
		"no qualification": mutate(revoke, func(_, d map[string]any) { delete(d, "qualification") }),
		"no version":       mutate(revoke, func(_, d map[string]any) { delete(d, "version") }),
		"no occurred_at":   mutate(revoke, func(_, d map[string]any) { delete(d, "occurred_at") }),
		"the grant's type": mutate(revoke, func(e, _ map[string]any) {
			e["type"] = "com.warehouse.wms.workforce-scheduling.associate.QualificationGranted"
		}),
	} {
		if err := revoked(v); err == nil {
			t.Errorf("revoke, %s: the schema accepted a broken payload", name)
		}
	}
	if err := granted(asJSONValue(t, open.Value)); err != nil {
		t.Fatalf("a grant that does not expire is refused: %v", err)
	}
	for _, d := range []map[string]any{asJSONValue(t, grant.Value).(map[string]any)["data"].(map[string]any), asJSONValue(t, open.Value).(map[string]any)["data"].(map[string]any)} {
		if _, has := d["valid_until"]; has == (d["qualification"] == "Pick-Ünï") {
			t.Fatalf("valid_until must be present exactly for the qualification with a window: %v", d)
		}
	}
	if d := asJSONValue(t, revoke.Value).(map[string]any)["data"].(map[string]any); d["valid_from"] != nil || d["valid_until"] != nil {
		t.Fatalf("a revoke carries a window: %v", d)
	}
}

// The work rule schema is not vacuous either: a payload that loses a field, leaves a range, is not of the
// right type or carries the wrong type or schema is refused, and each bound of each range is accepted.
func TestTheAsyncAPISchemaRefusesABrokenWorkRulePayload(t *testing.T) {
	spec := loadAsyncSpec(t)
	m, err := events.Encoder{}.Encode(context.Background(), ruleEvents(t)[0])
	check(t, err)
	mutate := func(f func(env, data map[string]any)) any {
		v := asJSONValue(t, m.Value).(map[string]any)
		f(v, v["data"].(map[string]any))
		return v
	}
	valid := validator(t, spec, "WorkRulePolicyChangedEvent")
	if err := valid(asJSONValue(t, m.Value)); err != nil {
		t.Fatalf("the encoded event is refused: %v", err)
	}
	set := func(key string, v any) any { return mutate(func(_, d map[string]any) { d[key] = v }) }
	drop := func(key string) any { return mutate(func(_, d map[string]any) { delete(d, key) }) }
	broken := map[string]any{
		"no site": drop("site"), "no max_shift_minutes": drop("max_shift_minutes"), "no min_rest_minutes": drop("min_rest_minutes"),
		"no max_weekly_minutes": drop("max_weekly_minutes"), "no max_consecutive_days": drop("max_consecutive_days"),
		"no publish_notice_days": drop("publish_notice_days"), "no version": drop("version"), "no occurred_at": drop("occurred_at"),
		"shift 59": set("max_shift_minutes", 59), "shift 961": set("max_shift_minutes", 961), "rest -1": set("min_rest_minutes", -1),
		"rest 2881": set("min_rest_minutes", 2881), "weekly 59": set("max_weekly_minutes", 59), "weekly 10081": set("max_weekly_minutes", 10081),
		"days 0": set("max_consecutive_days", 0), "days 32": set("max_consecutive_days", 32), "notice -1": set("publish_notice_days", -1),
		"notice 61": set("publish_notice_days", 61), "version 0": set("version", 0), "version as text": set("version", "1"),
		"shift as text": set("max_shift_minutes", "480"), "an empty site": set("site", ""), "a site of 65": set("site", strings.Repeat("s", 65)),
		"the profile's type": mutate(func(e, _ map[string]any) {
			e["type"] = "com.warehouse.wms.workforce-scheduling.associate.WorkRulePolicyChanged"
		}),
		"foreign schema": mutate(func(e, _ map[string]any) {
			e["dataschema"] = "urn:warehouse:workforce-scheduling:events:WorkRulePolicyChanged:v2"
		}),
		"no subject": mutate(func(e, _ map[string]any) { delete(e, "subject") }),
	}
	for name, v := range broken {
		if err := valid(v); err == nil {
			t.Errorf("%s: the schema accepted a broken payload", name)
		}
	}
	for _, c := range []struct {
		key string
		v   int
	}{
		{"max_shift_minutes", 60}, {"max_shift_minutes", 960}, {"min_rest_minutes", 0}, {"min_rest_minutes", 2880},
		{"max_weekly_minutes", 60}, {"max_weekly_minutes", 10080}, {"max_consecutive_days", 1}, {"max_consecutive_days", 31},
		{"publish_notice_days", 0}, {"publish_notice_days", 60}, {"version", 1},
	} {
		if err := valid(set(c.key, c.v)); err != nil {
			t.Errorf("%s = %d is refused: %v", c.key, c.v, err)
		}
	}
}

// The roster schemas are not vacuous either: a payload that loses a field, has the wrong type, is not a day or
// carries the wrong type or schema is refused; an assignment without an intended path is accepted and one with
// an empty path is not.
func TestTheAsyncAPISchemasRefuseABrokenSchedulePayload(t *testing.T) {
	spec := loadAsyncSpec(t)
	evs := scheduleEvents(t)
	for _, tc := range []struct {
		ev     int
		schema string
		drop   []string
	}{
		{0, "SchedulePublishedEvent", []string{"site", "from", "to", "version", "assignment_count", "occurred_at"}},
		{1, "AssociateScheduledEvent", []string{"site", "from", "to", "associate_id", "scheduled_shift_id", "shift_start", "shift_end", "late", "version", "occurred_at"}},
		{4, "AssociateUnscheduledEvent", []string{"site", "from", "to", "associate_id", "scheduled_shift_id", "shift_start", "shift_end", "late", "version", "occurred_at"}},
	} {
		m, err := events.Encoder{}.Encode(context.Background(), evs[tc.ev])
		check(t, err)
		valid := validator(t, spec, tc.schema)
		if err := valid(asJSONValue(t, m.Value)); err != nil {
			t.Fatalf("the encoded %s is refused: %v", tc.schema, err)
		}
		mutate := func(f func(env, data map[string]any)) any {
			v := asJSONValue(t, m.Value).(map[string]any)
			f(v, v["data"].(map[string]any))
			return v
		}
		for _, key := range tc.drop {
			if err := valid(mutate(func(_, d map[string]any) { delete(d, key) })); err == nil {
				t.Errorf("%s without %s: the schema accepted a broken payload", tc.schema, key)
			}
		}
		for name, v := range map[string]any{
			"version 0":       mutate(func(_, d map[string]any) { d["version"] = 0 }),
			"version as text": mutate(func(_, d map[string]any) { d["version"] = "2" }),
			"from not a day":  mutate(func(_, d map[string]any) { d["from"] = "21/12/2026" }),
			"to not a day":    mutate(func(_, d map[string]any) { d["to"] = "2026-12-21T00:00:00Z" }),
			"empty site":      mutate(func(_, d map[string]any) { d["site"] = "" }),
			"site of 65":      mutate(func(_, d map[string]any) { d["site"] = strings.Repeat("s", 65) }),
			"another type": mutate(func(e, _ map[string]any) {
				e["type"] = "com.warehouse.wms.workforce-scheduling.shift." + tc.schema[:len(tc.schema)-len("Event")]
			}),
			"foreign schema": mutate(func(e, _ map[string]any) { e["dataschema"] = "urn:warehouse:workforce-scheduling:events:Other:v1" }),
			"no subject":     mutate(func(e, _ map[string]any) { delete(e, "subject") }),
		} {
			if err := valid(v); err == nil {
				t.Errorf("%s, %s: the schema accepted a broken payload", tc.schema, name)
			}
		}
	}
	m, err := events.Encoder{}.Encode(context.Background(), evs[1])
	check(t, err)
	valid := validator(t, spec, "AssociateScheduledEvent")
	for name, v := range map[string]any{
		"an empty intended path": func() any {
			e := asJSONValue(t, m.Value).(map[string]any)
			e["data"].(map[string]any)["intended_path"] = ""
			return e
		}(),
		"late as text": func() any {
			e := asJSONValue(t, m.Value).(map[string]any)
			e["data"].(map[string]any)["late"] = "false"
			return e
		}(),
		"a null version": func() any {
			e := asJSONValue(t, m.Value).(map[string]any)
			e["data"].(map[string]any)["version"] = nil
			return e
		}(),
	} {
		if err := valid(v); err == nil {
			t.Errorf("%s: the schema accepted a broken payload", name)
		}
	}
	m, err = events.Encoder{}.Encode(context.Background(), evs[3])
	check(t, err)
	if err := valid(asJSONValue(t, m.Value)); err != nil {
		t.Errorf("an assignment with no intended path is refused: %v", err)
	}
	pub, err := events.Encoder{}.Encode(context.Background(), evs[0])
	check(t, err)
	over := asJSONValue(t, pub.Value).(map[string]any)
	over["data"].(map[string]any)["assignment_count"] = 5001
	if err := validator(t, spec, "SchedulePublishedEvent")(over); err == nil {
		t.Error("a publication of 5001 assignments is accepted")
	}
}

// The initiated_by object of a publication is not vacuous either: it is optional as a whole, and when it is there it
// needs both fields, bounded, and no other.
func TestTheAsyncAPISchemaRefusesABrokenInitiatedBy(t *testing.T) {
	spec := loadAsyncSpec(t)
	m, err := events.Encoder{}.Encode(context.Background(), initiatedPublication(t))
	check(t, err)
	valid := validator(t, spec, "SchedulePublishedEvent")
	if err := valid(asJSONValue(t, m.Value)); err != nil {
		t.Fatalf("the encoded publication by an agent is refused: %v", err)
	}
	with := func(f func(by map[string]any)) any {
		v := asJSONValue(t, m.Value).(map[string]any)
		f(v["data"].(map[string]any)["initiated_by"].(map[string]any))
		return v
	}
	for name, v := range map[string]any{
		"no agent":             with(func(by map[string]any) { delete(by, "agent") }),
		"no via":               with(func(by map[string]any) { delete(by, "via") }),
		"an empty agent":       with(func(by map[string]any) { by["agent"] = "" }),
		"an agent of 129":      with(func(by map[string]any) { by["agent"] = strings.Repeat("a", 129) }),
		"an empty via":         with(func(by map[string]any) { by["via"] = "" }),
		"a via of 17":          with(func(by map[string]any) { by["via"] = strings.Repeat("v", 17) }),
		"an agent as a number": with(func(by map[string]any) { by["agent"] = 7 }),
		"another key":          with(func(by map[string]any) { by["approved_by"] = "someone" }),
	} {
		if err := valid(v); err == nil {
			t.Errorf("%s: the schema accepted a broken initiated_by", name)
		}
	}
	bare := asJSONValue(t, m.Value).(map[string]any)
	delete(bare["data"].(map[string]any), "initiated_by")
	if err := valid(bare); err != nil {
		t.Errorf("a publication without initiated_by is refused: %v", err)
	}
	if err := valid(with(func(by map[string]any) { by["via"] = "a2a" })); err != nil {
		t.Errorf("a surface the reader does not know is refused: %v", err)
	}
}
