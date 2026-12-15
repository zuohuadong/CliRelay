package providers

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/patchfield"
)

type MetaPatch struct {
	APIKey         *string                 `json:"api-key"`
	Name           *string                 `json:"name"`
	Disabled       *bool                   `json:"disabled"`
	Priority       *int                    `json:"priority"`
	Prefix         *string                 `json:"prefix"`
	BaseURL        *string                 `json:"base-url"`
	ProxyURL       *string                 `json:"proxy-url"`
	ProxyID        *string                 `json:"proxy-id"`
	Headers        *map[string]string      `json:"headers"`
	Models         *[]config.MetaModel     `json:"models"`
	ExcludedModels *[]string               `json:"excluded-models"`
	DisableCooling patchfield.NullableBool `json:"disable-cooling"`
}

func (s *Service) MetaKeys() []config.MetaKey {
	if s == nil || s.cfg == nil || len(s.cfg.MetaKey) == 0 {
		return nil
	}
	out := make([]config.MetaKey, len(s.cfg.MetaKey))
	for i := range s.cfg.MetaKey {
		copyEntry := s.cfg.MetaKey[i]
		NormalizeMetaKey(&copyEntry)
		out[i] = copyEntry
	}
	return out
}

func (s *Service) ReplaceMetaKeys(entries []config.MetaKey) error {
	if s == nil || s.cfg == nil {
		return nil
	}
	filtered := make([]config.MetaKey, 0, len(entries))
	for i := range entries {
		NormalizeMetaKey(&entries[i])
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
	prev := append([]config.MetaKey(nil), s.cfg.MetaKey...)
	next := &config.Config{MetaKey: filtered}
	prepareProviderStableIDs(&config.Config{MetaKey: prev}, next)
	s.cfg.MetaKey = next.MetaKey
	s.cfg.SanitizeMetaKeys()
	if err := s.runValidator(); err != nil {
		s.cfg.MetaKey = prev
		return err
	}
	return nil
}

func (s *Service) PatchMetaKey(index *int, apiKey *string, name *string, patch MetaPatch) error {
	if s == nil || s.cfg == nil {
		return ErrItemNotFound
	}
	targetIndex := -1
	if index != nil && *index >= 0 && *index < len(s.cfg.MetaKey) {
		targetIndex = *index
	}
	if targetIndex == -1 && apiKey != nil {
		match := strings.TrimSpace(*apiKey)
		for i := range s.cfg.MetaKey {
			if s.cfg.MetaKey[i].APIKey == match {
				targetIndex = i
				break
			}
		}
	}
	if targetIndex == -1 && name != nil {
		match := strings.TrimSpace(*name)
		for i := range s.cfg.MetaKey {
			if s.cfg.MetaKey[i].Name == match {
				targetIndex = i
				break
			}
		}
	}
	if targetIndex == -1 {
		return ErrItemNotFound
	}

	entry := s.cfg.MetaKey[targetIndex]
	if patch.APIKey != nil {
		entry.APIKey = strings.TrimSpace(*patch.APIKey)
	}
	if patch.Name != nil {
		entry.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Disabled != nil {
		entry.Disabled = *patch.Disabled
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
		entry.Models = append([]config.MetaModel(nil), (*patch.Models)...)
	}
	if patch.ExcludedModels != nil {
		entry.ExcludedModels = config.NormalizeExcludedModels(*patch.ExcludedModels)
	}
	patch.DisableCooling.Apply(&entry.DisableCooling)
	NormalizeMetaKey(&entry)
	prev := append([]config.MetaKey(nil), s.cfg.MetaKey...)
	s.cfg.MetaKey[targetIndex] = entry
	s.cfg.SanitizeMetaKeys()
	if err := s.runValidator(); err != nil {
		s.cfg.MetaKey = prev
		return err
	}
	return nil
}

func (s *Service) DeleteMetaKeyByAPIKey(apiKey string) bool {
	if s == nil || s.cfg == nil {
		return false
	}
	out := make([]config.MetaKey, 0, len(s.cfg.MetaKey))
	for _, entry := range s.cfg.MetaKey {
		if entry.APIKey != apiKey {
			out = append(out, entry)
		}
	}
	if len(out) == len(s.cfg.MetaKey) {
		return false
	}
	s.cfg.MetaKey = out
	s.cfg.SanitizeMetaKeys()
	return true
}

func (s *Service) DeleteMetaKeyByName(name string) bool {
	if s == nil || s.cfg == nil {
		return false
	}
	out := make([]config.MetaKey, 0, len(s.cfg.MetaKey))
	for _, entry := range s.cfg.MetaKey {
		if entry.Name != name {
			out = append(out, entry)
		}
	}
	if len(out) == len(s.cfg.MetaKey) {
		return false
	}
	s.cfg.MetaKey = out
	s.cfg.SanitizeMetaKeys()
	return true
}

func (s *Service) DeleteMetaKeyByIndex(index int) bool {
	if s == nil || s.cfg == nil || index < 0 || index >= len(s.cfg.MetaKey) {
		return false
	}
	s.cfg.MetaKey = append(s.cfg.MetaKey[:index], s.cfg.MetaKey[index+1:]...)
	s.cfg.SanitizeMetaKeys()
	return true
}

func NormalizeMetaKey(entry *config.MetaKey) {
	if entry == nil {
		return
	}
	entry.APIKey = strings.TrimSpace(entry.APIKey)
	entry.Name = strings.TrimSpace(entry.Name)
	entry.Prefix = strings.TrimSpace(entry.Prefix)
	base := strings.TrimSpace(entry.BaseURL)
	if base == "" {
		base = config.DefaultMetaBaseURL
	} else {
		base = strings.TrimSuffix(base, "/")
	}
	entry.BaseURL = base
	entry.ProxyURL = strings.TrimSpace(entry.ProxyURL)
	entry.ProxyID = strings.TrimSpace(entry.ProxyID)
	entry.Headers = config.NormalizeHeaders(entry.Headers)
	entry.Models = config.NormalizeMetaModels(entry.Models)
	entry.ExcludedModels = config.NormalizeExcludedModels(entry.ExcludedModels)
}
