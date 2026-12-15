package providers

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/patchfield"
)

type Sub2APIKeyPatch struct {
	APIKey         *string                 `json:"api-key"`
	Name           *string                 `json:"name"`
	Priority       *int                    `json:"priority"`
	Prefix         *string                 `json:"prefix"`
	BaseURL        *string                 `json:"base-url"`
	APIProtocol    *string                 `json:"api-protocol"`
	ProxyURL       *string                 `json:"proxy-url"`
	ProxyID        *string                 `json:"proxy-id"`
	Headers        *map[string]string      `json:"headers"`
	Models         *[]config.Sub2APIModel  `json:"models"`
	ExcludedModels *[]string               `json:"excluded-models"`
	DisableCooling patchfield.NullableBool `json:"disable-cooling"`
	Disabled       *bool                   `json:"disabled"`
}

type sub2apiKeyAccess[T any] struct {
	apiKey         func(*T) *string
	name           func(*T) *string
	priority       func(*T) *int
	prefix         func(*T) *string
	baseURL        func(*T) *string
	apiProtocol    func(*T) *string
	proxyURL       func(*T) *string
	proxyID        func(*T) *string
	headers        func(*T) *map[string]string
	models         func(*T) *[]config.Sub2APIModel
	excludedModels func(*T) *[]string
	disableCooling func(*T) **bool
	disabled       func(*T) *bool
	defaultBaseURL string
	normalize      func(*T)
	getList        func(*config.Config) *[]T
	sanitize       func(*config.Config)
}

func zhipuKeyAccess() sub2apiKeyAccess[config.ZhipuKey] {
	return sub2apiKeyAccess[config.ZhipuKey]{
		apiKey:         func(e *config.ZhipuKey) *string { return &e.APIKey },
		name:           func(e *config.ZhipuKey) *string { return &e.Name },
		priority:       func(e *config.ZhipuKey) *int { return &e.Priority },
		prefix:         func(e *config.ZhipuKey) *string { return &e.Prefix },
		baseURL:        func(e *config.ZhipuKey) *string { return &e.BaseURL },
		apiProtocol:    func(e *config.ZhipuKey) *string { return &e.APIProtocol },
		proxyURL:       func(e *config.ZhipuKey) *string { return &e.ProxyURL },
		proxyID:        func(e *config.ZhipuKey) *string { return &e.ProxyID },
		headers:        func(e *config.ZhipuKey) *map[string]string { return &e.Headers },
		models:         func(e *config.ZhipuKey) *[]config.Sub2APIModel { return &e.Models },
		excludedModels: func(e *config.ZhipuKey) *[]string { return &e.ExcludedModels },
		disableCooling: func(e *config.ZhipuKey) **bool { return &e.DisableCooling },
		disabled:       func(e *config.ZhipuKey) *bool { return &e.Disabled },
		defaultBaseURL: config.DefaultZhipuBaseURL,
		normalize:      NormalizeZhipuKey,
		getList:        func(c *config.Config) *[]config.ZhipuKey { return &c.ZhipuKey },
		sanitize:       func(c *config.Config) { c.SanitizeZhipuKeys() },
	}
}

func deepSeekKeyAccess() sub2apiKeyAccess[config.DeepSeekKey] {
	return sub2apiKeyAccess[config.DeepSeekKey]{
		apiKey:         func(e *config.DeepSeekKey) *string { return &e.APIKey },
		name:           func(e *config.DeepSeekKey) *string { return &e.Name },
		priority:       func(e *config.DeepSeekKey) *int { return &e.Priority },
		prefix:         func(e *config.DeepSeekKey) *string { return &e.Prefix },
		baseURL:        func(e *config.DeepSeekKey) *string { return &e.BaseURL },
		apiProtocol:    func(e *config.DeepSeekKey) *string { return &e.APIProtocol },
		proxyURL:       func(e *config.DeepSeekKey) *string { return &e.ProxyURL },
		proxyID:        func(e *config.DeepSeekKey) *string { return &e.ProxyID },
		headers:        func(e *config.DeepSeekKey) *map[string]string { return &e.Headers },
		models:         func(e *config.DeepSeekKey) *[]config.Sub2APIModel { return &e.Models },
		excludedModels: func(e *config.DeepSeekKey) *[]string { return &e.ExcludedModels },
		disableCooling: func(e *config.DeepSeekKey) **bool { return &e.DisableCooling },
		disabled:       func(e *config.DeepSeekKey) *bool { return &e.Disabled },
		defaultBaseURL: config.DefaultDeepSeekBaseURL,
		normalize:      NormalizeDeepSeekKey,
		getList:        func(c *config.Config) *[]config.DeepSeekKey { return &c.DeepSeekKey },
		sanitize:       func(c *config.Config) { c.SanitizeDeepSeekKeys() },
	}
}

func miniMaxKeyAccess() sub2apiKeyAccess[config.MiniMaxKey] {
	return sub2apiKeyAccess[config.MiniMaxKey]{
		apiKey:         func(e *config.MiniMaxKey) *string { return &e.APIKey },
		name:           func(e *config.MiniMaxKey) *string { return &e.Name },
		priority:       func(e *config.MiniMaxKey) *int { return &e.Priority },
		prefix:         func(e *config.MiniMaxKey) *string { return &e.Prefix },
		baseURL:        func(e *config.MiniMaxKey) *string { return &e.BaseURL },
		apiProtocol:    func(e *config.MiniMaxKey) *string { return &e.APIProtocol },
		proxyURL:       func(e *config.MiniMaxKey) *string { return &e.ProxyURL },
		proxyID:        func(e *config.MiniMaxKey) *string { return &e.ProxyID },
		headers:        func(e *config.MiniMaxKey) *map[string]string { return &e.Headers },
		models:         func(e *config.MiniMaxKey) *[]config.Sub2APIModel { return &e.Models },
		excludedModels: func(e *config.MiniMaxKey) *[]string { return &e.ExcludedModels },
		disableCooling: func(e *config.MiniMaxKey) **bool { return &e.DisableCooling },
		disabled:       func(e *config.MiniMaxKey) *bool { return &e.Disabled },
		defaultBaseURL: config.DefaultMiniMaxBaseURL,
		normalize:      NormalizeMiniMaxKey,
		getList:        func(c *config.Config) *[]config.MiniMaxKey { return &c.MiniMaxKey },
		sanitize:       func(c *config.Config) { c.SanitizeMiniMaxKeys() },
	}
}

func typeSafeKeyAccess() sub2apiKeyAccess[config.TypeSafeKey] {
	return sub2apiKeyAccess[config.TypeSafeKey]{
		apiKey:         func(e *config.TypeSafeKey) *string { return &e.APIKey },
		name:           func(e *config.TypeSafeKey) *string { return &e.Name },
		priority:       func(e *config.TypeSafeKey) *int { return &e.Priority },
		prefix:         func(e *config.TypeSafeKey) *string { return &e.Prefix },
		baseURL:        func(e *config.TypeSafeKey) *string { return &e.BaseURL },
		proxyURL:       func(e *config.TypeSafeKey) *string { return &e.ProxyURL },
		proxyID:        func(e *config.TypeSafeKey) *string { return &e.ProxyID },
		headers:        func(e *config.TypeSafeKey) *map[string]string { return &e.Headers },
		models:         func(e *config.TypeSafeKey) *[]config.Sub2APIModel { return &e.Models },
		excludedModels: func(e *config.TypeSafeKey) *[]string { return &e.ExcludedModels },
		disableCooling: func(e *config.TypeSafeKey) **bool { return &e.DisableCooling },
		disabled:       func(e *config.TypeSafeKey) *bool { return &e.Disabled },
		defaultBaseURL: config.DefaultTypeSafeBaseURL,
		normalize:      NormalizeTypeSafeKey,
		getList:        func(c *config.Config) *[]config.TypeSafeKey { return &c.TypeSafeKey },
		sanitize:       func(c *config.Config) { c.SanitizeTypeSafeKeys() },
	}
}

func normalizeSub2APIEntry[T any](entry *T, acc sub2apiKeyAccess[T]) {
	if entry == nil {
		return
	}
	*acc.apiKey(entry) = strings.TrimSpace(*acc.apiKey(entry))
	*acc.name(entry) = strings.TrimSpace(*acc.name(entry))
	*acc.prefix(entry) = strings.TrimSpace(*acc.prefix(entry))
	base := strings.TrimSuffix(strings.TrimSpace(*acc.baseURL(entry)), "/")
	if base == "" {
		base = acc.defaultBaseURL
	}
	*acc.baseURL(entry) = base
	if acc.apiProtocol != nil {
		*acc.apiProtocol(entry) = config.NormalizeAPIProtocol(*acc.apiProtocol(entry))
	}
	*acc.proxyURL(entry) = strings.TrimSpace(*acc.proxyURL(entry))
	*acc.proxyID(entry) = strings.TrimSpace(*acc.proxyID(entry))
	*acc.headers(entry) = config.NormalizeHeaders(*acc.headers(entry))
	*acc.models(entry) = config.NormalizeSub2APIModels(*acc.models(entry))
	*acc.excludedModels(entry) = config.NormalizeExcludedModels(*acc.excludedModels(entry))
}

func listSub2APIKeys[T any](s *Service, acc sub2apiKeyAccess[T]) []T {
	if s == nil || s.cfg == nil {
		return nil
	}
	src := *acc.getList(s.cfg)
	if len(src) == 0 {
		return nil
	}
	out := make([]T, len(src))
	for i := range src {
		c := src[i]
		acc.normalize(&c)
		out[i] = c
	}
	return out
}

func replaceSub2APIKeys[T any](s *Service, entries []T, acc sub2apiKeyAccess[T]) error {
	if s == nil || s.cfg == nil {
		return nil
	}
	filtered := make([]T, 0, len(entries))
	for i := range entries {
		acc.normalize(&entries[i])
		if strings.TrimSpace(*acc.apiKey(&entries[i])) == "" {
			continue
		}
		if err := validateOptionalBaseURL(*acc.baseURL(&entries[i])); err != nil {
			return err
		}
		if err := validateOptionalProxyURL(*acc.proxyURL(&entries[i])); err != nil {
			return err
		}
		filtered = append(filtered, entries[i])
	}
	if len(entries) > 0 && len(filtered) == 0 {
		return ErrProviderAPIKeyRequired
	}
	dst := acc.getList(s.cfg)
	prev := append([]T(nil), (*dst)...)
	var prevCfg, nextCfg config.Config
	*acc.getList(&prevCfg) = prev
	*acc.getList(&nextCfg) = filtered
	prepareProviderStableIDs(&prevCfg, &nextCfg)
	*dst = *acc.getList(&nextCfg)
	acc.sanitize(s.cfg)
	if err := s.runValidator(); err != nil {
		*dst = prev
		return err
	}
	return nil
}

func patchSub2APIKey[T any](s *Service, index *int, apiKey *string, name *string, patch Sub2APIKeyPatch, acc sub2apiKeyAccess[T]) error {
	if s == nil || s.cfg == nil {
		return ErrItemNotFound
	}
	list := *acc.getList(s.cfg)
	target := -1
	if index != nil && *index >= 0 && *index < len(list) {
		target = *index
	}
	if target == -1 && apiKey != nil {
		match := strings.TrimSpace(*apiKey)
		for i := range list {
			if *acc.apiKey(&list[i]) == match {
				target = i
				break
			}
		}
	}
	if target == -1 && name != nil {
		match := strings.TrimSpace(*name)
		for i := range list {
			if *acc.name(&list[i]) == match {
				target = i
				break
			}
		}
	}
	if target == -1 {
		return ErrItemNotFound
	}

	entry := list[target]
	if patch.APIKey != nil {
		trimmed := strings.TrimSpace(*patch.APIKey)
		if trimmed == "" {
			return ErrProviderAPIKeyRequired
		}
		*acc.apiKey(&entry) = trimmed
	}
	if patch.Name != nil {
		*acc.name(&entry) = strings.TrimSpace(*patch.Name)
	}
	if patch.Priority != nil {
		*acc.priority(&entry) = *patch.Priority
	}
	if patch.Prefix != nil {
		*acc.prefix(&entry) = strings.TrimSpace(*patch.Prefix)
	}
	if patch.BaseURL != nil {
		trimmed := strings.TrimSpace(*patch.BaseURL)
		if err := validateOptionalBaseURL(trimmed); err != nil {
			return err
		}
		*acc.baseURL(&entry) = trimmed
	}
	if patch.APIProtocol != nil && acc.apiProtocol != nil {
		*acc.apiProtocol(&entry) = config.NormalizeAPIProtocol(*patch.APIProtocol)
	}
	if patch.ProxyURL != nil {
		trimmed := strings.TrimSpace(*patch.ProxyURL)
		if err := validateOptionalProxyURL(trimmed); err != nil {
			return err
		}
		*acc.proxyURL(&entry) = trimmed
	}
	if patch.ProxyID != nil {
		*acc.proxyID(&entry) = strings.TrimSpace(*patch.ProxyID)
	}
	if patch.Headers != nil {
		*acc.headers(&entry) = config.NormalizeHeaders(*patch.Headers)
	}
	if patch.Models != nil {
		*acc.models(&entry) = append([]config.Sub2APIModel(nil), (*patch.Models)...)
	}
	if patch.ExcludedModels != nil {
		*acc.excludedModels(&entry) = config.NormalizeExcludedModels(*patch.ExcludedModels)
	}
	patch.DisableCooling.Apply(acc.disableCooling(&entry))
	if patch.Disabled != nil {
		*acc.disabled(&entry) = *patch.Disabled
	}
	acc.normalize(&entry)
	prev := append([]T(nil), list...)
	(*acc.getList(s.cfg))[target] = entry
	acc.sanitize(s.cfg)
	if err := s.runValidator(); err != nil {
		*acc.getList(s.cfg) = prev
		return err
	}
	return nil
}

func deleteSub2APIKeyByField[T any](s *Service, match string, field func(*T) *string, acc sub2apiKeyAccess[T]) bool {
	if s == nil || s.cfg == nil {
		return false
	}
	list := *acc.getList(s.cfg)
	out := make([]T, 0, len(list))
	for i := range list {
		if *field(&list[i]) != match {
			out = append(out, list[i])
		}
	}
	if len(out) == len(list) {
		return false
	}
	*acc.getList(s.cfg) = out
	acc.sanitize(s.cfg)
	return true
}

func deleteSub2APIKeyByIndex[T any](s *Service, index int, acc sub2apiKeyAccess[T]) bool {
	if s == nil || s.cfg == nil {
		return false
	}
	list := *acc.getList(s.cfg)
	if index < 0 || index >= len(list) {
		return false
	}
	*acc.getList(s.cfg) = append(list[:index], list[index+1:]...)
	acc.sanitize(s.cfg)
	return true
}

func NormalizeZhipuKey(e *config.ZhipuKey)       { normalizeSub2APIEntry(e, zhipuKeyAccess()) }
func NormalizeDeepSeekKey(e *config.DeepSeekKey) { normalizeSub2APIEntry(e, deepSeekKeyAccess()) }
func NormalizeMiniMaxKey(e *config.MiniMaxKey)   { normalizeSub2APIEntry(e, miniMaxKeyAccess()) }
func NormalizeTypeSafeKey(e *config.TypeSafeKey) { normalizeSub2APIEntry(e, typeSafeKeyAccess()) }

func (s *Service) ZhipuKeys() []config.ZhipuKey { return listSub2APIKeys(s, zhipuKeyAccess()) }
func (s *Service) ReplaceZhipuKeys(entries []config.ZhipuKey) error {
	return replaceSub2APIKeys(s, entries, zhipuKeyAccess())
}
func (s *Service) PatchZhipuKey(idx *int, k, n *string, p Sub2APIKeyPatch) error {
	return patchSub2APIKey(s, idx, k, n, p, zhipuKeyAccess())
}
func (s *Service) DeleteZhipuKeyByAPIKey(k string) bool {
	return deleteSub2APIKeyByField(s, k, zhipuKeyAccess().apiKey, zhipuKeyAccess())
}
func (s *Service) DeleteZhipuKeyByName(n string) bool {
	return deleteSub2APIKeyByField(s, n, zhipuKeyAccess().name, zhipuKeyAccess())
}
func (s *Service) DeleteZhipuKeyByIndex(i int) bool {
	return deleteSub2APIKeyByIndex(s, i, zhipuKeyAccess())
}

func (s *Service) DeepSeekKeys() []config.DeepSeekKey { return listSub2APIKeys(s, deepSeekKeyAccess()) }
func (s *Service) ReplaceDeepSeekKeys(entries []config.DeepSeekKey) error {
	return replaceSub2APIKeys(s, entries, deepSeekKeyAccess())
}
func (s *Service) PatchDeepSeekKey(idx *int, k, n *string, p Sub2APIKeyPatch) error {
	return patchSub2APIKey(s, idx, k, n, p, deepSeekKeyAccess())
}
func (s *Service) DeleteDeepSeekKeyByAPIKey(k string) bool {
	return deleteSub2APIKeyByField(s, k, deepSeekKeyAccess().apiKey, deepSeekKeyAccess())
}
func (s *Service) DeleteDeepSeekKeyByName(n string) bool {
	return deleteSub2APIKeyByField(s, n, deepSeekKeyAccess().name, deepSeekKeyAccess())
}
func (s *Service) DeleteDeepSeekKeyByIndex(i int) bool {
	return deleteSub2APIKeyByIndex(s, i, deepSeekKeyAccess())
}

func (s *Service) MiniMaxKeys() []config.MiniMaxKey { return listSub2APIKeys(s, miniMaxKeyAccess()) }
func (s *Service) ReplaceMiniMaxKeys(entries []config.MiniMaxKey) error {
	return replaceSub2APIKeys(s, entries, miniMaxKeyAccess())
}
func (s *Service) PatchMiniMaxKey(idx *int, k, n *string, p Sub2APIKeyPatch) error {
	return patchSub2APIKey(s, idx, k, n, p, miniMaxKeyAccess())
}
func (s *Service) DeleteMiniMaxKeyByAPIKey(k string) bool {
	return deleteSub2APIKeyByField(s, k, miniMaxKeyAccess().apiKey, miniMaxKeyAccess())
}
func (s *Service) DeleteMiniMaxKeyByName(n string) bool {
	return deleteSub2APIKeyByField(s, n, miniMaxKeyAccess().name, miniMaxKeyAccess())
}
func (s *Service) DeleteMiniMaxKeyByIndex(i int) bool {
	return deleteSub2APIKeyByIndex(s, i, miniMaxKeyAccess())
}

func (s *Service) TypeSafeKeys() []config.TypeSafeKey { return listSub2APIKeys(s, typeSafeKeyAccess()) }
func (s *Service) ReplaceTypeSafeKeys(entries []config.TypeSafeKey) error {
	return replaceSub2APIKeys(s, entries, typeSafeKeyAccess())
}
func (s *Service) PatchTypeSafeKey(idx *int, k, n *string, p Sub2APIKeyPatch) error {
	return patchSub2APIKey(s, idx, k, n, p, typeSafeKeyAccess())
}
func (s *Service) DeleteTypeSafeKeyByAPIKey(k string) bool {
	return deleteSub2APIKeyByField(s, k, typeSafeKeyAccess().apiKey, typeSafeKeyAccess())
}
func (s *Service) DeleteTypeSafeKeyByName(n string) bool {
	return deleteSub2APIKeyByField(s, n, typeSafeKeyAccess().name, typeSafeKeyAccess())
}
func (s *Service) DeleteTypeSafeKeyByIndex(i int) bool {
	return deleteSub2APIKeyByIndex(s, i, typeSafeKeyAccess())
}
