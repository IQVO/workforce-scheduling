// Agentic Standard v2 (AS-4): the Streamable HTTP handler is stateless, so it answers the 2026-07-28 per-request
// handshake (server/discover) while legacy session-based clients keep working. Raw POSTs, no SDK client: these pin the
// wire facts, not the SDK's negotiation.
package mcp_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	inboundmcp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/mcp"
)

const newProtocol = "2026-07-28"

// newProtocolParams is the per-request _meta every 2026-07-28 call carries.
func newProtocolParams(extra map[string]any) map[string]any {
	p := map[string]any{"_meta": map[string]any{
		"io.modelcontextprotocol/protocolVersion":    newProtocol,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

// rawPost sends one JSON-RPC request and returns the status, the response headers and the decoded JSON-RPC answer. A
// text/event-stream body is unwrapped to its first data: line.
func rawPost(t *testing.T, url string, headers map[string]string, method string, params any) (int, http.Header, map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	payload := string(raw)
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		for _, line := range strings.Split(payload, "\n") {
			if data, ok := strings.CutPrefix(line, "data:"); ok {
				payload = strings.TrimSpace(data)
				break
			}
		}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(payload), &out); err != nil {
		t.Fatalf("%s: response is not JSON (%v): %s", method, err, raw)
	}
	return resp.StatusCode, resp.Header, out
}

func newStatelessServer(t *testing.T) (*rig, string) {
	t.Helper()
	r := newRig(t)
	r.seed()
	srv := httptest.NewServer(inboundmcp.Handler(inboundmcp.NewServer(r.deps)))
	t.Cleanup(srv.Close)
	return r, srv.URL
}

func protocolHeaders(method string) map[string]string {
	return map[string]string{"MCP-Protocol-Version": newProtocol, "Mcp-Method": method}
}

// callHeaders are the headers of a tools/call of the 2026-07-28 revision: the method and the name of the tool.
func callHeaders(tool string) map[string]string {
	h := protocolHeaders("tools/call")
	h["Mcp-Name"] = tool
	return h
}

func resultOf(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	if e, ok := resp["error"]; ok {
		t.Fatalf("JSON-RPC error: %v", e)
	}
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("response has no result object: %v", resp)
	}
	return res
}

// (a) server/discover with no initialize and no session advertises 2026-07-28 and issues no session.
func TestStatelessServerDiscoverAdvertisesTheNewRevision(t *testing.T) {
	_, url := newStatelessServer(t)
	status, hdr, resp := rawPost(t, url, protocolHeaders("server/discover"), "server/discover", newProtocolParams(nil))
	if status != http.StatusOK {
		t.Fatalf("server/discover status = %d, want 200 (body %v)", status, resp)
	}
	if id := hdr.Get("Mcp-Session-Id"); id != "" {
		t.Errorf("stateless server issued Mcp-Session-Id %q", id)
	}
	versions, _ := resultOf(t, resp)["supportedVersions"].([]any)
	found := false
	for _, v := range versions {
		found = found || v == newProtocol
	}
	if !found {
		t.Fatalf("supportedVersions = %v, want it to contain %s", versions, newProtocol)
	}
}

// (b) tools/list and tools/call work with no session at all, on both mounts of the handler, and a write call carries its
// own key.
func TestStatelessToolsListAndCallNeedNoSession(t *testing.T) {
	_, url := newStatelessServer(t)
	status, hdr, resp := rawPost(t, url, protocolHeaders("tools/list"), "tools/list", newProtocolParams(nil))
	if status != http.StatusOK || hdr.Get("Mcp-Session-Id") != "" {
		t.Fatalf("tools/list status %d session %q", status, hdr.Get("Mcp-Session-Id"))
	}
	if tools, _ := resultOf(t, resp)["tools"].([]any); len(tools) != 14 {
		t.Fatalf("tools/list = %d tools, want 14", len(tools))
	}
	_, _, resp = rawPost(t, url, callHeaders("get_work_rules"), "tools/call", newProtocolParams(map[string]any{
		"name": "get_work_rules", "arguments": map[string]any{"site": "WH1"},
	}))
	res := resultOf(t, resp)
	if res["isError"] == true || res["structuredContent"].(map[string]any)["site"] != "WH1" {
		t.Fatalf("tools/call = %v", res)
	}
	_, _, resp = rawPost(t, url, callHeaders("publish_work_schedule"), "tools/call", newProtocolParams(map[string]any{
		"name": "publish_work_schedule", "arguments": map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo, "idempotency_key": "raw-1", "initiated_by": map[string]any{"agent": "raw-agent"}},
	}))
	if res := resultOf(t, resp); res["isError"] == true || res["structuredContent"].(map[string]any)["status"] != "PUBLISHED" {
		t.Fatalf("publish over a raw POST = %v", res)
	}
}

// (c) a legacy client that opens a session with initialize still works: the surface is the same.
func TestStatelessServerStillAnswersALegacyInitialize(t *testing.T) {
	_, url := newStatelessServer(t)
	status, _, resp := rawPost(t, url, nil, "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "legacy", "version": "0"},
	})
	if status != http.StatusOK {
		t.Fatalf("initialize status = %d (%v)", status, resp)
	}
	if info := resultOf(t, resp)["serverInfo"].(map[string]any); info["name"] != "workforce-scheduling-mcp" {
		t.Fatalf("serverInfo = %v", info)
	}
}

// (d) the handler is not an authenticated surface: no credential is asked for (fleet rule no-auth-and-mcp).
func TestTheHandlerAsksForNoCredential(t *testing.T) {
	_, url := newStatelessServer(t)
	status, hdr, _ := rawPost(t, url, protocolHeaders("tools/list"), "tools/list", newProtocolParams(nil))
	if status == http.StatusUnauthorized || status == http.StatusForbidden || hdr.Get("WWW-Authenticate") != "" {
		t.Fatalf("the handler asked for a credential: %d %v", status, hdr)
	}
}
