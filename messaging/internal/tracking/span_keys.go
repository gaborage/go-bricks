package tracking

// Span attribute keys that semconv v1.45.0 removed. The framework still emits them
// under these names: adopting the v1.45.0 names renames keys that consumer dashboards
// read, which would be a breaking change and needs its own ADR.
const (
	// AttrMessagingSystem: v1.45.0 renames this to messaging.system.name.
	AttrMessagingSystem = "messaging.system"
	// AttrRabbitMQDestinationRoutingKey: v1.45.0 renames this to rabbitmq.destination.routing_key.
	AttrRabbitMQDestinationRoutingKey = "messaging.rabbitmq.destination.routing_key"
	// AttrRabbitMQMessageDeliveryTag: v1.45.0 renames this to rabbitmq.message.delivery_tag.
	AttrRabbitMQMessageDeliveryTag = "messaging.rabbitmq.message.delivery_tag"
)
