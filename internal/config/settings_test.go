package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestLoadSettings(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want Settings
	}{
		{
			"defaults",
			nil,
			Settings{"/config/feeds.yaml", ":8080", 10 * time.Minute, 30 * time.Second, slog.LevelInfo},
		},
		{
			"empty means default",
			map[string]string{"ANY2RSS_CONFIG": "", "ANY2RSS_LISTEN": "", "ANY2RSS_CACHE_TTL": ""},
			Settings{"/config/feeds.yaml", ":8080", 10 * time.Minute, 30 * time.Second, slog.LevelInfo},
		},
		{
			"all set",
			map[string]string{
				"ANY2RSS_CONFIG":        "/tmp/f.yaml",
				"ANY2RSS_LISTEN":        "127.0.0.1:9000",
				"ANY2RSS_CACHE_TTL":     "1h",
				"ANY2RSS_FETCH_TIMEOUT": "5s",
				"ANY2RSS_LOG_LEVEL":     "debug",
			},
			Settings{"/tmp/f.yaml", "127.0.0.1:9000", time.Hour, 5 * time.Second, slog.LevelDebug},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			got, err := LoadSettings()
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLoadSettingsErrors(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want []string
	}{
		{
			"every problem is reported",
			map[string]string{"ANY2RSS_CACHE_TTL": "ten", "ANY2RSS_FETCH_TIMEOUT": "-1s", "ANY2RSS_LOG_LEVEL": "loud"},
			[]string{"ANY2RSS_CACHE_TTL: ", "ANY2RSS_FETCH_TIMEOUT: must be positive", "ANY2RSS_LOG_LEVEL: "},
		},
		{
			"zero duration",
			map[string]string{"ANY2RSS_CACHE_TTL": "0s"},
			[]string{"ANY2RSS_CACHE_TTL: must be positive"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			got, err := LoadSettings()
			if err == nil {
				t.Fatal("got no error")
			}
			if got.FeedsFile != "/config/feeds.yaml" {
				t.Errorf("FeedsFile = %q, want the default", got.FeedsFile)
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}
