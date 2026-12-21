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
	rebuildGroups()
	modelNames.Unlock()
	t.Cleanup(func() {
		modelNames.Lock()
		modelNames.renames, modelNames.catalogs, modelNames.store = oldRenames, oldCatalogs, oldStore
		rebuildGroups()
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

// TestObserveCatalogPreservesMultiTierRenameHashes 验证同一公开 ID 在 Pro 与 Ultra 上 hash 不同时两个层级都改名后，旧 ID 在两个层级的目录中都解析到各自的当前模型，目录还是旧 ID 的账号用新 ID 也能解析
func TestObserveCatalogPreservesMultiTierRenameHashes(t *testing.T) {
	isolateModelNameState(t)

	makeCatalog := func(id, hash string) ModelCatalog {
		m := Model{ID: id, Hash: hash, Mode: 3, Position: "chat/3"}
		return ModelCatalog{
			models: []Model{m},
			lookup: map[string]int{id: 0},
		}
	}

	// Pro 账号的 gemini-4-neon（hash e6fa609c3fa255c0）改名为 gemini-neon
	observeCatalog("pro-acc", "pro", makeCatalog("gemini-4-neon", "e6fa609c3fa255c0"))
	observeCatalog("pro-acc", "pro", makeCatalog("gemini-neon", "e6fa609c3fa255c0"))

	// Ultra 账号的 gemini-4-neon（hash 797f3d0293f288ad）改名为 gemini-neon
	observeCatalog("ultra-acc", "ultra", makeCatalog("gemini-4-neon", "797f3d0293f288ad"))
	observeCatalog("ultra-acc", "ultra", makeCatalog("gemini-neon", "797f3d0293f288ad"))

	proCatalog := makeCatalog("gemini-neon", "e6fa609c3fa255c0")
	ultraCatalog := makeCatalog("gemini-neon", "797f3d0293f288ad")
	staleCatalog := makeCatalog("gemini-4-neon", "e6fa609c3fa255c0")

	if got, err := proCatalog.Resolve("gemini-4-neon"); err != nil || got.Hash != "e6fa609c3fa255c0" {
		t.Fatalf("pro Resolve(gemini-4-neon) = (%+v, %v), want hash e6fa609c3fa255c0", got, err)
	}
	if got, err := ultraCatalog.Resolve("gemini-4-neon"); err != nil || got.Hash != "797f3d0293f288ad" {
		t.Fatalf("ultra Resolve(gemini-4-neon) = (%+v, %v), want hash 797f3d0293f288ad", got, err)
	}
	if got, err := staleCatalog.Resolve("gemini-neon"); err != nil || got.ID != "gemini-4-neon" {
		t.Fatalf("stale Resolve(gemini-neon) = (%+v, %v), want gemini-4-neon", got, err)
	}
}
