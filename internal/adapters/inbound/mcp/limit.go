package mcp

import (
	"fmt"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// limitOf turns the optional limit argument of a list tool into the limit of the query. An omitted limit is 0, the use
// case's "default page". A limit that is given must be at least 1, so a limit of 0 is refused as invalid-list-query
// exactly as the REST API refuses ?limit=0 (the use case alone reads 0 as "not given"); one over MaxListLimit is
// refused by the use case.
func limitOf(limit *int) (int, error) {
	if limit == nil {
		return 0, nil
	}
	if *limit < 1 {
		return 0, fmt.Errorf("%w: limit must be 1..%d", usecases.ErrInvalidListQuery, usecases.MaxListLimit)
	}
	return *limit, nil
}
