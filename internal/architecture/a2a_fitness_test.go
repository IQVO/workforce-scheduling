package architecture

// A2A inbound adapter sensors (docs/adr/0022). The A2A server is an ADDITIVE,
// READ-ONLY third driving adapter over the same use cases as the MCP server (docs/adr/0015). The MCP server has one L3 write,
// the publication of a roster; the A2A agent has none, because publishing is a decision of a person (human-commit) and a
// delegation of a goal is not that decision. Pinned structurally:
//
//   - the adapter depends only on application and domain, and nothing depends
//     on it (TestA2AAdapterDependencyRule);
//   - the adapter and cmd/a2a reach only read identifiers: the hardened agent
//     read-only sensor (agent_readonly_fitness_test.go, its config in
//     agent_readonly_config_test.go) covers the a2a surface
//     (TestAgentSurfacesAreReadOnly);
//   - this context has no OUTBOUND A2A client: it never delegates to a sibling
//     (fleet rule context-boundaries; TestNoOutboundA2AClient, proven by
//     TestOutboundA2AClientSensorBites).

import (
	"fmt"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	archgo "github.com/arch-go/arch-go/api"
	"github.com/arch-go/arch-go/api/configuration"
)

func TestA2AAdapterDependencyRule(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)

	t.Run("a2a adapter depends only on application and domain", func(t *testing.T) {
		result := archgo.CheckArchitecture(moduleInfo, configuration.Config{
			DependenciesRules: []*configuration.DependenciesRule{
				{
					Package: "**.internal.adapters.inbound.a2a.**",
					ShouldOnlyDependsOn: &configuration.Dependencies{
						Internal: []string{
							"**.internal.adapters.inbound.a2a.**",
							"**.internal.application.**",
							"**.internal.domain.**",
						},
					},
				},
			},
		})
		assertArchGoPasses(t, result)
	})

	t.Run("nothing else depends on the a2a adapter", func(t *testing.T) {
		result := archgo.CheckArchitecture(moduleInfo, configuration.Config{
			DependenciesRules: []*configuration.DependenciesRule{
				{
					Package: "**.internal.**",
					ShouldNotDependsOn: &configuration.Dependencies{
						Internal: []string{"**.internal.adapters.inbound.a2a.**"},
					},
				},
			},
		})
		assertArchGoPasses(t, result)
	})
}

// a2aClientImportSuffix is the SDK package of an outbound A2A client.
const a2aClientImportSuffix = "a2a-go/v2/a2aclient"

// outboundA2AClientImports returns one finding per import of the SDK's client
// package (or a package below it) in one source.
func outboundA2AClientImports(filename string, src any) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(path, a2aClientImportSuffix) || strings.Contains(path, a2aClientImportSuffix+"/") {
			out = append(out, fmt.Sprintf("%s imports %s", fset.Position(imp.Pos()), path))
		}
	}
	return out, nil
}

// TestNoOutboundA2AClient: this context is delegated TO and never delegates
// (no live lookups of sibling contexts). No non-test file
// under cmd/ or internal/ may import the A2A client.
func TestNoOutboundA2AClient(t *testing.T) {
	files := append(goFilesUnder(t, "..", false), goFilesUnder(t, filepath.Join("..", "..", "cmd"), false)...)
	if len(files) == 0 {
		t.Fatal("no Go file found: the sensor would pass vacuously")
	}
	for _, path := range files {
		found, err := outboundA2AClientImports(path, nil)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, v := range found {
			t.Errorf("OUTBOUND A2A CLIENT: %s -- this context has no outbound client to a sibling (fleet rule context-boundaries, docs/adr/0022)", v)
		}
	}
}

func TestOutboundA2AClientSensorBites(t *testing.T) {
	for name, tc := range map[string]struct {
		src  string
		want int
	}{
		"the SDK client is flagged":     {"package x\nimport \"github.com/a2aproject/a2a-go/v2/a2aclient\"", 1},
		"an aliased client is flagged":  {"package x\nimport c \"github.com/a2aproject/a2a-go/v2/a2aclient\"", 1},
		"a nested client package":       {"package x\nimport \"github.com/a2aproject/a2a-go/v2/a2aclient/jsonrpc\"", 1},
		"the server SDK package passes": {"package x\nimport \"github.com/a2aproject/a2a-go/v2/a2asrv\"", 0},
		"the core SDK package passes":   {"package x\nimport \"github.com/a2aproject/a2a-go/v2/a2a\"", 0},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := outboundA2AClientImports("src.go", tc.src)
			if err != nil || len(got) != tc.want {
				t.Fatalf("findings = %v (err %v), want %d", got, err, tc.want)
			}
		})
	}
}
