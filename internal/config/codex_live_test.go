package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestCodexLiveMediaRelayConfigValidateAndYAML(t *testing.T) {
	raw := `
enabled: true
max-sessions: 16
public-ip: "203.0.113.10"
udp-port-min: 40000
udp-port-max: 40063
allow-private-remote-ips: false
ice-servers:
  - urls:
      - "stun:stun.cloudflare.com:3478"
      - "turns:turn.example.com:5349"
    username: "user"
    credential: "secret"
`
	var cfg CodexLiveMediaRelayConfig
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("yaml.Unmarshal failed: %v", err)
	}
	if !cfg.DisablePrivateRemoteIPs {
		t.Fatal("expected allow-private-remote-ips: false to set DisablePrivateRemoteIPs = true")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() unexpected error: %v", err)
	}
}

func TestCodexLiveMediaRelayConfigRejectsInsufficientUDPPorts(t *testing.T) {
	cfg := CodexLiveMediaRelayConfig{
		Enabled:     true,
		MaxSessions: 32,
		UDPPortMin:  40000,
		UDPPortMax:  40020,
	}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "requires at least 64 ports") {
		t.Fatalf("Validate() = %v, want insufficient UDP ports error", err)
	}
}

func TestCodexLiveMediaRelayConfigRejectsInvalidSchemeAndIP(t *testing.T) {
	badIP := CodexLiveMediaRelayConfig{
		Enabled:  true,
		PublicIP: "not-an-ip",
	}
	if err := badIP.Validate(); err == nil {
		t.Fatal("expected invalid public-ip error")
	}

	badICE := CodexLiveMediaRelayConfig{
		Enabled: true,
		ICEServers: []CodexLiveICEServerConfig{
			{URLs: []string{"https://example.com"}},
		},
	}
	if err := badICE.Validate(); err == nil || !strings.Contains(err.Error(), "unsupported scheme") {
		t.Fatalf("Validate() = %v, want unsupported scheme error", err)
	}
}
