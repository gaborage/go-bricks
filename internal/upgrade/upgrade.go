// Package upgrade is the seam between server and package websocket, whose connections outlive the HTTP
// request that opened them. net/http forgets a hijacked connection, so its Shutdown neither
// waits for one nor closes it; a Drainer gives the Server a Drain that does both.
package upgrade

import (
	"context"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/logger"
)

// Token is the first parameter of server.AddUpgrade. A package outside this module cannot
// import internal/, so it cannot mint one; the zero value is refused.
type Token struct{ minted bool }

// Mint returns the token a framework package passes to server.AddUpgrade.
func Mint() Token { return Token{minted: true} }

// Minted reports whether Mint made t.
func (t Token) Minted() bool { return t.minted }

// Drainer holds the live upgraded connections of one Server.
type Drainer interface {
	// Drain closes every connection and returns once the last one's work has stopped, or with
	// ctx's error once ctx ends. Server.Shutdown calls it while it drains its HTTP requests.
	Drain(ctx context.Context) error
}

// Env is what the Server gives a hub to build itself from. Logger may be nil.
type Env struct {
	Config *config.Config
	Logger logger.Logger
}
