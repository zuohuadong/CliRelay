package registry

import "sort"

// DevinModelConfig captures the static facts about a Devin / Cognition model.
//
// The catalog is the one the Devin CLI reads for itself: the same ids, the same
// context ceilings, and the thinking levels each model advertises. It is copied
// from upstream (internal/registry/models/devin_models.json) rather than fetched,
// so a model set change shows up as a code change instead of a silent drift.
type DevinModelConfig struct {
	ContextLength       int
	MaxCompletionTokens int
	ThinkingLevels      []string
}

// GetDevinModelConfig returns the static configuration for Devin models.
func GetDevinModelConfig() map[string]*DevinModelConfig {
	return map[string]*DevinModelConfig{
		"swe-2-1":                  {ContextLength: 262144, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"swe-2":                    {ContextLength: 262000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"medium", "high", "max"}},
		"swe-2-flash":              {ContextLength: 262144, MaxCompletionTokens: 64000, ThinkingLevels: []string{"medium", "high", "max"}},
		"claude-fable-5-2":         {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"claude-opus-5-5":          {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"gpt-6-2-astra":            {ContextLength: 1050000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"gpt-6-astra":              {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"gpt-6-sol":                {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "low", "medium", "high", "xhigh", "max"}},
		"gpt-6-luna":               {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "low", "medium", "high", "xhigh", "max"}},
		"gemini-4-carbon":          {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high"}},
		"kimi-k3-1-pro":            {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "max"}},
		"glm-5-3":                  {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "high", "max"}},
		"claude-sonnet-5-5":        {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"gemini-3-8-flash":         {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high"}},
		"claude-opus-4-7":          {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"claude-opus-4-8":          {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"claude-opus-5":            {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"claude-5-fable":           {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"claude-fable-5-1":         {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"claude-sonnet-5":          {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"claude-haiku-5-5":         {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"gemini-3-5-flash":         {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"minimal", "low", "medium", "high"}},
		"gemini-3-6-flash":         {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"minimal", "low", "medium", "high"}},
		"gemini-3-7-flash":         {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high"}},
		"gemini-4-argon":           {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high"}},
		"gemini-4-hydrogen":        {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh"}},
		"gemini-4-neon":            {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh"}},
		"gpt-5-6-sol":              {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "low", "medium", "high", "xhigh", "max"}},
		"gpt-5-6-terra":            {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "low", "medium", "high", "xhigh", "max"}},
		"gpt-5-6-luna":             {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "low", "medium", "high", "xhigh", "max"}},
		"gpt-6-2-sol":              {ContextLength: 1050000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"gpt-6-1-sol":              {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"gpt-6-1-terra":            {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
		"glm-5-2":                  {ContextLength: 200000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "max"}},
		"glm-5-2-1m":               {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "max"}},
		"grok-4-6":                 {ContextLength: 500000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh"}},
		"grok-4-7":                 {ContextLength: 500000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh"}},
		"muse-wonder-1-0":          {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"minimal", "low", "medium", "high", "xhigh", "max"}},
		"nemotron-3-5-super":       {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "medium", "high"}},
		"nemotron-3-5-lightning":   {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "high"}},
		"kimi-k3":                  {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "high", "max"}},
		"glm-5-3-flash":            {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "high", "max"}},
		"deepseek-v4-flash":        {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"high", "max"}},
		"deepseek-v4-1-flash-1017": {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "low", "high", "max"}},
		"swe-1-7":                  {ContextLength: 262000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"medium"}},
		"swe-2-flash-lightning":    {ContextLength: 262144, MaxCompletionTokens: 64000, ThinkingLevels: []string{"medium", "high", "max"}},
		"swe-2-lightning":          {ContextLength: 262144, MaxCompletionTokens: 64000, ThinkingLevels: []string{"medium", "high", "max"}},
		"claude-opus-4-6":          {ContextLength: 200000, MaxCompletionTokens: 64000},
		"claude-opus-4-6-1m":       {ContextLength: 1000000, MaxCompletionTokens: 64000},
		"gpt-5-4":                  {ContextLength: 272000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "low", "medium", "high", "xhigh"}},
		"gpt-5-5":                  {ContextLength: 272000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "low", "medium", "high", "xhigh"}},
		"gpt-5-4-mini":             {ContextLength: 400000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh"}},
		"claude-sonnet-4-6":        {ContextLength: 200000, MaxCompletionTokens: 64000},
		"claude-sonnet-4-6-1m":     {ContextLength: 1000000, MaxCompletionTokens: 64000},
		"kimi-k2-6":                {ContextLength: 262144, MaxCompletionTokens: 64000},
		"kimi-k2-7":                {ContextLength: 262144, MaxCompletionTokens: 64000},
		"nemotron-3-ultra":         {ContextLength: 1000000, MaxCompletionTokens: 64000, ThinkingLevels: []string{"none", "medium", "high"}},
		"swe-1-6":                  {ContextLength: 200000, MaxCompletionTokens: 64000},
		"deepseek-v4-pro":          {ContextLength: 1048576, MaxCompletionTokens: 64000, ThinkingLevels: []string{"high", "max"}},
		"swe-2-1-lightning":        {ContextLength: 262144, MaxCompletionTokens: 64000, ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}},
	}
}

// GetDevinModels renders the catalog as model definitions for listing.
func GetDevinModels() []*ModelInfo {
	cfg := GetDevinModelConfig()
	if len(cfg) == 0 {
		return nil
	}
	models := make([]*ModelInfo, 0, len(cfg))
	for modelID, entry := range cfg {
		if modelID == "" || entry == nil {
			continue
		}
		info := &ModelInfo{
			ID:                  modelID,
			Object:              "model",
			OwnedBy:             "devin",
			Type:                "devin",
			DisplayName:         modelID,
			InputTokenLimit:     entry.ContextLength,
			MaxCompletionTokens: entry.MaxCompletionTokens,
		}
		if len(entry.ThinkingLevels) > 0 {
			info.Thinking = &ThinkingSupport{Levels: entry.ThinkingLevels}
		}
		models = append(models, info)
	}
	sort.Slice(models, func(i, j int) bool {
		return models[i].ID < models[j].ID
	})
	return models
}
