package mcp_test

import (
	"context"
	"net/http/httptest"
	"sort"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	inboundmcp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/mcp"
)

// wireSession serves deps over the REAL Streamable HTTP handler and connects an SDK client to it, so a test sees exactly
// what a model host sees.
func wireSession(t *testing.T, deps inboundmcp.Deps) *sdk.ClientSession {
	t.Helper()
	srv := httptest.NewServer(inboundmcp.Handler(inboundmcp.NewServer(deps)))
	t.Cleanup(srv.Close)
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil).Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: srv.URL}, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// wireTools lists every tool over the real handler with EVERY optional port wired, sorted by name: the complete surface.
func wireTools(t *testing.T) []*sdk.Tool {
	t.Helper()
	return sortedTools(t, wireSession(t, newRig(t).deps))
}

func sortedTools(t *testing.T, session *sdk.ClientSession) []*sdk.Tool {
	t.Helper()
	res, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	sort.Slice(res.Tools, func(i, j int) bool { return res.Tools[i].Name < res.Tools[j].Name })
	return res.Tools
}
