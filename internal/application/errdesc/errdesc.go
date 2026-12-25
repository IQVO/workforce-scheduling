// Package errdesc describes a failure for a log line or a span without the values it may quote. Associate ids are
// personal data here, and a Postgres error text repeats the values of the row it refused.
package errdesc

import (
	"errors"
	"strings"
)

type sqlStater interface{ SQLState() string }

// Describe is the text of err on one line; a database error is reduced to its SQLSTATE.
func Describe(err error) string {
	if err == nil {
		return ""
	}
	var s sqlStater
	if errors.As(err, &s) {
		return "database error (SQLSTATE " + s.SQLState() + ")"
	}
	return strings.ReplaceAll(strings.ReplaceAll(err.Error(), "\r", ""), "\n", "")
}
