package runtimeconfig

import (
	"encoding/json"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	log "github.com/sirupsen/logrus"
)

const (
	RuntimeSettingZhipuKeys    = "zhipu-api-key"
	RuntimeSettingDeepSeekKeys = "deepseek-api-key"
	RuntimeSettingMiniMaxKeys  = "minimax-api-key"
	RuntimeSettingTypeSafeKeys = "typesafe-api-key"
)

func sub2apiProviderSpecs() []Spec {
	return []Spec{
		{
			Key: RuntimeSettingZhipuKeys,
			Meaningful: func(cfg *config.Config) bool {
				return len(cfg.ZhipuKey) > 0
			},
			Value: func(cfg *config.Config) any {
				holder := &config.Config{ZhipuKey: append([]config.ZhipuKey(nil), cfg.ZhipuKey...)}
				holder.SanitizeZhipuKeys()
				return holder.ZhipuKey
			},
			Apply: func(cfg *config.Config, raw json.RawMessage) bool {
				var value []config.ZhipuKey
				if err := json.Unmarshal(raw, &value); err != nil {
					log.Warnf("runtimeconfig: decode %s: %v", RuntimeSettingZhipuKeys, err)
					return false
				}
				holder := &config.Config{ZhipuKey: value}
				holder.SanitizeZhipuKeys()
				cfg.ZhipuKey = holder.ZhipuKey
				return true
			},
		},
		{
			Key: RuntimeSettingDeepSeekKeys,
			Meaningful: func(cfg *config.Config) bool {
				return len(cfg.DeepSeekKey) > 0
			},
			Value: func(cfg *config.Config) any {
				holder := &config.Config{DeepSeekKey: append([]config.DeepSeekKey(nil), cfg.DeepSeekKey...)}
				holder.SanitizeDeepSeekKeys()
				return holder.DeepSeekKey
			},
			Apply: func(cfg *config.Config, raw json.RawMessage) bool {
				var value []config.DeepSeekKey
				if err := json.Unmarshal(raw, &value); err != nil {
					log.Warnf("runtimeconfig: decode %s: %v", RuntimeSettingDeepSeekKeys, err)
					return false
				}
				holder := &config.Config{DeepSeekKey: value}
				holder.SanitizeDeepSeekKeys()
				cfg.DeepSeekKey = holder.DeepSeekKey
				return true
			},
		},
		{
			Key: RuntimeSettingMiniMaxKeys,
			Meaningful: func(cfg *config.Config) bool {
				return len(cfg.MiniMaxKey) > 0
			},
			Value: func(cfg *config.Config) any {
				holder := &config.Config{MiniMaxKey: append([]config.MiniMaxKey(nil), cfg.MiniMaxKey...)}
				holder.SanitizeMiniMaxKeys()
				return holder.MiniMaxKey
			},
			Apply: func(cfg *config.Config, raw json.RawMessage) bool {
				var value []config.MiniMaxKey
				if err := json.Unmarshal(raw, &value); err != nil {
					log.Warnf("runtimeconfig: decode %s: %v", RuntimeSettingMiniMaxKeys, err)
					return false
				}
				holder := &config.Config{MiniMaxKey: value}
				holder.SanitizeMiniMaxKeys()
				cfg.MiniMaxKey = holder.MiniMaxKey
				return true
			},
		},
		{
			Key: RuntimeSettingTypeSafeKeys,
			Meaningful: func(cfg *config.Config) bool {
				return len(cfg.TypeSafeKey) > 0
			},
			Value: func(cfg *config.Config) any {
				holder := &config.Config{TypeSafeKey: append([]config.TypeSafeKey(nil), cfg.TypeSafeKey...)}
				holder.SanitizeTypeSafeKeys()
				return holder.TypeSafeKey
			},
			Apply: func(cfg *config.Config, raw json.RawMessage) bool {
				var value []config.TypeSafeKey
				if err := json.Unmarshal(raw, &value); err != nil {
					log.Warnf("runtimeconfig: decode %s: %v", RuntimeSettingTypeSafeKeys, err)
					return false
				}
				holder := &config.Config{TypeSafeKey: value}
				holder.SanitizeTypeSafeKeys()
				cfg.TypeSafeKey = holder.TypeSafeKey
				return true
			},
		},
	}
}
