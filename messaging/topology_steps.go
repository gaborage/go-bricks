package messaging

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/gaborage/go-bricks/logger"
)

// topologyStep is one recorded declaration. The first declare, a repair pass and a restore
// all walk the same steps, each in its own order.
type topologyStep struct {
	// key names the step in logs and in the skip set.
	key     string
	declare func(context.Context) error
	// external marks a step that needs something this service does not create.
	external bool
	// failure opens the error a startup that fails on this step returns.
	failure string
	// logDeclared reports the step's success at startup. A pass logs once for all its steps.
	logDeclared func(logger.Logger)
}

// topologySteps records the declarations in the order the first declare runs them:
// exchanges, then queues, each in ascending name order, then bindings in registration
// order. An exchange or queue with no declaration here counts as external: nothing in this
// service would create it.
// A binding's key carries its index in the append-only registration order, so two bindings
// whose names join to the same text or which differ only in Args never share a skip-set entry.
func topologySteps(client AMQPClient, exchanges map[string]*ExchangeDeclaration, queues map[string]*QueueDeclaration, bindings []*BindingDeclaration) []topologyStep {
	steps := make([]topologyStep, 0, len(exchanges)+len(queues)+len(bindings))
	for _, name := range slices.Sorted(maps.Keys(exchanges)) {
		steps = append(steps, exchangeStep(client, exchanges[name]))
	}
	for _, name := range slices.Sorted(maps.Keys(queues)) {
		steps = append(steps, queueStep(client, queues[name]))
	}
	for i, binding := range bindings {
		exchange, exchangeDeclared := exchanges[binding.Exchange]
		_, queueDeclared := queues[binding.Queue]
		external := !exchangeDeclared || exchange.Passive || !queueDeclared
		steps = append(steps, bindingStep(client, i, binding, external))
	}
	return steps
}

func exchangeStep(client AMQPClient, exchange *ExchangeDeclaration) topologyStep {
	return topologyStep{
		key:      "exchange:" + exchange.Name,
		declare:  func(ctx context.Context) error { return client.DeclareExchange(ctx, exchange) },
		external: exchange.Passive,
		failure:  "failed to declare exchange " + exchange.Name,
		logDeclared: func(log logger.Logger) {
			if exchange.Passive {
				// No type: the broker ignores one on a passive declare, so logging an
				// empty string as this exchange's type would read as a defect.
				log.Info().
					Str("exchange", exchange.Name).
					Msg("External exchange verified")
				return
			}
			log.Info().
				Str("exchange", exchange.Name).
				Str("type", exchange.Type).
				Msg("Exchange declared successfully")
		},
	}
}

func queueStep(client AMQPClient, queue *QueueDeclaration) topologyStep {
	return topologyStep{
		key:     "queue:" + queue.Name,
		declare: func(ctx context.Context) error { return client.DeclareQueue(ctx, queue) },
		failure: "failed to declare queue " + queue.Name,
		logDeclared: func(log logger.Logger) {
			log.Info().
				Str("queue", queue.Name).
				Msg("Queue declared successfully")
		},
	}
}

func bindingStep(client AMQPClient, index int, binding *BindingDeclaration, external bool) topologyStep {
	return topologyStep{
		key:      fmt.Sprintf("binding[%d]:%s|%s|%s", index, binding.Queue, binding.Exchange, binding.RoutingKey),
		declare:  func(ctx context.Context) error { return client.BindQueue(ctx, binding) },
		external: external,
		failure:  fmt.Sprintf("failed to bind queue %s to exchange %s", binding.Queue, binding.Exchange),
		logDeclared: func(log logger.Logger) {
			log.Info().
				Str("queue", binding.Queue).
				Str("exchange", binding.Exchange).
				Str("routing_key", binding.RoutingKey).
				Msg("Queue binding created successfully")
		},
	}
}

// splitSteps separates the steps that need only what this service creates from the external
// ones, each in recorded order.
func splitSteps(steps []topologyStep) (owned, external []topologyStep) {
	for i := range steps {
		if steps[i].external {
			external = append(external, steps[i])
		} else {
			owned = append(owned, steps[i])
		}
	}
	return owned, external
}

// ownedFirst returns the steps in the order a repair pass runs them. A pass ends at its first
// refusal, so a missing external exchange must not come before anything this service can
// restore without it.
func ownedFirst(steps []topologyStep) []topologyStep {
	owned, external := splitSteps(steps)
	return append(owned, external...)
}
