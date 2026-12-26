package websocket_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
	"github.com/gaborage/go-bricks/server"
	"github.com/gaborage/go-bricks/websocket"
)

func TestClientExchangesMessages(t *testing.T) {
	a := start(t, always(session{receive: echoText}))
	c := a.connect(tenantA)
	c.send("one")
	assert.Equal(t, "one", c.next())
}

func TestOpenSeesTheRequest(t *testing.T) {
	a := start(t, func(ctx server.HandlerContext) (websocket.Session, server.IAPIError) {
		device := ctx.Param("device")
		return session{poll: func(callCtx context.Context) ([]string, error) {
			tenant, _ := multitenant.GetTenant(callCtx)
			return texts{device + "@" + tenant}, nil
		}}, nil
	})
	assert.Equal(t, "d1@"+tenantA, a.connect(tenantA).next())
}

func TestConnectionOutlivesTheHTTPTimeouts(t *testing.T) {
	a := start(t, always(session{receive: echoText}))
	c := a.connect(tenantA)
	time.Sleep(3 * httpTimeout)
	c.send("still here")
	assert.Equal(t, "still here", c.next())
}

func TestOpenRefusalIsAnOrdinaryHTTPAnswer(t *testing.T) {
	a := start(t, func(server.HandlerContext) (websocket.Session, server.IAPIError) {
		return nil, server.NewForbiddenError("unknown device")
	})
	_, got := a.dial(tenantA)
	assert.Equal(t, http.StatusForbidden, got.status)
	assert.Contains(t, got.body, `"message":"unknown device"`)
}

func TestOpenReturningNothingIsAServerError(t *testing.T) {
	a := start(t, func(server.HandlerContext) (websocket.Session, server.IAPIError) { return nil, nil })
	_, got := a.dial(tenantA)
	assert.Equal(t, http.StatusInternalServerError, got.status)
}

func TestMisuseFailsAtRegistration(t *testing.T) {
	cfg := &config.Config{}
	srv := server.New(cfg, logger.New("disabled", false))
	hr := server.NewHandlerRegistry(cfg)
	opts := websocket.Options{PollInterval: time.Second}
	assert.PanicsWithValue(t, "websocket: Handle /x needs an Open function", func() {
		websocket.Handle(hr, srv.ModuleGroup(), "/x", opts, nil)
	})
	assert.PanicsWithValue(t, "websocket: Handle /x needs a positive Options.PollInterval", func() {
		websocket.Handle(hr, srv.ModuleGroup(), "/x", websocket.Options{}, always(session{}))
	})
}

func TestHandleRefusesAConfigThatWasNotValidated(t *testing.T) {
	tests := []struct {
		name  string
		unset func(*config.Config)
	}{
		{name: "max_connections", unset: func(cfg *config.Config) { cfg.WebSocket.MaxConnections = 0 }},
		{name: "max_message_bytes", unset: func(cfg *config.Config) { cfg.WebSocket.MaxMessageBytes = 0 }},
		{name: "ping_interval", unset: func(cfg *config.Config) { cfg.WebSocket.PingInterval = 0 }},
		{name: "write_timeout", unset: func(cfg *config.Config) { cfg.WebSocket.Timeout.Write = 0 }},
		{name: "call_timeout", unset: func(cfg *config.Config) { cfg.Server.Timeout.Middleware = 0 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{WebSocket: config.WebSocketConfig{
				MaxConnections: 1, MaxMessageBytes: 1, PingInterval: 1, Timeout: config.WebSocketTimeoutConfig{Write: 1},
			}}
			cfg.Server.Timeout.Middleware = 1
			tt.unset(cfg)
			srv := server.New(cfg, logger.New("disabled", false))
			assert.PanicsWithValue(t, "websocket: the config was not validated; call config.Validate first", func() {
				websocket.Handle(server.NewHandlerRegistry(cfg), srv.ModuleGroup(), "/x",
					websocket.Options{PollInterval: time.Second}, always(session{}))
			})
		})
	}
}
