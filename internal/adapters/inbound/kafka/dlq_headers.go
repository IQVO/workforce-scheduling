package kafka

import (
	"strings"
	"time"
	"unicode/utf8"

	segmentio "github.com/segmentio/kafka-go"
)

// The cause of a failure is bounded once, before it reaches a header, a log line or a span: the decoder's own error
// quotes the data it could not read, so a poison message of 600 KB would otherwise make a dead letter twice that size,
// over what the writer and the broker take, and the one message would stop the consumer for good.
const (
	MaxCauseBytes = 512
	CauseMarker   = "...[cut]"
)

// BoundCause is the text of err, valid UTF-8 and without line breaks, cut on a rune boundary at MaxCauseBytes (the cut
// is marked). It is the only text of a failure that leaves the consumer.
func BoundCause(err error) string {
	if err == nil {
		return ""
	}
	s := strings.NewReplacer("\r", "", "\n", "").Replace(strings.ToValidUTF8(err.Error(), "\uFFFD"))
	if len(s) <= MaxCauseBytes {
		return s
	}
	cut := MaxCauseBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + CauseMarker
}

// dlqHeaders is the header set of a dead letter: the headers the message came
// with, then where it was read, why it failed and when (RFC 3339, UTC). The
// labour plan consumer writes these three.
func dlqHeaders(msg segmentio.Message, cause string, failedAt time.Time) []segmentio.Header {
	headers := append([]segmentio.Header{}, msg.Headers...)
	return append(headers,
		segmentio.Header{Key: "x-dlq-source-topic", Value: []byte(msg.Topic)},
		segmentio.Header{Key: "x-dlq-error", Value: []byte(cause)},
		segmentio.Header{Key: "x-dlq-failed-at", Value: []byte(failedAt.UTC().Format(time.RFC3339))},
	)
}
