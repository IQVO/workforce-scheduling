package http

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func errUnknownQuery(name string) error {
	return fmt.Errorf("%w: %q is not a parameter of this operation", errUnknownQueryParameter, name)
}

func invalidQuery(name, why string) error {
	return fmt.Errorf("%w: %s %s", errInvalidQuery, name, why)
}

func invalidPath(name string, cause error) error {
	return fmt.Errorf("%w: %s: %w", errInvalidPathParameter, name, cause)
}

// pathParam returns the DECODED value of a path parameter. chi routes on the request's RawPath
// when it has one (lower-case hex in an escape, an escaped slash) and then hands a handler the raw,
// still-escaped segment; a request without RawPath carries it decoded already. Every spelling of an
// escape (%c3%a9, %C3%A9, the letters themselves) must name one value, and the rule that follows
// applies to that value, so a control character cannot pass as its own escape text.
func pathParam(r *http.Request, name string) (string, error) {
	raw := chi.URLParam(r, name)
	if r.URL.RawPath == "" {
		return raw, nil
	}
	v, err := url.PathUnescape(raw)
	if err != nil {
		return "", invalidPath(name, errors.New("is not valid percent-encoding"))
	}
	return v, nil
}

// pathSite reads {site} and validates it with the domain rule: a canonical site code (no
// surrounding whitespace, no control character, valid UTF-8, at most 64 bytes), applied to the
// decoded value. It runs before any use case, so a NUL byte or invalid UTF-8 never reaches a
// Postgres text parameter.
func pathSite(r *http.Request) (string, error) {
	raw, err := pathParam(r, "site")
	if err != nil {
		return "", err
	}
	site, err := shared.NewSiteCode(raw)
	if err != nil || site.String() != raw {
		return "", invalidPath("site", errors.Join(shared.ErrInvalidSiteCode, err))
	}
	return raw, nil
}

// pathCode reads {code} and validates it as a shift code.
func pathCode(r *http.Request) (string, error) {
	raw, err := pathParam(r, "code")
	if err != nil {
		return "", err
	}
	if _, err := shared.NewShiftCode(raw); err != nil {
		return "", invalidPath("code", err)
	}
	return raw, nil
}

// pathShiftID reads {id} and validates it as a scheduled shift id.
func pathShiftID(r *http.Request) (string, error) {
	raw, err := pathParam(r, "id")
	if err != nil {
		return "", err
	}
	if _, err := shared.NewScheduledShiftId(raw); err != nil {
		return "", invalidPath("id", err)
	}
	return raw, nil
}

// rejectBadQuery answers 400 for a query string that does not parse (a bad percent escape):
// net/url would otherwise drop the pair silently and the request would be read as if the parameter
// were absent.
func rejectBadQuery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := url.ParseQuery(r.URL.RawQuery); err != nil {
			writeError(w, r, invalidQuery("query string", "is not valid percent-encoding"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// unknownParam returns the first query parameter of r (sorted) not in allowed, or "".
func unknownParam(r *http.Request, allowed ...string) string {
	known := map[string]bool{}
	for _, a := range allowed {
		known[a] = true
	}
	var names []string
	for name := range r.URL.Query() {
		if !known[name] {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	return names[0]
}

// singleQuery returns the one value of a query parameter ("" when absent) and fails when it is
// repeated.
func singleQuery(r *http.Request, name string) (string, error) {
	vals := r.URL.Query()[name]
	if len(vals) > 1 {
		return "", invalidQuery(name, "must not be repeated")
	}
	if len(vals) == 0 {
		return "", nil
	}
	return vals[0], nil
}

// queryDate reads an optional YYYY-MM-DD query parameter; a malformed date is refused here, before
// any use case or SQL sees it.
func queryDate(r *http.Request, name string) (string, error) {
	raw, err := singleQuery(r, name)
	if err != nil || raw == "" {
		return "", err
	}
	if _, perr := shared.ParseLocalDate(raw); perr != nil {
		return "", invalidQuery(name, "must be a date written YYYY-MM-DD")
	}
	return raw, nil
}

// queryBool parses an optional boolean query parameter (false when absent).
func queryBool(r *http.Request, name string) (bool, error) {
	raw, err := singleQuery(r, name)
	if err != nil || raw == "" {
		return false, err
	}
	b, perr := strconv.ParseBool(raw)
	if perr != nil {
		return false, invalidQuery(name, "must be true or false")
	}
	return b, nil
}

// queryLimit parses the optional limit: 0 (the use case's default) when absent, else an integer; its
// range is the use case's.
func queryLimit(r *http.Request) (int, error) {
	raw, err := singleQuery(r, "limit")
	if err != nil {
		return 0, err
	}
	if _, present := r.URL.Query()["limit"]; !present {
		return 0, nil
	}
	n, perr := strconv.Atoi(raw)
	if perr != nil {
		return 0, invalidQuery("limit", "must be an integer")
	}
	if n == 0 {
		// The use case reads 0 as "the default"; a caller who wrote limit=0 asked for an empty page.
		return 0, fmt.Errorf("%w: limit must be 1..%d", usecases.ErrInvalidListQuery, usecases.MaxListLimit)
	}
	return n, nil
}
