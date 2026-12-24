// Package config loads and validates the server settings and the feeds file.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"time"

	"github.com/caarlos0/env/v11"
)

const envPrefix = "ANY2RSS_"

// Settings are the server settings, read from the environment.
type Settings struct {
	FeedsFile    string        `env:"CONFIG" envDefault:"/config/feeds.yaml"`
	Listen       string        `env:"LISTEN" envDefault:":8080"`
	CacheTTL     time.Duration `env:"CACHE_TTL" envDefault:"10m"`
	FetchTimeout time.Duration `env:"FETCH_TIMEOUT" envDefault:"30s"`
	LogLevel     slog.Level    `env:"LOG_LEVEL" envDefault:"info"`
}

// LoadSettings reads the settings from the environment. The error joins every
// problem, and the settings without a problem are valid even then.
func LoadSettings() (Settings, error) {
	s, err := env.ParseAsWithOptions[Settings](env.Options{
		Prefix: envPrefix,
		FuncMap: map[reflect.Type]env.ParserFunc{
			reflect.TypeFor[time.Duration](): func(v string) (any, error) { return parseDuration(v) },
		},
	})
	if err == nil {
		return s, nil
	}

	var all env.AggregateError
	if !errors.As(err, &all) {
		return s, fmt.Errorf("read the environment: %w", err)
	}
	errs := make([]error, 0, len(all.Errors))
	for _, err := range all.Errors {
		// The library names the struct field, the user knows the variable.
		var parseErr env.ParseError
		if errors.As(err, &parseErr) {
			if f, ok := reflect.TypeFor[Settings]().FieldByName(parseErr.Name); ok {
				err = fmt.Errorf("%s%s: %w", envPrefix, f.Tag.Get("env"), parseErr.Err)
			}
		}
		errs = append(errs, err)
	}
	return s, errors.Join(errs...)
}

func parseDuration(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, err
	}
	if d <= 0 {
		return 0, fmt.Errorf("must be positive, got %s", s)
	}
	return d, nil
}
