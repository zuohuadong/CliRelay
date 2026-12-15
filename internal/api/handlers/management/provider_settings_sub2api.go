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

func putSub2APIKeys[T any](h *ProviderKeysHandler, c *gin.Context, label string, replace func(*providersettings.Service, []T) error) {
	data, err := c.GetRawData()
	if err != nil {
		writeReadBodyError(c, err, 0)
		return
	}
	var arr []T
	if err = json.Unmarshal(data, &arr); err != nil {
		var obj struct {
			Items []T `json:"items"`
		}
		if err2 := json.Unmarshal(data, &obj); err2 != nil || len(obj.Items) == 0 {
			writeInvalidBodyError(c, err)
			return
		}
		arr = obj.Items
	}
	if err := replace(providerSettingsService(h, c), arr); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_provider_config", label+" 密钥配置校验失败："+err.Error())
		return
	}
	h.persistProviderSettings(c)
}

func patchSub2APIKey(h *ProviderKeysHandler, c *gin.Context, label string, apply func(*providersettings.Service, *int, *string, *string, providersettings.Sub2APIKeyPatch) error) {
	var body struct {
		APIKey *string                           `json:"api-key"`
		Name   *string                           `json:"name"`
		Index  *int                              `json:"index"`
		Value  *providersettings.Sub2APIKeyPatch `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if body.Value == nil {
		writeMissingFieldError(c, "value", "请提供要修改的 "+label+" 密钥字段对象 value")
		return
	}
	if err := apply(providerSettingsService(h, c), body.Index, body.APIKey, body.Name, *body.Value); err != nil {
		if errors.Is(err, providersettings.ErrItemNotFound) {
			writeNotFoundError(c, label+" 密钥条目", "")
			return
		}
		writeError(c, http.StatusBadRequest, "invalid_provider_config", "更新 "+label+" 密钥配置失败："+err.Error())
		return
	}
	h.persistProviderSettings(c)
}

func deleteSub2APIKey(
	h *ProviderKeysHandler,
	c *gin.Context,
	label string,
	byKey func(*providersettings.Service, string) bool,
	byName func(*providersettings.Service, string) bool,
	byIdx func(*providersettings.Service, int) bool,
) {
	svc := providerSettingsService(h, c)
	if apiKey := strings.TrimSpace(c.Query("api-key")); apiKey != "" {
		if byKey(svc, apiKey) {
			h.persistProviderSettings(c)
			return
		}
		writeNotFoundError(c, label+" 密钥条目", "")
		return
	}
	if name := strings.TrimSpace(c.Query("name")); name != "" {
		if byName(svc, name) {
			h.persistProviderSettings(c)
			return
		}
		writeNotFoundError(c, label+" 密钥条目", name)
		return
	}
	if idxStr := c.Query("index"); idxStr != "" {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && byIdx(svc, idx) {
			h.persistProviderSettings(c)
			return
		}
	}
	writeMissingFieldError(c, "api-key/name/index", "删除 "+label+" 密钥时必须通过查询参数提供 api-key、name 或 index")
}

// zhipu-api-key: []ZhipuKey
func (h *ProviderKeysHandler) GetZhipuKeys(c *gin.Context) {
	h.jsonWithRequestVersion(c, settingsstore.RuntimeSettingZhipuKeys, providerListBody("zhipu-api-key", providerSettingsService(h, c).ZhipuKeys()))
}
func (h *ProviderKeysHandler) PutZhipuKeys(c *gin.Context) {
	putSub2APIKeys(h, c, "Zhipu GLM", (*providersettings.Service).ReplaceZhipuKeys)
}
func (h *ProviderKeysHandler) PatchZhipuKey(c *gin.Context) {
	patchSub2APIKey(h, c, "Zhipu GLM", (*providersettings.Service).PatchZhipuKey)
}
func (h *ProviderKeysHandler) DeleteZhipuKey(c *gin.Context) {
	deleteSub2APIKey(h, c, "Zhipu GLM", (*providersettings.Service).DeleteZhipuKeyByAPIKey, (*providersettings.Service).DeleteZhipuKeyByName, (*providersettings.Service).DeleteZhipuKeyByIndex)
}

// deepseek-api-key: []DeepSeekKey
func (h *ProviderKeysHandler) GetDeepSeekKeys(c *gin.Context) {
	h.jsonWithRequestVersion(c, settingsstore.RuntimeSettingDeepSeekKeys, providerListBody("deepseek-api-key", providerSettingsService(h, c).DeepSeekKeys()))
}
func (h *ProviderKeysHandler) PutDeepSeekKeys(c *gin.Context) {
	putSub2APIKeys(h, c, "DeepSeek", (*providersettings.Service).ReplaceDeepSeekKeys)
}
func (h *ProviderKeysHandler) PatchDeepSeekKey(c *gin.Context) {
	patchSub2APIKey(h, c, "DeepSeek", (*providersettings.Service).PatchDeepSeekKey)
}
func (h *ProviderKeysHandler) DeleteDeepSeekKey(c *gin.Context) {
	deleteSub2APIKey(h, c, "DeepSeek", (*providersettings.Service).DeleteDeepSeekKeyByAPIKey, (*providersettings.Service).DeleteDeepSeekKeyByName, (*providersettings.Service).DeleteDeepSeekKeyByIndex)
}

// minimax-api-key: []MiniMaxKey
func (h *ProviderKeysHandler) GetMiniMaxKeys(c *gin.Context) {
	h.jsonWithRequestVersion(c, settingsstore.RuntimeSettingMiniMaxKeys, providerListBody("minimax-api-key", providerSettingsService(h, c).MiniMaxKeys()))
}
func (h *ProviderKeysHandler) PutMiniMaxKeys(c *gin.Context) {
	putSub2APIKeys(h, c, "MiniMax", (*providersettings.Service).ReplaceMiniMaxKeys)
}
func (h *ProviderKeysHandler) PatchMiniMaxKey(c *gin.Context) {
	patchSub2APIKey(h, c, "MiniMax", (*providersettings.Service).PatchMiniMaxKey)
}
func (h *ProviderKeysHandler) DeleteMiniMaxKey(c *gin.Context) {
	deleteSub2APIKey(h, c, "MiniMax", (*providersettings.Service).DeleteMiniMaxKeyByAPIKey, (*providersettings.Service).DeleteMiniMaxKeyByName, (*providersettings.Service).DeleteMiniMaxKeyByIndex)
}

// typesafe-api-key: []TypeSafeKey
func (h *ProviderKeysHandler) GetTypeSafeKeys(c *gin.Context) {
	h.jsonWithRequestVersion(c, settingsstore.RuntimeSettingTypeSafeKeys, providerListBody("typesafe-api-key", providerSettingsService(h, c).TypeSafeKeys()))
}
func (h *ProviderKeysHandler) PutTypeSafeKeys(c *gin.Context) {
	putSub2APIKeys[config.TypeSafeKey](h, c, "TypeSafe", (*providersettings.Service).ReplaceTypeSafeKeys)
}
func (h *ProviderKeysHandler) PatchTypeSafeKey(c *gin.Context) {
	patchSub2APIKey(h, c, "TypeSafe", (*providersettings.Service).PatchTypeSafeKey)
}
func (h *ProviderKeysHandler) DeleteTypeSafeKey(c *gin.Context) {
	deleteSub2APIKey(h, c, "TypeSafe", (*providersettings.Service).DeleteTypeSafeKeyByAPIKey, (*providersettings.Service).DeleteTypeSafeKeyByName, (*providersettings.Service).DeleteTypeSafeKeyByIndex)
}
