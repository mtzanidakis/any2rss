package source

import (
	"testing"

	"github.com/mtzanidakis/any2rss/internal/config"
)

func TestNew(t *testing.T) {
	t.Parallel()
	logger, _ := testLogger()
	for _, typ := range []string{config.TypeSitemap, config.TypeWordPress} {
		if src, err := New(&config.Feed{Type: typ}, testClient(), logger); err != nil || src == nil {
			t.Errorf("New(%q) = %v, %v", typ, src, err)
		}
	}
	if src, err := New(&config.Feed{Type: "other"}, testClient(), logger); err == nil {
		t.Errorf("New(other) = %v, want an error", src)
	}
}
