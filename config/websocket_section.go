package config

import (
	"fmt"
	"time"
)

// MaxWebSocketWriteTimeout is the most websocket.timeout.write may be. A ping or a pong waits
// behind the message being sent, and the WebSocket library drops the connection after 5s of that.
const MaxWebSocketWriteTimeout = 5 * time.Second

// WebSocket defaults; normalizeWebSocket is their one owner.
const (
	defaultWebSocketMaxConnections  = 5000                     // About 160 MiB at 32 KiB a connection
	defaultWebSocketMaxMessageBytes = 64 << 10                 // 64 KiB
	defaultWebSocketPingInterval    = 30 * time.Second         // Under the 60s idle timeout an AWS load balancer defaults to
	defaultWebSocketWriteTimeout    = MaxWebSocketWriteTimeout // Longest a slow client may take to accept one message
)

// normalizeWebSocket fills the websocket section: zero applies the default, and for
// maxconnectionspertenant means no per-tenant limit. A negative is invalid everywhere.
func normalizeWebSocket(cfg *WebSocketConfig) error {
	if err := applyNonNegativeDefault(&cfg.MaxConnections, defaultWebSocketMaxConnections, "websocket.maxconnections"); err != nil {
		return err
	}
	if err := applyNonNegativeDefault(&cfg.MaxConnectionsPerTenant, 0, "websocket.maxconnectionspertenant"); err != nil {
		return err
	}
	if err := applyNonNegativeDefault(&cfg.MaxMessageBytes, defaultWebSocketMaxMessageBytes, "websocket.maxmessagebytes"); err != nil {
		return err
	}
	if err := applyNonNegativeDefault(&cfg.PingInterval, defaultWebSocketPingInterval, "websocket.pinginterval"); err != nil {
		return err
	}
	if err := applyNonNegativeDefault(&cfg.Timeout.Write, defaultWebSocketWriteTimeout, "websocket.timeout.write"); err != nil {
		return err
	}
	if cfg.Timeout.Write > MaxWebSocketWriteTimeout {
		return NewValidationError("websocket.timeout.write", fmt.Sprintf("must not exceed %v", MaxWebSocketWriteTimeout))
	}
	return nil
}
