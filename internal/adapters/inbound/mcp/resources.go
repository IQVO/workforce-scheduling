package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mimeTypeJSON is the MIME type of every resource this server serves.
const mimeTypeJSON = "application/json"

// coverageScheme is the scheme of the one resource: the coverage of one (scheduled shift, path). It maps one to one to
// get_coverage, the same use case with the same answer; there is no resource without a tool behind it.
const coverageScheme = "coverage://"

// registerResources adds the coverage resource. Per the charter a resource is a bounded-context contract tied to a
// decision, not a bulk dump: "does this shift have the heads its plan requires on this path?" is the question a roster
// is judged by before it is published.
func (d Deps) registerResources(server *mcp.Server) {
	if d.Coverage == nil {
		return
	}
	server.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: coverageScheme + "{scheduled_shift_id}/{path_id}",
		Name:        "coverage",
		Description: "The coverage of one scheduled shift on one process path: required heads against published and draft heads and the gap, the answer of get_coverage.",
		MIMEType:    mimeTypeJSON,
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		shift, path, err := parseCoverageURI(req.Params.URI)
		if err != nil {
			return nil, err
		}
		out, err := d.getCoverage(ctx, getCoverageInput{ScheduledShiftID: shift, PathID: path})
		if err != nil {
			return nil, mapErrorContext(ctx, err)
		}
		body, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: mimeTypeJSON, Text: string(body)}}}, nil
	})
}

// parseCoverageURI extracts the scheduled shift id and the path from coverage://{scheduled_shift_id}/{path_id}. The two
// segments are model-supplied and therefore untrusted: a malformed URI or an empty segment is refused, never defaulted,
// and their format is the use case's to judge.
func parseCoverageURI(uri string) (shift, path string, err error) {
	rest, ok := strings.CutPrefix(uri, coverageScheme)
	if !ok {
		return "", "", fmt.Errorf("resource uri must start with %q", coverageScheme)
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("resource uri must be %s{scheduled_shift_id}/{path_id}", coverageScheme)
	}
	return parts[0], parts[1], nil
}
