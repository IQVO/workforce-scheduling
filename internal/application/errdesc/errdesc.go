// Package errdesc describes a failure for a log line or a span without the values it may quote. Associate ids are
// personal data here, and a Postgres error text repeats the values of the row it refused.
package errdesc

import (
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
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
	return strings.ReplaceAll(strings.ReplaceAll(withoutValues(err), "\r", ""), "\n", "")
}

// withoutValues is err's text with every value-quoting cause in its chain (JSON, time and number parsing,
// request URL query and userinfo) replaced by a description of its kind.
func withoutValues(err error) string {
	msg := err.Error()
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		msg = strings.ReplaceAll(msg, syntaxErr.Error(), "invalid JSON")
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		msg = strings.ReplaceAll(msg, typeErr.Error(), "JSON field "+strconv.Quote(typeErr.Field)+" has the wrong type")
	}
	var timeErr *time.ParseError
	if errors.As(err, &timeErr) {
		msg = strings.ReplaceAll(msg, timeErr.Error(), "invalid timestamp")
	}
	var numErr *strconv.NumError
	if errors.As(err, &numErr) {
		msg = strings.ReplaceAll(msg, numErr.Error(), "invalid number: "+numErr.Err.Error())
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		bare := "redacted"
		if u, parseErr := url.Parse(urlErr.URL); parseErr == nil {
			u.RawQuery, u.Fragment, u.User = "", "", nil
			bare = u.String()
		}
		msg = strings.ReplaceAll(msg, strconv.Quote(urlErr.URL), strconv.Quote(bare))
	}
	return msg
}
