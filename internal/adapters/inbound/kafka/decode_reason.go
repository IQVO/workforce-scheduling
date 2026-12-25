package kafka

import (
	"encoding/json"
	"errors"
	"fmt"
)

// decodeReason says why data could not be read into dst without quoting it: the decoders' own errors repeat the
// payload, and an attendance payload names an associate.
func decodeReason(data []byte, dst any) string {
	var typed *json.UnmarshalTypeError
	if errors.As(json.Unmarshal(data, dst), &typed) {
		return fmt.Sprintf("field %q has the wrong JSON type", typed.Field)
	}
	return "not the JSON the contract describes"
}
