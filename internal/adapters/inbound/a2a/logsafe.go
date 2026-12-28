package a2a

import (
	"errors"
	"fmt"
	"reflect"
)

// describe is what an unexpected error may put in a log line: the SQLSTATE of a database error, or the Go type of anything
// else. The text of an error is never logged: it can quote an associate id or the values of a row, and a request-derived
// line break forges a log line (docs/adr/0017).
func describe(err error) string {
	var s sqlStater
	if errors.As(err, &s) {
		return "database error (SQLSTATE " + s.SQLState() + ")"
	}
	return fmt.Sprintf("unexpected error of type %s", reflect.TypeOf(err))
}
