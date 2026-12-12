package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateServerSuccess(t *testing.T) {
	tests := []struct {
		name string
		cfg  ServerConfig
	}{
		{
			name: "standard_config",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:       15 * time.Second,
					Write:      30 * time.Second,
					Middleware: 5 * time.Second,
					Shutdown:   10 * time.Second,
				},
			},
		},
		{
			name: "minimum_port",
			cfg: ServerConfig{
				Port: 1,
				Timeout: TimeoutConfig{
					Read:       1 * time.Second,
					Write:      2 * time.Second,
					Middleware: 1 * time.Second,
					Shutdown:   1 * time.Second,
				},
			},
		},
		{
			name: "maximum_port",
			cfg: ServerConfig{
				Port: 65535,
				Timeout: TimeoutConfig{
					Read:       1 * time.Hour,
					Write:      2 * time.Hour,
					Middleware: 30 * time.Second,
					Shutdown:   1 * time.Minute,
				},
			},
		},
		{
			name: "common_ports",
			cfg: ServerConfig{
				Port: 3000,
				Timeout: TimeoutConfig{
					Read:       10 * time.Second,
					Write:      20 * time.Second,
					Middleware: 5 * time.Second,
					Shutdown:   10 * time.Second,
				},
			},
		},
		{
			name: "tls_disabled_ignores_material",
			cfg: ServerConfig{
				Port:    8080,
				Timeout: standardServerTimeout(),
				TLS: ServerTLSConfig{
					Enabled:    false,
					CertFile:   "/staged/cert.pem",
					CertValue:  "staged-cert-value",
					MinVersion: "bogus",
				},
			},
		},
		{
			name: "tls_enabled_valid",
			cfg: ServerConfig{
				Port:    8080,
				Timeout: standardServerTimeout(),
				TLS: ServerTLSConfig{
					Enabled:    true,
					CertFile:   "/etc/tls/cert.pem",
					KeyFile:    "/etc/tls/key.pem",
					MinVersion: "1.3",
				},
			},
		},
		{name: "tls_mtls_valid", cfg: mtlsServerConfig(tlsClientAuthRequireVerify, "", "aGVsbG8=")},
		{name: "tls_verify_with_client_ca_file", cfg: mtlsServerConfig(tlsClientAuthVerify, testClientCAFile, "")},
		{name: "tls_disabled_ignores_staged_clientauth", cfg: func() ServerConfig { c := mtlsServerConfig("request", "", ""); c.TLS.Enabled = false; return c }()},
		{name: "tls_mtls_beside_forwardedcert", cfg: func() ServerConfig {
			c := mtlsServerConfig(tlsClientAuthRequireVerify, testClientCAFile, "")
			c.ForwardedClientCert = ForwardedClientCertConfig{Enabled: true, Require: true}
			return c
		}()},
		{
			name: "forwardedcert_enabled_valid",
			cfg: ServerConfig{
				Port:    8080,
				Timeout: standardServerTimeout(),
				ForwardedClientCert: ForwardedClientCertConfig{
					Enabled: true,
					Require: true,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkServer(&tt.cfg)
			assert.NoError(t, err)
		})
	}
}

func standardServerTimeout() TimeoutConfig {
	return TimeoutConfig{
		Read:       15 * time.Second,
		Write:      30 * time.Second,
		Middleware: 5 * time.Second,
		Shutdown:   10 * time.Second,
	}
}

func TestValidateServerFailures(t *testing.T) {
	tests := []struct {
		name          string
		cfg           ServerConfig
		expectedError string
	}{
		{
			name: "zero_port",
			cfg: ServerConfig{
				Port: 0,
				Timeout: TimeoutConfig{
					Read:       15 * time.Second,
					Write:      30 * time.Second,
					Middleware: 5 * time.Second,
					Shutdown:   10 * time.Second,
				},
			},
			expectedError: serverPort,
		},
		{
			name: "negative_port",
			cfg: ServerConfig{
				Port: -1,
				Timeout: TimeoutConfig{
					Read:       15 * time.Second,
					Write:      30 * time.Second,
					Middleware: 5 * time.Second,
					Shutdown:   10 * time.Second,
				},
			},
			expectedError: serverPort,
		},
		{
			name: "port_too_high",
			cfg: ServerConfig{
				Port: 65536,
				Timeout: TimeoutConfig{
					Read:       15 * time.Second,
					Write:      30 * time.Second,
					Middleware: 5 * time.Second,
					Shutdown:   10 * time.Second,
				},
			},
			expectedError: serverPort,
		},
		{
			name: "zero_read_timeout",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:  0,
					Write: 30 * time.Second,
				},
			},
			expectedError: "server.timeout.read must be positive",
		},
		{
			name: "negative_read_timeout",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:  -1 * time.Second,
					Write: 30 * time.Second,
				},
			},
			expectedError: "server.timeout.read must be positive",
		},
		{
			name: "zero_write_timeout",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:  15 * time.Second,
					Write: 0,
				},
			},
			expectedError: "server.timeout.write must be positive",
		},
		{
			name: "negative_write_timeout",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:  15 * time.Second,
					Write: -1 * time.Second,
				},
			},
			expectedError: "server.timeout.write must be positive",
		},
		{
			// The bound is <=, not <: zero is a delivered value, not "unset".
			name: "middleware_timeout_zero_rejected",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:       15 * time.Second,
					Write:      30 * time.Second,
					Middleware: 0,
					Shutdown:   10 * time.Second,
				},
			},
			expectedError: "server.timeout.middleware must be positive",
		},
		{
			// Same bound on the shutdown budget, reached only once the
			// middleware/write pair above it is valid.
			name: "shutdown_timeout_zero_rejected",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:       15 * time.Second,
					Write:      30 * time.Second,
					Middleware: 5 * time.Second,
					Shutdown:   0,
				},
			},
			expectedError: "server.timeout.shutdown must be positive",
		},
		{
			name: "middleware_timeout_equal_to_write_timeout",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:       15 * time.Second,
					Write:      10 * time.Second,
					Middleware: 10 * time.Second,
					Shutdown:   5 * time.Second,
				},
			},
			expectedError: "server.timeout.middleware must be less than server.timeout.write",
		},
		{
			name: "middleware_timeout_greater_than_write_timeout",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:       15 * time.Second,
					Write:      5 * time.Second,
					Middleware: 10 * time.Second,
					Shutdown:   5 * time.Second,
				},
			},
			expectedError: "server.timeout.middleware must be less than server.timeout.write",
		},
		{
			name: "negative_gzip_minlength",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:       15 * time.Second,
					Write:      30 * time.Second,
					Middleware: 5 * time.Second,
					Shutdown:   10 * time.Second,
				},
				Gzip: GzipConfig{MinLength: -1},
			},
			expectedError: "server.gzip.minlength",
		},
		{
			name: "negative_bodylimit",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:       15 * time.Second,
					Write:      30 * time.Second,
					Middleware: 5 * time.Second,
					Shutdown:   10 * time.Second,
				},
				BodyLimit: -1,
			},
			expectedError: "server.bodylimit",
		},
		{
			name: "negative_idle",
			cfg: ServerConfig{
				Port: 8080,
				Timeout: TimeoutConfig{
					Read:       15 * time.Second,
					Write:      30 * time.Second,
					Idle:       -1 * time.Second,
					Middleware: 5 * time.Second,
					Shutdown:   10 * time.Second,
				},
			},
			expectedError: "server.timeout.idle",
		},
		{
			name: "tls_enabled_missing_key",
			cfg: ServerConfig{
				Port:    8080,
				Timeout: standardServerTimeout(),
				TLS: ServerTLSConfig{
					Enabled:  true,
					CertFile: "/etc/tls/cert.pem",
				},
			},
			expectedError: "server.tls.key",
		},
		{
			name: "tls_cert_file_and_value_both_set",
			cfg: ServerConfig{
				Port:    8080,
				Timeout: standardServerTimeout(),
				TLS: ServerTLSConfig{
					Enabled:   true,
					CertFile:  "/etc/tls/cert.pem",
					CertValue: "aGVsbG8=",
					KeyFile:   "/etc/tls/key.pem",
				},
			},
			expectedError: "server.tls.cert",
		},
		{
			name: "tls_bad_minversion",
			cfg: ServerConfig{
				Port:    8080,
				Timeout: standardServerTimeout(),
				TLS: ServerTLSConfig{
					Enabled:    true,
					CertFile:   "/etc/tls/cert.pem",
					KeyFile:    "/etc/tls/key.pem",
					MinVersion: "1.1",
				},
			},
			expectedError: "server.tls.minversion",
		},
		{name: "tls_bad_clientauth", cfg: mtlsServerConfig("mtls", testClientCAFile, ""), expectedError: "server.tls.clientauth"},
		{name: "tls_verify_without_client_ca", cfg: mtlsServerConfig(tlsClientAuthVerify, "", ""), expectedError: "server.tls.clientcafile"},
		{name: "tls_client_ca_without_verify", cfg: mtlsServerConfig("", testClientCAFile, ""), expectedError: "server.tls.clientcafile"},
		{name: "tls_client_ca_value_without_verify", cfg: mtlsServerConfig("", "", "aGVsbG8="), expectedError: "server.tls.clientcafile"},
		{name: "tls_client_ca_file_and_value_both_set", cfg: mtlsServerConfig(tlsClientAuthRequireVerify, testClientCAFile, "aGVsbG8="), expectedError: "server.tls.clientcafile"},
		{
			name: "forwardedcert_require_without_enabled",
			cfg: ServerConfig{
				Port:    8080,
				Timeout: standardServerTimeout(),
				ForwardedClientCert: ForwardedClientCertConfig{
					Enabled: false,
					Require: true,
				},
			},
			expectedError: "server.forwardedclientcert.require",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkServer(&tt.cfg)
			require.ErrorContains(t, err, tt.expectedError)
		})
	}
}

// trustedProxyServerConfig returns a ServerConfig that satisfies every other
// checkServer check, so any error can only come from TrustedProxies.
const testClientCAFile = "/etc/tls/client-ca.pem"

// mtlsServerConfig is a valid server config with TLS enabled and the given
// client-auth policy and client-CA sources.
func mtlsServerConfig(clientAuth, caFile, caValue string) ServerConfig {
	cfg := createValidServerConfig()
	cfg.TLS = ServerTLSConfig{
		Enabled:       true,
		CertFile:      "/etc/tls/cert.pem",
		KeyFile:       "/etc/tls/key.pem",
		ClientAuth:    clientAuth,
		ClientCAFile:  caFile,
		ClientCAValue: caValue,
	}
	return cfg
}

func trustedProxyServerConfig(entries ...string) ServerConfig {
	cfg := createValidServerConfig()
	cfg.TrustedProxies = entries
	return cfg
}

func TestTrustedProxiesRejectsInvalidCIDR(t *testing.T) {
	tests := []struct {
		name  string
		entry string
	}{
		{name: "not_a_cidr", entry: "not-a-cidr"},
		// net.ParseCIDR rejects a bare address, so an operator writing a single
		// host gets an error rather than a silently dropped entry.
		{name: "bare_ip_without_prefix", entry: "10.0.0.5"},
		// net.ParseCIDR accepts these and masks them to 10.0.0.0/8, widening
		// the trusted set past what was written.
		{name: "host_bits_set", entry: "10.1.2.3/8"},
		// A default route trusts every proxy, which walks the XFF chain to its
		// caller-authored left-most entry.
		{name: "ipv4_default_route", entry: "0.0.0.0/0"},
		{name: "ipv6_default_route", entry: "::/0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := trustedProxyServerConfig(tt.entry)
			err := checkServer(&cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "server.trustedproxies")
		})
	}
}

func TestTrustedProxiesAcceptsValidCIDRs(t *testing.T) {
	// The whitespace-padded entry pins the TrimSpace inside ParseTrustedProxyCIDR:
	// validateCIDRList and server.ParseCIDRs both forgive incidental YAML spacing,
	// and a disagreement here would let validation accept an entry the extractor
	// then silently drops.
	cfg := trustedProxyServerConfig("10.0.0.0/8", "2001:db8::/32", "  172.16.0.0/12  ")
	assert.NoError(t, checkServer(&cfg))
}

// TestParseTrustedProxyCIDRRejectsMappedDefaultRoute pins the exported per-entry parser
// directly. The set-level coverage check also catches this shape, so reverting the parser's
// own normalization breaks no other test — but ParseTrustedProxyCIDR is exported and
// server.trustedProxyOptions calls it per entry, so a consumer reaching it without the set
// check must still be told that "::ffff:0.0.0.0/96" is a default route.
//
// Mask.Size() reads it as 96 of 128 bits; Contains re-derives a 4-byte mask and matches
// every IPv4 address. NormalizeIPNet measures the one Contains will use.
func TestParseTrustedProxyCIDRRejectsMappedDefaultRoute(t *testing.T) {
	for _, entry := range []string{"::ffff:0.0.0.0/96", "::ffff:0:0/96", "0:0:0:0:0:ffff:0:0/96"} {
		t.Run(safeSubtestName(entry), func(t *testing.T) {
			_, err := ParseTrustedProxyCIDR(entry)
			require.Error(t, err, "%s matches every IPv4 address", entry)
			assert.ErrorIs(t, err, errTrustedProxyDefaultRoute)
		})
	}

	// A genuine /96 that is NOT v4-mapped stays legal — the rule is about what Contains
	// will match, not about the number 96.
	_, err := ParseTrustedProxyCIDR("2001:db8::/96")
	assert.NoError(t, err)
}

// TestNormalizeServerBodyLimit pins server.bodylimit on both configuration doors.
// Every literal-door case runs through Validate rather than checkServer alone:
// normalization and rejection are one contract, and only the whole path shows that
// a zero is filled while a negative is refused instead of quietly defaulted.
func TestNormalizeServerBodyLimit(t *testing.T) {
	tests := []struct {
		name          string
		bodyLimit     int64
		expected      int64
		expectedError string
	}{
		// Zero means "unset": koanf's default and a struct literal look identical
		// here, so this is the case the ownership move exists for.
		{name: "literal_door_zero_fills_default", bodyLimit: 0, expected: DefaultBodyLimitBytes},
		// An operator who wrote a number keeps it, including one below the default.
		{name: "literal_door_explicit_value_survives", bodyLimit: 1024, expected: 1024},
		{name: "literal_door_value_above_default_survives", bodyLimit: DefaultBodyLimitBytes * 2, expected: DefaultBodyLimitBytes * 2},
		// The case that separates "fill a zero" from "fill anything non-positive":
		// a negative must reach validation as an operator error, never be laundered
		// into the default.
		{name: "literal_door_negative_is_rejected", bodyLimit: -1, expectedError: "server.bodylimit"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := createValidFullConfig()
			cfg.Server.BodyLimit = tt.bodyLimit

			err := Validate(cfg)

			if tt.expectedError != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedError)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, cfg.Server.BodyLimit)
		})
	}

	// The other door: an absent key must render the same 10 MB, so the koanf default
	// and the normalize fill cannot drift apart unnoticed.
	t.Run("koanf_door_absent_defaults", func(t *testing.T) {
		cfg, err := LoadFromMap(nil)
		require.NoError(t, err)
		assert.Equal(t, DefaultBodyLimitBytes, cfg.Server.BodyLimit)
	})
}

// TestNormalizeServerIdleTimeout pins server.timeout.idle on every configuration door
// (ADR-154): a zero takes DefaultServerIdleTimeout whether it was unset or explicit, a
// negative fails naming the key instead of disabling the idle timeout, and a positive
// value survives.
func TestNormalizeServerIdleTimeout(t *testing.T) {
	handBuilt := func(idle time.Duration) func(*testing.T) (*Config, error) {
		return func(*testing.T) (*Config, error) {
			cfg := createValidFullConfig()
			cfg.Server.Timeout.Idle = idle
			return cfg, Validate(cfg)
		}
	}
	loaded := func(files, env map[string]string) func(*testing.T) (*Config, error) {
		return func(t *testing.T) (*Config, error) { return loadConfigFixture(t, files, env) }
	}

	tests := []struct {
		name    string
		load    func(*testing.T) (*Config, error)
		want    time.Duration
		wantErr bool
	}{
		{name: "hand_built_zero_fills_default", load: handBuilt(0), want: DefaultServerIdleTimeout},
		{name: "hand_built_negative_is_rejected", load: handBuilt(-5 * time.Second), wantErr: true},
		{name: "hand_built_explicit_value_survives", load: handBuilt(30 * time.Second), want: 30 * time.Second},
		{name: "env_zero_fills_default", load: loaded(nil, map[string]string{"SERVER_TIMEOUT_IDLE": "0s"}), want: DefaultServerIdleTimeout},
		{name: "env_negative_fails_load", load: loaded(nil, map[string]string{"SERVER_TIMEOUT_IDLE": "-1s"}), wantErr: true},
		{name: "nested_yaml_negative_fails_load", load: loaded(map[string]string{testConfigFileYAML: "server:\n  timeout:\n    idle: -1s\n"}, nil), wantErr: true},
		{name: "absent_key_fills_default", load: loaded(nil, nil), want: DefaultServerIdleTimeout},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := tt.load(t)

			if tt.wantErr {
				var cfgErr *ConfigError
				require.ErrorAs(t, err, &cfgErr)
				assert.Equal(t, "server.timeout.idle", cfgErr.Field)
				assert.Equal(t, errMustBeNonNegative, cfgErr.Message)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg.Server.Timeout.Idle)
		})
	}
}

// probeServerConfig returns a ServerConfig that satisfies every other checkServer
// check, so any error can only come from the probe keys.
func probeServerConfig(host string, port int, probeHost string, probePort int) ServerConfig {
	cfg := createValidServerConfig()
	cfg.Host = host
	cfg.Port = port
	cfg.Probes = ProbesConfig{Host: probeHost, Port: probePort}
	return cfg
}

// TestServerProbesCollisionDisabledOnEphemeralServerPort pins that a disabled probe
// listener never collides, even beside server.port 0 — the ephemeral port a Go-assembled
// config uses in tests, which server.Start re-checks without validation.
func TestServerProbesCollisionDisabledOnEphemeralServerPort(t *testing.T) {
	cfg := probeServerConfig("0.0.0.0", 0, "", 0)

	assert.NoError(t, cfg.CheckProbeCollision())
}

// TestServerProbesPortRange pins server.probes.port's domain: 0 disables the listener,
// 1..65535 enables it, anything else fails naming the key.
func TestServerProbesPortRange(t *testing.T) {
	tests := []struct {
		name    string
		port    int
		wantErr bool
	}{
		{name: "zero_disables", port: 0},
		{name: "minimum", port: 1},
		{name: "maximum", port: 65535},
		{name: "negative", port: -1, wantErr: true},
		{name: "too_high", port: 65536, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := probeServerConfig("0.0.0.0", 8080, "", tt.port)

			err := checkServer(&cfg)

			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			requireTreeError(t, err, fieldServerProbesPort, "invalid value")
		})
	}
}

// TestServerProbesCollisionMatrix pins ADR-120's collision rule: an equal port is refused
// when the effective hosts are equal strings or either is unspecified, and passes between
// distinct specific hosts, aliases included.
func TestServerProbesCollisionMatrix(t *testing.T) {
	tests := []struct {
		name      string
		host      string
		probeHost string
		probePort int
		wantErr   bool
	}{
		{name: "equal_hosts_same_port", host: "127.0.0.1", probeHost: "127.0.0.1", probePort: 8080, wantErr: true},
		{name: "inherited_host_same_port", host: "10.0.0.5", probeHost: "", probePort: 8080, wantErr: true},
		{name: "unspecified_server_host_specific_probe_host", host: "0.0.0.0", probeHost: "127.0.0.1", probePort: 8080, wantErr: true},
		{name: "specific_server_host_unspecified_probe_host", host: "127.0.0.1", probeHost: "0.0.0.0", probePort: 8080, wantErr: true},
		{name: "empty_server_host_specific_probe_host", host: "", probeHost: "127.0.0.1", probePort: 8080, wantErr: true},
		{name: "ipv6_unspecified_server_host", host: "::", probeHost: "127.0.0.1", probePort: 8080, wantErr: true},
		{name: "bracketed_ipv6_unspecified_probe_host", host: "127.0.0.1", probeHost: "[::]", probePort: 8080, wantErr: true},
		{name: "distinct_specific_hosts_same_port", host: "10.0.0.5", probeHost: "127.0.0.1", probePort: 8080},
		// An alias pair is not judged here; the second bind fails with the OS error.
		{name: "alias_hosts_same_port", host: "localhost", probeHost: "127.0.0.1", probePort: 8080},
		{name: "equal_hosts_distinct_port", host: "0.0.0.0", probeHost: "", probePort: 9090},
		{name: "disabled_never_collides", host: "0.0.0.0", probeHost: "", probePort: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := probeServerConfig(tt.host, 8080, tt.probeHost, tt.probePort)

			err := checkServer(&cfg)

			assert.Equal(t, tt.wantErr, cfg.CheckProbeCollision() != nil, "validation and server.Start must apply one rule")
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			var cfgErr *ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, "server.probes.port", cfgErr.Field)
			assert.Contains(t, cfgErr.Message, "server.port")
		})
	}
}

// TestServerEffectiveProbeHost pins the accessor's fallback: server.probes.host when set,
// else server.host.
func TestServerEffectiveProbeHost(t *testing.T) {
	cfg := ServerConfig{Host: "0.0.0.0"}
	assert.Equal(t, "0.0.0.0", cfg.EffectiveProbeHost())

	cfg.Probes.Host = "127.0.0.1"
	assert.Equal(t, "127.0.0.1", cfg.EffectiveProbeHost())
}

// TestLoadServerProbesFromEnv pins the env mapping of both probe keys, and that the
// listener is off by default.
func TestLoadServerProbesFromEnv(t *testing.T) {
	cfg, err := loadConfigFixture(t, nil, nil)
	require.NoError(t, err)
	assert.Zero(t, cfg.Server.Probes.Port, "the probe listener is opt-in")
	assert.Empty(t, cfg.Server.Probes.Host)

	cfg, err = loadConfigFixture(t, nil, map[string]string{
		"SERVER_PROBES_PORT": "9090",
		"SERVER_PROBES_HOST": "127.0.0.1",
	})
	require.NoError(t, err)
	assert.Equal(t, 9090, cfg.Server.Probes.Port)
	assert.Equal(t, "127.0.0.1", cfg.Server.Probes.Host)
	assert.Equal(t, "127.0.0.1", cfg.Server.EffectiveProbeHost())
}

// TestLoadServerProbesCollisionFailsLoad pins that the collision rule runs on the Load path,
// not only through checkServer: the default server.host is unspecified, so reusing
// server.port refuses.
func TestLoadServerProbesCollisionFailsLoad(t *testing.T) {
	_, err := loadConfigFixture(t, nil, map[string]string{"SERVER_PROBES_PORT": "8080"})

	var cfgErr *ConfigError
	require.ErrorAs(t, err, &cfgErr)
	assert.Equal(t, "server.probes.port", cfgErr.Field)
}

// TestValidateServerTLSClientAuthNamesValidValues pins that a refused policy,
// including the stdlib's unverified request/require, names both valid values.
func TestValidateServerTLSClientAuthNamesValidValues(t *testing.T) {
	for name, refused := range map[string]string{"request": "request", "require": "require", "capitalized_verify": "Verify"} {
		t.Run(name, func(t *testing.T) {
			cfg := mtlsServerConfig(refused, testClientCAFile, "")
			err := validateServerTLS(&cfg.TLS)
			var cfgErr *ConfigError
			require.ErrorAs(t, err, &cfgErr)
			assert.Equal(t, fieldServerTLSClientAuth, cfgErr.Field)
			assert.Contains(t, err.Error(), tlsClientAuthVerify)
			assert.Contains(t, err.Error(), tlsClientAuthRequireVerify)
		})
	}

	t.Run("required_when_names_the_policy", func(t *testing.T) {
		cfg := mtlsServerConfig(tlsClientAuthVerify, "", "")
		err := validateServerTLS(&cfg.TLS)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "required when server.tls.clientauth is set")
	})
}

// TestServerProbesRefuseRequireVerify pins that the probe listener's certless
// application-listener check rules out require-verify, naming both keys, while verify
// and a staged policy on a disabled listener stay allowed.
func TestServerProbesRefuseRequireVerify(t *testing.T) {
	withProbes := func(cfg ServerConfig) ServerConfig {
		cfg.Probes = ProbesConfig{Port: 9090}
		return cfg
	}

	t.Run("require_verify_refused", func(t *testing.T) {
		cfg := withProbes(mtlsServerConfig(tlsClientAuthRequireVerify, testClientCAFile, ""))
		err := checkServer(&cfg)
		var cfgErr *ConfigError
		require.ErrorAs(t, err, &cfgErr)
		assert.Equal(t, fieldServerProbesPort, cfgErr.Field)
		assert.Contains(t, err.Error(), fieldServerTLSClientAuth)
	})

	t.Run("verify_allowed", func(t *testing.T) {
		cfg := withProbes(mtlsServerConfig(tlsClientAuthVerify, testClientCAFile, ""))
		assert.NoError(t, checkServer(&cfg))
	})

	t.Run("staged_require_verify_allowed", func(t *testing.T) {
		cfg := withProbes(mtlsServerConfig(tlsClientAuthRequireVerify, testClientCAFile, ""))
		cfg.TLS.Enabled = false
		assert.NoError(t, checkServer(&cfg))
	})

	t.Run("require_verify_without_probes_allowed", func(t *testing.T) {
		cfg := mtlsServerConfig(tlsClientAuthRequireVerify, testClientCAFile, "")
		assert.NoError(t, checkServer(&cfg))
	})
}

// errSysHostNotLoopback is the tail of every server.sys.host refusal's message.
const errSysHostNotLoopback = "is not a loopback IP address"

// sysServerConfig returns a ServerConfig that satisfies every other checkServer check, with
// server.port 8080 and server.probes.port 9090, so any error can only come from the sys keys.
func sysServerConfig(sysHost string, sysPort int) ServerConfig {
	cfg := probeServerConfig("0.0.0.0", 8080, "127.0.0.1", 9090)
	cfg.Sys = SysConfig{Host: sysHost, Port: sysPort}
	return cfg
}

// TestServerSysDisabledByDefault pins that the zero value disables the sys listener and binds
// 127.0.0.1 when enabled, never server.host.
func TestServerSysDisabledByDefault(t *testing.T) {
	cfg := createValidServerConfig()
	cfg.Host = "0.0.0.0"

	require.NoError(t, checkServer(&cfg))
	require.NoError(t, cfg.CheckSysListener())
	assert.Equal(t, "127.0.0.1", cfg.EffectiveSysHost(), "never server.host")

	cfg.Sys.Host = "::1"
	assert.Equal(t, "::1", cfg.EffectiveSysHost())
}

// TestServerSysHostSpellings pins which bind hosts the sys listener accepts: loopback IP
// literals, bracketed or not, including the IPv4-mapped form, which net.IP.IsLoopback accepts
// and which binds as 127.0.0.1. A name, an unspecified address and any other address are
// refused naming server.sys.host, whether or not the port enables the listener.
func TestServerSysHostSpellings(t *testing.T) {
	tests := []struct {
		name    string
		host    string
		wantErr bool
	}{
		{name: "unset_takes_loopback", host: ""},
		{name: "ipv4_loopback", host: "127.0.0.1"},
		{name: "ipv4_loopback_block", host: "127.0.0.6"},
		{name: "ipv4_loopback_block_top", host: "127.255.255.254"},
		{name: "ipv6_loopback", host: "::1"},
		{name: "bracketed_ipv6_loopback", host: "[::1]"},
		{name: "ipv4_mapped_loopback", host: "::ffff:127.0.0.1"},
		{name: "localhost_name", host: "localhost", wantErr: true},
		{name: "other_name", host: "sys.internal", wantErr: true},
		{name: "ipv4_unspecified", host: "0.0.0.0", wantErr: true},
		{name: "ipv6_unspecified", host: "::", wantErr: true},
		{name: "bracketed_ipv6_unspecified", host: "[::]", wantErr: true},
		{name: "private_address", host: "10.0.0.5", wantErr: true},
		{name: "ipv4_mapped_private", host: "::ffff:10.0.0.5", wantErr: true},
		{name: "zoned_ipv6_loopback", host: "::1%lo0", wantErr: true},
		{name: "whitespace", host: " ", wantErr: true},
		{name: "padded_loopback", host: " 127.0.0.1", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, port := range []int{0, 9191} {
				cfg := sysServerConfig(tt.host, port)

				err := checkServer(&cfg)

				if port > 0 {
					assert.Equal(t, tt.wantErr, cfg.CheckSysListener() != nil, "validation and server.Start must apply one rule")
				}
				if !tt.wantErr {
					require.NoError(t, err)
					continue
				}
				requireTreeError(t, err, fieldServerSysHost, errSysHostNotLoopback)
			}
		})
	}
}

// TestServerSysRefusalTexts pins every refusal's field and complete text: the field, the
// message and the action. server.port 8080 and server.probes.port 9090 are refused whatever the
// hosts.
func TestServerSysRefusalTexts(t *testing.T) {
	tests := []struct {
		name    string
		host    string
		port    int
		field   string
		wantErr string
	}{
		{
			name:  "non_loopback_host",
			host:  "0.0.0.0",
			port:  9191,
			field: fieldServerSysHost,
			wantErr: `config_invalid: server.sys.host "0.0.0.0" is not a loopback IP address ` +
				`set server.sys.host to a loopback IP literal such as 127.0.0.1 or ::1, or remove it to bind 127.0.0.1`,
		},
		{
			name:  "server_port",
			port:  8080,
			field: fieldServerSysPort,
			wantErr: "config_invalid: server.sys.port 8080 is also server.port " +
				"give server.sys.port a port of its own, distinct from server.port and server.probes.port",
		},
		{
			name:  "probes_port",
			port:  9090,
			field: fieldServerSysPort,
			wantErr: "config_invalid: server.sys.port 9090 is also server.probes.port " +
				"give server.sys.port a port of its own, distinct from server.port and server.probes.port",
		},
		{
			name:    "out_of_range",
			port:    65536,
			field:   fieldServerSysPort,
			wantErr: "config_invalid: server.sys.port invalid value: 65536 must be one of: 0 (disabled), 1-65535",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := sysServerConfig(tt.host, tt.port)

			err := checkServer(&cfg)

			requireTreeError(t, err, tt.field, "")
			assert.Equal(t, tt.wantErr, err.Error())
		})
	}
}

// TestServerSysHostRefusalRendering pins how a refused server.sys.host is shown: an IP literal
// quoted, any other value through saferender.PlainToken, so a plain name stays readable while a
// dotted name or a connection string is withheld (ADR-159).
func TestServerSysHostRefusalRendering(t *testing.T) {
	const password = "s3cr3t-pw"
	tests := []struct {
		name string
		host string
		want string
	}{
		{name: "ipv4_unspecified", host: "0.0.0.0", want: `"0.0.0.0" is not a loopback IP address`},
		{name: "ipv4_private", host: "10.0.0.5", want: `"10.0.0.5" is not a loopback IP address`},
		{name: "bracketed_ipv6_unspecified", host: "[::]", want: `"[::]" is not a loopback IP address`},
		{name: "plain_name", host: "localhost", want: "localhost is not a loopback IP address"},
		{name: "dotted_name", host: "db.internal", want: "<withheld: not a plain identifier, 11 bytes> is not a loopback IP address"},
		{
			name: "credential_url", host: "redis://:" + password + "@10.0.0.7:6379",
			want: "<withheld: not a plain identifier, 32 bytes> is not a loopback IP address",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := sysServerConfig(tt.host, 9191)

			err := checkServer(&cfg)

			cfgErr := requireTreeError(t, err, fieldServerSysHost, errSysHostNotLoopback)
			assert.Equal(t, tt.want, cfgErr.Message)
			assert.NotContains(t, err.Error(), password)
		})
	}
}

// TestServerSysPortRangeAndCollisions pins server.sys.port's domain and its strict same-port
// rule beyond the inputs TestServerSysRefusalTexts pins: 0 disables the listener, 1..65535
// enables it, a negative port is refused, a colliding port is refused even on a distinct
// loopback host, and a disabled probe listener's 0 never collides.
func TestServerSysPortRangeAndCollisions(t *testing.T) {
	tests := []struct {
		name      string
		host      string
		port      int
		probePort int
		wantErr   bool
	}{
		{name: "zero_disables", port: 0, probePort: 9090},
		{name: "minimum", port: 1, probePort: 9090},
		{name: "maximum", port: 65535, probePort: 9090},
		{name: "own_port", port: 9191, probePort: 9090},
		{name: "negative", port: -1, probePort: 9090, wantErr: true},
		{name: "server_port_distinct_hosts", host: "127.0.0.2", port: 8080, probePort: 9090, wantErr: true},
		{name: "probes_port_distinct_hosts", host: "::1", port: 9090, probePort: 9090, wantErr: true},
		{name: "probes_disabled", port: 9191, probePort: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := sysServerConfig(tt.host, tt.port)
			cfg.Probes.Port = tt.probePort

			err := checkServer(&cfg)

			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			requireTreeError(t, err, fieldServerSysPort, "")
		})
	}
}

// TestLoadServerSysFromYAMLAndEnv pins the delivery of both sys keys: off by default, read from
// YAML and from SERVER_SYS_PORT and SERVER_SYS_HOST, and judged on the Load path.
func TestLoadServerSysFromYAMLAndEnv(t *testing.T) {
	cfg, err := loadConfigFixture(t, nil, nil)
	require.NoError(t, err)
	assert.Zero(t, cfg.Server.Sys.Port, "the sys listener is opt-in")
	assert.Empty(t, cfg.Server.Sys.Host)

	cfg, err = loadDeliveredEmptyFixture(t, "server:\n  sys:\n    port: 9191\n    host: \"::1\"\n", nil)
	require.NoError(t, err)
	assert.Equal(t, 9191, cfg.Server.Sys.Port)
	assert.Equal(t, "::1", cfg.Server.EffectiveSysHost())

	cfg, err = loadConfigFixture(t, nil, map[string]string{
		"SERVER_SYS_PORT": "9191",
		"SERVER_SYS_HOST": "127.0.0.1",
	})
	require.NoError(t, err)
	assert.Equal(t, 9191, cfg.Server.Sys.Port)
	assert.Equal(t, "127.0.0.1", cfg.Server.Sys.Host)

	_, err = loadConfigFixture(t, nil, map[string]string{"SERVER_SYS_PORT": "9191", "SERVER_SYS_HOST": "localhost"})
	requireTreeError(t, err, fieldServerSysHost, errSysHostNotLoopback)

	// The default server.port is 8080.
	_, err = loadConfigFixture(t, nil, map[string]string{"SERVER_SYS_PORT": "8080"})
	requireTreeError(t, err, fieldServerSysPort, "is also server.port")
}

// TestLoadServerSysHostDeliveredEmptyBindsLoopback pins why server.sys.host is not a
// delivered-empty rejecting key: an empty value takes the loopback default, which widens
// nothing. A whitespace-only value is no loopback literal and is refused.
func TestLoadServerSysHostDeliveredEmptyBindsLoopback(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		env  map[string]string
	}{
		{name: "env_empty", env: map[string]string{"SERVER_SYS_PORT": "9191", "SERVER_SYS_HOST": ""}},
		{name: "yaml_empty_string", yaml: "server:\n  sys:\n    port: 9191\n    host: \"\"\n"},
		{name: "yaml_bare_null", yaml: "server:\n  sys:\n    port: 9191\n    host:\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := loadDeliveredEmptyFixture(t, tt.yaml, tt.env)

			require.NoError(t, err)
			assert.Equal(t, 9191, cfg.Server.Sys.Port)
			assert.Empty(t, cfg.Server.Sys.Host)
			assert.Equal(t, "127.0.0.1", cfg.Server.EffectiveSysHost())
		})
	}

	t.Run("env_whitespace", func(t *testing.T) {
		_, err := loadConfigFixture(t, nil, map[string]string{"SERVER_SYS_PORT": "9191", "SERVER_SYS_HOST": "  "})

		requireTreeError(t, err, fieldServerSysHost, errSysHostNotLoopback)
	})
}
