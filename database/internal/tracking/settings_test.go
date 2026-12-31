package tracking

import (
	"testing"
	"time"

	"github.com/gaborage/go-bricks/config"
)

func TestNewSettingsDefaultsWhenConfigNil(t *testing.T) {
	settings := NewSettings(nil)

	if settings.slowQueryThreshold != DefaultSlowQueryThreshold {
		t.Fatalf("expected default slow query threshold, got %v", settings.slowQueryThreshold)
	}
	if settings.maxQueryLength != DefaultMaxQueryLength {
		t.Fatalf("expected default max query length, got %d", settings.maxQueryLength)
	}
	if settings.logQueryParameters {
		t.Fatalf("expected parameters logging disabled by default")
	}
}

func TestNewSettingsUsesPositiveOverrides(t *testing.T) {
	cfg := &config.DatabaseConfig{}
	cfg.Query.Slow.Threshold = 5 * time.Second
	cfg.Query.Log.MaxLength = 123
	cfg.Query.Log.Parameters = true

	settings := NewSettings(cfg)

	if settings.slowQueryThreshold != 5*time.Second {
		t.Fatalf("expected slow query threshold override, got %v", settings.slowQueryThreshold)
	}
	if settings.maxQueryLength != 123 {
		t.Fatalf("expected max length override, got %d", settings.maxQueryLength)
	}
	if !settings.logQueryParameters {
		t.Fatalf("expected parameters logging enabled")
	}
}

func TestNewSettingsIgnoresNonPositiveOverrides(t *testing.T) {
	cfg := &config.DatabaseConfig{}
	cfg.Query.Slow.Threshold = 0
	cfg.Query.Log.MaxLength = -10

	settings := NewSettings(cfg)

	if settings.slowQueryThreshold != DefaultSlowQueryThreshold {
		t.Fatalf("expected default slow query threshold, got %v", settings.slowQueryThreshold)
	}
	if settings.maxQueryLength != DefaultMaxQueryLength {
		t.Fatalf("expected default max query length, got %d", settings.maxQueryLength)
	}
}

// TestNewSettingsSlowQueryEnabled pins the tri-state (ADR-208): only an explicit false turns
// the slow query WARN off, so a section that omits the key and a zero config both keep it.
func TestNewSettingsSlowQueryEnabled(t *testing.T) {
	tests := []struct {
		name string
		cfg  *config.DatabaseConfig
		want bool
	}{
		{name: "nil_config", want: true},
		{name: "absent", cfg: slowQueryConfig(nil), want: true},
		{name: "explicit_true", cfg: slowQueryConfig(new(true)), want: true},
		{name: "explicit_false", cfg: slowQueryConfig(new(false)), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings := NewSettings(tt.cfg)

			if got := settings.isSlow(DefaultSlowQueryThreshold + time.Nanosecond); got != tt.want {
				t.Fatalf("isSlow above the threshold = %v, want %v", got, tt.want)
			}
			if settings.isSlow(DefaultSlowQueryThreshold) {
				t.Fatal("isSlow at the threshold = true, want false")
			}
		})
	}
}

func slowQueryConfig(enabled *bool) *config.DatabaseConfig {
	return &config.DatabaseConfig{Query: config.QueryConfig{Slow: config.SlowQueryConfig{Enabled: enabled}}}
}

func TestSettingsAccessorsReturnStoredValues(t *testing.T) {
	settings := Settings{
		maxQueryLength:     42,
		logQueryParameters: true,
	}

	if settings.MaxQueryLength() != 42 {
		t.Fatalf("unexpected MaxQueryLength value: %d", settings.MaxQueryLength())
	}
	if !settings.LogQueryParameters() {
		t.Fatalf("expected LogQueryParameters to be true")
	}
}
