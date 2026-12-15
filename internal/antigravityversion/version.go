// Package antigravityversion tracks the Antigravity Hub release CliRelay claims
// to be when it calls the CloudCode endpoints.
//
// The upstream reads the client identity out of the User-Agent and answers a
// stale one with a reduced model set and a coarser quota view, so the release
// has to keep moving on its own rather than waiting for a code change. The Hub
// publishes its current release on the auto-updater manifest it ships for
// itself; the shipping client also appends a build changelist ("cl=") that is
// pinned per release, verified from the Hub's own `language_server --stamp`
// metadata. Both are needed: a User-Agent that names a release without its
// changelist is not a shape any shipping Hub produces.
package antigravityversion

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

const (
	// FallbackVersion is used until the manifest has been read (or when it
	// cannot be reached). Cloud Code rejects newer models for clients below
	// 2.23.0, so this floor must stay at or above that version.
	FallbackVersion = "2.40.0"

	// HubClientKind is the client token the Hub puts in front of its platform
	// metadata.
	HubClientKind = "aidev_client"

	// ManifestURL is the arm64 macOS auto-updater manifest the Hub publishes for
	// itself; its `version` field is the release the shipping client reports.
	ManifestURL = "https://antigravity-hub-auto-updater-974169037036.us-central1.run.app/manifest/latest-arm64-mac.yml"

	refreshInterval = 6 * time.Hour
	fetchTimeout    = 10 * time.Second
)

// changelists pins the build changelist of each known Hub release. Changelists
// belong to a release, not to the newest manifest, so a newer release that is
// missing here must never inherit an older one: it falls back to the highest
// pinned pair, which keeps version and changelist ordered.
var changelists = map[string]string{
	"2.23.0": "998057262",
	"2.24.0": "1000335682",
	"2.29.0": "1013060670",
	"2.32.1": "1021296516",
	"2.32.2": "1022991777",
	"2.33.0": "1023160026",
	"2.34.0": "1026637980",
	"2.35.0": "1028447422",
	"2.35.1": "1029194470",
	"2.35.2": "1029311855",
	"2.36.0": "1031268331",
	"2.37.0": "1033035865",
	"2.38.0": "1035709027",
	"2.39.0": "1038497264",
	"2.40.0": "1042482837",
}

var releaseVersionRe = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+){1,3}$`)

// platform is the platform metadata the Hub writes, using its own spelling of
// the two fields and the macOS/arm64 values every shipping Hub reports. A
// gateway running on Linux still has to claim an identity that ships.
const platform = "os_type=darwin; arch=arm64"

var (
	mu      sync.RWMutex
	version = FallbackVersion

	// manifestURL is ManifestURL, kept in a variable so tests can point it at a
	// local server.
	manifestURL = ManifestURL
)

// Version returns the Hub release currently advertised.
func Version() string {
	mu.RLock()
	defer mu.RUnlock()
	return version
}

// Changelist returns the build changelist pinned for the release the User-Agent
// advertises.
func Changelist() string {
	_, cl := resolvedRelease(Version())
	return cl
}

// resolvedRelease pairs the tracked release with the changelist that belongs to
// it. A release the manifest reports but that is not pinned yet resolves to the
// highest pinned pair instead of borrowing a foreign changelist: version and
// changelist travel together in a real Hub, so an unmapped pair must not be
// constructed — being one release behind is consistent, a mismatched pair is
// not.
func resolvedRelease(tracked string) (string, string) {
	if cl, ok := changelists[tracked]; ok {
		return tracked, cl
	}
	highestVersion, highestCL := "", ""
	for v, cl := range changelists {
		if compareVersions(v, highestVersion) > 0 {
			highestVersion, highestCL = v, cl
		}
	}
	return highestVersion, highestCL
}

// changelistFor is resolvedRelease narrowed to the changelist.
func changelistFor(version string) string {
	_, cl := resolvedRelease(version)
	return cl
}

// UserAgentFor renders the Hub User-Agent for a release.
func UserAgentFor(version, changelist string) string {
	metadata := HubClientKind + "; " + platform
	if strings.TrimSpace(changelist) != "" {
		metadata += "; cl=" + changelist
	}
	return "antigravity/hub/" + version + " (" + metadata + ")"
}

// UserAgent returns the Hub User-Agent for the tracked release, or for the
// highest pinned release while the tracked one has no pinned changelist.
func UserAgent() string {
	v, cl := resolvedRelease(Version())
	return UserAgentFor(v, cl)
}

// UserAgentFallback returns the User-Agent for FallbackVersion, i.e. what is
// advertised before the manifest has been read.
func UserAgentFallback() string {
	return UserAgentFor(FallbackVersion, changelists[FallbackVersion])
}

// SetVersionForTest pins the tracked release without touching the network.
func SetVersionForTest(v string) (restore func()) {
	v = strings.TrimSpace(v)
	if !releaseVersionRe.MatchString(v) {
		return func() {}
	}
	mu.Lock()
	previous := version
	version = v
	mu.Unlock()
	return func() {
		mu.Lock()
		version = previous
		mu.Unlock()
	}
}

// StartUpdater refreshes the tracked release now and every refreshInterval
// until ctx is cancelled. Failures keep the previous value: a manifest outage
// must never make the advertised identity worse, only staler.
func StartUpdater(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		ticker := time.NewTicker(refreshInterval)
		defer ticker.Stop()
		refresh(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refresh(ctx)
			}
		}
	}()
}

func refresh(ctx context.Context) {
	latest, err := fetchLatestVersion(ctx)
	if err != nil {
		log.Debugf("antigravity version: keeping %s, manifest unavailable: %v", Version(), err)
		return
	}
	mu.Lock()
	previous := version
	version = latest
	mu.Unlock()
	if previous != latest {
		advertised, cl := resolvedRelease(latest)
		if advertised == latest {
			log.Infof("antigravity version: hub manifest moved %s -> %s (cl=%s)", previous, latest, cl)
			return
		}
		log.Infof("antigravity version: hub manifest moved %s -> %s, advertising %s (cl=%s) until %s is pinned", previous, latest, advertised, cl, latest)
	}
}

func fetchLatestVersion(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, errReq := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if errReq != nil {
		return "", errReq
	}
	resp, errDo := http.DefaultClient.Do(req)
	if errDo != nil {
		return "", errDo
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return "", io.ErrUnexpectedEOF
	}
	body, errRead := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if errRead != nil {
		return "", errRead
	}
	var manifest struct {
		Version string `yaml:"version"`
	}
	if errUnmarshal := yaml.Unmarshal(body, &manifest); errUnmarshal != nil {
		return "", errUnmarshal
	}
	candidate := strings.TrimSpace(manifest.Version)
	if !releaseVersionRe.MatchString(candidate) {
		return "", io.ErrUnexpectedEOF
	}
	return candidate, nil
}

// compareVersions orders dotted numeric releases; a missing component counts as
// zero, so "2.35" and "2.35.0" compare equal.
func compareVersions(a, b string) int {
	if b == "" {
		if a == "" {
			return 0
		}
		return 1
	}
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	for i := 0; i < len(aParts) || i < len(bParts); i++ {
		var aPart, bPart int
		if i < len(aParts) {
			aPart = atoiSafe(aParts[i])
		}
		if i < len(bParts) {
			bPart = atoiSafe(bParts[i])
		}
		switch {
		case aPart > bPart:
			return 1
		case aPart < bPart:
			return -1
		}
	}
	return 0
}

func atoiSafe(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return n
		}
		n = n*10 + int(r-'0')
	}
	return n
}
