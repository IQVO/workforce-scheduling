package http

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

// The refusals of a body before any handler reads it.
var (
	errBodyTooLarge         = errors.New("request body is larger than 64 KiB")
	errUnsupportedMediaType = errors.New("the request body must be application/json")
)

// apiHeaders forbids content sniffing and caching on every answer: the API serves state that
// changes, and problem documents and probes must not be stored by an intermediary either.
func apiHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// bodyRules is the media type and size check of a route that takes a body (every POST and PUT with
// one): 415 unless the Content-Type is application/json (UTF-8), 413 over maxBodyBytes, both before
// the Idempotency-Key middleware, so a refused request never records its key. A request with no
// body takes no Content-Type. The body is read here with a bound and handed on whole.
func bodyRules(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength == 0 || r.Body == nil || r.Body == http.NoBody {
			next.ServeHTTP(w, r)
			return
		}
		if !isJSONMediaType(r.Header.Get("Content-Type")) {
			writeError(w, r, errUnsupportedMediaType)
			return
		}
		if r.ContentLength > maxBodyBytes {
			writeError(w, r, errBodyTooLarge)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
		_ = r.Body.Close()
		if err != nil {
			writeError(w, r, errMalformedRequest)
			return
		}
		if len(body) > maxBodyBytes {
			writeError(w, r, errBodyTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
}

// isJSONMediaType reports whether a Content-Type header names application/json, with no charset or
// with UTF-8 (the media type is case-insensitive).
func isJSONMediaType(contentType string) bool {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "application/json" {
		return false
	}
	charset, has := params["charset"]
	return !has || strings.EqualFold(charset, "utf-8")
}
