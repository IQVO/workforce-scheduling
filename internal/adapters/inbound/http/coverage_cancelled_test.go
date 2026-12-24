package http_test

import "testing"

// A cancelled shift keeps its row, counted as the roster left it (the schedule keeps its assignments), and says so: the
// single row and the listing carry shift_cancelled, and gap=open leaves the row out because its gap is not one to act on.
func TestACancelledShiftIsFlaggedAndLeftOutOfTheOpenGaps(t *testing.T) {
	f := rosterFixture(t)
	mon, tue := f.scheduleOne("2026-12-28"), f.scheduleOne("2026-12-29")
	f.plan("WH1", "SHIFT-AM", mon, "PICK", 2, 1)
	f.plan("WH1", "SHIFT-AM-2", tue, "PICK", 2, 1)
	f.wantRow(t, mon, map[string]any{"shift_cancelled": false, "gap_heads": 2.0})
	f.cancelShift(mon)

	f.wantRow(t, mon, map[string]any{"shift_cancelled": true, "gap_heads": 2.0, "required_heads": 2.0, "version": 1.0})
	f.wantRow(t, tue, map[string]any{"shift_cancelled": false, "gap_heads": 2.0})
	for target, want := range map[string][]string{
		"/coverage?gap=open":                           {tue + "/PICK"},
		"/coverage":                                    {mon + "/PICK", tue + "/PICK"},
		"/coverage?scheduled_shift_id=" + mon:          {mon + "/PICK"},
		"/coverage?gap=open&scheduled_shift_id=" + mon: nil,
	} {
		got := keysOf(rowsOf(t, f.get(target)))
		if len(got) != len(want) {
			t.Fatalf("%s = %v, want %v", target, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s = %v, want %v", target, got, want)
			}
		}
	}
	for _, r := range rowsOf(t, f.get("/coverage")) {
		if want := r["scheduled_shift_id"] == mon; r["shift_cancelled"] != want {
			t.Errorf("listing row %v: shift_cancelled = %v, want %v", r["scheduled_shift_id"], r["shift_cancelled"], want)
		}
	}
}
