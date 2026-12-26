package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateWebSocketDefaults(t *testing.T) {
	cfg := createValidFullConfig()
	require.NoError(t, Validate(cfg))
	assert.Equal(t, WebSocketConfig{
		MaxConnections:  5000,
		MaxMessageBytes: 64 << 10,
		PingInterval:    30 * time.Second,
		Timeout:         WebSocketTimeoutConfig{Write: 5 * time.Second},
	}, cfg.WebSocket)
}

func TestLoadWebSocketFromEnvironment(t *testing.T) {
	clearEnvironmentVariables()
	defer clearEnvironmentVariables()
	t.Setenv("WEBSOCKET_MAXCONNECTIONS", "7")
	t.Setenv("WEBSOCKET_MAXCONNECTIONSPERTENANT", "3")
	t.Setenv("WEBSOCKET_MAXMESSAGEBYTES", "1024")
	t.Setenv("WEBSOCKET_PINGINTERVAL", "10s")
	t.Setenv("WEBSOCKET_TIMEOUT_WRITE", "2s")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, WebSocketConfig{
		MaxConnections:          7,
		MaxConnectionsPerTenant: 3,
		MaxMessageBytes:         1024,
		PingInterval:            10 * time.Second,
		Timeout:                 WebSocketTimeoutConfig{Write: 2 * time.Second},
	}, cfg.WebSocket)
}

func TestValidateWebSocketRejectsOutOfRange(t *testing.T) {
	tests := []struct {
		name  string
		field string
		cfg   WebSocketConfig
	}{
		{name: "max_connections", field: "websocket.maxconnections", cfg: WebSocketConfig{MaxConnections: -1}},
		{name: "max_connections_per_tenant", field: "websocket.maxconnectionspertenant", cfg: WebSocketConfig{MaxConnectionsPerTenant: -1}},
		{name: "max_message_bytes", field: "websocket.maxmessagebytes", cfg: WebSocketConfig{MaxMessageBytes: -1}},
		{name: "ping_interval", field: "websocket.pinginterval", cfg: WebSocketConfig{PingInterval: -1}},
		{name: "write_timeout", field: "websocket.timeout.write", cfg: WebSocketConfig{Timeout: WebSocketTimeoutConfig{Write: -1}}},
		{name: "write_timeout_over_the_cap", field: "websocket.timeout.write", cfg: WebSocketConfig{Timeout: WebSocketTimeoutConfig{Write: MaxWebSocketWriteTimeout + 1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := createValidFullConfig()
			cfg.WebSocket = tt.cfg
			assertValidationError(t, Validate(cfg), tt.field)
		})
	}
}
