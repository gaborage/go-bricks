// Package actionline holds the fields every action record shares, whatever unit
// of work it closes: an HTTP request's access line and a consumed message's
// outcome line (ADR-192). One copy, so the two records cannot drift apart in
// the keys a log query joins or filters them on.
package actionline

import (
	"context"

	"github.com/gaborage/go-bricks/internal/action"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
)

// The result codes an action record carries in result_code.
const (
	ResultInfo  = "INFO"
	ResultWarn  = "WARN"
	ResultError = "ERROR"
)

// Summary is a finished unit's shared fields, read once from its context. It
// holds plain values so it can travel on a struct that must not keep a context.
type Summary struct {
	Tenant                                           string
	AMQPPublished, AMQPElapsed, DBQueries, DBElapsed int64
}

// From reads the summary ctx carries; call it once the unit has finished. A
// context without a tenant or without counters reads as empty and zero. The unit
// is looked up once: a consumed message's context is several layers deep, and
// this runs for every message.
func From(ctx context.Context) Summary {
	var s Summary
	s.Tenant, _ = multitenant.GetTenant(ctx) // NOSONAR: an absent tenant is the single-tenant case, not an error
	if unit := action.From(ctx); unit != nil {
		s.AMQPPublished = unit.AMQPCount.Load()
		s.AMQPElapsed = unit.AMQPElapsed.Load()
		s.DBQueries = unit.DBCount.Load()
		s.DBElapsed = unit.DBElapsed.Load()
	}
	return s
}

// Stamp makes e an action record: log.type routes it to the action processor,
// which exports every severity at every sampling rate. tenant is written only
// when the unit had one.
func (s *Summary) Stamp(e logger.LogEvent, resultCode string) logger.LogEvent {
	if s.Tenant != "" {
		e = e.Str("tenant", s.Tenant)
	}
	return e.Str("log.type", "action").
		Str("result_code", resultCode).
		Int64("amqp_published", s.AMQPPublished).
		Int64("amqp_elapsed", s.AMQPElapsed).
		Int64("db_queries", s.DBQueries).
		Int64("db_elapsed", s.DBElapsed)
}
