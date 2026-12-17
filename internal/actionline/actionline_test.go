package actionline

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
)

func TestFromReadsTheUnitsCountersAndTenant(t *testing.T) {
	ctx := multitenant.SetTenant(logger.WithRequestCounters(context.Background()), "tenant-abc-123")
	for range 5 {
		logger.IncrementAMQPCounter(ctx)
	}
	logger.AddAMQPElapsed(ctx, 1500)
	for range 3 {
		logger.IncrementDBCounter(ctx)
	}
	logger.AddDBElapsed(ctx, 2500)

	assert.Equal(t, Summary{
		Tenant: "tenant-abc-123", AMQPPublished: 5, AMQPElapsed: 1500, DBQueries: 3, DBElapsed: 2500,
	}, From(ctx))
}

func TestFromReadsAnEmptyContextAsZero(t *testing.T) {
	assert.Equal(t, Summary{}, From(context.Background()))
}

func TestFromReadsPartialActivity(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	for range 10 {
		logger.IncrementAMQPCounter(ctx)
	}

	assert.Equal(t, Summary{AMQPPublished: 10}, From(ctx))
}

func TestStampWritesTheSharedFieldsInOrder(t *testing.T) {
	tests := []struct {
		name    string
		summary Summary
		want    [][2]string
	}{
		{
			name:    "with_tenant",
			summary: Summary{Tenant: "acme", AMQPPublished: 1, AMQPElapsed: 2, DBQueries: 3, DBElapsed: 4},
			want: [][2]string{
				{"tenant", "acme"},
				{"log.type", "action"},
				{"result_code", ResultError},
				{"amqp_published", "1"},
				{"amqp_elapsed", "2"},
				{"db_queries", "3"},
				{"db_elapsed", "4"},
			},
		},
		{
			name:    "without_tenant",
			summary: Summary{},
			want: [][2]string{
				{"log.type", "action"},
				{"result_code", ResultError},
				{"amqp_published", "0"},
				{"amqp_elapsed", "0"},
				{"db_queries", "0"},
				{"db_elapsed", "0"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event := &pairEvent{}

			got := tt.summary.Stamp(event, ResultError)

			assert.Same(t, event, got, "the caller keeps appending to the same event")
			assert.Equal(t, tt.want, event.pairs)
		})
	}
}

// pairEvent records each field as a key and its rendered value, in order.
type pairEvent struct{ pairs [][2]string }

func (e *pairEvent) add(k string, v any) logger.LogEvent {
	e.pairs = append(e.pairs, [2]string{k, fmt.Sprint(v)})
	return e
}

func (e *pairEvent) Msg(string)                                    {}
func (e *pairEvent) Msgf(string, ...any)                           {}
func (e *pairEvent) Err(err error) logger.LogEvent                 { return e.add("error", err) }
func (e *pairEvent) Str(k, v string) logger.LogEvent               { return e.add(k, v) }
func (e *pairEvent) Int(k string, v int) logger.LogEvent           { return e.add(k, v) }
func (e *pairEvent) Int64(k string, v int64) logger.LogEvent       { return e.add(k, v) }
func (e *pairEvent) Uint64(k string, v uint64) logger.LogEvent     { return e.add(k, v) }
func (e *pairEvent) Dur(k string, v time.Duration) logger.LogEvent { return e.add(k, v) }
func (e *pairEvent) Interface(k string, v any) logger.LogEvent     { return e.add(k, v) }
func (e *pairEvent) Bytes(k string, v []byte) logger.LogEvent      { return e.add(k, string(v)) }
func (e *pairEvent) Bool(k string, v bool) logger.LogEvent         { return e.add(k, v) }
func (e *pairEvent) Enabled() bool                                 { return true }

var _ logger.LogEvent = (*pairEvent)(nil)
