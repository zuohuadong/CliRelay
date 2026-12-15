package management

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	providersettings "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/providers"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/runtimeconfig"
	settingsstore "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
)

// meta-api-key: []MetaKey
func (h *ProviderKeysHandler) GetMetaKeys(c *gin.Context) {
	h.jsonWithRequestVersion(c, settingsstore.RuntimeSettingMetaKeys, providerListBody("meta-api-key", providerSettingsService(h, c).MetaKeys()))
}

func (h *ProviderKeysHandler) PutMetaKeys(c *gin.Context) {
	data, err := c.GetRawData()
	if err != nil {
		writeReadBodyError(c, err, 0)
		return
	}
	var arr []config.MetaKey
	if err = json.Unmarshal(data, &arr); err != nil {
		var obj struct {
			Items []config.MetaKey `json:"items"`
		}
		if err2 := json.Unmarshal(data, &obj); err2 != nil || len(obj.Items) == 0 {
			writeInvalidBodyError(c, err)
			return
		}
		arr = obj.Items
	}
	if err := providerSettingsService(h, c).ReplaceMetaKeys(arr); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_provider_config", "Meta 密钥配置校验失败："+err.Error())
		return
	}
	h.persistProviderSettings(c)
}

func (h *ProviderKeysHandler) PatchMetaKey(c *gin.Context) {
	var body struct {
		APIKey *string                     `json:"api-key"`
		Name   *string                     `json:"name"`
		Index  *int                        `json:"index"`
		Value  *providersettings.MetaPatch `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if body.Value == nil {
		writeMissingFieldError(c, "value", "请提供要修改的 Meta 密钥字段对象 value")
		return
	}
	if err := providerSettingsService(h, c).PatchMetaKey(body.Index, body.APIKey, body.Name, *body.Value); err != nil {
		if errors.Is(err, providersettings.ErrItemNotFound) {
			writeNotFoundError(c, "Meta 密钥条目", "")
			return
		}
		writeError(c, http.StatusBadRequest, "invalid_provider_config", "更新 Meta 密钥配置失败："+err.Error())
		return
	}
	h.persistProviderSettings(c)
}

func (h *ProviderKeysHandler) DeleteMetaKey(c *gin.Context) {
	if apiKey := strings.TrimSpace(c.Query("api-key")); apiKey != "" {
		if providerSettingsService(h, c).DeleteMetaKeyByAPIKey(apiKey) {
			h.persistProviderSettings(c)
			return
		}
		writeNotFoundError(c, "Meta 密钥条目", "")
		return
	}
	if name := strings.TrimSpace(c.Query("name")); name != "" {
		if providerSettingsService(h, c).DeleteMetaKeyByName(name) {
			h.persistProviderSettings(c)
			return
		}
		writeNotFoundError(c, "Meta 密钥条目", name)
		return
	}
	if idxStr := c.Query("index"); idxStr != "" {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && providerSettingsService(h, c).DeleteMetaKeyByIndex(idx) {
			h.persistProviderSettings(c)
			return
		}
	}
	writeMissingFieldError(c, "api-key/name/index", "删除 Meta 密钥时必须通过查询参数提供 api-key、name 或 index")
}

// GetClaudeUpstreamRequestCompression returns global claude-upstream-request-compression.
func (h *Handler) GetClaudeUpstreamRequestCompression(c *gin.Context) {
	enabled := false
	if h != nil && h.cfg != nil {
		enabled = h.cfg.ClaudeUpstreamRequestCompression
	}
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingClaudeUpstreamRequestCompression, gin.H{
		"claude-upstream-request-compression": enabled,
	})
}

// PutClaudeUpstreamRequestCompression updates global claude-upstream-request-compression.
func (h *Handler) PutClaudeUpstreamRequestCompression(c *gin.Context) {
	h.updateBoolField(c, func(cfg *config.Config, v bool) {
		cfg.ClaudeUpstreamRequestCompression = v
	})
}
