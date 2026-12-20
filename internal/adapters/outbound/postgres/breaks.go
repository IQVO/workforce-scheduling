package postgres

import (
	"encoding/json"
	"fmt"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// breakJSON is the stored form of one planned break; the domain type carries no JSON tags.
type breakJSON struct {
	OffsetMinutes int  `json:"offset_minutes"`
	Minutes       int  `json:"minutes"`
	Paid          bool `json:"paid"`
}

// encodeBreaks returns the jsonb text of the breaks: always an array, [] when there are none.
func encodeBreaks(breaks []calendar.PlannedBreak) ([]byte, error) {
	out := make([]breakJSON, 0, len(breaks))
	for _, b := range breaks {
		out = append(out, breakJSON{OffsetMinutes: b.OffsetMinutes, Minutes: b.Minutes, Paid: b.Paid})
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("encode breaks: %w", err)
	}
	return raw, nil
}

// decodeBreaks reads the jsonb text back; no breaks is a nil slice, as the aggregates keep it.
func decodeBreaks(raw []byte) ([]calendar.PlannedBreak, error) {
	var in []breakJSON
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("%w: breaks: %w", calendar.ErrInvalidSnapshot, err)
	}
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]calendar.PlannedBreak, 0, len(in))
	for _, b := range in {
		out = append(out, calendar.PlannedBreak{OffsetMinutes: b.OffsetMinutes, Minutes: b.Minutes, Paid: b.Paid})
	}
	return out, nil
}
