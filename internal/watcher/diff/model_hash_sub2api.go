package diff

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

// ComputeSub2APIModelsHash returns a stable hash for Sub2APIModel slices (Zhipu, DeepSeek, MiniMax, TypeSafe).
func ComputeSub2APIModelsHash(models []config.Sub2APIModel) string {
	keys := normalizeModelPairs(func(out func(key string)) {
		for _, model := range models {
			name := strings.TrimSpace(model.Name)
			alias := strings.TrimSpace(model.Alias)
			if name == "" && alias == "" {
				continue
			}
			out(strings.ToLower(name) + "|" + strings.ToLower(alias))
		}
	})
	return hashJoined(keys)
}
