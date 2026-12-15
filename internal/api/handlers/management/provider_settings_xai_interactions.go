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
	settingsstore "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
)

// xai-api-key: []XAIKey
func (h *ProviderKeysHandler) GetXAIKeys(c *gin.Context) {
	h.jsonWithRequestVersion(c, settingsstore.RuntimeSettingXAIKeys, providerListBody("xai-api-key", providerSettingsService(h, c).XAIKeys()))
}

func (h *ProviderKeysHandler) PutXAIKeys(c *gin.Context) {
	data, err := c.GetRawData()
	if err != nil {
		writeReadBodyError(c, err, 0)
		return
	}
	var arr []config.XAIKey
	if err = json.Unmarshal(data, &arr); err != nil {
		var obj struct {
			Items []config.XAIKey `json:"items"`
		}
		if err2 := json.Unmarshal(data, &obj); err2 != nil || len(obj.Items) == 0 {
			writeInvalidBodyError(c, err)
			return
		}
		arr = obj.Items
	}
	if err := providerSettingsService(h, c).ReplaceXAIKeys(arr); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_provider_config", "xAI 密钥配置校验失败："+err.Error())
		return
	}
	h.persistProviderSettings(c)
}

func (h *ProviderKeysHandler) PatchXAIKey(c *gin.Context) {
	var body struct {
		APIKey *string                    `json:"api-key"`
		Name   *string                    `json:"name"`
		Index  *int                       `json:"index"`
		Value  *providersettings.XAIPatch `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if body.Value == nil {
		writeMissingFieldError(c, "value", "请提供要修改的 xAI 密钥字段对象 value")
		return
	}
	if err := providerSettingsService(h, c).PatchXAIKey(body.Index, body.APIKey, body.Name, *body.Value); err != nil {
		if errors.Is(err, providersettings.ErrItemNotFound) {
			writeNotFoundError(c, "xAI 密钥条目", "")
			return
		}
		writeError(c, http.StatusBadRequest, "invalid_provider_config", "更新 xAI 密钥配置失败："+err.Error())
		return
	}
	h.persistProviderSettings(c)
}

func (h *ProviderKeysHandler) DeleteXAIKey(c *gin.Context) {
	if apiKey := strings.TrimSpace(c.Query("api-key")); apiKey != "" {
		if providerSettingsService(h, c).DeleteXAIKeyByAPIKey(apiKey) {
			h.persistProviderSettings(c)
			return
		}
		writeNotFoundError(c, "xAI 密钥条目", "")
		return
	}
	if name := strings.TrimSpace(c.Query("name")); name != "" {
		if providerSettingsService(h, c).DeleteXAIKeyByName(name) {
			h.persistProviderSettings(c)
			return
		}
		writeNotFoundError(c, "xAI 密钥条目", name)
		return
	}
	if idxStr := c.Query("index"); idxStr != "" {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && providerSettingsService(h, c).DeleteXAIKeyByIndex(idx) {
			h.persistProviderSettings(c)
			return
		}
	}
	writeMissingFieldError(c, "api-key/name/index", "删除 xAI 密钥时必须通过查询参数提供 api-key、name 或 index")
}

// interactions-api-key: []GeminiKey
func (h *ProviderKeysHandler) GetInteractionsKeys(c *gin.Context) {
	h.jsonWithRequestVersion(c, settingsstore.RuntimeSettingInteractionsKeys, providerListBody("interactions-api-key", providerSettingsService(h, c).InteractionsKeys()))
}

func (h *ProviderKeysHandler) PutInteractionsKeys(c *gin.Context) {
	data, err := c.GetRawData()
	if err != nil {
		writeReadBodyError(c, err, 0)
		return
	}
	var arr []config.GeminiKey
	if err = json.Unmarshal(data, &arr); err != nil {
		var obj struct {
			Items []config.GeminiKey `json:"items"`
		}
		if err2 := json.Unmarshal(data, &obj); err2 != nil || len(obj.Items) == 0 {
			writeInvalidBodyError(c, err)
			return
		}
		arr = obj.Items
	}
	if err := providerSettingsService(h, c).ReplaceInteractionsKeys(arr); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_provider_config", "Interactions 密钥配置校验失败："+err.Error())
		return
	}
	h.persistProviderSettings(c)
}

func (h *ProviderKeysHandler) PatchInteractionsKey(c *gin.Context) {
	var body struct {
		APIKey *string                             `json:"api-key"`
		Name   *string                             `json:"name"`
		Index  *int                                `json:"index"`
		Value  *providersettings.InteractionsPatch `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if body.Value == nil {
		writeMissingFieldError(c, "value", "请提供要修改的 Interactions 密钥字段对象 value")
		return
	}
	if err := providerSettingsService(h, c).PatchInteractionsKey(body.Index, body.APIKey, body.Name, *body.Value); err != nil {
		if errors.Is(err, providersettings.ErrItemNotFound) {
			writeNotFoundError(c, "Interactions 密钥条目", "")
			return
		}
		writeError(c, http.StatusBadRequest, "invalid_provider_config", "更新 Interactions 密钥配置失败："+err.Error())
		return
	}
	h.persistProviderSettings(c)
}

func (h *ProviderKeysHandler) DeleteInteractionsKey(c *gin.Context) {
	if apiKey := strings.TrimSpace(c.Query("api-key")); apiKey != "" {
		if providerSettingsService(h, c).DeleteInteractionsKeyByAPIKey(apiKey) {
			h.persistProviderSettings(c)
			return
		}
		writeNotFoundError(c, "Interactions 密钥条目", "")
		return
	}
	if name := strings.TrimSpace(c.Query("name")); name != "" {
		if providerSettingsService(h, c).DeleteInteractionsKeyByName(name) {
			h.persistProviderSettings(c)
			return
		}
		writeNotFoundError(c, "Interactions 密钥条目", name)
		return
	}
	if idxStr := c.Query("index"); idxStr != "" {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && providerSettingsService(h, c).DeleteInteractionsKeyByIndex(idx) {
			h.persistProviderSettings(c)
			return
		}
	}
	writeMissingFieldError(c, "api-key/name/index", "删除 Interactions 密钥时必须通过查询参数提供 api-key、name 或 index")
}
