package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateSchedulerTimezoneDefault(t *testing.T) {
	tests := []struct {
		name             string
		input            string
		expectedTimezone string
	}{
		{name: "empty_defaults_to_utc", input: "", expectedTimezone: "UTC"},
		{name: "explicit_utc_preserved", input: "UTC", expectedTimezone: "UTC"},
		{name: "iana_name_preserved", input: "America/New_York", expectedTimezone: "America/New_York"},
		{name: "asia_iana_preserved", input: "Asia/Tokyo", expectedTimezone: "Asia/Tokyo"},
		{name: "europe_iana_preserved", input: "Europe/London", expectedTimezone: "Europe/London"},
		{name: "dash_sentinel_preserved", input: "-", expectedTimezone: "-"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &SchedulerConfig{Timezone: tt.input}
			err := normalizeScheduler(cfg)
			require.NoError(t, err)
			assert.Equal(t, tt.expectedTimezone, cfg.Timezone)
		})
	}
}

func TestValidateSchedulerTimezoneRejectsInvalid(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "unknown_iana_name", input: "Not/AZone"},
		{name: "garbage_string", input: "xyz"},
		{name: "numeric_offset_not_iana", input: "+05:30"},
		{name: "literal_local_rejected", input: "Local"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &SchedulerConfig{Timezone: tt.input}
			err := normalizeScheduler(cfg)
			assertValidationError(t, err, "scheduler.timezone")
		})
	}
}

func TestValidateSchedulerTimezoneWiredIntoValidate(t *testing.T) {
	cfg := createValidFullConfig()
	cfg.Scheduler.Timezone = "Not/AZone"
	err := Validate(cfg)
	require.Error(t, err)
	assert.ErrorContains(t, err, "scheduler config:") //nolint:testifylint // wrapper prefix; the independent inner-cause clause follows
	require.ErrorContains(t, err, "scheduler.timezone")
}

func TestNormalizeSchedulerTimeoutDefaults(t *testing.T) {
	tests := []struct {
		name             string
		shutdown         time.Duration
		slowJob          time.Duration
		expectedShutdown time.Duration
		expectedSlowJob  time.Duration
	}{
		{
			name:             "zero_fills_both_defaults",
			expectedShutdown: 30 * time.Second,
			expectedSlowJob:  25 * time.Second,
		},
		{
			name:             "explicit_values_preserved",
			shutdown:         90 * time.Second,
			slowJob:          2 * time.Second,
			expectedShutdown: 90 * time.Second,
			expectedSlowJob:  2 * time.Second,
		},
		{
			name:             "zero_fills_only_the_unset_key",
			slowJob:          2 * time.Second,
			expectedShutdown: 30 * time.Second,
			expectedSlowJob:  2 * time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &SchedulerConfig{Timeout: SchedulerTimeoutConfig{Shutdown: tt.shutdown, SlowJob: tt.slowJob}}

			require.NoError(t, normalizeScheduler(cfg))

			assert.Equal(t, tt.expectedShutdown, cfg.Timeout.Shutdown)
			assert.Equal(t, tt.expectedSlowJob, cfg.Timeout.SlowJob)
		})
	}
}

// TestValidateSchedulerSummaryWindow pins scheduler.summary.window at startup: zero
// becomes 5m, and a window that is negative, under 1m, or does not divide 24h fails.
func TestValidateSchedulerSummaryWindow(t *testing.T) {
	tests := []struct {
		name    string
		window  time.Duration
		want    time.Duration
		wantErr bool
	}{
		{name: "zero_becomes_five_minutes", want: 5 * time.Minute},
		{name: "one_minute_floor_accepted", window: time.Minute, want: time.Minute},
		{name: "one_day_accepted", window: 24 * time.Hour, want: 24 * time.Hour},
		{name: "thirty_seconds_rejected", window: 30 * time.Second, wantErr: true},
		{name: "seven_minutes_rejected", window: 7 * time.Minute, wantErr: true},
		{name: "two_days_rejected", window: 48 * time.Hour, wantErr: true},
		{name: "negative_rejected", window: -time.Minute, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := createValidFullConfig()
			cfg.Scheduler.Summary.Window = tt.window

			err := Validate(cfg)

			if tt.wantErr {
				assertValidationError(t, err, "scheduler.summary.window")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg.Scheduler.Summary.Window)
		})
	}
}

// A negative duration used to be absorbed by the scheduler module's use-time
// fallback. With that fallback gone it would reach the module verbatim, so
// normalization rejects it here instead.
func TestNormalizeSchedulerRejectsNegativeTimeouts(t *testing.T) {
	tests := []struct {
		name    string
		timeout SchedulerTimeoutConfig
		field   string
	}{
		{
			name:    "negative_shutdown",
			timeout: SchedulerTimeoutConfig{Shutdown: -time.Second},
			field:   "scheduler.timeout.shutdown",
		},
		{
			name:    "negative_slowjob",
			timeout: SchedulerTimeoutConfig{SlowJob: -time.Second},
			field:   "scheduler.timeout.slowjob",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := normalizeScheduler(&SchedulerConfig{Timeout: tt.timeout})

			assertValidationError(t, err, tt.field)
		})
	}
}

// The keys reach hand-built configs through Validate (ADR-064), which is the
// only path that ever normalized them for a config koanf never loaded.
func TestValidateFillsSchedulerTimeoutsOnHandBuiltConfig(t *testing.T) {
	cfg := createValidFullConfig()
	cfg.Scheduler.Timeout = SchedulerTimeoutConfig{}

	require.NoError(t, Validate(cfg))

	assert.Equal(t, 30*time.Second, cfg.Scheduler.Timeout.Shutdown)
	assert.Equal(t, 25*time.Second, cfg.Scheduler.Timeout.SlowJob)
}

func TestValidateSchedulerCIDRListRejectsAllInvalid(t *testing.T) {
	tests := []struct {
		name      string
		security  SchedulerSecurityConfig
		wantField string
	}{
		{
			name:      "allowlist_all_invalid",
			security:  SchedulerSecurityConfig{CIDRAllowlist: []string{"not-a-cidr", "also-bad"}},
			wantField: "scheduler.security.cidrallowlist",
		},
		{
			name:      "trustedproxies_all_invalid",
			security:  SchedulerSecurityConfig{TrustedProxies: []string{"garbage"}},
			wantField: "scheduler.security.trustedproxies",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &SchedulerConfig{Security: tt.security, Summary: SchedulerSummaryConfig{Window: defaultSchedulerSummaryWindow}}
			err := checkScheduler(cfg)
			assertValidationError(t, err, tt.wantField)
		})
	}
}

func TestValidateSchedulerCIDRListAcceptsValidCases(t *testing.T) {
	tests := []struct {
		name     string
		security SchedulerSecurityConfig
	}{
		{name: "empty_lists", security: SchedulerSecurityConfig{}},
		{name: "single_valid", security: SchedulerSecurityConfig{CIDRAllowlist: []string{"10.0.0.0/8"}}},
		{name: "valid_multi", security: SchedulerSecurityConfig{CIDRAllowlist: []string{"10.0.0.0/8", "192.168.0.0/16"}}},
		{name: "partial_invalid_keeps_valid", security: SchedulerSecurityConfig{CIDRAllowlist: []string{"10.0.0.0/8", "bad"}}},
		{name: "valid_trustedproxies", security: SchedulerSecurityConfig{TrustedProxies: []string{"172.16.0.0/12"}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &SchedulerConfig{Security: tt.security, Summary: SchedulerSummaryConfig{Window: defaultSchedulerSummaryWindow}}
			require.NoError(t, checkScheduler(cfg))
		})
	}
}

// TestLoadFailsOnAllInvalidCIDRAllowlistEnv proves the env -> comma-split -> validate
// chain: a multi-element env list of invalid CIDRs splits into several invalid entries,
// which then fail startup instead of silently degrading to localhost-only.
func TestLoadFailsOnAllInvalidCIDRAllowlistEnv(t *testing.T) {
	clearEnvironmentVariables()
	t.Setenv("SCHEDULER_SECURITY_CIDRALLOWLIST", "bad1,bad2")
	cfg, err := Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "scheduler.security.cidrallowlist")
}

// TestValidateSchedulerCIDRListRejectsHostBits pins that an entry with host bits fails
// startup on both scheduler keys instead of widening to its network (ADR-187): unlike an
// unparseable entry, it would not be dropped, it would be read as a larger range.
func TestValidateSchedulerCIDRListRejectsHostBits(t *testing.T) {
	tests := []struct {
		name      string
		security  SchedulerSecurityConfig
		wantField string
		wantRange string
	}{
		{
			name:      "allowlist_loopback_host_with_range_prefix",
			security:  SchedulerSecurityConfig{CIDRAllowlist: []string{"127.0.0.1/8", "::1/128"}},
			wantField: "scheduler.security.cidrallowlist",
			wantRange: "127.0.0.0/8",
		},
		{
			name:      "allowlist_host_bits_beside_a_valid_entry",
			security:  SchedulerSecurityConfig{CIDRAllowlist: []string{"10.0.0.0/8", "192.168.1.55/16"}},
			wantField: "scheduler.security.cidrallowlist",
			wantRange: "192.168.0.0/16",
		},
		{
			name:      "trustedproxies_loopback_host_with_range_prefix",
			security:  SchedulerSecurityConfig{TrustedProxies: []string{"127.0.0.1/8"}},
			wantField: "scheduler.security.trustedproxies",
			wantRange: "127.0.0.0/8",
		},
		{
			name:      "trustedproxies_ipv6_host_bits",
			security:  SchedulerSecurityConfig{TrustedProxies: []string{"2001:db8::1/32"}},
			wantField: "scheduler.security.trustedproxies",
			wantRange: "2001:db8::/32",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &SchedulerConfig{Security: tt.security, Summary: SchedulerSummaryConfig{Window: defaultSchedulerSummaryWindow}}
			err := checkScheduler(cfg)
			assertValidationError(t, err, tt.wantField)
			require.ErrorContains(t, err, "host bits set")
			assert.ErrorContains(t, err, tt.wantRange)
		})
	}

	t.Run("single_hosts_in_cidr_form_are_valid", func(t *testing.T) {
		cfg := &SchedulerConfig{
			Security: SchedulerSecurityConfig{CIDRAllowlist: []string{"127.0.0.1/32", "::1/128"}, TrustedProxies: []string{"10.0.0.5/32"}},
			Summary:  SchedulerSummaryConfig{Window: defaultSchedulerSummaryWindow},
		}
		require.NoError(t, checkScheduler(cfg))
	})
}
