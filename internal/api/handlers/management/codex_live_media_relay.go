package management

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/runtimeconfigpersist"
)

type codexLiveMediaRelayResponse struct {
	LiveMediaRelay config.CodexLiveMediaRelayConfig `json:"live-media-relay"`
	Status         any                              `json:"status,omitempty"`
	Persistent     bool                             `json:"persistent"`
}

// SetCodexLiveStatusProvider registers the runtime status snapshot callback for Pion WebRTC media relay.
func (h *Handler) SetCodexLiveStatusProvider(provider func() any) {
	if h == nil {
		return
	}
	h.codexLiveStatus = provider
}

// GetCodexLiveMediaRelay returns the current node's Pion WebRTC media relay configuration and live session status.
func (h *Handler) GetCodexLiveMediaRelay(c *gin.Context) {
	var current config.CodexLiveMediaRelayConfig
	if h != nil && h.cfg != nil {
		current = config.CleanCodexLiveMediaRelay(h.cfg.Codex.LiveMediaRelay)
	}
	var runtimeStatus any
	if h != nil && h.codexLiveStatus != nil {
		runtimeStatus = h.codexLiveStatus()
	}
	c.JSON(http.StatusOK, codexLiveMediaRelayResponse{
		LiveMediaRelay: current,
		Status:         runtimeStatus,
		Persistent:     h != nil && strings.TrimSpace(h.configFilePath) != "",
	})
}

// PutCodexLiveMediaRelay validates, persists via runtimeconfigpersist.SaveNodeLocalConfig
// (when backed by a node config.yaml), and hot-reloads the Pion WebRTC media relay configuration.
func (h *Handler) PutCodexLiveMediaRelay(c *gin.Context) {
	if h == nil || h.cfg == nil {
		writeServiceUnavailableError(c, "配置服务")
		return
	}
	rawBody, errRead := c.GetRawData()
	if errRead != nil {
		writeInvalidBodyError(c, errRead)
		return
	}

	var next config.CodexLiveMediaRelayConfig
	var wrapper struct {
		LiveMediaRelay *config.CodexLiveMediaRelayConfig `json:"live-media-relay"`
	}
	if errWrap := json.Unmarshal(rawBody, &wrapper); errWrap == nil && wrapper.LiveMediaRelay != nil {
		next = *wrapper.LiveMediaRelay
	} else if errDirect := json.Unmarshal(rawBody, &next); errDirect != nil {
		writeInvalidBodyError(c, errDirect)
		return
	}

	next = config.CleanCodexLiveMediaRelay(next)
	// Preserve existing HMAC key when omitted from JSON response/request round-trips.
	if next.ClientSecretHMACKey == "" {
		next.ClientSecretHMACKey = h.cfg.Codex.LiveMediaRelay.ClientSecretHMACKey
	}
	if errValidate := next.Validate(); errValidate != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": gin.H{
				"code":    "invalid_config",
				"message": errValidate.Error(),
			},
		})
		return
	}

	h.mu.Lock()
	previous := h.cfg.Codex.LiveMediaRelay
	h.cfg.Codex.LiveMediaRelay = next
	configPath := strings.TrimSpace(h.configFilePath)
	if configPath != "" {
		if _, errStat := os.Stat(configPath); errStat == nil {
			if errSave := runtimeconfigpersist.SaveNodeLocalConfig(h.cfg, configPath); errSave != nil {
				h.cfg.Codex.LiveMediaRelay = previous
				h.mu.Unlock()
				writeInternalError(c, "保存 Codex Live WebRTC 媒体中继配置", errSave)
				return
			}
		}
	}
	hook := h.onConfigMutated
	cfgRef := h.cfg
	h.mu.Unlock()

	if hook != nil {
		hook(cfgRef)
	}
	h.GetCodexLiveMediaRelay(c)
}
