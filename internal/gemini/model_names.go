package gemini

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
)

// DefaultModelID 是解析为各账号官方默认模型的公开 ID
const DefaultModelID = "gemini-default"

// CatalogEntry 是账号目录中一个位置键上的公开 ID 与模型 hash，Alternate 是该位置在两个名称间交替时的另一个 ID
type CatalogEntry struct {
	Position  string `json:"position"`
	ID        string `json:"id"`
	Hash      string `json:"hash,omitempty"`
	Alternate string `json:"alternate,omitempty"`
	// Original 记录本账号在同一位置、同一 hash 下首次观察到的名称。
	Original string `json:"original,omitempty"`
}

// AccountCatalog 是账号最近一次读取的目录：层级、各位置键上的公开 ID 与上锁的公开 ID
type AccountCatalog struct {
	Tier    string         `json:"tier"`
	Entries []CatalogEntry `json:"entries"`
	Locked  []string       `json:"locked,omitempty"`
}

// ModelRename 是一条同一位置模型 hash 不变而公开 ID 变化时的改名记录
type ModelRename struct {
	Current string `json:"current"`
	Hash    string `json:"hash"`
}

// ModelNameStore 保存公开 ID 的改名记录与各账号最近一次读取的目录
type ModelNameStore interface {
	LoadModelNames() (renames map[string]ModelRename, catalogs map[string]AccountCatalog, err error)
	SaveModelNames(accountID string, catalog AccountCatalog, renames map[string]ModelRename) error
}

// modelNames 是进程内的改名记录（旧 ID 到当前 ID 与模型 hash）与各账号最近一次读取的目录
var modelNames struct {
	sync.RWMutex
	renames  map[string]ModelRename
	catalogs map[string]AccountCatalog
	store    ModelNameStore
}

// LoadModelNames 从 store 读入带模型 hash 的改名记录与各账号最近的目录，之后读到的目录写回 store
func LoadModelNames(store ModelNameStore) error {
	loaded, catalogs, err := store.LoadModelNames()
	if err != nil {
		return err
	}
	renames := make(map[string]ModelRename, len(loaded))
	for old, rename := range loaded {
		if rename.Current != "" && rename.Hash != "" {
			renames[old] = rename
		}
	}
	modelNames.Lock()
	defer modelNames.Unlock()
	modelNames.renames, modelNames.catalogs, modelNames.store = renames, catalogs, store
	return nil
}

// NormalizeModelID 返回去掉首尾空白、Gemini API 的 models/ 前缀、社区通用的 google/ 前缀与 Claude Code 1M 上下文模式的 [1m] 后缀并转为小写的模型 ID
func NormalizeModelID(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.TrimSuffix(value, "[1m]")
	value = strings.TrimPrefix(value, "models/")
	return strings.TrimPrefix(value, "google/")
}

// CanonicalModelID 返回规范化后的模型 ID，有改名记录或已知改名时为改名后的当前 ID
func CanonicalModelID(value string) string {
	return ModelPolicyKeys(value)[0]
}

// 已知改名用于没有历史目录的新安装。之后的改名由 observeCatalog 按位置和 hash 识别。
var chatRenames = map[string]string{
	"gemini-4-neon":        "gemini-neon",
	"gemini-4-neon-task":   "gemini-neon-task",
	"gemini-4-carbon":      "gemini-carbon",
	"gemini-4-carbon-task": "gemini-carbon-task",
}

// KnownModelRenames 返回没有历史目录时也能识别的模型改名副本。
func KnownModelRenames() map[string]string {
	modelNames.RLock()
	defer modelNames.RUnlock()
	return maps.Clone(chatRenames)
}

// ModelPolicyKeys 在同一份目录快照中查找策略名。当前名优先，其余历史名
// 按字典序打破冲突，用于配置匹配、模型解析和模型目录别名。
func ModelPolicyKeys(value string) []string {
	id := NormalizeModelID(value)
	modelNames.RLock()
	defer modelNames.RUnlock()
	// 不同账号的同名模型可能有不同 hash，历史记录不一定被折叠成一步。
	// 这里只归并策略名，模型选择仍由账号目录核验。限制步数以防异常循环。
	current := func(name string) string {
		for n := 0; n <= len(modelNames.renames)+len(chatRenames); n++ {
			if r, ok := modelNames.renames[name]; ok {
				name = r.Current
			} else if next, ok := chatRenames[name]; ok {
				if r, reversed := modelNames.renames[next]; reversed && r.Current == name {
					break
				}
				name = next
			} else {
				break
			}
		}
		return name
	}
	target := current(id)
	keys := []string{target}
	for old := range modelNames.renames {
		if old != target && current(old) == target {
			keys = append(keys, old)
		}
	}
	for old := range chatRenames {
		if _, seen := modelNames.renames[old]; !seen && old != target && current(old) == target {
			keys = append(keys, old)
		}
	}
	slices.Sort(keys[1:])
	return keys
}

// ModelPolicyMatch 判断两个模型 ID 是否属于同一个当前模型或改名前的策略名。
func ModelPolicyMatch(left, right string) bool {
	leftKeys, rightKeys := ModelPolicyKeys(left), ModelPolicyKeys(right)
	for _, key := range leftKeys {
		if slices.Contains(rightKeys, key) {
			return true
		}
	}
	return false
}

// IsKnownModelAlias 判断两个模型 ID 是否是已知改名前后的名称，不包含需要目录 hash 校验的动态改名。
func IsKnownModelAlias(left, right string) bool {
	left, right = NormalizeModelID(left), NormalizeModelID(right)
	return chatRenames[left] == right || chatRenames[right] == left
}

// matchesChatName 只接受已知名称，或同一 hash 的目录改名。不能仅凭 mode
// 识别模型，否则后续占用相同位置的其他模型也可能收到兼容参数。
func (m Model) matchesChatName(account, original string) bool {
	for _, name := range []string{original, chatRenames[original]} {
		if name == m.ID {
			return true
		}
		if r, ok := renamedModel(name); ok && r.Current == m.ID && r.Hash != "" && r.Hash == m.Hash {
			return true
		}
	}
	// 全局改名表每个旧名只保存一个 hash，其他批次使用本账号的连续记录。
	modelNames.RLock()
	defer modelNames.RUnlock()
	for _, entry := range modelNames.catalogs[account].Entries {
		if entry.ID == m.ID && entry.Position == m.Position && entry.Hash != "" && entry.Hash == m.Hash &&
			(entry.Original == original || entry.Original == chatRenames[original]) {
			return true
		}
	}
	return false
}

// renamedModel 返回旧 ID 改名后的当前 ID 与模型 hash
func renamedModel(id string) (ModelRename, bool) {
	modelNames.RLock()
	defer modelNames.RUnlock()
	rename, ok := modelNames.renames[id]
	return rename, ok
}

// alternateModel 返回账号最近一次读取的目录中与 id 交替出现在同一位置上的当前 ID
func alternateModel(accountID, id string) (string, bool) {
	id = NormalizeModelID(id)
	modelNames.RLock()
	defer modelNames.RUnlock()
	for _, entry := range modelNames.catalogs[accountID].Entries {
		if entry.Alternate == id && entry.Hash != "" {
			return entry.ID, true
		}
	}
	return "", false
}

// ModelRenames 返回改名记录的副本，键为旧 ID，值为当前 ID 与模型 hash
func ModelRenames() map[string]ModelRename {
	modelNames.RLock()
	defer modelNames.RUnlock()
	return maps.Clone(modelNames.renames)
}

// AccountCatalogs 返回各账号最近一次读取的目录副本
func AccountCatalogs() map[string]AccountCatalog {
	modelNames.RLock()
	defer modelNames.RUnlock()
	return maps.Clone(modelNames.catalogs)
}

// ObserveCatalog 把账号当前的目录与层级交给 observeCatalog，尚未初始化时不做任何事
func (c *Client) ObserveCatalog() {
	bootstrap, err := c.bootstrapSnapshot()
	if err != nil {
		return
	}
	observeCatalog(c.accountID, c.tierFor(bootstrap), bootstrap.Catalog)
}

// observeCatalog 记录账号读到的目录：与该账号上次同层级的目录比较，同一位置键上模型 hash 不变且 ID 由 A 变为 B、A 不在新目录且 B 不在旧目录时记一条改名，已有指向 A 且同 hash 的记录改指 B；B 已记为同 hash 改名到 A 时是目录在两个名称间交替，不记改名，把 A 记为该位置的交替 ID；再保存本次目录
func observeCatalog(accountID, tier string, catalog ModelCatalog) {
	current := AccountCatalog{Tier: tier, Locked: slices.Clone(catalog.locked)}
	ids := make(map[string]bool)
	for _, model := range catalog.models {
		if model.Position == "" || model.Gem != "" {
			continue
		}
		id := strings.ToLower(model.ID)
		current.Entries = append(current.Entries, CatalogEntry{Position: model.Position, ID: id, Hash: model.Hash})
		ids[id] = true
	}
	modelNames.Lock()
	defer modelNames.Unlock()
	if modelNames.renames == nil {
		modelNames.renames = make(map[string]ModelRename)
	}
	if modelNames.catalogs == nil {
		modelNames.catalogs = make(map[string]AccountCatalog)
	}
	previous, seen := modelNames.catalogs[accountID]
	if seen && previous.Tier == tier {
		previousIDs := make(map[string]bool)
		for _, entry := range previous.Entries {
			previousIDs[entry.ID] = true
		}
		for _, entry := range previous.Entries {
			index := slices.IndexFunc(current.Entries, func(next CatalogEntry) bool { return next.Position == entry.Position })
			if index < 0 {
				continue
			}
			next := current.Entries[index]
			if next.ID == entry.ID {
				if entry.Hash != "" && entry.Hash == next.Hash {
					current.Entries[index].Alternate = entry.Alternate
					current.Entries[index].Original = entry.Original
				}
				continue
			}
			if entry.Hash == "" || next.Hash == "" || entry.Hash != next.Hash {
				continue
			}
			if ids[entry.ID] || previousIDs[next.ID] {
				continue
			}
			current.Entries[index].Original = entry.Original
			if entry.Original == "" {
				current.Entries[index].Original = entry.ID
			}
			existing := modelNames.renames[entry.ID]
			reverse := modelNames.renames[next.ID]
			switch {
			case existing.Current == next.ID && existing.Hash == next.Hash:
				continue
			case reverse.Current == entry.ID && reverse.Hash == next.Hash:
				current.Entries[index].Alternate = entry.ID
				continue
			}
			for old, rename := range modelNames.renames {
				if rename.Current == entry.ID && rename.Hash == entry.Hash {
					modelNames.renames[old] = ModelRename{Current: next.ID, Hash: next.Hash}
				}
			}
			modelNames.renames[entry.ID] = ModelRename{Current: next.ID, Hash: next.Hash}
			delete(modelNames.renames, next.ID)
			logging.Info(accountID, "模型改名", "旧 ID", entry.ID, "新 ID", next.ID, "hash", next.Hash)
		}
	}
	modelNames.catalogs[accountID] = current
	if modelNames.store != nil {
		if err := modelNames.store.SaveModelNames(accountID, current, modelNames.renames); err != nil {
			logging.Warn(accountID, "保存模型目录与改名记录失败", "错误", err)
		}
	}
}
