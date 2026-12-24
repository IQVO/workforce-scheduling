package architecture

import (
	"path/filepath"
	"testing"

	archgo "github.com/arch-go/arch-go/api"
	"github.com/arch-go/arch-go/api/configuration"
)

// internal/composition holds the wiring both binaries share (the pool, the migrations, every use case over the real
// adapters), so the sensors that watch cmd/ watch it too: it is the place that decides which adapter runs.

// The runtime wiring never imports an in-memory adapter (hard rule 2). TestRuntimeBinaryHasNoInMemoryAdapters scans cmd/
// and the composition together; this one names the composition on its own so a failure says where the wiring moved.
func TestCompositionHasNoInMemoryAdapters(t *testing.T) {
	files := goFilesUnder(t, filepath.Join("..", "composition"), false)
	if len(files) == 0 {
		t.Fatal("internal/composition holds no non-test Go file: the sensor would pass vacuously")
	}
	for _, path := range files {
		findings, err := memoryImports(path, nil)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, finding := range findings {
			t.Errorf("%s", runtimeBinaryViolation(finding))
		}
	}
}

// Nothing under internal/adapters, internal/application or internal/domain imports internal/composition: only a cmd/
// package does (ADR 0015).
func TestOnlyCmdImportsTheComposition(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)
	for _, layer := range []string{"**.internal.adapters.**", "**.internal.application.**", "**.internal.domain.**"} {
		rule := &configuration.DependenciesRule{
			Package:            layer,
			ShouldNotDependsOn: &configuration.Dependencies{Internal: []string{"**.internal.composition"}},
		}
		result := archgo.CheckArchitecture(moduleInfo, configuration.Config{DependenciesRules: []*configuration.DependenciesRule{rule}})
		assertPass(t, result)
	}
}

// The composition wires outbound adapters, never an inbound one: the inbound adapters are wired by the cmd that serves them.
func TestTheCompositionImportsNoInboundAdapter(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)
	rule := &configuration.DependenciesRule{
		Package:            "**.internal.composition",
		ShouldNotDependsOn: &configuration.Dependencies{Internal: []string{"**.internal.adapters.inbound.**"}},
	}
	assertPass(t, archgo.CheckArchitecture(moduleInfo, configuration.Config{DependenciesRules: []*configuration.DependenciesRule{rule}}))
}
