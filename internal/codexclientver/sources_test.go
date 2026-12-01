package codexclientver

import (
	"context"
	"errors"
	"testing"
)

// A blocked or rate-limited GitHub must not freeze the presented client at the
// compiled floor: the npm registry publishes the same version.
func TestReleaseSourcesFallThrough(t *testing.T) {
	restore := setReleaseSourcesForTest([]releaseFetcher{
		func(context.Context) (string, error) { return "", errors.New("403") },
		func(context.Context) (string, error) { return "0.172.0", nil },
		func(context.Context) (string, error) { return "0.160.0", nil },
	})
	t.Cleanup(restore)
	tag, err := fetchReleaseFromSources(context.Background())
	if err != nil {
		t.Fatalf("fetchReleaseFromSources: %v", err)
	}
	if tag != "0.172.0" {
		t.Fatalf("tag = %q, want the first source that answered", tag)
	}
}

func TestReleaseSourcesReportFailureWhenAllFail(t *testing.T) {
	restore := setReleaseSourcesForTest([]releaseFetcher{
		func(context.Context) (string, error) { return "", errors.New("blocked") },
		nil,
	})
	t.Cleanup(restore)
	if _, err := fetchReleaseFromSources(context.Background()); err == nil {
		t.Fatal("want an error when no source answers")
	}
}

func setReleaseSourcesForTest(sources []releaseFetcher) func() {
	prev := releaseSources
	releaseSources = sources
	return func() { releaseSources = prev }
}
