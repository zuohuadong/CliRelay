package providers

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/patchfield"
)

type XAIPatch struct {
	APIKey         *string                 `json:"api-key"`
	Name           *string                 `json:"name"`
	Priority       *int                    `json:"priority"`
	Prefix         *string                 `json:"prefix"`
	BaseURL        *string                 `json:"base-url"`
	Websockets     *bool                   `json:"websockets"`
	ProxyURL       *string                 `json:"proxy-url"`
	ProxyID        *string                 `json:"proxy-id"`
	Headers        *map[string]string      `json:"headers"`
	Models         *[]config.CodexModel    `json:"models"`
	ExcludedModels *[]string               `json:"excluded-models"`
	DisableCooling patchfield.NullableBool `json:"disable-cooling"`
}

type InteractionsPatch struct {
	APIKey         *string                 `json:"api-key"`
	Name           *string                 `json:"name"`
	Priority       *int                    `json:"priority"`
	Prefix         *string                 `json:"prefix"`
	BaseURL        *string                 `json:"base-url"`
	ProxyURL       *string                 `json:"proxy-url"`
	ProxyID        *string                 `json:"proxy-id"`
	Headers        *map[string]string      `json:"headers"`
	Models         *[]config.GeminiModel   `json:"models"`
	ExcludedModels *[]string               `json:"excluded-models"`
	DisableCooling patchfield.NullableBool `json:"disable-cooling"`
}

func (s *Service) XAIKeys() []config.XAIKey {
	if s == nil || s.cfg == nil || len(s.cfg.XAIKey) == 0 {
		return nil
	}
	out := make([]config.XAIKey, len(s.cfg.XAIKey))
	for i := range s.cfg.XAIKey {
		copyEntry := s.cfg.XAIKey[i]
		NormalizeXAIKey(&copyEntry)
		out[i] = copyEntry
	}
	return out
}

func (s *Service) ReplaceXAIKeys(entries []config.XAIKey) error {
	if s == nil || s.cfg == nil {
		return nil
	}
	filtered := make([]config.XAIKey, 0, len(entries))
	for i := range entries {
		NormalizeXAIKey(&entries[i])
		if strings.TrimSpace(entries[i].APIKey) == "" {
			continue
		}
		if err := validateOptionalBaseURL(entries[i].BaseURL); err != nil {
			return err
		}
		if err := validateOptionalProxyURL(entries[i].ProxyURL); err != nil {
			return err
		}
		filtered = append(filtered, entries[i])
	}
	if len(entries) > 0 && len(filtered) == 0 {
		return ErrProviderAPIKeyRequired
	}
	prev := append([]config.XAIKey(nil), s.cfg.XAIKey...)
	next := &config.Config{XAIKey: filtered}
	prepareProviderStableIDs(&config.Config{XAIKey: prev}, next)
	s.cfg.XAIKey = next.XAIKey
	s.cfg.SanitizeXAIKeys()
	if err := s.runValidator(); err != nil {
		s.cfg.XAIKey = prev
		return err
	}
	return nil
}

func (s *Service) PatchXAIKey(index *int, apiKey *string, name *string, patch XAIPatch) error {
	if s == nil || s.cfg == nil {
		return ErrItemNotFound
	}
	targetIndex := -1
	if index != nil && *index >= 0 && *index < len(s.cfg.XAIKey) {
		targetIndex = *index
	}
	if targetIndex == -1 && apiKey != nil {
		match := strings.TrimSpace(*apiKey)
		for i := range s.cfg.XAIKey {
			if s.cfg.XAIKey[i].APIKey == match {
				targetIndex = i
				break
			}
		}
	}
	if targetIndex == -1 && name != nil {
		match := strings.TrimSpace(*name)
		for i := range s.cfg.XAIKey {
			if s.cfg.XAIKey[i].Name == match {
				targetIndex = i
				break
			}
		}
	}
	if targetIndex == -1 {
		return ErrItemNotFound
	}

	entry := s.cfg.XAIKey[targetIndex]
	if patch.APIKey != nil {
		trimmed := strings.TrimSpace(*patch.APIKey)
		if trimmed == "" {
			return ErrProviderAPIKeyRequired
		}
		entry.APIKey = trimmed
	}
	if patch.Name != nil {
		entry.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Priority != nil {
		entry.Priority = *patch.Priority
	}
	if patch.Prefix != nil {
		entry.Prefix = strings.TrimSpace(*patch.Prefix)
	}
	if patch.BaseURL != nil {
		trimmed := strings.TrimSpace(*patch.BaseURL)
		if err := validateOptionalBaseURL(trimmed); err != nil {
			return err
		}
		entry.BaseURL = trimmed
	}
	if patch.Websockets != nil {
		entry.Websockets = *patch.Websockets
	}
	if patch.ProxyURL != nil {
		trimmed := strings.TrimSpace(*patch.ProxyURL)
		if err := validateOptionalProxyURL(trimmed); err != nil {
			return err
		}
		entry.ProxyURL = trimmed
	}
	if patch.ProxyID != nil {
		entry.ProxyID = strings.TrimSpace(*patch.ProxyID)
	}
	if patch.Headers != nil {
		entry.Headers = config.NormalizeHeaders(*patch.Headers)
	}
	if patch.Models != nil {
		entry.Models = append([]config.CodexModel(nil), (*patch.Models)...)
	}
	if patch.ExcludedModels != nil {
		entry.ExcludedModels = config.NormalizeExcludedModels(*patch.ExcludedModels)
	}
	patch.DisableCooling.Apply(&entry.DisableCooling)
	NormalizeXAIKey(&entry)
	prev := append([]config.XAIKey(nil), s.cfg.XAIKey...)
	s.cfg.XAIKey[targetIndex] = entry
	s.cfg.SanitizeXAIKeys()
	if err := s.runValidator(); err != nil {
		s.cfg.XAIKey = prev
		return err
	}
	return nil
}

func (s *Service) DeleteXAIKeyByAPIKey(apiKey string) bool {
	if s == nil || s.cfg == nil {
		return false
	}
	out := make([]config.XAIKey, 0, len(s.cfg.XAIKey))
	for _, entry := range s.cfg.XAIKey {
		if entry.APIKey != apiKey {
			out = append(out, entry)
		}
	}
	if len(out) == len(s.cfg.XAIKey) {
		return false
	}
	s.cfg.XAIKey = out
	s.cfg.SanitizeXAIKeys()
	return true
}

func (s *Service) DeleteXAIKeyByName(name string) bool {
	if s == nil || s.cfg == nil {
		return false
	}
	out := make([]config.XAIKey, 0, len(s.cfg.XAIKey))
	for _, entry := range s.cfg.XAIKey {
		if entry.Name != name {
			out = append(out, entry)
		}
	}
	if len(out) == len(s.cfg.XAIKey) {
		return false
	}
	s.cfg.XAIKey = out
	s.cfg.SanitizeXAIKeys()
	return true
}

func (s *Service) DeleteXAIKeyByIndex(index int) bool {
	if s == nil || s.cfg == nil || index < 0 || index >= len(s.cfg.XAIKey) {
		return false
	}
	s.cfg.XAIKey = append(s.cfg.XAIKey[:index], s.cfg.XAIKey[index+1:]...)
	s.cfg.SanitizeXAIKeys()
	return true
}

func NormalizeXAIKey(entry *config.XAIKey) {
	if entry == nil {
		return
	}
	entry.APIKey = strings.TrimSpace(entry.APIKey)
	entry.Name = strings.TrimSpace(entry.Name)
	entry.Prefix = strings.TrimSpace(entry.Prefix)
	base := strings.TrimSpace(entry.BaseURL)
	if base == "" {
		base = config.DefaultXAIBaseURL
	} else {
		base = strings.TrimSuffix(base, "/")
	}
	entry.BaseURL = base
	entry.AlphaSearch = false
	entry.ProxyURL = strings.TrimSpace(entry.ProxyURL)
	entry.ProxyID = strings.TrimSpace(entry.ProxyID)
	entry.Headers = config.NormalizeHeaders(entry.Headers)
	entry.Models = config.NormalizeCodexModels(entry.Models)
	entry.ExcludedModels = config.NormalizeExcludedModels(entry.ExcludedModels)
}

func (s *Service) InteractionsKeys() []config.GeminiKey {
	if s == nil || s.cfg == nil || len(s.cfg.InteractionsKey) == 0 {
		return nil
	}
	out := make([]config.GeminiKey, len(s.cfg.InteractionsKey))
	for i := range s.cfg.InteractionsKey {
		copyEntry := s.cfg.InteractionsKey[i]
		NormalizeInteractionsKey(&copyEntry)
		out[i] = copyEntry
	}
	return out
}

func (s *Service) ReplaceInteractionsKeys(entries []config.GeminiKey) error {
	if s == nil || s.cfg == nil {
		return nil
	}
	filtered := make([]config.GeminiKey, 0, len(entries))
	for i := range entries {
		NormalizeInteractionsKey(&entries[i])
		if strings.TrimSpace(entries[i].APIKey) == "" {
			continue
		}
		if err := validateOptionalBaseURL(entries[i].BaseURL); err != nil {
			return err
		}
		if err := validateOptionalProxyURL(entries[i].ProxyURL); err != nil {
			return err
		}
		filtered = append(filtered, entries[i])
	}
	if len(entries) > 0 && len(filtered) == 0 {
		return ErrProviderAPIKeyRequired
	}
	prev := append([]config.GeminiKey(nil), s.cfg.InteractionsKey...)
	next := &config.Config{InteractionsKey: filtered}
	prepareProviderStableIDs(&config.Config{InteractionsKey: prev}, next)
	s.cfg.InteractionsKey = next.InteractionsKey
	s.cfg.SanitizeInteractionsKeys()
	if err := s.runValidator(); err != nil {
		s.cfg.InteractionsKey = prev
		return err
	}
	return nil
}

func (s *Service) PatchInteractionsKey(index *int, apiKey *string, name *string, patch InteractionsPatch) error {
	if s == nil || s.cfg == nil {
		return ErrItemNotFound
	}
	targetIndex := -1
	if index != nil && *index >= 0 && *index < len(s.cfg.InteractionsKey) {
		targetIndex = *index
	}
	if targetIndex == -1 && apiKey != nil {
		match := strings.TrimSpace(*apiKey)
		for i := range s.cfg.InteractionsKey {
			if s.cfg.InteractionsKey[i].APIKey == match {
				targetIndex = i
				break
			}
		}
	}
	if targetIndex == -1 && name != nil {
		match := strings.TrimSpace(*name)
		for i := range s.cfg.InteractionsKey {
			if s.cfg.InteractionsKey[i].Name == match {
				targetIndex = i
				break
			}
		}
	}
	if targetIndex == -1 {
		return ErrItemNotFound
	}

	entry := s.cfg.InteractionsKey[targetIndex]
	if patch.APIKey != nil {
		trimmed := strings.TrimSpace(*patch.APIKey)
		if trimmed == "" {
			return ErrProviderAPIKeyRequired
		}
		entry.APIKey = trimmed
	}
	if patch.Name != nil {
		entry.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Priority != nil {
		entry.Priority = *patch.Priority
	}
	if patch.Prefix != nil {
		entry.Prefix = strings.TrimSpace(*patch.Prefix)
	}
	if patch.BaseURL != nil {
		trimmed := strings.TrimSpace(*patch.BaseURL)
		if err := validateOptionalBaseURL(trimmed); err != nil {
			return err
		}
		entry.BaseURL = trimmed
	}
	if patch.ProxyURL != nil {
		trimmed := strings.TrimSpace(*patch.ProxyURL)
		if err := validateOptionalProxyURL(trimmed); err != nil {
			return err
		}
		entry.ProxyURL = trimmed
	}
	if patch.ProxyID != nil {
		entry.ProxyID = strings.TrimSpace(*patch.ProxyID)
	}
	if patch.Headers != nil {
		entry.Headers = config.NormalizeHeaders(*patch.Headers)
	}
	if patch.Models != nil {
		entry.Models = append([]config.GeminiModel(nil), (*patch.Models)...)
	}
	if patch.ExcludedModels != nil {
		entry.ExcludedModels = config.NormalizeExcludedModels(*patch.ExcludedModels)
	}
	patch.DisableCooling.Apply(&entry.DisableCooling)
	NormalizeInteractionsKey(&entry)
	prev := append([]config.GeminiKey(nil), s.cfg.InteractionsKey...)
	s.cfg.InteractionsKey[targetIndex] = entry
	s.cfg.SanitizeInteractionsKeys()
	if err := s.runValidator(); err != nil {
		s.cfg.InteractionsKey = prev
		return err
	}
	return nil
}

func (s *Service) DeleteInteractionsKeyByAPIKey(apiKey string) bool {
	if s == nil || s.cfg == nil {
		return false
	}
	out := make([]config.GeminiKey, 0, len(s.cfg.InteractionsKey))
	for _, entry := range s.cfg.InteractionsKey {
		if entry.APIKey != apiKey {
			out = append(out, entry)
		}
	}
	if len(out) == len(s.cfg.InteractionsKey) {
		return false
	}
	s.cfg.InteractionsKey = out
	s.cfg.SanitizeInteractionsKeys()
	return true
}

func (s *Service) DeleteInteractionsKeyByName(name string) bool {
	if s == nil || s.cfg == nil {
		return false
	}
	out := make([]config.GeminiKey, 0, len(s.cfg.InteractionsKey))
	for _, entry := range s.cfg.InteractionsKey {
		if entry.Name != name {
			out = append(out, entry)
		}
	}
	if len(out) == len(s.cfg.InteractionsKey) {
		return false
	}
	s.cfg.InteractionsKey = out
	s.cfg.SanitizeInteractionsKeys()
	return true
}

func (s *Service) DeleteInteractionsKeyByIndex(index int) bool {
	if s == nil || s.cfg == nil || index < 0 || index >= len(s.cfg.InteractionsKey) {
		return false
	}
	s.cfg.InteractionsKey = append(s.cfg.InteractionsKey[:index], s.cfg.InteractionsKey[index+1:]...)
	s.cfg.SanitizeInteractionsKeys()
	return true
}

func NormalizeInteractionsKey(entry *config.GeminiKey) {
	if entry == nil {
		return
	}
	entry.APIKey = strings.TrimSpace(entry.APIKey)
	entry.Name = strings.TrimSpace(entry.Name)
	entry.Prefix = strings.TrimSpace(entry.Prefix)
	entry.BaseURL = strings.TrimSuffix(strings.TrimSpace(entry.BaseURL), "/")
	entry.ProxyURL = strings.TrimSpace(entry.ProxyURL)
	entry.ProxyID = strings.TrimSpace(entry.ProxyID)
	entry.Headers = config.NormalizeHeaders(entry.Headers)
	entry.Models = config.NormalizeGeminiModels(entry.Models)
	entry.ExcludedModels = config.NormalizeExcludedModels(entry.ExcludedModels)
}
