package errdesc_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
)

type pgLike struct{}

func (pgLike) Error() string    { return `invalid input syntax: "ASSOC-1"` }
func (pgLike) SQLState() string { return "22P02" }

func TestDescribe(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{errors.New("a\r\nb"), "ab"},
		{fmt.Errorf("save: %w", pgLike{}), "database error (SQLSTATE 22P02)"},
	} {
		if got := errdesc.Describe(c.err); got != c.want {
			t.Errorf("Describe(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}
