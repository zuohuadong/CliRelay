package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

// DefaultCodexLiveMediaMaxSessions is the default in-process Pion WebRTC media session limit.
const DefaultCodexLiveMediaMaxSessions = 32

const (
	EnvWebRTCEnabled      = "CLIRELAY_WEBRTC_ENABLED"
	EnvWebRTCPublicIP     = "CLIRELAY_WEBRTC_PUBLIC_IP"
	EnvWebRTCUDPPortMin   = "CLIRELAY_WEBRTC_UDP_PORT_MIN"
	EnvWebRTCUDPPortMax   = "CLIRELAY_WEBRTC_UDP_PORT_MAX"
	EnvRealtimeHMACSecret = "CLIRELAY_REALTIME_HMAC_SECRET"
)

// CodexLiveICEServerConfig configures one STUN or TURN server used by Pion WebRTC media relay.
type CodexLiveICEServerConfig struct {
	URLs       []string `yaml:"urls" json:"urls"`
	Username   string   `yaml:"username,omitempty" json:"username,omitempty"`
	Credential string   `yaml:"credential,omitempty" json:"credential,omitempty"`
}

// CodexLiveMediaRelayConfig configures the optional in-process Pion WebRTC media relay for Codex Live / Realtime calls.
type CodexLiveMediaRelayConfig struct {
	Enabled                 bool                       `yaml:"enabled,omitempty" json:"enabled"`
	MaxSessions             int                        `yaml:"max-sessions,omitempty" json:"max-sessions,omitempty"`
	PublicIP                string                     `yaml:"public-ip,omitempty" json:"public-ip,omitempty"`
	UDPPortMin              uint16                     `yaml:"udp-port-min,omitempty" json:"udp-port-min,omitempty"`
	UDPPortMax              uint16                     `yaml:"udp-port-max,omitempty" json:"udp-port-max,omitempty"`
	DisablePrivateRemoteIPs bool                       `yaml:"disable-private-remote-ips,omitempty" json:"disable-private-remote-ips,omitempty"`
	ICEServers              []CodexLiveICEServerConfig `yaml:"ice-servers,omitempty" json:"ice-servers,omitempty"`
	ClientSecretHMACKey     string                     `yaml:"client-secret-hmac-key,omitempty" json:"-"`
}

// UnmarshalYAML supports the deprecated allow-private-remote-ips setting while
// preserving the default behavior of allowing private downstream candidates when unset.
func (c *CodexLiveMediaRelayConfig) UnmarshalYAML(value *yaml.Node) error {
	type plain CodexLiveMediaRelayConfig
	var decoded plain
	if errDecode := value.Decode(&decoded); errDecode != nil {
		return errDecode
	}
	var allowPrivate *bool
	var disablePrivate *bool
	if value.Kind == yaml.MappingNode {
		for index := 0; index+1 < len(value.Content); index += 2 {
			key := value.Content[index].Value
			switch key {
			case "allow-private-remote-ips":
				var setting bool
				if errDecode := value.Content[index+1].Decode(&setting); errDecode != nil {
					return fmt.Errorf("decode codex.live-media-relay.allow-private-remote-ips: %w", errDecode)
				}
				allowPrivate = &setting
			case "disable-private-remote-ips":
				var setting bool
				if errDecode := value.Content[index+1].Decode(&setting); errDecode != nil {
					return fmt.Errorf("decode codex.live-media-relay.disable-private-remote-ips: %w", errDecode)
				}
				disablePrivate = &setting
			}
		}
	}
	if allowPrivate != nil && disablePrivate != nil {
		return errors.New("codex.live-media-relay cannot set both allow-private-remote-ips and disable-private-remote-ips")
	}
	if allowPrivate != nil {
		decoded.DisablePrivateRemoteIPs = !*allowPrivate
		log.Warn("codex.live-media-relay.allow-private-remote-ips is deprecated; use disable-private-remote-ips with the inverse value")
	}
	*c = CleanCodexLiveMediaRelay(CodexLiveMediaRelayConfig(decoded))
	return nil
}

// CleanCodexLiveMediaRelay normalizes whitespace and empty entries on a relay config.
func CleanCodexLiveMediaRelay(in CodexLiveMediaRelayConfig) CodexLiveMediaRelayConfig {
	out := in
	out.PublicIP = strings.TrimSpace(out.PublicIP)
	out.ClientSecretHMACKey = strings.TrimSpace(out.ClientSecretHMACKey)
	if len(in.ICEServers) > 0 {
		cleanedServers := make([]CodexLiveICEServerConfig, 0, len(in.ICEServers))
		for _, srv := range in.ICEServers {
			urls := make([]string, 0, len(srv.URLs))
			for _, rawURL := range srv.URLs {
				if trimmed := strings.TrimSpace(rawURL); trimmed != "" {
					urls = append(urls, trimmed)
				}
			}
			username := strings.TrimSpace(srv.Username)
			credential := strings.TrimSpace(srv.Credential)
			if len(urls) == 0 && username == "" && credential == "" {
				continue
			}
			cleanedServers = append(cleanedServers, CodexLiveICEServerConfig{
				URLs:       urls,
				Username:   username,
				Credential: credential,
			})
		}
		if len(cleanedServers) > 0 {
			out.ICEServers = cleanedServers
		} else {
			out.ICEServers = nil
		}
	} else {
		out.ICEServers = nil
	}
	return out
}

// SanitizeCodexLiveMediaRelay normalizes Codex Live media relay settings in-place.
func (cfg *Config) SanitizeCodexLiveMediaRelay() {
	if cfg == nil {
		return
	}
	cfg.Codex.LiveMediaRelay = CleanCodexLiveMediaRelay(cfg.Codex.LiveMediaRelay)
}

func (cfg *Config) applyCodexLiveEnvOverrides() {
	if cfg == nil {
		return
	}
	if raw := strings.TrimSpace(os.Getenv(EnvWebRTCEnabled)); raw != "" {
		switch strings.ToLower(raw) {
		case "1", "true", "yes", "on":
			cfg.Codex.LiveMediaRelay.Enabled = true
		case "0", "false", "no", "off":
			cfg.Codex.LiveMediaRelay.Enabled = false
		}
	}
	if publicIP := strings.TrimSpace(os.Getenv(EnvWebRTCPublicIP)); publicIP != "" {
		cfg.Codex.LiveMediaRelay.PublicIP = publicIP
	}
	if minRaw := strings.TrimSpace(os.Getenv(EnvWebRTCUDPPortMin)); minRaw != "" {
		if parsed, err := strconv.ParseUint(minRaw, 10, 16); err == nil {
			cfg.Codex.LiveMediaRelay.UDPPortMin = uint16(parsed)
		}
	}
	if maxRaw := strings.TrimSpace(os.Getenv(EnvWebRTCUDPPortMax)); maxRaw != "" {
		if parsed, err := strconv.ParseUint(maxRaw, 10, 16); err == nil {
			cfg.Codex.LiveMediaRelay.UDPPortMax = uint16(parsed)
		}
	}
	if secret := strings.TrimSpace(os.Getenv(EnvRealtimeHMACSecret)); secret != "" {
		cfg.Codex.LiveMediaRelay.ClientSecretHMACKey = secret
	}
}

// EffectiveMaxSessions returns the configured media session limit.
func (c CodexLiveMediaRelayConfig) EffectiveMaxSessions() int {
	if c.MaxSessions > 0 {
		return c.MaxSessions
	}
	return DefaultCodexLiveMediaMaxSessions
}

// Validate verifies the Codex Live media relay configuration.
func (c CodexLiveMediaRelayConfig) Validate() error {
	if c.MaxSessions < 0 {
		return errors.New("codex.live-media-relay.max-sessions must not be negative")
	}
	if publicIP := strings.TrimSpace(c.PublicIP); publicIP != "" && net.ParseIP(publicIP) == nil {
		return fmt.Errorf("codex.live-media-relay.public-ip is invalid: %q", publicIP)
	}
	if (c.UDPPortMin == 0) != (c.UDPPortMax == 0) {
		return errors.New("codex.live-media-relay UDP port minimum and maximum must both be set")
	}
	if c.UDPPortMin > c.UDPPortMax {
		return errors.New("codex.live-media-relay.udp-port-min must not exceed udp-port-max")
	}
	if !c.Enabled {
		return nil
	}
	if c.UDPPortMin != 0 {
		availablePorts := int(c.UDPPortMax) - int(c.UDPPortMin) + 1
		requiredPorts := c.EffectiveMaxSessions() * 2
		if availablePorts < requiredPorts {
			return fmt.Errorf("codex.live-media-relay UDP range requires at least %d ports for %d sessions", requiredPorts, c.EffectiveMaxSessions())
		}
	}
	for serverIndex, server := range c.ICEServers {
		if len(server.URLs) == 0 {
			return fmt.Errorf("codex.live-media-relay.ice-servers[%d].urls is required", serverIndex)
		}
		for _, rawURL := range server.URLs {
			parsed, errParse := url.Parse(strings.TrimSpace(rawURL))
			if errParse != nil || parsed.Scheme == "" {
				return fmt.Errorf("codex.live-media-relay.ice-servers[%d] contains an invalid URL", serverIndex)
			}
			switch strings.ToLower(parsed.Scheme) {
			case "stun", "stuns", "turn", "turns":
			default:
				return fmt.Errorf("codex.live-media-relay.ice-servers[%d] uses unsupported scheme %q", serverIndex, parsed.Scheme)
			}
		}
	}
	return nil
}
