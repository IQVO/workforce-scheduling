package errdesc_test

import (
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
)

// redactPGError is a driver error whose text quotes a row value.
type redactPGError struct{}

func (redactPGError) Error() string {
	return `ERROR: invalid input syntax for type uuid: "SECRET-4711" (SQLSTATE 22P02)`
}

func (redactPGError) SQLState() string { return "22P02" }

var errRedactPG = errors.Join(redactPGError{})

func TestDescribeDropsTheValuesAnErrorQuotes(t *testing.T) {
	var n struct{ N int }
	_, timeErr := time.Parse(time.RFC3339, "SECRET-4711")
	_, numErr := strconv.Atoi("SECRET-4711")
	for name, err := range map[string]error{
		"database": errRedactPG,
		"json":     json.Unmarshal([]byte(`{"N":4711e9999}`), &n),
		"time":     timeErr,
		"number":   numErr,
		"url":      &url.Error{Op: "Get", URL: "http://u:p@h/x?q=SECRET-4711", Err: errors.New("refused")},
	} {
		if got := errdesc.Describe(err); got == "" || strings.Contains(got, "4711") {
			t.Errorf("%s: %q", name, got)
		}
	}
}
