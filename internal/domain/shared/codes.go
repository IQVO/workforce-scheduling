package shared

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxShiftCodeLength is the longest shift code, in characters.
	MaxShiftCodeLength = 32
	// MinReasonCodeLength and MaxReasonCodeLength bound a reason code, in characters.
	MinReasonCodeLength = 2
	MaxReasonCodeLength = 40
	// MaxSiteCodeLength is the longest site code, in bytes: a site is a btree key in Postgres.
	MaxSiteCodeLength = 64
	// scheduledShiftIdLength is the length of a canonical UUID string.
	scheduledShiftIdLength = 36
)

var (
	// ErrInvalidSiteCode is returned when a site code is blank, longer than 64 bytes, not valid UTF-8
	// or holds a control character.
	ErrInvalidSiteCode = errors.New("site code must be 1..64 bytes of valid UTF-8 without control characters")
	// ErrInvalidShiftCode is returned when a shift code is not 1..32 characters of [A-Za-z0-9._-] starting with a letter or digit.
	ErrInvalidShiftCode = errors.New("shift code must be 1..32 characters of A-Z a-z 0-9 . _ -, starting with a letter or digit")
	// ErrInvalidScheduledShiftId is returned when an id is not a canonical lower-case version 7 UUID.
	ErrInvalidScheduledShiftId = errors.New("scheduled shift id must be a canonical lower-case version 7 uuid")
	// ErrInvalidReasonCode is returned when a reason code is not an upper-case code of 2..40 characters.
	ErrInvalidReasonCode = errors.New("reason code must be 2..40 characters of A-Z 0-9 _, starting with a letter")
)

// SiteCode is the canonical site identifier of the fleet (for example "WH1"). The value
// is accepted as given after its surrounding whitespace is trimmed, provided it is 1..64 bytes of
// valid UTF-8 without a control character (a NUL byte or invalid UTF-8 cannot be stored in Postgres
// text, and a very long value breaks its btree key limit); this context never validates it against
// facility-layout.
type SiteCode string

// NewSiteCode trims the input and refuses a blank code, a code longer than 64 bytes, one that is
// not valid UTF-8 and one with a control character.
func NewSiteCode(v string) (SiteCode, error) {
	trimmed := strings.TrimSpace(v)
	if !validSiteCode(trimmed) {
		return "", ErrInvalidSiteCode
	}
	return SiteCode(trimmed), nil
}

func validSiteCode(v string) bool {
	if v == "" || len(v) > MaxSiteCodeLength || !utf8.ValidString(v) {
		return false
	}
	return !strings.ContainsFunc(v, unicode.IsControl)
}

// String returns the code.
func (s SiteCode) String() string { return string(s) }

// Valid reports whether the code is already trimmed and satisfies the site code rule.
func (s SiteCode) Valid() bool {
	return string(s) == strings.TrimSpace(string(s)) && validSiteCode(string(s))
}

// ShiftCode is the opaque token of a shift, the fleet's legacy shift_id (for example "S1", "NIGHT").
type ShiftCode string

// NewShiftCode validates a shift code.
func NewShiftCode(v string) (ShiftCode, error) {
	if !validShiftCode(v) {
		return "", ErrInvalidShiftCode
	}
	return ShiftCode(v), nil
}

// String returns the code.
func (c ShiftCode) String() string { return string(c) }

// Valid reports whether the code satisfies the shift code rule.
func (c ShiftCode) Valid() bool { return validShiftCode(string(c)) }

func validShiftCode(v string) bool {
	if v == "" || len(v) > MaxShiftCodeLength {
		return false
	}
	for i := 0; i < len(v); i++ {
		if !isAlnum(v[i]) && (i == 0 || (v[i] != '.' && v[i] != '_' && v[i] != '-')) {
			return false
		}
	}
	return true
}

func isAlnum(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

// ScheduledShiftId identifies one scheduled shift: a canonical lower-case version 7 UUID.
// This package only validates it; the application mints it.
type ScheduledShiftId string

// NewScheduledShiftId validates a scheduled shift id.
func NewScheduledShiftId(raw string) (ScheduledShiftId, error) {
	if !validScheduledShiftId(raw) {
		return "", ErrInvalidScheduledShiftId
	}
	return ScheduledShiftId(raw), nil
}

// String returns the id.
func (i ScheduledShiftId) String() string { return string(i) }

// Valid reports whether the id is a canonical lower-case version 7 UUID.
func (i ScheduledShiftId) Valid() bool { return validScheduledShiftId(string(i)) }

func validScheduledShiftId(v string) bool {
	if len(v) != scheduledShiftIdLength {
		return false
	}
	for i := 0; i < len(v); i++ {
		switch i {
		case 8, 13, 18, 23:
			if v[i] != '-' {
				return false
			}
		case 14:
			if v[i] != '7' {
				return false
			}
		case 19:
			if !strings.ContainsRune("89ab", rune(v[i])) {
				return false
			}
		default:
			if !isLowerHex(v[i]) {
				return false
			}
		}
	}
	return true
}

func isLowerHex(b byte) bool { return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' }

// ReasonCode is a code that explains a decision, never free text.
type ReasonCode string

// NewReasonCode validates a reason code.
func NewReasonCode(v string) (ReasonCode, error) {
	if !validReasonCode(v) {
		return "", ErrInvalidReasonCode
	}
	return ReasonCode(v), nil
}

// String returns the code.
func (r ReasonCode) String() string { return string(r) }

// Valid reports whether the code satisfies the reason code rule.
func (r ReasonCode) Valid() bool { return validReasonCode(string(r)) }

func validReasonCode(v string) bool {
	if len(v) < MinReasonCodeLength || len(v) > MaxReasonCodeLength {
		return false
	}
	for i := 0; i < len(v); i++ {
		upper := v[i] >= 'A' && v[i] <= 'Z'
		if !upper && (i == 0 || (v[i] != '_' && (v[i] < '0' || v[i] > '9'))) {
			return false
		}
	}
	return true
}
