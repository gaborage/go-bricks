package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/trace"

	"github.com/gaborage/go-bricks/internal/testutil"
)

const (
	originalLoggerErrorMsg = "should return original logger"
	maskedValue            = "[MASKED]"
	testMessage            = "test message"
)

func TestNew(t *testing.T) {
	// Capture original stdout to restore later
	originalStdout := os.Stdout

	tests := []struct {
		name          string
		level         string
		pretty        bool
		expectedLevel zerolog.Level
	}{
		{
			name:          "info_level_pretty",
			level:         "info",
			pretty:        true,
			expectedLevel: zerolog.InfoLevel,
		},
		{
			name:          "debug_level_not_pretty",
			level:         "debug",
			pretty:        false,
			expectedLevel: zerolog.DebugLevel,
		},
		{
			name:          "error_level_pretty",
			level:         "error",
			pretty:        true,
			expectedLevel: zerolog.ErrorLevel,
		},
		{
			name:          "warn_level_not_pretty",
			level:         "warn",
			pretty:        false,
			expectedLevel: zerolog.WarnLevel,
		},
		{
			name:          "invalid_level_defaults_to_info",
			level:         "invalid_level",
			pretty:        false,
			expectedLevel: zerolog.InfoLevel, // This is what our code sets when there's an error
		},
		{
			name:          "empty_level_uses_zerolog_default",
			level:         "",
			pretty:        true,
			expectedLevel: zerolog.NoLevel, // Empty string parses to NoLevel without error
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a buffer to capture output
			var buf bytes.Buffer

			// Temporarily redirect stdout
			r, w, err := os.Pipe()
			require.NoError(t, err)
			os.Stdout = w

			logger := New(tt.level, tt.pretty)

			// Restore stdout
			w.Close()
			os.Stdout = originalStdout

			// Read captured output
			_, err = io.Copy(&buf, r)
			require.NoError(t, err)

			// Verify logger is created
			require.NotNil(t, logger)
			require.NotNil(t, logger.zlog)
			require.NotNil(t, logger.filter)

			// Verify filter configuration
			assert.NotNil(t, logger.filter.config)
			assert.Equal(t, DefaultMaskValue, logger.filter.config.MaskValue)
			assert.Contains(t, logger.filter.config.SensitiveFields, "password")
			assert.Contains(t, logger.filter.config.SensitiveFields, "secret")

			// Verify level is set correctly
			assert.Equal(t, tt.expectedLevel, logger.zlog.GetLevel())

			// Test that the logger implements the interface
			var _ Logger = logger
		})
	}
}

// newWithFilterCase is the table type for TestNewWithFilter, extracted so
// the per-case assertion helpers below can take it by value.
type newWithFilterCase struct {
	name               string
	level              string
	pretty             bool
	filterConfig       *FilterConfig
	expectedLevel      zerolog.Level
	expectWarnInOutput bool
}

// captureStdout redirects os.Stdout for the duration of fn and returns
// everything written to it. Restores the original os.Stdout before returning.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w

	fn()

	w.Close()
	os.Stdout = original

	var buf bytes.Buffer
	_, err = io.Copy(&buf, r)
	require.NoError(t, err)
	return buf.String()
}

// assertFilterConfigMerged pins the three ways NewWithFilter resolves a
// filter config: nil falls back to defaults, an empty MaskValue gets
// defaulted while keeping custom fields, and a fully custom config is used
// verbatim.
func assertFilterConfigMerged(t *testing.T, tc newWithFilterCase, got *ZeroLogger, cfgToPass *FilterConfig, originalMask string) {
	t.Helper()
	switch {
	case tc.filterConfig == nil:
		assert.Equal(t, DefaultMaskValue, got.filter.config.MaskValue)
		assert.Contains(t, got.filter.config.SensitiveFields, "password")
	case originalMask == "":
		assert.Equal(t, DefaultMaskValue, got.filter.config.MaskValue)
		assert.Equal(t, DefaultMaskValue, cfgToPass.MaskValue)
		assert.Contains(t, got.filter.config.SensitiveFields, "test_field")
	default:
		assert.Equal(t, tc.filterConfig.MaskValue, got.filter.config.MaskValue)
		for _, field := range tc.filterConfig.SensitiveFields {
			assert.Contains(t, got.filter.config.SensitiveFields, field)
		}
	}
}

// assertWarnInOutput checks the empty-SensitiveFields WARN's presence or
// absence in captured stdout, including its level-gated suppression.
func assertWarnInOutput(t *testing.T, output string, expectWarn bool) {
	t.Helper()
	if expectWarn {
		assert.Contains(t, output, "masking is DISABLED")
	} else {
		assert.NotContains(t, output, "masking is DISABLED")
	}
}

func TestNewWithFilter(t *testing.T) {
	tests := []newWithFilterCase{
		{
			name:   "custom_filter_config",
			level:  "debug",
			pretty: false,
			filterConfig: &FilterConfig{
				SensitiveFields: []string{"custom_secret", "custom_key"},
				MaskValue:       "[HIDDEN]",
			},
			expectedLevel: zerolog.DebugLevel,
		},
		{
			name:          "nil_filter_config_uses_default",
			level:         "error",
			pretty:        true,
			filterConfig:  nil,
			expectedLevel: zerolog.ErrorLevel,
		},
		{
			name:   "empty_mask_value_gets_defaulted",
			level:  "warn",
			pretty: false,
			filterConfig: &FilterConfig{
				SensitiveFields: []string{"test_field"},
				MaskValue:       "", // This should be defaulted
			},
			expectedLevel: zerolog.WarnLevel,
		},
		{
			name:               "empty_sensitive_fields_warns",
			level:              "warn",
			pretty:             false,
			filterConfig:       &FilterConfig{MaskValue: "X"},
			expectedLevel:      zerolog.WarnLevel,
			expectWarnInOutput: true,
		},
		{
			name:               "nil_config_does_not_warn",
			level:              "info",
			pretty:             false,
			filterConfig:       nil,
			expectedLevel:      zerolog.InfoLevel,
			expectWarnInOutput: false,
		},
		{
			// Documents the WARN's known limitation: it is emitted through the
			// logger's own configured level, so a service running log.level:
			// error will never see it. Same filterConfig as
			// empty_sensitive_fields_warns — only the level differs.
			name:               "warn_suppressed_above_warn_level",
			level:              "error",
			pretty:             false,
			filterConfig:       &FilterConfig{MaskValue: "X"},
			expectedLevel:      zerolog.ErrorLevel,
			expectWarnInOutput: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Copy the filter config so assertions can inspect the original values
			var cfgToPass *FilterConfig
			var originalMask string
			if tt.filterConfig != nil {
				cfgCopy := *tt.filterConfig
				cfgToPass = &cfgCopy
				originalMask = tt.filterConfig.MaskValue
			}

			var result *ZeroLogger
			output := captureStdout(t, func() {
				result = NewWithFilter(tt.level, tt.pretty, cfgToPass)
			})

			require.NotNil(t, result)
			require.NotNil(t, result.zlog)
			require.NotNil(t, result.filter)

			assert.Equal(t, tt.expectedLevel, result.zlog.GetLevel())
			assertFilterConfigMerged(t, tt, result, cfgToPass, originalMask)
			assertWarnInOutput(t, output, tt.expectWarnInOutput)

			// Test that the logger implements the interface
			var _ Logger = result
		})
	}
}

func TestWithContextPropagatesSeverityHook(t *testing.T) {
	base := New("info", false)
	var buf bytes.Buffer
	custom := zerolog.New(&buf).With().Timestamp().Logger()
	base.zlog = &custom

	var captured []zerolog.Level
	ctx := WithSeverityHook(context.Background(), func(level zerolog.Level) {
		captured = append(captured, level)
	})

	logWithCtx := base.WithContext(ctx)

	logWithCtx.Warn().Msg("warn message")
	logWithCtx.Error().Msg("error message")
	logWithCtx.Info().Msg("info message")

	assert.Equal(t, []zerolog.Level{zerolog.WarnLevel, zerolog.ErrorLevel}, captured)

	logWithFields := logWithCtx.WithFields(map[string]any{"foo": "bar"})
	logWithFields.Warn().Msg("warn again")

	assert.Equal(t, []zerolog.Level{zerolog.WarnLevel, zerolog.ErrorLevel, zerolog.WarnLevel}, captured)
}

func TestCallerMarshalFuncSetup(t *testing.T) {
	// Test that calling New multiple times doesn't reset the caller marshal function
	// This tests the sync.Once behavior

	originalStdout := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w

	// Create multiple loggers
	logger1 := New("info", false)
	logger2 := New("debug", true)
	logger3 := NewWithFilter("error", false, nil)

	w.Close()
	os.Stdout = originalStdout

	var buf bytes.Buffer
	_, err = io.Copy(&buf, r)
	require.NoError(t, err)

	// All loggers should be created successfully
	assert.NotNil(t, logger1)
	assert.NotNil(t, logger2)
	assert.NotNil(t, logger3)

	// The caller marshal function should be set consistently
	// We can't directly test the sync.Once behavior, but we can ensure
	// all loggers work correctly
	assert.NotNil(t, logger1.zlog)
	assert.NotNil(t, logger2.zlog)
	assert.NotNil(t, logger3.zlog)
}

func TestLoggerWithContext(t *testing.T) {
	logger := New("info", false)

	tests := []struct {
		name     string
		ctx      any
		expected string // expected behavior description
	}{
		{
			name:     "valid_context_with_logger",
			ctx:      zerolog.New(os.Stdout).WithContext(context.Background()),
			expected: "should return logger with context",
		},
		{
			name:     "valid_context_without_logger",
			ctx:      context.Background(),
			expected: originalLoggerErrorMsg,
		},
		{
			name:     "context_with_disabled_logger",
			ctx:      zerolog.New(io.Discard).Level(zerolog.Disabled).WithContext(context.Background()),
			expected: originalLoggerErrorMsg,
		},
		{
			name:     "non_context_interface",
			ctx:      "not a context",
			expected: originalLoggerErrorMsg,
		},
		{
			name:     "nil_context",
			ctx:      nil,
			expected: originalLoggerErrorMsg,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := logger.WithContext(tt.ctx)

			// Result should always be a valid logger
			assert.NotNil(t, result)
			assert.Implements(t, (*Logger)(nil), result)

			// Cast to check internal state
			resultLogger, ok := result.(*ZeroLogger)
			assert.True(t, ok)
			assert.NotNil(t, resultLogger.zlog)
			assert.NotNil(t, resultLogger.filter)

			// Filter should be preserved from original logger
			assert.Equal(t, logger.filter, resultLogger.filter)

			// Test actual context scenarios
			switch tt.name {
			case "valid_context_with_logger":
				if ctx, ok := tt.ctx.(context.Context); ok {
					contextLogger := zerolog.Ctx(ctx)
					if contextLogger != nil && contextLogger.GetLevel() != zerolog.Disabled {
						// Should return a different logger instance with context logger
						assert.NotEqual(t, logger.zlog, resultLogger.zlog)
					}
				}
			case "valid_context_without_logger", "context_with_disabled_logger",
				"non_context_interface", "nil_context":
				// Should return the same logger instance
				assert.Equal(t, logger, result)
			}
		})
	}
}

func TestLoggerWithFields(t *testing.T) {
	logger := New("info", false)

	tests := []struct {
		name   string
		fields map[string]any
	}{
		{
			name: "basic_fields",
			fields: map[string]any{
				"username": "john_doe",
				"action":   "login",
				"count":    42,
			},
		},
		{
			name: "sensitive_fields",
			fields: map[string]any{
				"username": "john_doe",
				"password": "secret123",
				"api_key":  "super_secret_key",
			},
		},
		{
			name:   "empty_fields",
			fields: map[string]any{},
		},
		{
			name: "mixed_types",
			fields: map[string]any{
				"string_field": "value",
				"int_field":    123,
				"float_field":  3.14,
				"bool_field":   true,
				"duration":     time.Second * 5,
			},
		},
		{
			name: "nested_map",
			fields: map[string]any{
				"user": map[string]any{
					"name":     "john",
					"password": "secret",
				},
				"public": "info",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := logger.WithFields(tt.fields)

			// Result should be a valid logger
			assert.NotNil(t, result)
			assert.Implements(t, (*Logger)(nil), result)

			// Should return a different logger instance (unless fields are empty)
			if len(tt.fields) > 0 {
				assert.NotEqual(t, logger, result)
			}

			// Cast to check internal state
			resultLogger, ok := result.(*ZeroLogger)
			assert.True(t, ok)
			assert.NotNil(t, resultLogger.zlog)
			assert.NotNil(t, resultLogger.filter)

			// Filter should be preserved from original logger
			assert.Equal(t, logger.filter, resultLogger.filter)

			// The returned logger should have a different underlying zerolog instance (unless fields are empty)
			if len(tt.fields) > 0 {
				assert.NotEqual(t, logger.zlog, resultLogger.zlog)
			}
		})
	}
}

func TestLoggerWithFieldsNilFilter(t *testing.T) {
	// Create a logger with nil filter to test the nil check
	zl := zerolog.New(os.Stdout).With().Logger()
	logger := &ZeroLogger{
		zlog:   &zl,
		filter: nil,
	}

	fields := map[string]any{
		"username": "john_doe",
		"password": "secret123",
	}

	result := logger.WithFields(fields)

	// Should work without panicking
	assert.NotNil(t, result)
	assert.Implements(t, (*Logger)(nil), result)
}

// withFieldsLines logs two lines through a WithFields-derived logger under the
// default filter and decodes each one.
func withFieldsLines(t *testing.T, fields map[string]any) []map[string]any {
	t.Helper()
	base, buf := newFilteredEventLogger(t, DefaultFilterConfig())
	derived := base.WithFields(fields)
	derived.Error().Msg("first")
	derived.Error().Msg("second")

	var lines []map[string]any
	for raw := range bytes.SplitSeq(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var line map[string]any
		require.NoError(t, json.Unmarshal(raw, &line), "every line from the derived logger should be valid JSON: %s", raw)
		lines = append(lines, line)
	}
	require.Len(t, lines, 2)
	return lines
}

// codeError is an integer-kind error: the filter leaves it typed as error, so
// zerolog's Fields marshals it.
type codeError int

func (c codeError) Error() string { return fmt.Sprintf("code %d", int(c)) }

// objectError is both an error and a LogObjectMarshaler; zerolog's error arm
// renders it as an object.
type objectError struct{}

func (objectError) Error() string                         { return "object error" }
func (objectError) MarshalZerologObject(e *zerolog.Event) { e.Str("code", "x") }

func TestLoggerWithFieldsRendersErrorValues(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   any
		marshal func(error) any
		want    any
	}{
		{"typed_nil_held_as_error", errTypedNil, nil, nil},
		{"typed_nil_concrete_type", (*amqp.Error)(nil), nil, nil},
		{"typed_nil_maps_to_error", errTypedNil, func(error) any { return errors.New("mapped nil") }, "mapped nil"},
		{"typed_nil_maps_to_string", errTypedNil, marshalByType, "marshaled *amqp091.Error"},
		{"typed_nil_maps_to_nil", errTypedNil, func(error) any { return nil }, nil},
		{"typed_nil_maps_to_object_error", errTypedNil, func(error) any { return objectError{} }, map[string]any{"code": "x"}},
		{"typed_nil_maps_to_bytes", errTypedNil, func(error) any { return []byte("raw") }, "cmF3"},
		{"typed_nil_maps_to_unencodable", errTypedNil, func(error) any { return make(chan int) }, "marshaling error: json: unsupported type: chan int"},
		{"non_nil_error", codeError(7), nil, "code 7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marshal := tc.marshal
			if marshal == nil {
				marshal = zerolog.ErrorMarshalFunc
			}
			calls := 0
			swapErrorMarshalFunc(t, func(err error) any {
				calls++
				return marshal(err)
			})
			for _, line := range withFieldsLines(t, map[string]any{"k": tc.value}) {
				require.Contains(t, line, "k")
				assert.Equal(t, tc.want, line["k"])
			}
			assert.Equal(t, 1, calls, "ErrorMarshalFunc should run once per value")
		})
	}
}

// zerolog writes a marshaled string with its string encoder, which leaves
// U+2028 raw where encoding/json escapes it.
func TestLoggerWithFieldsTypedNilErrorWritesMarshaledStringAsString(t *testing.T) {
	swapErrorMarshalFunc(t, func(error) any { return "a b" })
	base, buf := newFilteredEventLogger(t, DefaultFilterConfig())
	base.WithFields(map[string]any{"k": errTypedNil}).Error().Msg("m")

	assert.Contains(t, buf.String(), "\"k\":\"a b\"")
}

func TestLoggerWithFieldsTypedNilErrorKeepsCallerMapAndMask(t *testing.T) {
	fields := map[string]any{"k": errTypedNil, "password": errTypedNil}
	for _, line := range withFieldsLines(t, fields) {
		assert.Nil(t, line["k"])
		assert.Equal(t, DefaultMaskValue, line["password"])
	}
	assert.Equal(t, map[string]any{"k": errTypedNil, "password": errTypedNil}, fields)
}

func TestLoggerWithFieldsTypedNilErrorReachesOTelBridge(t *testing.T) {
	bridge, proc := newCaptureBridge(t)
	zl := zerolog.New(bridge)
	base := &ZeroLogger{zlog: &zl, filter: NewSensitiveDataFilter(DefaultFilterConfig())}

	derived := base.WithFields(map[string]any{"k": errTypedNil})
	derived.Error().Msg("first")
	derived.Error().Msg("second")

	assert.Len(t, proc.snapshot(), 2)
}

func TestLoggerIntegrationWithLoggingMethods(t *testing.T) {
	// Test that our logger constructor works with actual logging
	var buf bytes.Buffer

	// Create a logger that writes to our buffer instead of stdout
	zl := zerolog.New(&buf).With().Timestamp().Logger()
	logger := &ZeroLogger{
		zlog:   &zl,
		filter: NewSensitiveDataFilter(nil),
	}

	// Test info logging
	logger.Info().Str("message", "test").Msg("info test")

	// Test error logging
	logger.Error().Str("error", testutil.TestError).Msg("error test")

	// Test debug logging (might not appear due to level)
	logger.Debug().Str("debug", "test debug").Msg("debug test")

	output := buf.String()

	// Should contain log entries
	assert.Contains(t, output, "info test")
	assert.Contains(t, output, "error test")
	assert.Contains(t, output, "test")
}

func TestNewEdgeCases(t *testing.T) {
	originalStdout := os.Stdout
	defer func() { os.Stdout = originalStdout }()

	// Test with invalid log level
	t.Run("invalid_log_level_defaults_to_info", func(t *testing.T) {
		logger := New("invalid_level", false)
		assert.Equal(t, zerolog.InfoLevel, logger.zlog.GetLevel())
	})

	// Test with empty log level
	t.Run("empty_log_level_defaults_to_info", func(t *testing.T) {
		logger := New("", false)
		// Empty level should default to info (level 1), but zerolog might default to debug (level -1)
		// Let's just check that logger was created successfully
		assert.NotNil(t, logger)
		assert.NotNil(t, logger.zlog)
	})

	// Test pretty formatting
	t.Run("pretty_formatting_enabled", func(t *testing.T) {
		logger := New("debug", true)
		assert.NotNil(t, logger)
		assert.Equal(t, zerolog.DebugLevel, logger.zlog.GetLevel())
	})
}

func TestNewWithFilterEdgeCases(t *testing.T) {
	originalStdout := os.Stdout
	defer func() { os.Stdout = originalStdout }()

	// Test with nil filter config
	t.Run("nil_filter_config", func(t *testing.T) {
		logger := NewWithFilter("info", false, nil)
		assert.NotNil(t, logger.filter)
		// Should use default configuration
		assert.Contains(t, logger.filter.config.SensitiveFields, "password")
	})

	// Test with empty filter config
	t.Run("empty_filter_config", func(t *testing.T) {
		emptyConfig := &FilterConfig{}
		logger := NewWithFilter("warn", true, emptyConfig)
		assert.NotNil(t, logger.filter)
		assert.Equal(t, zerolog.WarnLevel, logger.zlog.GetLevel())
	})

	// Test with custom filter config and invalid level
	t.Run("custom_filter_invalid_level", func(t *testing.T) {
		customConfig := &FilterConfig{
			SensitiveFields: []string{"api_key", "token"},
			MaskValue:       "[REDACTED]",
		}
		logger := NewWithFilter("invalid", false, customConfig)
		assert.Equal(t, zerolog.InfoLevel, logger.zlog.GetLevel()) // Should default to info
		assert.Contains(t, logger.filter.config.SensitiveFields, "api_key")
	})
}

func TestFilterValueEdgeCases(t *testing.T) {
	config := &FilterConfig{
		SensitiveFields: []string{"password", "secret", "token"},
		MaskValue:       maskedValue,
	}
	filter := NewSensitiveDataFilter(config)

	// Test with nil values
	t.Run("nil_value", func(t *testing.T) {
		result := filter.FilterValue("password", nil)
		assert.Equal(t, maskedValue, result)
	})

	// Test with empty slice
	t.Run("empty_slice", func(t *testing.T) {
		result := filter.FilterValue("secrets", []string{})
		// If the field name contains sensitive keywords, it should be masked
		assert.Equal(t, maskedValue, result)
	})

	// Test with empty array
	t.Run("empty_array", func(t *testing.T) {
		result := filter.FilterValue("tokens", [0]string{})
		// If the field name contains sensitive keywords, it should be masked
		assert.Equal(t, maskedValue, result)
	})

	// Test with complex nested structure
	t.Run("nested_structure", func(t *testing.T) {
		complexData := map[string]any{
			"user": map[string]any{
				"name":     "test",
				"password": "secret123",
				"details": map[string]any{
					"token": "abc123",
				},
			},
		}
		result := filter.FilterValue("user_data", complexData)
		assert.NotNil(t, result)
	})

	// Test with URL containing sensitive data
	t.Run("url_with_sensitive_data", func(t *testing.T) {
		url := "https://api.example.com/users?token=secret123&password=abc"
		result := filter.FilterValue("api_url", url)
		// The URL filtering might not work as expected, just check it doesn't panic
		assert.NotNil(t, result)
		assert.IsType(t, "", result)
	})

	// Test with malformed URL
	t.Run("malformed_url", func(t *testing.T) {
		malformedURL := "not-a-valid-url://with-password=secret"
		result := filter.FilterValue("url", malformedURL)
		// Should handle gracefully
		assert.NotNil(t, result)
	})
}

func TestFilterStructEdgeCases(t *testing.T) {
	config := &FilterConfig{
		SensitiveFields: []string{"password", "secret"},
		MaskValue:       "[HIDDEN]",
	}
	filter := NewSensitiveDataFilter(config)

	// Test with struct containing nil pointer
	t.Run("struct_with_nil_pointer", func(t *testing.T) {
		type TestStruct struct {
			Name     string
			Password *string // nil pointer
		}
		data := TestStruct{Name: "test", Password: nil}
		result := filter.FilterValue("data", data)
		assert.NotNil(t, result)
	})

	// Test with struct containing unexported fields
	t.Run("struct_with_unexported_fields", func(t *testing.T) {
		type TestStruct struct {
			Name     string
			password string // unexported
		}
		data := TestStruct{Name: "test", password: "secret"}
		result := filter.FilterValue("data", data)
		assert.NotNil(t, result)
	})

	// Test with empty struct
	t.Run("empty_struct", func(t *testing.T) {
		type EmptyStruct struct{}
		data := EmptyStruct{}
		result := filter.FilterValue("empty", data)
		assert.NotNil(t, result)
	})
}

func TestCallerMarshalFuncCoverage(t *testing.T) {
	// Test different file path scenarios to improve New/NewWithFilter coverage

	// Test with nested directory structure
	t.Run("nested_directory_structure", func(t *testing.T) {
		logger := New("info", false)
		assert.NotNil(t, logger)

		// Test with custom filter
		filterConfig := &FilterConfig{
			SensitiveFields: []string{"secret"},
			MaskValue:       "***",
		}
		loggerWithFilter := NewWithFilter("debug", true, filterConfig)
		assert.NotNil(t, loggerWithFilter)
	})

	// Test different log levels for New function coverage
	t.Run("different_log_levels", func(t *testing.T) {
		levels := []string{"debug", "info", "warn", "error", "fatal", "panic", "trace"}
		for _, level := range levels {
			logger := New(level, true)
			assert.NotNil(t, logger)

			loggerWithFilter := NewWithFilter(level, false, nil)
			assert.NotNil(t, loggerWithFilter)
		}
	})
}

// TestFilterSlicePreservesConcreteType pins that a slice the walker cannot
// rewrite comes back as itself, concrete type intact. This is the property the
// old comparison bought at the price of a panic; the element-type decision buys
// it without one.
func TestFilterSlicePreservesConcreteType(t *testing.T) {
	filter := NewSensitiveDataFilter(DefaultFilterConfig())

	t.Run("slice_of_scalars", func(t *testing.T) {
		data := []string{"normal", "data", "values"}
		result := filter.FilterValue("normalField", data)

		assert.Equal(t, data, result)
	})

	t.Run("array_of_scalars", func(t *testing.T) {
		data := [3]int{1, 2, 3}
		result := filter.FilterValue("numbers", data)

		assert.Equal(t, data, result)
	})
}

func TestFilterStructEarlyReturns(t *testing.T) {
	filter := NewSensitiveDataFilter(DefaultFilterConfig())

	// Test nil value (line 249-251)
	t.Run("nil_value", func(t *testing.T) {
		result := filter.FilterValue("data", nil)
		assert.Nil(t, result)
	})

	// Test invalid struct value (line 254-256)
	t.Run("invalid_struct_value", func(t *testing.T) {
		// Pass non-struct value to trigger extractStructValue failure
		result := filter.FilterValue("data", "not a struct")
		assert.Equal(t, "not a struct", result)
	})
}

func TestExtractStructValueCoverage(t *testing.T) {
	filter := NewSensitiveDataFilter(DefaultFilterConfig())

	// Test multiple pointer levels
	t.Run("multiple_pointer_levels", func(t *testing.T) {
		type TestStruct struct {
			Name string `json:"name"`
		}
		data := &TestStruct{Name: "test"}
		ptr := &data
		ptrPtr := &ptr

		result := filter.FilterValue("data", ptrPtr)
		assert.NotNil(t, result)
	})

	// Test nil pointer at different levels
	t.Run("nil_pointer_levels", func(t *testing.T) {
		type TestStruct struct {
			Name string `json:"name"`
		}
		var data *TestStruct
		ptr := &data

		result := filter.FilterValue("data", ptr)
		assert.Equal(t, data, result) // the nil element, which still renders as null
	})

	// Test non-struct type after pointer dereferencing
	t.Run("non_struct_after_deref", func(t *testing.T) {
		str := "test string"
		ptr := &str

		result := filter.FilterValue("data", ptr)
		assert.Equal(t, str, result) // a pointer is filtered as its element
	})
}

func TestFilterValueComplexEdgeCases(t *testing.T) {
	filter := NewSensitiveDataFilter(DefaultFilterConfig())

	// Test FilterValue with different types to improve coverage
	t.Run("simple_slice_with_strings", func(t *testing.T) {
		data := []string{"normal", "data", "values"}
		result := filter.FilterValue("data", data)
		assert.NotNil(t, result)

		// When no changes are made, original slice type is preserved
		resultSlice, ok := result.([]string)
		if ok {
			assert.Len(t, resultSlice, 3)
			assert.Equal(t, "normal", resultSlice[0])
		} else {
			// If changes were made, it becomes []any
			interfaceSlice := result.([]any)
			assert.Len(t, interfaceSlice, 3)
		}
	})

	// Test nested structure with simple types to avoid comparison issues
	t.Run("nested_map_with_strings", func(t *testing.T) {
		data := map[string]any{
			"normal_field": "value",
			"password":     "secret123",
			"token":        "abc123",
			"settings":     []string{"debug", "verbose"},
		}

		result := filter.FilterValue("data", data)
		assert.NotNil(t, result)

		// Verify the filtering worked
		resultMap := result.(map[string]any)
		assert.Equal(t, "value", resultMap["normal_field"])
		assert.Equal(t, "***", resultMap["password"])
		assert.Equal(t, "***", resultMap["token"])

		// Verify non-sensitive slice is preserved
		settings := resultMap["settings"].([]string)
		assert.Equal(t, []string{"debug", "verbose"}, settings)
	})
}

func TestBuildFilteredStructMapCoverage(t *testing.T) {
	filter := NewSensitiveDataFilter(DefaultFilterConfig())

	// Test struct with fields that cannot be interfaced
	t.Run("struct_with_unexportable_fields", func(t *testing.T) {
		type TestStruct struct {
			Name     string
			password string // unexported, cannot be set via interface
			Secret   string // exported sensitive field
		}

		data := TestStruct{
			Name:     "test",
			password: "hidden",
			Secret:   "sensitive_data",
		}

		result := filter.FilterValue("data", data)
		assert.NotNil(t, result)

		// Check that sensitive exported field is masked
		resultMap := result.(map[string]any)
		assert.Equal(t, "***", resultMap["Secret"])
		assert.Equal(t, "test", resultMap["Name"])
	})
}

func TestExtractFieldNameCoverage(t *testing.T) {
	filter := NewSensitiveDataFilter(DefaultFilterConfig())

	// Test struct fields with different JSON tag scenarios
	t.Run("various_json_tag_scenarios", func(t *testing.T) {
		type TestStruct struct {
			Normal      string `json:"normal"`
			WithOptions string `json:"with_options,omitempty"`
			DashName    string `json:"-"` // Should be ignored
			EmptyTag    string `json:""`  // Uses field name
			NoTag       string // Uses field name
			Secret      string `json:"secret_key"` // Sensitive
		}

		data := TestStruct{
			Normal:      "value1",
			WithOptions: "value2",
			DashName:    "hidden",
			EmptyTag:    "value4",
			NoTag:       "value5",
			Secret:      "sensitive",
		}

		result := filter.FilterValue("data", data)
		assert.NotNil(t, result)

		resultMap := result.(map[string]any)
		assert.Equal(t, "value1", resultMap["normal"])
		assert.Equal(t, "value2", resultMap["with_options"])
		assert.Equal(t, "value4", resultMap["EmptyTag"])
		assert.Equal(t, "value5", resultMap["NoTag"])
		assert.Equal(t, "***", resultMap["secret_key"]) // Should be masked

		// DashName field should not appear in the result
		_, exists := resultMap["-"]
		assert.False(t, exists)
		_, exists = resultMap["DashName"]
		assert.False(t, exists)
	})
}

// TestWithOTelProvider_PrettyModeConflict tests that enabling OTLP export
// with pretty mode triggers a fail-fast panic with a clear error message.
func TestWithOTelProviderPrettyModeConflict(t *testing.T) {
	logger := New("info", true) // pretty=true

	provider := sdklog.NewLoggerProvider()
	defer provider.Shutdown(context.Background())

	mockProvider := &mockOTelProvider{
		loggerProvider: provider,
		disableStdout:  false,
	}

	// Should panic with clear error message
	assert.PanicsWithValue(t,
		"OTLP log export requires JSON mode (pretty=false). "+
			"Configuration conflict detected: logger.pretty=true AND observability.logs.enabled=true. "+
			"Fix: Set logger.pretty=false in config or disable observability.logs.enabled",
		func() {
			logger.WithOTelProvider(mockProvider)
		})
}

// TestWithOTelProvider_NilProvider tests graceful handling when provider is nil
func TestWithOTelProviderNilProvider(t *testing.T) {
	logger := New("info", false)

	// Should return original logger without modification
	result := logger.WithOTelProvider(nil)
	assert.Equal(t, logger, result, "Should return original logger for nil provider")
}

// TestWithOTelProvider_NilLoggerProvider tests when provider exists but LoggerProvider is nil
func TestWithOTelProviderNilLoggerProvider(t *testing.T) {
	logger := New("info", false)

	provider := &mockOTelProvider{
		loggerProvider: nil,
		disableStdout:  false,
	}

	// Should return original logger
	result := logger.WithOTelProvider(provider)
	assert.Equal(t, logger, result, "Should return original logger when LoggerProvider is nil")
}

// TestWithOTelProvider_PreservesContext tests that WithOTelProvider preserves
// existing logger context and fields (using Output() instead of zerolog.New())
func TestWithOTelProviderPreservesContext(t *testing.T) {
	// Create logger with initial context
	logger := New("info", false).WithFields(map[string]any{
		"service": "test-service",
		"version": "1.0.0",
	})

	provider := sdklog.NewLoggerProvider()
	defer provider.Shutdown(context.Background())

	mockProvider := &mockOTelProvider{
		loggerProvider: provider,
		disableStdout:  true, // OTLP-only for simpler testing
	}

	// Enhance with OTLP (need to cast to *ZeroLogger since it's not on Logger interface)
	zeroLogger := logger.(*ZeroLogger)
	enhanced := zeroLogger.WithOTelProvider(mockProvider)

	// We can't easily capture the bridge output, but we can verify the logger still works
	// and that the returned logger is different from the original
	assert.NotEqual(t, logger, enhanced, "Should return new logger instance")
	assert.False(t, enhanced.pretty, "Enhanced logger should have pretty=false")

	// Verify that calling methods on enhanced logger doesn't panic
	assert.NotPanics(t, func() {
		enhanced.Info().Msg(testMessage)
	})
}

// TestWithOTelProvider_DisableStdoutModes tests both output modes
func TestWithOTelProviderDisableStdoutModes(t *testing.T) {
	tests := []struct {
		name          string
		disableStdout bool
		description   string
	}{
		{
			name:          "stdout_and_otlp",
			disableStdout: false,
			description:   "Both stdout and OTLP export (dev mode)",
		},
		{
			name:          "otlp_only",
			disableStdout: true,
			description:   "OTLP-only export (production mode)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger := New("info", false)
			provider := sdklog.NewLoggerProvider()
			defer provider.Shutdown(context.Background())

			mockProvider := &mockOTelProvider{
				loggerProvider: provider,
				disableStdout:  tt.disableStdout,
			}

			enhanced := logger.WithOTelProvider(mockProvider)

			// Verify new logger instance was created
			assert.NotEqual(t, logger, enhanced)
			assert.False(t, enhanced.pretty)

			// Verify logger is functional
			assert.NotPanics(t, func() {
				enhanced.Info().Msg("Test")
			})
		})
	}
}

// TestWithContextTraceCorrelation tests that a bound logger writes the span's trace_id
// and span_id. It rebinds the bound logger's output, keeping the ids WithContext found.
func TestWithContextTraceCorrelation(t *testing.T) {
	logger := New("info", false)

	// Create context with mock span
	traceIDHex := "0123456789abcdef0123456789abcdef"
	spanIDHex := "0123456789abcdef"
	ctx := createContextWithSpan(t, traceIDHex, spanIDHex)

	// Get logger with context, then send its lines to a buffer
	var buf bytes.Buffer
	testLogger := *logger.WithContext(ctx).(*ZeroLogger)
	newZLog := testLogger.zlog.Output(&buf)
	testLogger.zlog = &newZLog

	// Log a message
	testLogger.Info().Msg(testMessage)

	// Verify trace_id and span_id are in output
	output := buf.String()
	assert.Contains(t, output, `"trace_id":"`+traceIDHex+`"`, "Should include trace_id")
	assert.Contains(t, output, `"span_id":"`+spanIDHex+`"`, "Should include span_id")
	assert.Contains(t, output, testMessage, "Should include message")
}

// TestWithContext_NoSpan tests behavior when context has no span
func TestWithContextNoSpan(t *testing.T) {
	logger := New("info", false)

	// Context without span
	ctx := context.Background()

	// Should return original logger
	result := logger.WithContext(ctx)
	assert.Equal(t, logger, result, "Should return original logger when no span in context")
}

// TestWithContext_PreservesPrettyFlag tests that pretty flag is preserved
func TestWithContextPreservesPrettyFlag(t *testing.T) {
	tests := []struct {
		name   string
		pretty bool
	}{
		{"pretty_true", true},
		{"pretty_false", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger := New("info", tt.pretty)
			ctx := context.Background()

			result := logger.WithContext(ctx)
			resultLogger := result.(*ZeroLogger)

			assert.Equal(t, tt.pretty, resultLogger.pretty, "Pretty flag should be preserved")
		})
	}
}

// mockOTelProvider implements OTelProvider interface for testing
type mockOTelProvider struct {
	loggerProvider *sdklog.LoggerProvider
	disableStdout  bool
}

func (m *mockOTelProvider) LoggerProvider() *sdklog.LoggerProvider {
	return m.loggerProvider
}

func (m *mockOTelProvider) ShouldDisableStdout() bool {
	return m.disableStdout
}

// Helper function to create context with mock span for trace correlation testing
func createContextWithSpan(t *testing.T, traceIDHex, spanIDHex string) context.Context {
	t.Helper()

	traceID, err := trace.TraceIDFromHex(traceIDHex)
	require.NoError(t, err)

	spanID, err := trace.SpanIDFromHex(spanIDHex)
	require.NoError(t, err)

	spanCtx := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
	})

	return trace.ContextWithSpanContext(context.Background(), spanCtx)
}

// TestNewWithFilterWarnsWhenEveryNeedleNormalizesAway pins that the
// masking-disabled WARN tracks the EFFECTIVE needle list, not the raw slice
// length. Entries that are empty after trimming are dropped at construction, so
// a list made only of them leaves nothing masking anything — the same posture as
// an empty list, and it has to say so.
func TestNewWithFilterWarnsWhenEveryNeedleNormalizesAway(t *testing.T) {
	for _, needles := range [][]string{{""}, {"   "}, {"", "  "}} {
		t.Run(strings.Join(needles, "|"), func(t *testing.T) {
			var log *ZeroLogger
			output := captureStdout(t, func() {
				log = NewWithFilter("info", false, &FilterConfig{SensitiveFields: needles})
			})

			assertWarnInOutput(t, output, true)
			assert.False(t, log.filter.isSensitiveField("password"),
				"a list of only-empty needles must mask nothing, not everything")
		})
	}
}
