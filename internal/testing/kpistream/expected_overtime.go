package kpistream

import (
	"fmt"
	"strings"

	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// overtime: the standing assignments of the shifts that stand in the window, per day and per Monday, under the regular shift the
// site had when each arrived. The overtime of a head is the minutes of its shift beyond that regular shift. No associate and no
// sum per associate is kept: the key of a line is a day or a week.
func (m *model) overtime(site string) string {
	days, weeks := map[string][4]int{}, map[string][4]int{}
	for k, a := range m.assigns {
		s, ok := m.inWindow(k[0], site)
		if !ok || s.cancelled || !a.present {
			continue
		}
		monday := s.date.AddDate(0, 0, -((int(s.date.Weekday()) + 6) % 7)).Format("2006-01-02")
		add := func(into map[string][4]int, key string) {
			t := into[key]
			if a.regular == 0 {
				t[3]++
			} else {
				t[0]++
				t[1] += a.minutes
				t[2] += max(0, a.minutes-a.regular)
			}
			into[key] = t
		}
		add(days, s.date.Format("2006-01-02"))
		add(weeks, monday)
	}
	var out strings.Builder
	for _, k := range sortedKeys(days) {
		fmt.Fprintf(&out, "overtime %s heads=%d minutes=%d over=%d uncounted=%d\n", k, days[k][0], days[k][1], days[k][2], days[k][3])
	}
	for _, k := range sortedKeys(weeks) {
		fmt.Fprintf(&out, "overtime_week %s heads=%d minutes=%d over=%d uncounted=%d\n", k, weeks[k][0], weeks[k][1], weeks[k][2], weeks[k][3])
	}
	return out.String()
}

func renderOvertime(out *strings.Builder, label string, rows []kpi.OvertimeRow) {
	for _, r := range rows {
		fmt.Fprintf(out, "%s %s heads=%d minutes=%d over=%d uncounted=%d\n", label, r.Date, r.Heads, r.ScheduledMinutes, r.OvertimeMinutes, r.UncountedHeads)
	}
}
