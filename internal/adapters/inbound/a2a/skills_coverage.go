package a2a

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// authorityL1 is the level of both skills: they read facts of this context in the order of their key and change nothing. A
// skill that ranks, recommends or proposes an action would be L2 and its own skill, and no ADR of this context grants L4 (an
// L2 constant is added the day a skill needs it: `unused` rejects one nothing references).
const authorityL1 = "L1"

// Bounds of what a call may ask for. The page is what one answer lists of each family; the identifiers of this context are at
// most 64 characters, so an argument longer than maxArgumentLen is no identifier at all.
const (
	defaultPage    = 20
	maxPage        = 50
	maxArgumentLen = 128
)

// The filters this adapter hands the use cases, spelled as the REST adapter spells them.
const (
	gapOpen       = "open"
	flexStateOpen = "OPEN"
)

func coverageStatusSkill() a2a.AgentSkill {
	return a2a.AgentSkill{
		ID:   skillCoverageStatus,
		Name: "Coverage status of a site",
		Description: "Read whether the roster of one site covers the labour the plan requires and what is open to fill the gap. Answers the coverage rows that " +
			"still miss heads (requiredHeads, publishedHeads, draftHeads, gapHeads, per scheduled shift and path, in the order of their key, siteMismatch and " +
			"shiftCancelled flagged) and the flex offers open at the site (VET to fill a gap, VTO over a surplus), each list cut at limit (optional, 1 to 50, " +
			"default 20) with a hasMore flag. With from and to (optional, YYYY-MM-DD, both or neither, exactly the period of a work schedule of 1 to 42 days) it " +
			"also answers that roster: its status, version, counts and the first 100 assignments. pathId (optional) narrows the gaps and the offers to one " +
			"process path. flexOfferId (optional, alone) answers that one offer with the heads taken. Read only: it changes nothing and ranks nothing.",
		Tags:       []string{"workforce", "coverage", "roster", "flex", "read", "authority:L1"},
		InputModes: []string{contentTypeJSON},
		Examples: []string{
			`{"skill":"coverage_status","arguments":{"site":"WH1"}}`,
			`{"skill":"coverage_status","arguments":{"site":"WH1","from":"2026-12-21","to":"2027-01-17","pathId":"PICK","limit":10}}`,
			`{"skill":"coverage_status","arguments":{"flexOfferId":"0194f3c2-7b1a-7c3e-8a5d-000000000001"}}`,
		},
	}
}

// coverageStatusArgs are the arguments of coverage_status. Limit is a pointer so an explicit 0 is refused instead of being read
// as "default".
type coverageStatusArgs struct {
	Site        string `json:"site"`
	From        string `json:"from"`
	To          string `json:"to"`
	PathID      string `json:"pathId"`
	FlexOfferID string `json:"flexOfferId"`
	Limit       *int   `json:"limit"`
}

// coverageResult is what coverage_status hands the dispatcher: the status of a site, or the one offer asked for.
type coverageResult struct {
	status  *coverageStatus
	offer   *flexOfferDetail
	summary string
}

func (a coverageStatusArgs) validate() *problem {
	if a.FlexOfferID != "" {
		if strings.TrimSpace(a.FlexOfferID) == "" {
			return problemInvalidArgument("flexOfferId must not be blank")
		}
		if a.Site != "" || a.From != "" || a.To != "" || a.PathID != "" || a.Limit != nil {
			return problemInvalidArgument("flexOfferId answers one offer and is given alone")
		}
		return longArgument("flexOfferId", a.FlexOfferID)
	}
	if strings.TrimSpace(a.Site) == "" {
		return problemInvalidArgument("site is required")
	}
	if (a.From == "") != (a.To == "") {
		return problemInvalidArgument("from and to are given together: they name the period of one work schedule")
	}
	for name, v := range map[string]string{"site": a.Site, "from": a.From, "to": a.To, "pathId": a.PathID} {
		if p := longArgument(name, v); p != nil {
			return p
		}
	}
	return nil
}

// longArgument refuses an argument longer than any identifier of this context.
func longArgument(name, value string) *problem {
	if len(value) > maxArgumentLen {
		return problemInvalidArgument("argument " + name + " is longer than " + strconv.Itoa(maxArgumentLen) + " characters")
	}
	return nil
}

// pageSize is the limit of a call: the default when it is not given, and 1 to maxPage when it is.
func pageSize(limit *int) (int, *problem) {
	if limit == nil {
		return defaultPage, nil
	}
	if *limit < 1 || *limit > maxPage {
		return 0, problemInvalidLimit()
	}
	return *limit, nil
}

// coverageStatus answers coverage_status over the reads of the roster, the coverage and the flex offers.
func (d Deps) coverageStatus(ctx context.Context, rawArgs json.RawMessage) (coverageResult, *problem) {
	var args coverageStatusArgs
	if p := decodeArguments(rawArgs, &args); p != nil {
		return coverageResult{}, p
	}
	if p := args.validate(); p != nil {
		return coverageResult{}, p
	}
	if args.FlexOfferID != "" {
		return d.oneOffer(ctx, args.FlexOfferID)
	}
	limit, p := pageSize(args.Limit)
	if p != nil {
		return coverageResult{}, p
	}
	out := coverageStatus{Site: args.Site}
	if args.From != "" {
		v, err := d.Reads.GetSchedule(ctx, usecases.ScheduleRef{Site: args.Site, From: args.From, To: args.To})
		if err != nil {
			return coverageResult{}, problemFromUseCase(ctx, err)
		}
		view := toScheduleView(v)
		out.Schedule = &view
	}
	gaps, err := d.Reads.ListCoverage(ctx, usecases.CoverageQuery{Site: args.Site, PathId: args.PathID, Gap: gapOpen, Limit: limit})
	if err != nil {
		return coverageResult{}, problemFromUseCase(ctx, err)
	}
	offers, err := d.Reads.ListFlexOffers(ctx, usecases.FlexQuery{Site: args.Site, Path: args.PathID, State: flexStateOpen, Limit: limit})
	if err != nil {
		return coverageResult{}, problemFromUseCase(ctx, err)
	}
	out.OpenGaps, out.OpenGapsHasMore = toCoverageRows(gaps.Items), gaps.NextCursor != ""
	out.OpenFlexOffers, out.OpenFlexOffersHasMore = toFlexOffers(offers.Items), offers.NextCursor != ""
	return coverageResult{status: &out, summary: out.describe()}, nil
}

func (d Deps) oneOffer(ctx context.Context, id string) (coverageResult, *problem) {
	v, err := d.Reads.GetFlexOffer(ctx, id)
	if err != nil {
		return coverageResult{}, problemFromUseCase(ctx, err)
	}
	offer := toFlexDetail(v)
	return coverageResult{offer: &offer, summary: offer.describe()}, nil
}
