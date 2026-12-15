//go:build solaris

package codexlive

import (
	"errors"
	"fmt"
	"runtime"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

func newMediaRelay(config.CodexLiveMediaRelayConfig, *mediaSessionLimiter) (mediaRelayFactory, error) {
	return nil, fmt.Errorf("Codex Live WebRTC media relay on %s: %w", runtime.GOOS, errors.ErrUnsupported)
}
