package antigravityversion

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUserAgentMatchesTheShippingHubShape(t *testing.T) {
	got := UserAgentFallback()
	want := "antigravity/hub/2.35.2 (aidev_client; os_type=darwin; arch=arm64; cl=1029311855)"
	if got != want {
		t.Fatalf("UserAgentFallback() = %q, want %q", got, want)
	}
}

func TestUserAgentForUnknownReleaseKeepsAnOrderedChangelist(t *testing.T) {
	got := UserAgentFor("2.99.0", changelistFor("2.99.0"))
	if !strings.Contains(got, "cl=") {
		t.Fatalf("UserAgentFor() = %q, want a cl= field", got)
	}
	if !strings.Contains(got, changelists["2.35.2"]) {
		t.Fatalf("UserAgentFor() = %q, want the highest pinned changelist %q", got, changelists["2.35.2"])
	}
}

func TestChangelistIsPinnedPerRelease(t *testing.T) {
	if got, want := changelistFor("2.34.0"), "1026637980"; got != want {
		t.Fatalf("changelistFor(2.34.0) = %q, want %q", got, want)
	}
	if got, want := changelistFor("2.35.1"), "1029194470"; got != want {
		t.Fatalf("changelistFor(2.35.1) = %q, want %q", got, want)
	}
}

func TestSetVersionForTestRestoresPreviousRelease(t *testing.T) {
	before := Version()
	restore := SetVersionForTest("2.40.1")
	if got := Version(); got != "2.40.1" {
		t.Fatalf("Version() = %q, want the pinned release", got)
	}
	restore()
	if got := Version(); got != before {
		t.Fatalf("Version() = %q after restore, want %q", got, before)
	}
}

func TestSetVersionForTestRejectsMalformedRelease(t *testing.T) {
	before := Version()
	SetVersionForTest("not-a-version")
	if got := Version(); got != before {
		t.Fatalf("Version() = %q, want it unchanged", got)
	}
}

func TestFetchLatestVersionReadsTheManifestVersion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("version: 2.36.0\nfiles:\n  - url: x\n    sha512: y\n"))
	}))
	defer server.Close()

	previous := manifestURL
	manifestURL = server.URL
	defer func() {
		manifestURL = previous
	}()

	got, err := fetchLatestVersion(context.Background())
	if err != nil {
		t.Fatalf("fetchLatestVersion: %v", err)
	}
	if got != "2.36.0" {
		t.Fatalf("fetchLatestVersion() = %q, want 2.36.0", got)
	}
}

func TestFetchLatestVersionRejectsMalformedManifest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("version: latest\n"))
	}))
	defer server.Close()

	previous := manifestURL
	manifestURL = server.URL
	defer func() {
		manifestURL = previous
	}()

	if _, err := fetchLatestVersion(context.Background()); err == nil {
		t.Fatal("fetchLatestVersion accepted a malformed version")
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2.35.2", "2.35.1", 1},
		{"2.35.1", "2.35.2", -1},
		{"2.35", "2.35.0", 0},
		{"2.40.0", "", 1},
		{"", "", 0},
	}
	for _, tc := range cases {
		if got := compareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestRefreshKeepsPreviousVersionWhenManifestIsUnreachable(t *testing.T) {
	restore := SetVersionForTest("2.35.2")
	defer restore()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	refresh(ctx)

	if got := Version(); got != "2.35.2" {
		t.Fatalf("Version() = %q, want the previous release kept", got)
	}
}
