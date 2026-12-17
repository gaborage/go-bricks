package observability

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/rawbytes"
	"github.com/knadh/koanf/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/config"
)

const (
	testServiceName    = "test-service"
	testTraceEndpointA = "localhost:4318"
	testTraceEndpointB = "localhost:4317"
	testAuthToken      = "Bearer test-token"
	xTraceHeaderKey    = "X-Trace-Key"
	testTraceValue     = "trace-value"
	xLogsHeaderKey     = "X-Logs-Key"
)

func TestConfigValidateNilConfig(t *testing.T) {
	var nilConfig *Config
	err := nilConfig.Validate()
	assert.ErrorIs(t, err, ErrNilConfig)
}

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr error
	}{
		{
			name: "valid config",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Sample: SampleConfig{
						Rate: Float64Ptr(0.5),
					},
				},
			},
			wantErr: nil,
		},
		{
			name: "disabled config does not validate",
			config: Config{
				Enabled: false,
			},
			wantErr: nil,
		},
		{
			name: "missing service name",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: "",
				},
			},
			wantErr: ErrMissingServiceName,
		},
		{
			name: "invalid sample rate - negative",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Sample: SampleConfig{
						Rate: Float64Ptr(-0.1),
					},
				},
			},
			wantErr: ErrInvalidSampleRate,
		},
		{
			name: "invalid sample rate - too high",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Sample: SampleConfig{
						Rate: Float64Ptr(1.1),
					},
				},
			},
			wantErr: ErrInvalidSampleRate,
		},
		{
			name: "nan_rate_rejected",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Sample: SampleConfig{
						Rate: Float64Ptr(math.NaN()),
					},
				},
			},
			wantErr: ErrInvalidSampleRate,
		},
		{
			name: "sample rate at boundary - 0.0",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Sample: SampleConfig{
						Rate: Float64Ptr(0.0),
					},
				},
			},
			wantErr: nil,
		},
		{
			name: "sample rate at boundary - 1.0",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Sample: SampleConfig{
						Rate: Float64Ptr(1.0),
					},
				},
			},
			wantErr: nil,
		},
		{
			name: "invalid log sampling rate - negative",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Logs: LogsConfig{
					Enabled:      BoolPtr(true),
					SamplingRate: Float64Ptr(-0.1),
				},
			},
			wantErr: ErrInvalidLogSamplingRate,
		},
		{
			name: "invalid log sampling rate - too high",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Logs: LogsConfig{
					Enabled:      BoolPtr(true),
					SamplingRate: Float64Ptr(1.1),
				},
			},
			wantErr: ErrInvalidLogSamplingRate,
		},
		{
			name: "valid log sampling rate - 0.5",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Logs: LogsConfig{
					Enabled:      BoolPtr(true),
					SamplingRate: Float64Ptr(0.5),
				},
			},
			wantErr: nil,
		},
		{
			name: "valid OTLP HTTP protocol",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Endpoint: "http://" + testTraceEndpointA,
					Protocol: "http",
					Sample: SampleConfig{
						Rate: Float64Ptr(1.0),
					},
				},
			},
			wantErr: nil,
		},
		{
			name: "valid OTLP gRPC protocol",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Endpoint: testTraceEndpointB,
					Protocol: "grpc",
					Sample: SampleConfig{
						Rate: Float64Ptr(1.0),
					},
				},
			},
			wantErr: nil,
		},
		{
			name: "metrics invalid protocol",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Enabled: BoolPtr(false),
				},
				Metrics: MetricsConfig{
					Enabled:  BoolPtr(true),
					Endpoint: testTraceEndpointA,
					Protocol: "websocket",
				},
			},
			wantErr: ErrInvalidProtocol,
		},
		{
			name: "metrics protocol inherits trace protocol",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Enabled:  BoolPtr(true),
					Endpoint: testTraceEndpointB,
					Protocol: ProtocolGRPC,
				},
				Metrics: MetricsConfig{
					Enabled:  BoolPtr(true),
					Endpoint: testTraceEndpointB,
				},
			},
			wantErr: nil,
		},
		{
			name: "metrics protocol defaults to http when trace disabled",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Enabled: BoolPtr(false),
				},
				Metrics: MetricsConfig{
					Enabled:  BoolPtr(true),
					Endpoint: "http://" + testTraceEndpointA,
				},
			},
			wantErr: nil,
		},
		{
			name: "invalid OTLP protocol",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Endpoint: testTraceEndpointA,
					Protocol: "websocket",
					Sample: SampleConfig{
						Rate: Float64Ptr(1.0),
					},
				},
			},
			wantErr: ErrInvalidProtocol,
		},
		{
			name: "stdout endpoint ignores protocol validation",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: testServiceName,
				},
				Trace: TraceConfig{
					Endpoint: "stdout",
					Protocol: "invalid",
					Sample: SampleConfig{
						Rate: Float64Ptr(1.0),
					},
				},
			},
			wantErr: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestConfigUnmarshalFromYAML reproduces the bug where observability config
// cannot be loaded from YAML due to InjectInto not supporting nested structs.
// This test validates that switching to Unmarshal with mapstructure tags fixes the issue.
func TestConfigUnmarshalFromYAML(t *testing.T) {
	// This test validates that mapstructure can properly unmarshal nested config structs
	// We test this directly using koanf's YAML provider rather than the full config.Load()
	// which requires a complete application config file.

	yamlContent := `
enabled: true
service:
  name: "test-service"
  version: "1.0.0"
environment: "development"
trace:
  enabled: true
  endpoint: "stdout"
  protocol: "http"
  insecure: true
  sample:
    rate: 0.5
  batch:
    timeout: 10s
    size: 256
  export:
    timeout: 20s
  max:
    queue:
      size: 1024
    batch:
      size: 128
metrics:
  enabled: true
  endpoint: "stdout"
  interval: 15s
  export:
    timeout: 25s
`

	// Use koanf directly to test unmarshaling
	k := koanf.New(".")
	err := k.Load(rawbytes.Provider([]byte(yamlContent)), yaml.Parser())
	require.NoError(t, err)

	// Try to unmarshal observability config
	var obsCfg Config
	err = k.Unmarshal("", &obsCfg)
	require.NoError(t, err, "Failed to unmarshal observability config from YAML")

	// Verify top-level fields
	assert.True(t, obsCfg.Enabled, "Enabled should be true")
	assert.Equal(t, "development", obsCfg.Environment, "Environment should be 'development'")

	// Verify nested service config
	assert.Equal(t, "test-service", obsCfg.Service.Name, "Service name should be loaded")
	assert.Equal(t, "1.0.0", obsCfg.Service.Version, "Service version should be loaded")

	// Verify nested trace config
	require.NotNil(t, obsCfg.Trace.Enabled, "Trace enabled should not be nil")
	assert.True(t, *obsCfg.Trace.Enabled, "Trace enabled should be true")
	assert.Equal(t, "stdout", obsCfg.Trace.Endpoint, "Trace endpoint should be 'stdout'")
	assert.Equal(t, "http", obsCfg.Trace.Protocol, "Trace protocol should be 'http'")
	assert.True(t, obsCfg.Trace.Insecure, "Trace insecure should be true")

	// Verify deeply nested trace sample config
	require.NotNil(t, obsCfg.Trace.Sample.Rate, "Sample rate should not be nil")
	assert.InDelta(t, 0.5, *obsCfg.Trace.Sample.Rate, 1e-9, "Sample rate should be 0.5")

	// Verify deeply nested trace batch config
	assert.Equal(t, 10*time.Second, obsCfg.Trace.Batch.Timeout, "Batch timeout should be 10s")
	assert.Equal(t, 256, obsCfg.Trace.Batch.Size, "Batch size should be 256")

	// Verify deeply nested trace export config
	assert.Equal(t, 20*time.Second, obsCfg.Trace.Export.Timeout, "Export timeout should be 20s")

	// Verify deeply nested trace max config
	assert.Equal(t, 1024, obsCfg.Trace.Max.Queue.Size, "Max queue size should be 1024")
	assert.Equal(t, 128, obsCfg.Trace.Max.Batch.Size, "Max batch size should be 128")

	// Verify nested metrics config
	require.NotNil(t, obsCfg.Metrics.Enabled, "Metrics enabled should not be nil")
	assert.True(t, *obsCfg.Metrics.Enabled, "Metrics enabled should be true")
	assert.Equal(t, "stdout", obsCfg.Metrics.Endpoint, "Metrics endpoint should be 'stdout'")
	assert.Equal(t, 15*time.Second, obsCfg.Metrics.Interval, "Metrics interval should be 15s")
	assert.Equal(t, 25*time.Second, obsCfg.Metrics.Export.Timeout, "Metrics export timeout should be 25s")
}

// TestConfigUnmarshalCompoundKeysBindFromYAML pins the user-facing #554 contract
// for the four compound-word observability keys, which load via Config.Unmarshal
// -> plain koanf.Unmarshal. koanf binds by koanf tag or the case-insensitive Go
// field name and NEVER honors the mapstructure tag, so only the flat-smushed YAML
// form binds; the pre-#554 underscored form is silently dropped (the bug).
//
// Because koanf ignores the mapstructure tag, a binding assertion alone cannot
// detect the tag rename — reverting the tags to the underscored form leaves the
// positive case green. The load-bearing rename guard is therefore
// TestObservabilityConfigTagsHaveNoUnderscore; this test instead documents both
// halves of the contract: the smushed form binds, the underscored form does not.
func TestConfigUnmarshalCompoundKeysBindFromYAML(t *testing.T) {
	t.Run("flat-smushed keys bind", func(t *testing.T) {
		yamlContent := `
metrics:
  histogramaggregation: exponential
logs:
  disablestdout: true
  slowrequestthreshold: 750ms
  samplingrate: 0.2
`
		k := koanf.New(".")
		require.NoError(t, k.Load(rawbytes.Provider([]byte(yamlContent)), yaml.Parser()))

		var obsCfg Config
		require.NoError(t, k.Unmarshal("", &obsCfg))

		assert.Equal(t, HistogramAggregationExponential, obsCfg.Metrics.HistogramAggregation,
			"metrics.histogramaggregation should bind from YAML")
		assert.True(t, obsCfg.Logs.DisableStdout,
			"logs.disablestdout should bind from YAML")
		assert.Equal(t, 750*time.Millisecond, obsCfg.Logs.SlowRequestThreshold,
			"logs.slowrequestthreshold should bind from YAML")
		require.NotNil(t, obsCfg.Logs.SamplingRate, "logs.samplingrate should bind from YAML (not stay nil)")
		assert.InDelta(t, 0.2, *obsCfg.Logs.SamplingRate, 1e-9,
			"logs.samplingrate should bind from YAML")
	})

	t.Run("underscored keys are silently dropped", func(t *testing.T) {
		// The pre-#554 underscored form matches neither a koanf tag nor the
		// field-name fallback, so every field stays at its zero value and a
		// service that set these in YAML silently got the framework default. This
		// negative assertion encodes why the keys must be flat-smushed: it fails if
		// someone later makes the underscored form bind (e.g. by switching the load
		// path to honor mapstructure tags), which would reintroduce the env-var
		// unreachability the smush convention exists to avoid.
		yamlContent := `
metrics:
  histogram_aggregation: exponential
logs:
  disable_stdout: true
  slow_request_threshold: 750ms
  sampling_rate: 0.2
`
		k := koanf.New(".")
		require.NoError(t, k.Load(rawbytes.Provider([]byte(yamlContent)), yaml.Parser()))

		var obsCfg Config
		require.NoError(t, k.Unmarshal("", &obsCfg))

		assert.Empty(t, obsCfg.Metrics.HistogramAggregation,
			"underscored metrics.histogram_aggregation must NOT bind (stays zero value)")
		assert.False(t, obsCfg.Logs.DisableStdout,
			"underscored logs.disable_stdout must NOT bind (stays zero value)")
		assert.Zero(t, obsCfg.Logs.SlowRequestThreshold,
			"underscored logs.slow_request_threshold must NOT bind (stays zero value)")
		assert.Nil(t, obsCfg.Logs.SamplingRate,
			"underscored logs.sampling_rate must NOT bind (stays nil)")
	})
}

// TestConfigApplyDefaults validates that default values are correctly applied
// to config fields that are not specified in the YAML file.
func TestConfigApplyDefaults(t *testing.T) {
	tests := []struct {
		name     string
		config   Config
		expected Config
	}{
		{
			name: "empty config gets all defaults",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: "test",
				},
			},
			expected: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name:    "test",
					Version: "unknown",
				},
				Environment: "development",
				Trace: TraceConfig{
					Enabled:  BoolPtr(true),
					Endpoint: EndpointStdout,
					Protocol: ProtocolHTTP,
					Insecure: false, // Default is secure; stdout exporter ignores the flag. Logs.Insecure defaults independently.
					Sample: SampleConfig{
						Rate: Float64Ptr(1.0),
					},
					Batch: BatchConfig{
						Timeout: 500 * time.Millisecond, // Development environment with stdout endpoint
						Size:    512,
					},
					Export: ExportConfig{
						Timeout: 10 * time.Second, // Development + stdout = 10s
					},
					Max: MaxConfig{
						Queue: QueueConfig{
							Size: 2048,
						},
						Batch: MaxBatchConfig{
							Size: 512,
						},
					},
				},
				Metrics: MetricsConfig{
					Enabled:  BoolPtr(true),
					Endpoint: EndpointStdout,
					Interval: 10 * time.Second,
					Export: MetricsExportConfig{
						Timeout: 10 * time.Second, // Development + stdout = 10s
					},
				},
			},
		},
		{
			name: "partial config preserves values and fills defaults",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name:    "custom-service",
					Version: "2.0.0",
				},
				Trace: TraceConfig{
					Endpoint: "http://custom:4318",
					Sample: SampleConfig{
						Rate: Float64Ptr(0.1),
					},
				},
			},
			expected: Config{
				Enabled: true,
				Service: ServiceConfig{
					Name:    "custom-service",
					Version: "2.0.0",
				},
				Environment: "development",
				Trace: TraceConfig{
					Enabled:  BoolPtr(true),
					Endpoint: "http://custom:4318",
					Protocol: ProtocolHTTP,
					Insecure: false, // Non-stdout endpoints default to false (secure)
					Sample: SampleConfig{
						Rate: Float64Ptr(0.1),
					},
					Batch: BatchConfig{
						Timeout: 500 * time.Millisecond, // Development environment gets fast export
						Size:    512,
					},
					Export: ExportConfig{
						Timeout: 10 * time.Second, // Development environment = 10s
					},
					Max: MaxConfig{
						Queue: QueueConfig{
							Size: 2048,
						},
						Batch: MaxBatchConfig{
							Size: 512,
						},
					},
				},
				Metrics: MetricsConfig{
					Enabled:  BoolPtr(true),
					Endpoint: EndpointStdout,
					Interval: 10 * time.Second,
					Export: MetricsExportConfig{
						Timeout: 10 * time.Second, // Development + stdout = 10s
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.config
			cfg.ApplyDefaults()

			assert.Equal(t, tt.expected.Service.Version, cfg.Service.Version)
			assert.Equal(t, tt.expected.Environment, cfg.Environment)

			// Compare pointer values
			if tt.expected.Trace.Enabled != nil {
				require.NotNil(t, cfg.Trace.Enabled)
				assert.Equal(t, *tt.expected.Trace.Enabled, *cfg.Trace.Enabled)
			} else {
				assert.Nil(t, cfg.Trace.Enabled)
			}

			assert.Equal(t, tt.expected.Trace.Endpoint, cfg.Trace.Endpoint)
			assert.Equal(t, tt.expected.Trace.Protocol, cfg.Trace.Protocol)
			assert.Equal(t, tt.expected.Trace.Insecure, cfg.Trace.Insecure)
			assert.Equal(t, tt.expected.Trace.Sample.Rate, cfg.Trace.Sample.Rate)
			assert.Equal(t, tt.expected.Trace.Batch.Timeout, cfg.Trace.Batch.Timeout)
			assert.Equal(t, tt.expected.Trace.Batch.Size, cfg.Trace.Batch.Size)
			assert.Equal(t, tt.expected.Trace.Export.Timeout, cfg.Trace.Export.Timeout)
			assert.Equal(t, tt.expected.Trace.Max.Queue.Size, cfg.Trace.Max.Queue.Size)
			assert.Equal(t, tt.expected.Trace.Max.Batch.Size, cfg.Trace.Max.Batch.Size)

			// Compare pointer values
			if tt.expected.Metrics.Enabled != nil {
				require.NotNil(t, cfg.Metrics.Enabled)
				assert.Equal(t, *tt.expected.Metrics.Enabled, *cfg.Metrics.Enabled)
			} else {
				assert.Nil(t, cfg.Metrics.Enabled)
			}

			assert.Equal(t, tt.expected.Metrics.Endpoint, cfg.Metrics.Endpoint)
			assert.Equal(t, tt.expected.Metrics.Interval, cfg.Metrics.Interval)
			assert.Equal(t, tt.expected.Metrics.Export.Timeout, cfg.Metrics.Export.Timeout)
		})
	}
}

// TestLogsHeadersMapIsolation verifies that logs headers are properly cloned
// from trace headers to avoid aliasing (mutations to one shouldn't affect the other).
func TestLogsHeadersMapIsolation(t *testing.T) {
	cfg := Config{
		Enabled: true,
		Service: ServiceConfig{
			Name: "test",
		},
		Trace: TraceConfig{
			Headers: map[string]string{
				"Authorization": testAuthToken,
				xTraceHeaderKey: testTraceValue,
			},
		},
	}

	// Apply defaults (this is where the cloning happens)
	cfg.ApplyDefaults()

	// Verify logs inherited trace headers
	require.NotNil(t, cfg.Logs.Headers, "Logs headers should be inherited from trace")
	assert.Equal(t, testAuthToken, cfg.Logs.Headers["Authorization"])
	assert.Equal(t, testTraceValue, cfg.Logs.Headers[xTraceHeaderKey])

	// Mutate logs headers
	cfg.Logs.Headers["Authorization"] = "Bearer logs-token"
	cfg.Logs.Headers[xLogsHeaderKey] = "logs-value"
	delete(cfg.Logs.Headers, xTraceHeaderKey)

	// Verify trace headers remain unchanged (no aliasing)
	assert.Equal(t, testAuthToken, cfg.Trace.Headers["Authorization"],
		"Trace Authorization should be unchanged after mutating logs headers")
	assert.Equal(t, testTraceValue, cfg.Trace.Headers[xTraceHeaderKey],
		"Trace X-Trace-Key should be unchanged after mutating logs headers")
	assert.NotContains(t, cfg.Trace.Headers, xLogsHeaderKey,
		"Trace headers should not have keys added to logs headers")

	// Verify logs headers have the mutations
	assert.Equal(t, "Bearer logs-token", cfg.Logs.Headers["Authorization"])
	assert.Equal(t, "logs-value", cfg.Logs.Headers[xLogsHeaderKey])
	assert.NotContains(t, cfg.Logs.Headers, xTraceHeaderKey)
}

// TestLogsInsecureDoesNotInheritFromTraceInsecure is a regression guard for
// the inheritance decoupling done in this PR. Before the fix, Logs.Insecure
// defaulted to *Trace.Insecure, which silently downgraded a remote OTLP logs
// endpoint to plaintext transport whenever the operator chose stdout traces.
// The decoupling MUST hold even when Trace.Insecure is explicitly true.
func TestLogsInsecureDoesNotInheritFromTraceInsecure(t *testing.T) {
	cfg := Config{
		Enabled: true,
		Service: ServiceConfig{Name: "test"},
		Trace: TraceConfig{
			Insecure: true, // Explicit, not inferred.
		},
		// Logs.Insecure deliberately unset.
	}

	cfg.ApplyDefaults()

	require.NotNil(t, cfg.Logs.Insecure, "Logs.Insecure must be populated after ApplyDefaults")
	assert.False(t, *cfg.Logs.Insecure,
		"Logs.Insecure must default to false (secure) regardless of Trace.Insecure — see PR #454")
}

// TestCloneHeaderMapNil verifies that cloning a nil map returns nil.
func TestCloneHeaderMapNil(t *testing.T) {
	result := cloneHeaderMap(nil)
	assert.Nil(t, result, "Cloning nil map should return nil")
}

// TestCloneHeaderMapEmpty verifies that cloning an empty map returns an empty map.
func TestCloneHeaderMapEmpty(t *testing.T) {
	original := make(map[string]string)
	clone := cloneHeaderMap(original)

	require.NotNil(t, clone, "Clone should not be nil")
	assert.Empty(t, clone, "Clone should be empty")

	// Verify they're different map instances
	clone["test"] = "value"
	assert.NotContains(t, original, "test", "Original map should not be affected by mutations to clone")
}

// TestCloneHeaderMapWithValues verifies proper cloning behavior.
func TestCloneHeaderMapWithValues(t *testing.T) {
	original := map[string]string{
		"key1": "value1",
		"key2": "value2",
		"key3": "value3",
	}

	clone := cloneHeaderMap(original)

	// Verify contents match
	require.NotNil(t, clone)
	assert.Len(t, clone, len(original))
	for k, v := range original {
		assert.Equal(t, v, clone[k], "Clone should have same value for key %s", k)
	}

	// Verify they're different map instances by mutating clone
	clone["key1"] = "modified"
	clone["key4"] = "new"
	delete(clone, "key2")

	// Original should be unchanged
	assert.Equal(t, "value1", original["key1"], "Original should not be affected")
	assert.Equal(t, "value2", original["key2"], "Original should not be affected")
	assert.NotContains(t, original, "key4", "Original should not have new keys from clone")
}

// TestConfigEnvironmentVariableOverrides validates that environment variables
// can override YAML configuration values.
// Note: Environment variable override behavior is tested in the integration tests
// (bootstrap_observability_test.go) since it requires the full config.Load() flow.
// This test demonstrates the structure that would be used.

func TestValidateEndpointFormat(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		protocol string
		wantErr  error
	}{
		{
			name:     "grpc with correct format",
			endpoint: "otlp.nr-data.net:4317",
			protocol: ProtocolGRPC,
			wantErr:  nil,
		},
		{
			name:     "grpc with https scheme - invalid",
			endpoint: "https://otlp.nr-data.net:4317",
			protocol: ProtocolGRPC,
			wantErr:  ErrInvalidEndpointFormat,
		},
		{
			name:     "grpc with http scheme - invalid",
			endpoint: "http://localhost:4317",
			protocol: ProtocolGRPC,
			wantErr:  ErrInvalidEndpointFormat,
		},
		{
			name:     "http with https scheme - valid",
			endpoint: "https://otlp.nr-data.net:4318/v1/traces",
			protocol: ProtocolHTTP,
			wantErr:  nil,
		},
		{
			name:     "http with http scheme - valid",
			endpoint: "http://localhost:4318/v1/traces",
			protocol: ProtocolHTTP,
			wantErr:  nil,
		},
		{
			name:     "http without scheme - invalid",
			endpoint: "localhost:4318",
			protocol: ProtocolHTTP,
			wantErr:  ErrInvalidEndpointFormat,
		},
		{
			name:     "stdout endpoint - always valid",
			endpoint: EndpointStdout,
			protocol: ProtocolGRPC,
			wantErr:  nil,
		},
		{
			name:     "empty endpoint - always valid",
			endpoint: "",
			protocol: ProtocolGRPC,
			wantErr:  nil,
		},
		{
			name:     "grpc localhost without scheme - valid",
			endpoint: "localhost:4317",
			protocol: ProtocolGRPC,
			wantErr:  nil,
		},
		{name: "http_unparseable", endpoint: "https://collector:4318/%zz", protocol: ProtocolHTTP, wantErr: ErrInvalidEndpointFormat},
		{name: "http_empty_host", endpoint: "http://", protocol: ProtocolHTTP, wantErr: ErrInvalidEndpointFormat},
		{name: "http_hostless_path", endpoint: "http:///v1/traces", protocol: ProtocolHTTP, wantErr: ErrInvalidEndpointFormat},
		{name: "http_userinfo", endpoint: "https://user:hunter2@collector:4318/v1/traces", protocol: ProtocolHTTP, wantErr: ErrInvalidEndpointFormat},
		{name: "http_query", endpoint: "https://collector:4318/v1/traces?tenant=a", protocol: ProtocolHTTP, wantErr: ErrInvalidEndpointFormat},
		{name: "http_fragment", endpoint: "https://collector:4318/v1/traces#top", protocol: ProtocolHTTP, wantErr: ErrInvalidEndpointFormat},
		{name: "http_encoded_slash", endpoint: "https://collector:4318/otlp%2Fv1/traces", protocol: ProtocolHTTP, wantErr: ErrInvalidEndpointFormat},
		{name: "http_root_path_valid", endpoint: "https://collector:4318/", protocol: ProtocolHTTP},
		{name: "http_port_only_valid", endpoint: "http://:4318", protocol: ProtocolHTTP},
		{name: "http_gateway_prefix_valid", endpoint: "https://gateway/otlp/v1/traces", protocol: ProtocolHTTP},
		{name: "grpc_grpc_scheme", endpoint: "grpc://collector:4317", protocol: ProtocolGRPC, wantErr: ErrInvalidEndpointFormat},
		{name: "grpc_uppercase_grpc_scheme", endpoint: "GRPC://collector:4317", protocol: ProtocolGRPC, wantErr: ErrInvalidEndpointFormat},
		{name: "grpc_uppercase_https_scheme", endpoint: "HTTPS://collector:4317", protocol: ProtocolGRPC, wantErr: ErrInvalidEndpointFormat},
		{name: "grpc_dns_target_valid", endpoint: "dns:///collector:4317", protocol: ProtocolGRPC},
		{name: "grpc_unix_absolute_target_valid", endpoint: "unix:///var/run/otel.sock", protocol: ProtocolGRPC},
		{name: "grpc_unix_relative_target_valid", endpoint: "unix:otel.sock", protocol: ProtocolGRPC},
		{name: "grpc_unix_abstract_target_valid", endpoint: "unix-abstract:otel", protocol: ProtocolGRPC},
		{name: "grpc_passthrough_target_valid", endpoint: "passthrough:///collector:4317", protocol: ProtocolGRPC},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateEndpointFormat(tt.endpoint, tt.protocol)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfigValidateEndpointFormat(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr error
	}{
		{
			name: "trace grpc with correct format",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Trace: TraceConfig{
					Endpoint: "otlp.nr-data.net:4317",
					Protocol: ProtocolGRPC,
				},
			},
			wantErr: nil,
		},
		{
			name: "trace grpc with https - invalid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Trace: TraceConfig{
					Endpoint: "https://otlp.nr-data.net:4317",
					Protocol: ProtocolGRPC,
				},
			},
			wantErr: ErrInvalidEndpointFormat,
		},
		{
			name: "metrics http with https - valid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:  BoolPtr(true),
					Endpoint: "https://otlp.nr-data.net:4318/v1/metrics",
					Protocol: ProtocolHTTP,
				},
			},
			wantErr: nil,
		},
		{
			name: "metrics http without scheme - invalid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:  BoolPtr(true),
					Endpoint: "otlp.nr-data.net:4318",
					Protocol: ProtocolHTTP,
				},
			},
			wantErr: ErrInvalidEndpointFormat,
		},
		{
			name: "logs grpc with http scheme - invalid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Logs: LogsConfig{
					Enabled:  BoolPtr(true),
					Endpoint: "http://localhost:4317",
					Protocol: ProtocolGRPC,
				},
			},
			wantErr: ErrInvalidEndpointFormat,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidateCompression(t *testing.T) {
	tests := []struct {
		name        string
		compression string
		wantErr     error
	}{
		{
			name:        "gzip_compression_valid",
			compression: "gzip",
			wantErr:     nil,
		},
		{
			name:        "no_compression_valid",
			compression: "none",
			wantErr:     nil,
		},
		{
			name:        "empty_compression_valid_will_use_default",
			compression: "",
			wantErr:     nil,
		},
		{
			name:        "invalid_compression_brotli",
			compression: "brotli",
			wantErr:     ErrInvalidCompression,
		},
		{
			name:        "invalid_compression_deflate",
			compression: "deflate",
			wantErr:     ErrInvalidCompression,
		},
		{
			name:        "invalid_compression_uppercase_GZIP",
			compression: "GZIP",
			wantErr:     ErrInvalidCompression,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateCompression(tt.compression)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfigValidateCompression(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr error
	}{
		{
			name: "trace_with_gzip_compression_valid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Trace: TraceConfig{
					Compression: "gzip",
				},
			},
			wantErr: nil,
		},
		{
			name: "trace_with_no_compression_valid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Trace: TraceConfig{
					Compression: "none",
				},
			},
			wantErr: nil,
		},
		{
			name: "trace_with_invalid_compression",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Trace: TraceConfig{
					Compression: "brotli",
				},
			},
			wantErr: ErrInvalidCompression,
		},
		{
			name: "metrics_with_gzip_compression_valid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:     BoolPtr(true),
					Compression: "gzip",
				},
			},
			wantErr: nil,
		},
		{
			name: "metrics_with_invalid_compression",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:     BoolPtr(true),
					Compression: "deflate",
				},
			},
			wantErr: ErrInvalidCompression,
		},
		{
			name: "logs_with_gzip_compression_valid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Logs: LogsConfig{
					Enabled:     BoolPtr(true),
					Compression: "gzip",
				},
			},
			wantErr: nil,
		},
		{
			name: "logs_with_no_compression_valid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Logs: LogsConfig{
					Enabled:     BoolPtr(true),
					Compression: "none",
				},
			},
			wantErr: nil,
		},
		{
			name: "logs_with_invalid_compression",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Logs: LogsConfig{
					Enabled:     BoolPtr(true),
					Compression: "GZIP",
				},
			},
			wantErr: ErrInvalidCompression,
		},
		{
			name: "all_signals_with_gzip_compression_valid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Trace: TraceConfig{
					Compression: "gzip",
				},
				Metrics: MetricsConfig{
					Enabled:     BoolPtr(true),
					Compression: "gzip",
				},
				Logs: LogsConfig{
					Enabled:     BoolPtr(true),
					Compression: "gzip",
				},
			},
			wantErr: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfigCompressionDefaults(t *testing.T) {
	tests := []struct {
		name               string
		config             Config
		expectedTraceComp  string
		expectedMetricComp string
		expectedLogComp    string
	}{
		{
			name: "defaults_to_gzip_for_all_signals",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
			},
			expectedTraceComp:  "gzip",
			expectedMetricComp: "gzip",
			expectedLogComp:    "gzip",
		},
		{
			name: "respects_explicit_none_compression",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Trace: TraceConfig{
					Compression: "none",
				},
				Metrics: MetricsConfig{
					Compression: "none",
				},
				Logs: LogsConfig{
					Compression: "none",
				},
			},
			expectedTraceComp:  "none",
			expectedMetricComp: "none",
			expectedLogComp:    "none",
		},
		{
			name: "mixed_compression_settings",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Trace: TraceConfig{
					Compression: "gzip",
				},
				Metrics: MetricsConfig{
					Compression: "none",
				},
				// Logs uses default
			},
			expectedTraceComp:  "gzip",
			expectedMetricComp: "none",
			expectedLogComp:    "gzip", // Default
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.config.ApplyDefaults()
			assert.Equal(t, tt.expectedTraceComp, tt.config.Trace.Compression)
			assert.Equal(t, tt.expectedMetricComp, tt.config.Metrics.Compression)
			assert.Equal(t, tt.expectedLogComp, tt.config.Logs.Compression)
		})
	}
}

func TestConfigEnvironmentAwareExportTimeouts(t *testing.T) {
	tests := []struct {
		name                   string
		environment            string
		traceEndpoint          string
		metricsEndpoint        string
		logsEndpoint           string
		expectedTraceTimeout   time.Duration
		expectedMetricsTimeout time.Duration
		expectedLogsTimeout    time.Duration
	}{
		{
			name:                   "development_environment_defaults_to_10s",
			environment:            EnvironmentDevelopment,
			traceEndpoint:          "http://localhost:4318",
			metricsEndpoint:        "http://localhost:4318",
			logsEndpoint:           "http://localhost:4318",
			expectedTraceTimeout:   10 * time.Second,
			expectedMetricsTimeout: 10 * time.Second,
			expectedLogsTimeout:    10 * time.Second,
		},
		{
			name:                   "production_environment_defaults_to_60s",
			environment:            "production",
			traceEndpoint:          "otlp.nr-data.net:4317",
			metricsEndpoint:        "otlp.nr-data.net:4317",
			logsEndpoint:           "otlp.nr-data.net:4317",
			expectedTraceTimeout:   60 * time.Second,
			expectedMetricsTimeout: 60 * time.Second,
			expectedLogsTimeout:    60 * time.Second,
		},
		{
			name:                   "staging_environment_defaults_to_60s",
			environment:            "staging",
			traceEndpoint:          "otlp.nr-data.net:4317",
			metricsEndpoint:        "otlp.nr-data.net:4317",
			logsEndpoint:           "otlp.nr-data.net:4317",
			expectedTraceTimeout:   60 * time.Second,
			expectedMetricsTimeout: 60 * time.Second,
			expectedLogsTimeout:    60 * time.Second,
		},
		{
			name:                   "stdout_endpoint_overrides_environment_to_10s",
			environment:            "production",
			traceEndpoint:          EndpointStdout,
			metricsEndpoint:        EndpointStdout,
			logsEndpoint:           EndpointStdout,
			expectedTraceTimeout:   10 * time.Second,
			expectedMetricsTimeout: 10 * time.Second,
			expectedLogsTimeout:    10 * time.Second,
		},
		{
			name:                   "default_environment_treated_as_development",
			environment:            "",
			traceEndpoint:          "http://localhost:4318",
			metricsEndpoint:        "http://localhost:4318",
			logsEndpoint:           "http://localhost:4318",
			expectedTraceTimeout:   10 * time.Second,
			expectedMetricsTimeout: 10 * time.Second,
			expectedLogsTimeout:    10 * time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: "test-service",
				},
				Environment: tt.environment,
				Trace: TraceConfig{
					Endpoint: tt.traceEndpoint,
				},
				Metrics: MetricsConfig{
					Endpoint: tt.metricsEndpoint,
				},
				Logs: LogsConfig{
					Endpoint: tt.logsEndpoint,
				},
			}

			cfg.ApplyDefaults()

			assert.Equal(t, tt.expectedTraceTimeout, cfg.Trace.Export.Timeout,
				"Trace export timeout mismatch for environment=%s, endpoint=%s", tt.environment, tt.traceEndpoint)
			assert.Equal(t, tt.expectedMetricsTimeout, cfg.Metrics.Export.Timeout,
				"Metrics export timeout mismatch for environment=%s, endpoint=%s", tt.environment, tt.metricsEndpoint)
			assert.Equal(t, tt.expectedLogsTimeout, cfg.Logs.Export.Timeout,
				"Logs export timeout mismatch for environment=%s, endpoint=%s", tt.environment, tt.logsEndpoint)
		})
	}
}

func TestConfigExplicitExportTimeoutPreserved(t *testing.T) {
	tests := []struct {
		name            string
		environment     string
		explicitTimeout time.Duration
	}{
		{
			name:            "explicit_90s_preserved_in_development",
			environment:     EnvironmentDevelopment,
			explicitTimeout: 90 * time.Second,
		},
		{
			name:            "explicit_5s_preserved_in_production",
			environment:     "production",
			explicitTimeout: 5 * time.Second,
		},
		{
			name:            "explicit_120s_preserved",
			environment:     "staging",
			explicitTimeout: 120 * time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				Enabled: true,
				Service: ServiceConfig{
					Name: "test-service",
				},
				Environment: tt.environment,
				Trace: TraceConfig{
					Endpoint: "otlp.nr-data.net:4317",
					Export: ExportConfig{
						Timeout: tt.explicitTimeout,
					},
				},
				Metrics: MetricsConfig{
					Endpoint: "otlp.nr-data.net:4317",
					Export: MetricsExportConfig{
						Timeout: tt.explicitTimeout,
					},
				},
				Logs: LogsConfig{
					Endpoint: "otlp.nr-data.net:4317",
					Export: ExportConfig{
						Timeout: tt.explicitTimeout,
					},
				},
			}

			cfg.ApplyDefaults()

			assert.Equal(t, tt.explicitTimeout, cfg.Trace.Export.Timeout,
				"Explicit trace export timeout should be preserved")
			assert.Equal(t, tt.explicitTimeout, cfg.Metrics.Export.Timeout,
				"Explicit metrics export timeout should be preserved")
			assert.Equal(t, tt.explicitTimeout, cfg.Logs.Export.Timeout,
				"Explicit logs export timeout should be preserved")
		})
	}
}

func TestValidateTemporality(t *testing.T) {
	tests := []struct {
		name        string
		temporality string
		wantErr     error
	}{
		{
			name:        "delta_temporality_valid",
			temporality: "delta",
			wantErr:     nil,
		},
		{
			name:        "cumulative_temporality_valid",
			temporality: "cumulative",
			wantErr:     nil,
		},
		{
			name:        "empty_temporality_valid_will_use_default",
			temporality: "",
			wantErr:     nil,
		},
		{
			name:        "invalid_temporality_incremental",
			temporality: "incremental",
			wantErr:     ErrInvalidTemporality,
		},
		{
			name:        "invalid_temporality_uppercase_DELTA",
			temporality: "DELTA",
			wantErr:     ErrInvalidTemporality,
		},
		{
			name:        "invalid_temporality_stateful",
			temporality: "stateful",
			wantErr:     ErrInvalidTemporality,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateTemporality(tt.temporality)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidateHistogramAggregation(t *testing.T) {
	tests := []struct {
		name        string
		aggregation string
		wantErr     error
	}{
		{
			name:        "exponential_aggregation_valid",
			aggregation: "exponential",
			wantErr:     nil,
		},
		{
			name:        "explicit_aggregation_valid",
			aggregation: "explicit",
			wantErr:     nil,
		},
		{
			name:        "empty_aggregation_valid_will_use_default",
			aggregation: "",
			wantErr:     nil,
		},
		{
			name:        "invalid_aggregation_histogram",
			aggregation: "histogram",
			wantErr:     ErrInvalidHistogramAggregation,
		},
		{
			name:        "invalid_aggregation_uppercase_EXPONENTIAL",
			aggregation: "EXPONENTIAL",
			wantErr:     ErrInvalidHistogramAggregation,
		},
		{
			name:        "invalid_aggregation_linear",
			aggregation: "linear",
			wantErr:     ErrInvalidHistogramAggregation,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateHistogramAggregation(tt.aggregation)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfigValidateTemporality(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr error
	}{
		{
			name: "metrics_with_delta_temporality_valid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:     BoolPtr(true),
					Temporality: "delta",
				},
			},
			wantErr: nil,
		},
		{
			name: "metrics_with_cumulative_temporality_valid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:     BoolPtr(true),
					Temporality: "cumulative",
				},
			},
			wantErr: nil,
		},
		{
			name: "metrics_with_invalid_temporality",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:     BoolPtr(true),
					Temporality: "incremental",
				},
			},
			wantErr: ErrInvalidTemporality,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfigValidateHistogramAggregation(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr error
	}{
		{
			name: "metrics_with_exponential_aggregation_valid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:              BoolPtr(true),
					HistogramAggregation: "exponential",
				},
			},
			wantErr: nil,
		},
		{
			name: "metrics_with_explicit_aggregation_valid",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:              BoolPtr(true),
					HistogramAggregation: "explicit",
				},
			},
			wantErr: nil,
		},
		{
			name: "metrics_with_invalid_aggregation",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:              BoolPtr(true),
					HistogramAggregation: "linear",
				},
			},
			wantErr: ErrInvalidHistogramAggregation,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfigValidateMetricsMaxBatchSize(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		size     int
		wantErr  error
	}{
		{name: "zero_means_no_cap", endpoint: EndpointStdout, size: 0},
		{name: "positive_accepted", endpoint: EndpointStdout, size: 1},
		{name: "negative_rejected_on_stdout", endpoint: EndpointStdout, size: -1, wantErr: ErrInvalidMetricsMaxBatchSize},
		{name: "negative_rejected_on_empty_endpoint", endpoint: "", size: -1, wantErr: ErrInvalidMetricsMaxBatchSize},
		{name: "negative_rejected_on_otlp", endpoint: "http://localhost:4318", size: -1, wantErr: ErrInvalidMetricsMaxBatchSize},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:  BoolPtr(true),
					Endpoint: tt.endpoint,
					Max:      MetricsMaxConfig{Batch: MaxBatchConfig{Size: tt.size}},
				},
			}
			err := cfg.Validate()
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestConfigValidateMetricsCardinalityLimit(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		limit    *int
		wantErr  error
	}{
		{name: "nil_leaves_sdk_default", endpoint: EndpointStdout},
		{name: "one_accepted", endpoint: EndpointStdout, limit: new(1)},
		{name: "zero_rejected_on_stdout", endpoint: EndpointStdout, limit: new(0), wantErr: ErrInvalidMetricsCardinalityLimit},
		{name: "negative_rejected_on_empty_endpoint", endpoint: "", limit: new(-1), wantErr: ErrInvalidMetricsCardinalityLimit},
		{name: "zero_rejected_on_otlp", endpoint: "http://localhost:4318", limit: new(0), wantErr: ErrInvalidMetricsCardinalityLimit},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Enabled:          BoolPtr(true),
					Endpoint:         tt.endpoint,
					CardinalityLimit: tt.limit,
				},
			}
			err := cfg.Validate()
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestConfigApplyDefaultsExportAttemptTimeout(t *testing.T) {
	for _, env := range []string{EnvironmentDevelopment, "production"} {
		t.Run(env, func(t *testing.T) {
			cfg := Config{Enabled: true, Environment: env, Trace: TraceConfig{Endpoint: "https://collector:4318"}}
			cfg.ApplyDefaults()

			assert.Equal(t, 10*time.Second, cfg.Trace.Export.Attempt.Timeout)
			assert.Equal(t, 10*time.Second, cfg.Metrics.Export.Attempt.Timeout)
			assert.Equal(t, 10*time.Second, cfg.Logs.Export.Attempt.Timeout)
		})
	}

	cfg := Config{Trace: TraceConfig{Export: ExportConfig{Attempt: AttemptConfig{Timeout: time.Second}}}}
	cfg.ApplyDefaults()
	assert.Equal(t, time.Second, cfg.Trace.Export.Attempt.Timeout, "an explicit value is kept")
}

func TestConfigApplyDefaultsShutdownTimeout(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
		want    time.Duration
	}{
		{name: "unset_takes_the_default", timeout: 0, want: 5 * time.Second},
		{name: "explicit_value_is_kept", timeout: time.Second, want: time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{Shutdown: ShutdownConfig{Timeout: tt.timeout}}
			cfg.ApplyDefaults()
			assert.Equal(t, tt.want, cfg.Shutdown.Timeout)
		})
	}
}

// TestConfigApplyDefaultsMaxQueueSize pins the logs queue default at twice the trace default:
// both dual-mode log routes share one queue (ADR-193), so the default total buffer is the one the
// two per-route queues of 2048 held.
func TestConfigApplyDefaultsMaxQueueSize(t *testing.T) {
	tests := []struct {
		name      string
		logs      int
		trace     int
		wantLogs  int
		wantTrace int
	}{
		{name: "unset_takes_the_defaults", wantLogs: 4096, wantTrace: 2048},
		{name: "explicit_values_are_kept", logs: 1000, trace: 500, wantLogs: 1000, wantTrace: 500},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{Enabled: true}
			cfg.Logs.Max.Queue.Size = tt.logs
			cfg.Trace.Max.Queue.Size = tt.trace
			cfg.ApplyDefaults()
			assert.Equal(t, tt.wantLogs, cfg.Logs.Max.Queue.Size)
			assert.Equal(t, tt.wantTrace, cfg.Trace.Max.Queue.Size)
		})
	}
}

func TestConfigValidateShutdownTimeout(t *testing.T) {
	tests := []struct {
		name    string
		enabled bool
		timeout time.Duration
		wantErr bool
	}{
		{name: "negative_rejected", enabled: true, timeout: -time.Nanosecond, wantErr: true},
		{name: "negative_ignored_when_disabled", timeout: -time.Nanosecond},
		{name: "zero_accepted", enabled: true, timeout: 0},
		{name: "positive_accepted", enabled: true, timeout: time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				Enabled:  tt.enabled,
				Service:  ServiceConfig{Name: testServiceName},
				Shutdown: ShutdownConfig{Timeout: tt.timeout},
			}
			err := cfg.Validate()
			if tt.wantErr {
				assert.ErrorIs(t, err, ErrInvalidShutdownTimeout)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestShutdownTimeoutDecode(t *testing.T) {
	cfg, err := config.LoadFromMap(map[string]any{"observability": map[string]any{
		"shutdown": map[string]any{"timeout": "2s"},
	}})
	require.NoError(t, err)

	var obs Config
	require.NoError(t, cfg.Unmarshal("observability", &obs))

	assert.Equal(t, 2*time.Second, obs.Shutdown.Timeout)
}

// timeoutKey sets one signal's timeout key to a duration.
type timeoutKey struct {
	signal string
	set    func(*Config, time.Duration)
}

func TestConfigValidateExportTimeout(t *testing.T) {
	assertTimeoutKeyValidation(t, ErrInvalidExportTimeout, EndpointStdout, []timeoutKey{
		{signal: "trace", set: func(c *Config, d time.Duration) { c.Trace.Export.Timeout = d }},
		{signal: "metrics", set: func(c *Config, d time.Duration) { c.Metrics.Export.Timeout = d }},
		{signal: "logs", set: func(c *Config, d time.Duration) { c.Logs.Export.Timeout = d }},
	})
}

// attemptTimeoutKeys sets each signal's export.attempt.timeout.
var attemptTimeoutKeys = []timeoutKey{
	{signal: "trace", set: func(c *Config, d time.Duration) { c.Trace.Export.Attempt.Timeout = d }},
	{signal: "metrics", set: func(c *Config, d time.Duration) { c.Metrics.Export.Attempt.Timeout = d }},
	{signal: "logs", set: func(c *Config, d time.Duration) { c.Logs.Export.Attempt.Timeout = d }},
}

func TestConfigValidateExportAttemptTimeout(t *testing.T) {
	assertTimeoutKeyValidation(t, ErrInvalidExportAttemptTimeout, testOTLPHTTPEndpoint, attemptTimeoutKeys)
}

// TestConfigValidateExportAttemptTimeoutIgnoredOffOTLPHTTP pins that only the OTLP/HTTP
// exporter's attempt timeout is judged: gRPC and stdout signals never read the key.
func TestConfigValidateExportAttemptTimeoutIgnoredOffOTLPHTTP(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		protocol string
	}{
		{name: "grpc_signal", endpoint: testOTLPGRPCEndpoint, protocol: ProtocolGRPC},
		{name: "stdout_signal", endpoint: EndpointStdout},
	}

	for _, tt := range tests {
		for _, key := range attemptTimeoutKeys {
			t.Run(tt.name+"_"+key.signal, func(t *testing.T) {
				cfg := Config{
					Enabled: true,
					Service: ServiceConfig{Name: testServiceName},
					Trace:   TraceConfig{Endpoint: tt.endpoint, Protocol: tt.protocol},
					Metrics: MetricsConfig{Enabled: BoolPtr(true), Endpoint: tt.endpoint},
					Logs:    LogsConfig{Enabled: BoolPtr(true), Endpoint: tt.endpoint},
				}
				key.set(&cfg, -time.Second)
				assert.NoError(t, cfg.Validate())
			})
		}
	}
}

func TestConfigValidateBatchTimeoutsAndMetricsInterval(t *testing.T) {
	assertTimeoutKeyValidation(t, ErrInvalidBatchTimeout, EndpointStdout, []timeoutKey{
		{signal: "trace", set: func(c *Config, d time.Duration) { c.Trace.Batch.Timeout = d }},
		{signal: "logs", set: func(c *Config, d time.Duration) { c.Logs.Batch.Timeout = d }},
	})
	assertTimeoutKeyValidation(t, ErrInvalidMetricsInterval, EndpointStdout, []timeoutKey{
		{signal: "metrics", set: func(c *Config, d time.Duration) { c.Metrics.Interval = d }},
	})
}

func TestConfigValidateTimingErrorsNameTheSignalOnce(t *testing.T) {
	tests := []struct {
		name string
		set  func(*Config)
		want string
	}{
		{
			name: "trace_batch_timeout",
			set:  func(c *Config) { c.Trace.Batch.Timeout = -time.Second },
			want: "trace: observability: batch timeout must not be negative",
		},
		{
			name: "logs_batch_timeout",
			set:  func(c *Config) { c.Logs.Batch.Timeout = -time.Second },
			want: "logs: observability: batch timeout must not be negative",
		},
		{
			name: "metrics_interval",
			set:  func(c *Config) { c.Metrics.Interval = -time.Second },
			want: "metrics: observability: interval must not be negative",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Trace:   TraceConfig{Endpoint: EndpointStdout},
				Metrics: MetricsConfig{Enabled: BoolPtr(true), Endpoint: EndpointStdout},
				Logs:    LogsConfig{Enabled: BoolPtr(true), Endpoint: EndpointStdout},
			}
			tt.set(&cfg)
			assert.EqualError(t, cfg.Validate(), tt.want)
		})
	}
}

// assertTimeoutKeyValidation pins that Validate rejects a negative value of each key with wantErr
// and accepts zero, a positive value, and a negative value on a disabled signal. Every signal
// exports to endpoint over the default protocol.
func assertTimeoutKeyValidation(t *testing.T, wantErr error, endpoint string, keys []timeoutKey) {
	t.Helper()
	disableSignal := map[string]func(*Config){
		"trace":   func(c *Config) { c.Trace.Enabled = BoolPtr(false) },
		"metrics": func(c *Config) { c.Metrics.Enabled = BoolPtr(false) },
		"logs":    func(c *Config) { c.Logs.Enabled = BoolPtr(false) },
	}
	tests := []struct {
		name     string
		timeout  time.Duration
		disabled bool
		wantErr  bool
	}{
		{name: "negative_rejected", timeout: -time.Nanosecond, wantErr: true},
		{name: "negative_ignored_when_signal_disabled", timeout: -time.Nanosecond, disabled: true},
		{name: "zero_accepted", timeout: 0},
		{name: "positive_accepted", timeout: time.Second},
	}

	for _, key := range keys {
		for _, tt := range tests {
			t.Run(key.signal+"_"+tt.name, func(t *testing.T) {
				cfg := Config{
					Enabled: true,
					Service: ServiceConfig{Name: testServiceName},
					Trace:   TraceConfig{Endpoint: endpoint},
					Metrics: MetricsConfig{Enabled: BoolPtr(true), Endpoint: endpoint},
					Logs:    LogsConfig{Enabled: BoolPtr(true), Endpoint: endpoint},
				}
				key.set(&cfg, tt.timeout)
				if tt.disabled {
					disableSignal[key.signal](&cfg)
				}
				err := cfg.Validate()
				if tt.wantErr {
					require.ErrorIs(t, err, wantErr)
					assert.ErrorContains(t, err, key.signal+":")
					return
				}
				assert.NoError(t, err)
			})
		}
	}
}

func TestMetricsCardinalityLimitDecode(t *testing.T) {
	tests := []struct {
		name    string
		metrics map[string]any
		want    *int
		wantErr string
	}{
		{name: "absent_stays_nil", metrics: map[string]any{"enabled": true}},
		{name: "numeric_string_binds_by_key", metrics: map[string]any{"cardinalitylimit": "5000"}, want: new(5000)},
		{name: "empty_string_fails_decode", metrics: map[string]any{"cardinalitylimit": ""}, wantErr: "delivered empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := config.LoadFromMap(map[string]any{"observability": map[string]any{"metrics": tt.metrics}})
			require.NoError(t, err)

			var obs Config
			err = cfg.Unmarshal("observability", &obs)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, obs.Metrics.CardinalityLimit)
		})
	}
}

func TestExportAttemptTimeoutDecode(t *testing.T) {
	want := map[string]time.Duration{"trace": 3 * time.Second, "metrics": 4 * time.Second, "logs": 5 * time.Second}
	attempts := func(obs *Config) map[string]time.Duration {
		return map[string]time.Duration{
			"trace":   obs.Trace.Export.Attempt.Timeout,
			"metrics": obs.Metrics.Export.Attempt.Timeout,
			"logs":    obs.Logs.Export.Attempt.Timeout,
		}
	}

	t.Run("yaml_keys", func(t *testing.T) {
		tree := map[string]any{}
		for signal, d := range want {
			tree[signal] = map[string]any{"export": map[string]any{"attempt": map[string]any{"timeout": d.String()}}}
		}
		cfg, err := config.LoadFromMap(map[string]any{"observability": tree})
		require.NoError(t, err)

		var obs Config
		require.NoError(t, cfg.Unmarshal("observability", &obs))
		assert.Equal(t, want, attempts(&obs))
	})

	t.Run("env_vars", func(t *testing.T) {
		t.Chdir(t.TempDir())
		for signal, d := range want {
			t.Setenv("OBSERVABILITY_"+strings.ToUpper(signal)+"_EXPORT_ATTEMPT_TIMEOUT", d.String())
		}
		cfg, err := config.Load()
		require.NoError(t, err)

		var obs Config
		require.NoError(t, cfg.Unmarshal("observability", &obs))
		assert.Equal(t, want, attempts(&obs))
	})
}

func TestConfigTemporalityDefaults(t *testing.T) {
	tests := []struct {
		name                 string
		config               Config
		expectedTemporality  string
		expectedHistogramAgg string
	}{
		{
			name: "defaults_to_cumulative_and_explicit",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
			},
			expectedTemporality:  "cumulative",
			expectedHistogramAgg: "explicit",
		},
		{
			name: "respects_explicit_delta_and_exponential",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Temporality:          "delta",
					HistogramAggregation: "exponential",
				},
			},
			expectedTemporality:  "delta",
			expectedHistogramAgg: "exponential",
		},
		{
			name: "mixed_delta_temporality_with_explicit_histogram",
			config: Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Metrics: MetricsConfig{
					Temporality: "delta",
					// HistogramAggregation uses default
				},
			},
			expectedTemporality:  "delta",
			expectedHistogramAgg: "explicit",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.config.ApplyDefaults()
			assert.Equal(t, tt.expectedTemporality, tt.config.Metrics.Temporality)
			assert.Equal(t, tt.expectedHistogramAgg, tt.config.Metrics.HistogramAggregation)
		})
	}
}

// TestObservabilityConfigTagsHaveNoUnderscore guards the bug class from #554:
// the observability tree is loaded via Config.Unmarshal("observability", ...),
// which runs plain koanf.Unmarshal. koanf binds by koanf tag or, when absent,
// the case-insensitive Go field name — it never honors the mapstructure tag.
// An underscored mapstructure tag (e.g. "histogram_aggregation") therefore (a)
// lies about the YAML key that actually binds (the field-name-smushed form), and
// (b) is unreachable from env vars, which nest on "_". Every koanf/mapstructure
// tag in the observability Config tree MUST be underscore-free, matching the
// flat-smushed convention #549 established for the config tree.
func TestObservabilityConfigTagsHaveNoUnderscore(t *testing.T) {
	offenders := collectUnderscoredConfigTags(reflect.TypeOf(Config{}), "", map[reflect.Type]bool{})
	if len(offenders) > 0 {
		t.Fatalf("observability config tags must be underscore-free (koanf binds on the\n"+
			"field-name fallback and env vars nest on '_'); offenders:\n  %s",
			strings.Join(offenders, "\n  "))
	}
}

// collectUnderscoredConfigTags walks a config struct tree (through pointers, maps,
// slices, and nested/embedded structs) and returns the dotted key paths whose
// koanf OR mapstructure tag contains an underscore. seen prevents revisiting
// shared types. This intentionally mirrors the config package's koanf-only walker
// but also covers mapstructure, because the observability tree is mapstructure-
// tagged; the logic is kept local to this package to avoid coupling observability
// to config (the two packages do not import each other).
func collectUnderscoredConfigTags(rt reflect.Type, prefix string, seen map[reflect.Type]bool) []string {
	rt = configTagUnderlyingStruct(rt)
	if rt == nil || seen[rt] {
		return nil
	}
	seen[rt] = true

	var offenders []string
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		// Unexported fields never receive config values, so their tags are
		// irrelevant to the binding invariant.
		if f.PkgPath != "" {
			continue
		}
		koanfName := configTagName(&f, "koanf")
		mapName := configTagName(&f, "mapstructure")
		// Untagged fields (incl. anonymous/embedded structs) keep the parent prefix
		// so their tagged children are still reached and checked. Prefer the koanf
		// name for the path, falling back to the mapstructure name.
		pathName := koanfName
		if pathName == "" {
			pathName = mapName
		}
		key := configTagChildKey(prefix, pathName)
		if strings.Contains(koanfName, "_") {
			offenders = append(offenders, key+` (koanf:"`+koanfName+`")`)
		}
		if strings.Contains(mapName, "_") {
			offenders = append(offenders, key+` (mapstructure:"`+mapName+`")`)
		}
		offenders = append(offenders, collectUnderscoredConfigTags(f.Type, key, seen)...)
	}
	return offenders
}

// configTagName returns the first segment of the named struct tag, treating the
// explicit "-" skip marker as empty (no key contributed).
func configTagName(f *reflect.StructField, tag string) string {
	name := strings.Split(f.Tag.Get(tag), ",")[0]
	if name == "-" {
		return ""
	}
	return name
}

// configTagUnderlyingStruct dereferences pointers and unwraps map/slice element
// types, returning the underlying struct type, or nil if the type bottoms out at
// a non-struct (a scalar leaf).
func configTagUnderlyingStruct(rt reflect.Type) reflect.Type {
	for {
		switch rt.Kind() {
		case reflect.Pointer, reflect.Map, reflect.Slice:
			rt = rt.Elem()
		case reflect.Struct:
			return rt
		default:
			return nil
		}
	}
}

// configTagChildKey joins a parent prefix with a leaf name, treating an empty
// name (untagged/embedded field) as a pass-through of the parent prefix.
func configTagChildKey(prefix, name string) string {
	switch {
	case name == "":
		return prefix
	case prefix == "":
		return name
	default:
		return prefix + "." + name
	}
}

// TestConfigValidateSkipsDisabledTrace pins that a disabled trace signal's keys never fail
// Validate, the same gate metrics and logs already have.
func TestConfigValidateSkipsDisabledTrace(t *testing.T) {
	cfg := Config{
		Enabled: true,
		Service: ServiceConfig{Name: testServiceName},
		Trace: TraceConfig{
			Enabled:     BoolPtr(false),
			Endpoint:    testOTLPHTTPEndpoint,
			Protocol:    ProtocolGRPC,
			Compression: "brotli",
			Sample:      SampleConfig{Rate: Float64Ptr(2)},
			Batch:       BatchConfig{Timeout: -time.Second},
		},
	}

	assert.NoError(t, cfg.Validate())
}

// TestConfigValidateDisabledTraceProtocolStillReachesMetrics pins the one way a disabled
// trace's keys are judged: a metrics or logs signal with no protocol of its own inherits
// trace.protocol, and its exporter is built with it.
func TestConfigValidateDisabledTraceProtocolStillReachesMetrics(t *testing.T) {
	cfg := Config{
		Enabled: true,
		Service: ServiceConfig{Name: testServiceName},
		Trace:   TraceConfig{Enabled: BoolPtr(false), Protocol: ProtocolGRPC},
		Metrics: MetricsConfig{Enabled: BoolPtr(true), Endpoint: testOTLPHTTPEndpoint},
	}

	err := cfg.Validate()

	require.ErrorIs(t, err, ErrInvalidEndpointFormat)
	assert.ErrorContains(t, err, "metrics:")
}

func TestConfigAttemptTimeoutOverruns(t *testing.T) {
	tests := []struct {
		name     string
		enabled  bool
		endpoint string
		protocol string
		attempt  time.Duration
		export   time.Duration
		want     []AttemptTimeoutOverrun
	}{
		{
			name: "attempt_above_export_on_otlp_http", enabled: true, endpoint: testOTLPHTTPEndpoint,
			attempt: 10 * time.Second, export: 5 * time.Second,
			want: []AttemptTimeoutOverrun{
				{Signal: "trace", Attempt: 10 * time.Second, Export: 5 * time.Second},
				{Signal: "metrics", Attempt: 10 * time.Second, Export: 5 * time.Second},
				{Signal: "logs", Attempt: 10 * time.Second, Export: 5 * time.Second},
			},
		},
		{name: "equal_values", enabled: true, endpoint: testOTLPHTTPEndpoint, attempt: 5 * time.Second, export: 5 * time.Second},
		{name: "attempt_below_export", enabled: true, endpoint: testOTLPHTTPEndpoint, attempt: time.Second, export: 5 * time.Second},
		{
			name: "grpc_signal", enabled: true, endpoint: testOTLPGRPCEndpoint, protocol: ProtocolGRPC,
			attempt: 10 * time.Second, export: 5 * time.Second,
		},
		{name: "stdout_signal", enabled: true, endpoint: EndpointStdout, attempt: 10 * time.Second, export: 5 * time.Second},
		{name: "observability_disabled", endpoint: testOTLPHTTPEndpoint, attempt: 10 * time.Second, export: 5 * time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			export := ExportConfig{Timeout: tt.export, Attempt: AttemptConfig{Timeout: tt.attempt}}
			cfg := Config{
				Enabled: tt.enabled,
				Trace:   TraceConfig{Endpoint: tt.endpoint, Protocol: tt.protocol, Export: export},
				Metrics: MetricsConfig{Enabled: BoolPtr(true), Endpoint: tt.endpoint, Export: MetricsExportConfig(export)},
				Logs:    LogsConfig{Enabled: BoolPtr(true), Endpoint: tt.endpoint, Export: export},
			}

			assert.Equal(t, tt.want, cfg.AttemptTimeoutOverruns())
		})
	}
}

// TestConfigAttemptTimeoutOverrunsSkipsDisabledSignal pins that only an enabled signal is listed.
func TestConfigAttemptTimeoutOverrunsSkipsDisabledSignal(t *testing.T) {
	export := ExportConfig{Timeout: time.Second, Attempt: AttemptConfig{Timeout: 2 * time.Second}}
	cfg := Config{
		Enabled: true,
		Trace:   TraceConfig{Enabled: BoolPtr(false), Endpoint: testOTLPHTTPEndpoint, Export: export},
		Logs:    LogsConfig{Enabled: BoolPtr(true), Endpoint: testOTLPHTTPEndpoint, Export: export},
	}

	assert.Equal(t, []AttemptTimeoutOverrun{{Signal: "logs", Attempt: 2 * time.Second, Export: time.Second}},
		cfg.AttemptTimeoutOverruns())
}

func TestConfigValidateTransportAndCompressionErrorsNameTheSignal(t *testing.T) {
	tests := []struct {
		name    string
		set     func(*Config)
		wantErr error
		want    string
	}{
		{
			name:    "trace_grpc_with_url_scheme",
			set:     func(c *Config) { c.Trace.Endpoint, c.Trace.Protocol = "https://collector:4317", ProtocolGRPC },
			wantErr: ErrInvalidEndpointFormat,
			want:    "trace: observability: invalid endpoint format for protocol",
		},
		{
			name:    "metrics_http_without_scheme",
			set:     func(c *Config) { c.Metrics.Endpoint = "collector:4318" },
			wantErr: ErrInvalidEndpointFormat,
			want:    "metrics: observability: invalid endpoint format for protocol",
		},
		{
			name:    "trace_unknown_compression",
			set:     func(c *Config) { c.Trace.Compression = "brotli" },
			wantErr: ErrInvalidCompression,
			want:    "trace: observability: compression must be either 'gzip' or 'none'",
		},
		{
			name:    "metrics_unknown_compression",
			set:     func(c *Config) { c.Metrics.Compression = "brotli" },
			wantErr: ErrInvalidCompression,
			want:    "metrics: observability: compression must be either 'gzip' or 'none'",
		},
		{
			name:    "logs_unknown_compression",
			set:     func(c *Config) { c.Logs.Compression = "brotli" },
			wantErr: ErrInvalidCompression,
			want:    "logs: observability: compression must be either 'gzip' or 'none'",
		},
		{
			name:    "logs_unknown_protocol",
			set:     func(c *Config) { c.Logs.Endpoint, c.Logs.Protocol = testOTLPHTTPEndpoint, "udp" },
			wantErr: ErrInvalidProtocol,
			want:    "logs: observability: protocol must be either 'http' or 'grpc'",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				Enabled: true,
				Service: ServiceConfig{Name: testServiceName},
				Trace:   TraceConfig{Endpoint: EndpointStdout},
				Metrics: MetricsConfig{Enabled: BoolPtr(true), Endpoint: EndpointStdout},
				Logs:    LogsConfig{Enabled: BoolPtr(true), Endpoint: EndpointStdout},
			}
			tt.set(&cfg)
			err := cfg.Validate()
			require.ErrorIs(t, err, tt.wantErr)
			assert.EqualError(t, err, tt.want)
		})
	}
}
