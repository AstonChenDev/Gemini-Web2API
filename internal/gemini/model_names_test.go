package gemini

import (
	"slices"
	"testing"
)

func isolateModelNameState(t *testing.T) {
	t.Helper()
	modelNames.Lock()
	oldRenames, oldCatalogs, oldStore := modelNames.renames, modelNames.catalogs, modelNames.store
	modelNames.renames, modelNames.catalogs, modelNames.store = nil, nil, nil
	modelNames.Unlock()
	t.Cleanup(func() {
		modelNames.Lock()
		modelNames.renames, modelNames.catalogs, modelNames.store = oldRenames, oldCatalogs, oldStore
		modelNames.Unlock()
	})
}

func TestKnownModelPolicyAliases(t *testing.T) {
	isolateModelNameState(t)
	for _, tc := range []struct {
		legacy, current string
	}{
		{"gemini-4-neon", "gemini-neon"},
		{"gemini-4-neon-task", "gemini-neon-task"},
		{"gemini-4-carbon", "gemini-carbon"},
		{"gemini-4-carbon-task", "gemini-carbon-task"},
	} {
		if got := CanonicalModelID(tc.legacy); got != tc.current {
			t.Errorf("CanonicalModelID(%q) = %q, want %q", tc.legacy, got, tc.current)
		}
		if got := CanonicalModelID(tc.current); got != tc.current {
			t.Errorf("CanonicalModelID(%q) = %q, want %q", tc.current, got, tc.current)
		}
		if !ModelPolicyMatch(tc.legacy, tc.current) {
			t.Errorf("ModelPolicyMatch(%q, %q) = false", tc.legacy, tc.current)
		}
		if got := ModelPolicyKeys(tc.legacy); !slices.Equal(got, []string{tc.current, tc.legacy}) {
			t.Errorf("ModelPolicyKeys(%q) = %v", tc.legacy, got)
		}
	}
}

func TestModelCatalogResolvesKnownRename(t *testing.T) {
	isolateModelNameState(t)
	catalog := ModelCatalog{lookup: make(map[string]int), defaultIndex: -1}
	catalog.add(Model{ID: "gemini-neon", Hash: "neon", Mode: 3})
	model, err := catalog.Resolve("gemini-4-neon")
	if err != nil || model.ID != "gemini-neon" {
		t.Fatalf("legacy ID resolved to %+v, error %v", model, err)
	}

	legacyCatalog := ModelCatalog{lookup: make(map[string]int), defaultIndex: -1}
	legacyCatalog.add(Model{ID: "gemini-4-carbon", Hash: "carbon", Mode: 8})
	model, err = legacyCatalog.Resolve("gemini-carbon")
	if err != nil || model.ID != "gemini-4-carbon" {
		t.Fatalf("current ID resolved to %+v, error %v", model, err)
	}
}
