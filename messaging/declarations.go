package messaging

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/fnv"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gaborage/go-bricks/internal/sealruntime"
)

// streamOffsetInterval matches the interval form of x-stream-offset ("7D", "30m").
var streamOffsetInterval = regexp.MustCompile(`^\d+[YMDhms]$`)

// consumerKey uniquely identifies a consumer declaration.
// The combination of Queue + Consumer tag + EventType must be unique across all registrations.
type consumerKey struct {
	Queue     string
	Consumer  string
	EventType string
}

// consumerKeyFor is a declaration's identity: the one place the key is built.
func consumerKeyFor(declaration *ConsumerDeclaration) consumerKey {
	return consumerKey{
		Queue:     declaration.Queue,
		Consumer:  declaration.Consumer,
		EventType: declaration.EventType,
	}
}

// exchangeConflict records an exchange name declared twice with shapes that
// cannot merge.
type exchangeConflict struct {
	Exchange string
	Field    string // Type, a flag name, or `Args["<key>"]`
	Kept     string // the incumbent's value, which stays in effect
	Rejected string
}

// queueConflict records a queue name declared twice with shapes that cannot merge.
type queueConflict struct {
	Queue    string
	Field    string // flag name, or `Args["<key>"]`
	Kept     string // the incumbent's value, which stays in effect
	Rejected string
}

// Declarations stores messaging infrastructure declarations made by modules at startup.
// This is a pure data structure (no client dependencies) that can be validated once
// and replayed to multiple per-tenant registries.
type Declarations struct {
	Exchanges         map[string]*ExchangeDeclaration
	Queues            map[string]*QueueDeclaration
	Bindings          []*BindingDeclaration
	Publishers        []*PublisherDeclaration
	consumerIndex     map[consumerKey]*ConsumerDeclaration // Deduplication + O(1) lookup
	consumerOrder     []consumerKey                        // Deterministic iteration order
	exchangeConflicts []exchangeConflict                   // Incompatible exchange re-declarations, reported by Validate
	externalConflicts []string                             // Exchange names declared locally AND marked external, reported by Validate
	queueConflicts    []queueConflict                      // Incompatible queue re-declarations, reported by Validate
	queueTypeErrs     []error                              // Queue types or dead-letter strategies a declaration helper refused, reported by Validate
	atLeastOnceQueues map[string]struct{}                  // Primaries DeclareQueueWithDLQ opted into at-least-once dead-lettering, judged by Validate
	sealErr           error                                // First seal-tagged declaration that cannot seal, reported by Validate
	seal              *sealruntime.Runtime                 // Seal runtime the App bound, set once; nil until bound
}

// recordQueueTypeError keeps a helper's rejected queue type for Validate to
// report: the declaration helpers return a declaration, not an error, and the
// once-path is where a topology mistake must stop startup.
func (d *Declarations) recordQueueTypeError(err error) {
	d.queueTypeErrs = append(d.queueTypeErrs, err)
}

// recordSealError keeps the first sealing startup failure for Validate to report; startup
// stops at the first one, so later failures are not collected.
func (d *Declarations) recordSealError(err error) {
	if d.sealErr == nil {
		d.sealErr = err
	}
}

// bindSeal sets the seal runtime every seal-tagged declaration on d is built with. The app
// binds each Declarations once; a second bind is a wiring bug.
func (d *Declarations) bindSeal(rt *sealruntime.Runtime) {
	if d.seal != nil {
		panic("messaging: seal runtime already bound to these declarations")
	}
	d.seal = rt
}

// NewDeclarations creates a new empty declarations store.
func NewDeclarations() *Declarations {
	return &Declarations{
		Exchanges:     make(map[string]*ExchangeDeclaration),
		Queues:        make(map[string]*QueueDeclaration),
		Bindings:      make([]*BindingDeclaration, 0),
		Publishers:    make([]*PublisherDeclaration, 0),
		consumerIndex: make(map[consumerKey]*ConsumerDeclaration),
		consumerOrder: make([]consumerKey, 0),
	}
}

// RegisterExchange adds an exchange declaration to the store.
//
// Re-declaring a name merges when the shapes are compatible, so which call ran
// last no longer decides the type the broker gets. An incompatible
// re-declaration keeps the incumbent and records a conflict that Validate
// reports, because declaration order across modules is invisible at any single
// call site (ADR-118). RegisterQueue's Args caveat applies here unchanged: the
// conflict is reported by rendering the contested values, so exchange Args are
// broker topology and must not carry secrets either.
func (d *Declarations) RegisterExchange(e *ExchangeDeclaration) {
	if e == nil {
		return
	}

	// Exchanges is exported: an entry can be a caller's own pointer, or nil. A
	// missing key and a nil value both mean there is nothing to merge into, so
	// both fall through to the copy path, which replaces the nil entry.
	if incumbent := d.Exchanges[e.Name]; incumbent != nil {
		// Ownership before shape. A local declaration and an external reference
		// disagree on every shape field at once — the external one carries none —
		// so the shape comparison would report Type and name neither call site's
		// real mistake (ADR-119).
		if incumbent.Passive != e.Passive {
			d.recordExternalConflict(e.Name)
			return
		}
		if conflict, incompatible := exchangeMergeConflict(incumbent, e); incompatible {
			d.recordExchangeConflict(conflict)
			return
		}
		// The incumbent's Args map is already our own, so merging in place cannot
		// reach the caller's map (a map stored as a VALUE inside it still is).
		// A directly-inserted incumbent may carry a nil map, which maps.Copy
		// cannot write into.
		if incumbent.Args == nil {
			incumbent.Args = make(map[string]any)
		}
		maps.Copy(incumbent.Args, e.Args)
		return
	}

	// Copy into a new declaration so the caller's pointer is not the stored one.
	// One level deep: the map is new, values inside it are still the caller's.
	decl := &ExchangeDeclaration{
		Name:       e.Name,
		Type:       e.Type,
		Durable:    e.Durable,
		AutoDelete: e.AutoDelete,
		Internal:   e.Internal,
		NoWait:     e.NoWait,
		Passive:    e.Passive,
		Args:       make(map[string]any),
	}

	if e.Args != nil {
		maps.Copy(decl.Args, e.Args)
	}

	d.Exchanges[e.Name] = decl
}

// firstArgsDisagreement returns the first key both maps set to different
// values, visiting next's keys in sorted order so the recorded conflict — and
// therefore the startup error — is identical across runs. Only next's keys are
// scanned: a key only the incumbent holds is not contested, it survives the
// merge untouched.
func firstArgsDisagreement(incumbent, next map[string]any) (key string, kept, rejected any, found bool) {
	for _, k := range slices.Sorted(maps.Keys(next)) {
		incumbentValue, shared := incumbent[k]
		nextValue := next[k]
		// reflect.DeepEqual, not ==: Args values are `any`, and == panics on an
		// uncomparable dynamic type such as a slice or an amqp.Table.
		if !shared || reflect.DeepEqual(incumbentValue, nextValue) {
			continue
		}
		return k, incumbentValue, nextValue, true
	}

	return "", nil, nil, false
}

// renderConflictValues renders one contested pair for the startup error. The
// common case is %v and stays exactly that, so existing messages do not move.
// %v alone is not enough for Args, whose values are `any` compared with
// reflect.DeepEqual: that comparison is type-sensitive, so int(1) against "1"
// or int64(1) is a real conflict whose two sides render identically — naming no
// change an operator could make, and folding two distinct conflicts into one at
// recordExchangeConflict/recordQueueConflict, which dedup over the all-string
// struct. Only when the two renderings collide is the type the distinguishing
// fact, and only then is it printed. %T(%v), not %#v: %#v renders both int(1) and int64(1) as `1`, so
// it does not even separate the pair the gate compares, and it bypasses a
// value's own String(), printing more of that value than %v was willing to.
func renderConflictValues(kept, rejected any) (keptText, rejectedText string) {
	keptText, rejectedText = fmt.Sprintf("%v", kept), fmt.Sprintf("%v", rejected)
	if keptText != rejectedText {
		return keptText, rejectedText
	}
	return fmt.Sprintf("%T(%s)", kept, keptText), fmt.Sprintf("%T(%s)", rejected, rejectedText)
}

// exchangeMergeConflict reports the first difference that blocks merging two
// declarations of one exchange name: Type first, because it is the field the
// broker routes on and the one a shared DLX name actually collides over, then
// any differing flag, then one Args key carrying two values
// (firstArgsDisagreement).
func exchangeMergeConflict(incumbent, next *ExchangeDeclaration) (conflict exchangeConflict, incompatible bool) {
	switch {
	case incumbent.Type != next.Type:
		return newExchangeConflict(incumbent.Name, "Type", incumbent.Type, next.Type), true
	case incumbent.Durable != next.Durable:
		return newExchangeConflict(incumbent.Name, "Durable", incumbent.Durable, next.Durable), true
	case incumbent.AutoDelete != next.AutoDelete:
		return newExchangeConflict(incumbent.Name, "AutoDelete", incumbent.AutoDelete, next.AutoDelete), true
	case incumbent.Internal != next.Internal:
		return newExchangeConflict(incumbent.Name, "Internal", incumbent.Internal, next.Internal), true
	case incumbent.NoWait != next.NoWait:
		return newExchangeConflict(incumbent.Name, "NoWait", incumbent.NoWait, next.NoWait), true
	}

	if key, kept, rejected, found := firstArgsDisagreement(incumbent.Args, next.Args); found {
		return newExchangeConflict(incumbent.Name, fmt.Sprintf("Args[%q]", key), kept, rejected), true
	}

	return exchangeConflict{}, false
}

func newExchangeConflict(exchange, field string, kept, rejected any) exchangeConflict {
	keptText, rejectedText := renderConflictValues(kept, rejected)
	return exchangeConflict{
		Exchange: exchange,
		Field:    field,
		Kept:     keptText,
		Rejected: rejectedText,
	}
}

// recordExchangeConflict drops repeats of a disagreement already recorded, so
// the aggregate error counts distinct problems rather than rejected
// declarations. exchangeConflict is all-string, hence comparable.
func (d *Declarations) recordExchangeConflict(c exchangeConflict) {
	if slices.Contains(d.exchangeConflicts, c) {
		return
	}
	d.exchangeConflicts = append(d.exchangeConflicts, c)
}

// recordExternalConflict drops repeats, so the aggregate error counts names in
// dispute rather than rejected declarations.
func (d *Declarations) recordExternalConflict(name string) {
	if slices.Contains(d.externalConflicts, name) {
		return
	}
	d.externalConflicts = append(d.externalConflicts, name)
}

// RegisterQueue adds a queue declaration to the store.
//
// Re-declaring a name merges when the shapes are compatible, so
// DeclareQueueWithDLQ and DeclareQueue on one name compose instead of whichever
// ran last silently dropping the other's dead-letter args. An incompatible
// re-declaration keeps the incumbent and records a conflict that Validate
// reports, because declaration order across modules is invisible at any single
// call site. That report prints the contested Args values verbatim into a
// startup error, which the logger's key-based filter cannot mask — queue Args
// are broker topology and must not carry secrets.
func (d *Declarations) RegisterQueue(q *QueueDeclaration) {
	if q == nil {
		return
	}

	// Queues is exported: an entry can be a caller's own pointer, or nil. A
	// missing key and a nil value both mean there is nothing to merge into, so
	// both fall through to the copy path, which replaces the nil entry.
	if incumbent := d.Queues[q.Name]; incumbent != nil {
		if conflict, incompatible := queueMergeConflict(incumbent, q); incompatible {
			d.recordQueueConflict(conflict)
			return
		}
		// The incumbent's Args map is already our own, so merging in place cannot
		// reach the caller's map (a map stored as a VALUE inside it still is).
		// A directly-inserted incumbent may carry a nil map, which maps.Copy
		// cannot write into.
		if incumbent.Args == nil {
			incumbent.Args = make(map[string]any)
		}
		maps.Copy(incumbent.Args, q.Args)
		return
	}

	// Copy into a new declaration so the caller's pointer is not the stored one.
	// One level deep: the map is new, values inside it are still the caller's.
	decl := &QueueDeclaration{
		Name:       q.Name,
		Durable:    q.Durable,
		AutoDelete: q.AutoDelete,
		Exclusive:  q.Exclusive,
		NoWait:     q.NoWait,
		Args:       make(map[string]any),
	}

	if q.Args != nil {
		maps.Copy(decl.Args, q.Args)
	}

	d.Queues[q.Name] = decl
}

// queueMergeConflict reports the first difference that blocks merging two
// declarations of one queue name: any differing flag, or one Args key carrying
// two values (firstArgsDisagreement).
func queueMergeConflict(incumbent, next *QueueDeclaration) (conflict queueConflict, incompatible bool) {
	switch {
	case incumbent.Durable != next.Durable:
		return newQueueConflict(incumbent.Name, "Durable", incumbent.Durable, next.Durable), true
	case incumbent.AutoDelete != next.AutoDelete:
		return newQueueConflict(incumbent.Name, "AutoDelete", incumbent.AutoDelete, next.AutoDelete), true
	case incumbent.Exclusive != next.Exclusive:
		return newQueueConflict(incumbent.Name, "Exclusive", incumbent.Exclusive, next.Exclusive), true
	case incumbent.NoWait != next.NoWait:
		return newQueueConflict(incumbent.Name, "NoWait", incumbent.NoWait, next.NoWait), true
	}

	if key, kept, rejected, found := firstArgsDisagreement(incumbent.Args, next.Args); found {
		return newQueueConflict(incumbent.Name, fmt.Sprintf("Args[%q]", key), kept, rejected), true
	}

	return queueConflict{}, false
}

func newQueueConflict(queue, field string, kept, rejected any) queueConflict {
	keptText, rejectedText := renderConflictValues(kept, rejected)
	return queueConflict{
		Queue:    queue,
		Field:    field,
		Kept:     keptText,
		Rejected: rejectedText,
	}
}

// recordQueueConflict drops repeats of a disagreement already recorded, so the
// aggregate error counts distinct problems rather than rejected declarations.
// queueConflict is all-string, hence comparable.
func (d *Declarations) recordQueueConflict(c queueConflict) {
	if slices.Contains(d.queueConflicts, c) {
		return
	}
	d.queueConflicts = append(d.queueConflicts, c)
}

// RegisterBinding adds a binding declaration to the store.
func (d *Declarations) RegisterBinding(b *BindingDeclaration) {
	if b == nil {
		return
	}

	// Copy into a new declaration so the caller's pointer is not the stored one.
	// One level deep: the map is new, values inside it are still the caller's.
	decl := &BindingDeclaration{
		Queue:      b.Queue,
		Exchange:   b.Exchange,
		RoutingKey: b.RoutingKey,
		NoWait:     b.NoWait,
		Args:       make(map[string]any),
	}

	if b.Args != nil {
		maps.Copy(decl.Args, b.Args)
	}

	d.Bindings = append(d.Bindings, decl)
}

// RegisterPublisher adds a publisher declaration to the store.
func (d *Declarations) RegisterPublisher(p *PublisherDeclaration) {
	if p == nil {
		return
	}

	// Copy into a new declaration so the caller's pointer is not the stored one.
	// One level deep: the map is new, values inside it are still the caller's.
	decl := &PublisherDeclaration{
		Exchange:    p.Exchange,
		RoutingKey:  p.RoutingKey,
		EventType:   p.EventType,
		Description: p.Description,
		Mandatory:   p.Mandatory,
		Immediate:   p.Immediate,
		Headers:     make(map[string]any),
	}

	if p.Headers != nil {
		maps.Copy(decl.Headers, p.Headers)
	}

	d.Publishers = append(d.Publishers, decl)
}

// RegisterConsumer adds a consumer declaration to the store.
// Panics if a consumer with the same queue+consumer+event_type already exists.
func (d *Declarations) RegisterConsumer(c *ConsumerDeclaration) {
	if c == nil {
		return
	}

	key := consumerKeyFor(c)

	// Deduplication: panic if duplicate registration detected
	if d.consumerIndex == nil {
		d.consumerIndex = make(map[consumerKey]*ConsumerDeclaration)
	}

	if _, exists := d.consumerIndex[key]; exists {
		panic(fmt.Sprintf(
			"messaging: duplicate consumer declaration detected\n"+
				"  queue=%s consumer=%s event_type=%s\n"+
				"  Ensure each DeclareConsumer call is unique within DeclareMessaging",
			c.Queue, c.Consumer, c.EventType,
		))
	}

	// Copy into a new declaration so the caller's pointer is not the stored one.
	// One level deep: the map is new, values inside it are still the caller's.
	decl := &ConsumerDeclaration{
		Queue:          c.Queue,
		Consumer:       c.Consumer,
		AutoAck:        c.AutoAck,
		Exclusive:      c.Exclusive,
		NoLocal:        c.NoLocal,
		NoWait:         c.NoWait,
		EventType:      c.EventType,
		Description:    c.Description,
		Handler:        c.Handler, // Handlers are typically stateless, so no deep copy needed
		Workers:        c.Workers,
		PrefetchCount:  c.PrefetchCount,
		TenantOptional: c.TenantOptional,
		OnRefused:      c.OnRefused,
		Args:           make(map[string]any),
	}

	if c.Args != nil {
		maps.Copy(decl.Args, c.Args)
	}

	d.consumerIndex[key] = decl
	d.consumerOrder = append(d.consumerOrder, key)
}

// Consumers returns all consumer declarations in registration order.
// Used internally by ReplayToRegistry and for observability/metrics.
func (d *Declarations) Consumers() []*ConsumerDeclaration {
	result := make([]*ConsumerDeclaration, 0, len(d.consumerOrder))
	for _, key := range d.consumerOrder {
		result = append(result, d.consumerIndex[key])
	}
	return result
}

// Validate checks the integrity of all declarations.
// It ensures that references between declarations are valid.
func (d *Declarations) Validate() error {
	// A seal-tagged declaration that cannot seal — codec not linked, runtime not
	// configured, no key material, a refused declaration or Activation — is a
	// startup failure, never a publish-time one (ADR-097). It is reported before
	// the topology rules because it names a declaration the module author wrote
	// and the remedy is theirs (an import, a keystore entry, a selector), whereas
	// a queue conflict or a dangling binding is a relationship between modules.
	if d.sealErr != nil {
		return d.sealErr
	}
	if err := d.validateQueueConflicts(); err != nil {
		return err
	}

	// Joined, not sequential: the two classes carry different remedies and so
	// different headers, but a set holding one of each must still name both in
	// one boot — the property ADR-118 bought.
	if err := errors.Join(d.validateExchangeConflicts(), d.validateExternalExchangeConflicts()); err != nil {
		return err
	}

	// Length-bound every declared shortstr here rather than letting the first
	// publish discover it: an over-long name is unwritable, and on the publish
	// path that costs the shared connection (#1123).
	//
	// This is the one error from Validate that carries an exported sentinel. It
	// is deliberate: the same rule fires at runtime on the publish path, where a
	// caller must be able to branch on it with errors.Is, and one rule reported
	// two ways would be worse than one sentinel among plain errors here.
	if err := validateDeclaredShortStrs(d); err != nil {
		return err
	}

	if err := d.validateReferences(); err != nil {
		return err
	}

	if err := d.validateStreamDeclarations(); err != nil {
		return err
	}

	if err := d.validateQueueTypeDeclarations(); err != nil {
		return err
	}

	if err := d.validateExchangeShapes(); err != nil {
		return err
	}

	if err := d.validateDeadLetterTopology(); err != nil {
		return err
	}

	for _, publisher := range d.Publishers {
		if err := d.validatePublisherDestination(publisher); err != nil {
			return err
		}
	}

	return nil
}

// absentQueue and absentExchange render a dangling reference. Both say what was
// checked — a name missing from this declaration set, decided by a map lookup —
// because the old wording ("non-existent exchange") read as a broker fact and
// sent the reader to rabbitmqctl and the management UI, which show a healthy
// exchange. Only the exchange form offers the external remedy: a reference-only
// queue is not a thing this framework has (#1760).
func absentReference(kind, entity, name, remedy, suffix string) error {
	return fmt.Errorf("%s references %s %q, absent from this declaration set "+
		"(a local check; the broker was not contacted): %s%s", kind, entity, name, remedy, suffix)
}

func absentQueue(kind, name string) error {
	return absentReference(kind, "queue", name, "declare it with DeclareQueue", "")
}

func absentExchange(kind, name, suffix string) error {
	return absentReference(kind, "exchange", name,
		"declare it, or mark it external with DeclareExternalExchange when another service owns it", suffix)
}

// validateReferences checks that every binding and consumer names a
// declaration that exists: a dangling reference is a relationship between
// modules, invisible at either call site. An external exchange satisfies a
// reference exactly as a locally declared one does — it is in d.Exchanges,
// carrying Passive.
func (d *Declarations) validateReferences() error {
	for _, binding := range d.Bindings {
		if _, exists := d.Queues[binding.Queue]; !exists {
			return absentQueue("binding", binding.Queue)
		}
		if _, exists := d.Exchanges[binding.Exchange]; !exists {
			return absentExchange("binding", binding.Exchange, "")
		}
	}

	for _, consumer := range d.Consumers() {
		if _, exists := d.Queues[consumer.Queue]; !exists {
			return absentQueue("consumer", consumer.Queue)
		}
	}
	return nil
}

// validatePublisherDestination checks that one publisher declaration names a
// destination a publish can actually reach.
func (d *Declarations) validatePublisherDestination(publisher *PublisherDeclaration) error {
	// AMQP's built-in default exchange: never declared, and every queue is bound
	// to it under its own name, so this publisher routes by queue name through
	// its RoutingKey. That makes the routing key load-bearing: with both fields
	// empty the broker takes the publish and drops it (nothing is bound to ""
	// and publishes are not Mandatory by default), which is what an omitted
	// Exchange looks like. Fail startup instead of publishing into a black hole.
	if publisher.Exchange == "" {
		if publisher.RoutingKey == "" {
			return fmt.Errorf("publisher on the default exchange has no routing key: set RoutingKey to the target queue name%s",
				eventTypeSuffix(publisher.EventType))
		}
		return nil
	}

	if _, exists := d.Exchanges[publisher.Exchange]; !exists {
		return absentExchange("publisher", publisher.Exchange, eventTypeSuffix(publisher.EventType))
	}

	return nil
}

// eventTypeSuffix names the offending declaration in a validation error when its
// EventType is set — several publishers can share a destination, and EventType is
// the only field that tells them apart at a call site.
func eventTypeSuffix(eventType string) string {
	if eventType == "" {
		return ""
	}

	return fmt.Sprintf(" (event type %q)", eventType)
}

// validateStreamDeclarations enforces the shape RabbitMQ stream queues and
// their consumers must have. The broker rejects a violating declaration with an
// opaque channel error at declare time, so failing here names the offending
// queue and consumer instead. Aggregated so one boot reports every problem.
func (d *Declarations) validateStreamDeclarations() error {
	errs := d.validateStreamQueueShape()
	errs = append(errs, d.validateStreamConsumerRules()...)
	return errors.Join(errs...)
}

// validateStreamQueueShape reports every stream queue carrying a flag the broker
// refuses: streams must be durable, non-exclusive and non-auto-delete. Queues are
// visited in sorted order so the aggregate error is identical across runs.
func (d *Declarations) validateStreamQueueShape() []error {
	var errs []error

	for _, name := range slices.Sorted(maps.Keys(d.Queues)) {
		q := d.Queues[name]
		if !isStreamQueue(q) {
			continue
		}
		if !q.Durable {
			errs = append(errs, fmt.Errorf("stream queue %q must be durable", name))
		}
		if q.Exclusive {
			errs = append(errs, fmt.Errorf("stream queue %q must not be exclusive", name))
		}
		if q.AutoDelete {
			errs = append(errs, fmt.Errorf("stream queue %q must not be auto-delete", name))
		}
	}

	return errs
}

// validateStreamConsumerRules reports every consumer whose stream usage the broker
// would refuse or silently ignore: auto-ack on a stream (acks are consumer credit),
// a malformed x-stream-offset, or an x-stream-offset on a non-stream queue.
func (d *Declarations) validateStreamConsumerRules() []error {
	var errs []error

	for _, c := range d.Consumers() {
		offset, hasOffset := c.Args[argStreamOffset]

		if !isStreamQueue(d.Queues[c.Queue]) {
			if hasOffset {
				errs = append(errs, fmt.Errorf(
					"consumer %q on queue %q sets %s but the queue is not a stream queue",
					c.Consumer, c.Queue, argStreamOffset))
			}
			continue
		}

		if c.AutoAck {
			errs = append(errs, fmt.Errorf(
				"consumer %q on stream queue %q must use manual ack (AutoAck=false): acks are consumer credit on streams",
				c.Consumer, c.Queue))
		}
		if hasOffset && !isValidStreamOffset(offset) {
			errs = append(errs, fmt.Errorf(
				"consumer %q on stream queue %q has invalid %s value %v (%T): want \"first\"/\"last\"/\"next\", a non-negative int, a time.Time, or an interval like \"7D\"",
				c.Consumer, c.Queue, argStreamOffset, offset, offset))
		}
	}

	return errs
}

// validateQueueTypeDeclarations reports the queue types a declaration helper
// refused, plus the shape RabbitMQ quorum queues must have. Aggregated so one
// boot reports every problem.
func (d *Declarations) validateQueueTypeDeclarations() error {
	errs := slices.Clone(d.queueTypeErrs)
	errs = append(errs, d.validateQuorumQueueShape()...)
	errs = append(errs, d.validateAtLeastOnceDeadLettering()...)
	return errors.Join(errs...)
}

var coreExchangeTypes = []string{ExchangeTypeDirect, ExchangeTypeTopic, ExchangeTypeFanout, ExchangeTypeHeaders}

// validateExchangeShapes reports, in sorted order, every exchange whose declared
// shape cannot reach the broker: a local one naming a type the broker does not
// know (ADR-116), and an external one carrying shape at all (ADR-119). One walk
// over one map, because the two rules partition it — a declaration is always
// judged by exactly one of them, and a boot reports both classes.
func (d *Declarations) validateExchangeShapes() error {
	var errs []error

	for _, name := range slices.Sorted(maps.Keys(d.Exchanges)) {
		exchange := d.Exchanges[name]
		if exchange.Passive {
			if fields := externalShapeFields(exchange); len(fields) > 0 {
				errs = append(errs, fmt.Errorf(
					"external exchange %q is name-only, but sets %s: the owner alone decides the shape (ADR-119)",
					name, strings.Join(fields, ", ")))
			}
			continue
		}
		if isKnownExchangeType(exchange.Type) {
			continue
		}
		errs = append(errs, fmt.Errorf("exchange %q has unknown type %q: use %s or an x- plugin type",
			name, exchange.Type, strings.Join(coreExchangeTypes, ", ")))
	}

	return errors.Join(errs...)
}

func isKnownExchangeType(exchangeType string) bool {
	return slices.Contains(coreExchangeTypes, exchangeType) || strings.HasPrefix(exchangeType, "x-")
}

// validateQuorumQueueShape reports every quorum queue carrying a flag or arg the
// broker refuses with PRECONDITION_FAILED: quorum queues are always durable and
// always replicated, so they cannot be transient, auto-delete or exclusive, and
// they support neither priorities nor lazy mode. Queues are visited in sorted
// order so the aggregate error is identical across runs. Only the offending KEY
// is named, never its value: Args are broker topology, but this error reaches a
// startup log the key-based filter cannot mask.
func (d *Declarations) validateQuorumQueueShape() []error {
	var errs []error

	for _, name := range slices.Sorted(maps.Keys(d.Queues)) {
		q := d.Queues[name]
		if !isQuorumQueue(q) {
			continue
		}
		if !q.Durable {
			errs = append(errs, fmt.Errorf("quorum queue %q must be durable", name))
		}
		if q.Exclusive {
			errs = append(errs, fmt.Errorf("quorum queue %q must not be exclusive", name))
		}
		if q.AutoDelete {
			errs = append(errs, fmt.Errorf("quorum queue %q must not be auto-delete", name))
		}
		for _, arg := range []string{argMaxPriority, argQueueMode} {
			if _, set := q.Args[arg]; set {
				errs = append(errs, fmt.Errorf("quorum queue %q must not set %s", name, arg))
			}
		}
	}

	return errs
}

// validateAtLeastOnceDeadLettering reports, in sorted order, every primary that opted into
// at-least-once dead-lettering in a shape the broker accepts but silently downgrades to
// at-most-once: a final strategy other than at-least-once, not a quorum queue, or a final
// x-overflow other than reject-publish. Only queues
// that opted in through DeadLetterSpec.DeadLetterStrategy are judged, on their final declaration.
// The key is named, never its value.
func (d *Declarations) validateAtLeastOnceDeadLettering() []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(d.atLeastOnceQueues)) {
		q, exists := d.Queues[name]
		if !exists {
			continue
		}
		if q.Args[argDeadLetterStrategy] != DeadLetterStrategyAtLeastOnce {
			errs = append(errs, fmt.Errorf(
				"queue %q opts into at-least-once dead-lettering, but its final %s is not %s: leave the argument the helper wrote",
				name, argDeadLetterStrategy, DeadLetterStrategyAtLeastOnce))
		}
		if !isQuorumQueue(q) {
			errs = append(errs, fmt.Errorf(
				"queue %q opts into at-least-once dead-lettering, which needs %s quorum: drop the opt-in or declare it quorum",
				name, argQueueType))
		}
		if q.Args[argOverflow] != overflowRejectPublish {
			errs = append(errs, fmt.Errorf(
				"queue %q opts into at-least-once dead-lettering, which needs %s exactly %s; any other value, or none, makes the broker fall back to at-most-once",
				name, argOverflow, overflowRejectPublish))
		}
	}
	return errs
}

// isQuorumQueue reports whether a queue declaration asks the broker for a
// quorum queue.
func isQuorumQueue(q *QueueDeclaration) bool {
	return q != nil && q.Args[argQueueType] == QueueTypeQuorum
}

// isStreamQueue reports whether a queue declaration asks the broker for a
// stream queue.
func isStreamQueue(q *QueueDeclaration) bool {
	return q != nil && q.Args[argQueueType] == queueTypeStream
}

// isValidStreamOffset reports whether v is an x-stream-offset value RabbitMQ
// accepts: the named positions, an absolute offset, a timestamp, or an interval.
func isValidStreamOffset(v any) bool {
	switch value := v.(type) {
	case string:
		return value == streamOffsetFirst || value == streamOffsetLast ||
			value == streamOffsetNext || streamOffsetInterval.MatchString(value)
	case int:
		return value >= 0
	case int64:
		return value >= 0
	case time.Time:
		return true
	}
	return false
}

// validateQueueConflicts aggregates every incompatible queue re-declaration into
// one error, so an app with several conflicts sees them all in a single boot.
func (d *Declarations) validateQueueConflicts() error {
	if len(d.queueConflicts) == 0 {
		return nil
	}

	errs := []error{fmt.Errorf(
		"conflicting queue declarations (%d conflict(s)) — declarations merge only when compatible; align the call sites (DeclareQueueWithDLQ and DeclareQueue on one name must agree)",
		len(d.queueConflicts))}
	for _, c := range d.queueConflicts {
		errs = append(errs, fmt.Errorf("queue %q: %s kept %q vs rejected %q", c.Queue, c.Field, c.Kept, c.Rejected))
	}
	return errors.Join(errs...)
}

// validateExchangeConflicts aggregates every incompatible exchange
// re-declaration into one error, so an app with several conflicts sees them all
// in a single boot.
func (d *Declarations) validateExchangeConflicts() error {
	if len(d.exchangeConflicts) == 0 {
		return nil
	}

	errs := []error{fmt.Errorf(
		"conflicting exchange declarations (%d conflict(s)) — declarations merge only when compatible; "+
			"align the call sites (DeclareQueueWithDLQ's fanout DLX and "+
			"DeclareTopicExchange/DeclareDirectExchange on one name must agree)",
		len(d.exchangeConflicts))}
	for _, c := range d.exchangeConflicts {
		errs = append(errs, fmt.Errorf("exchange %q: %s kept %q vs rejected %q", c.Exchange, c.Field, c.Kept, c.Rejected))
	}
	return errors.Join(errs...)
}

// validateExternalExchangeConflicts aggregates every name this set both declares
// and marks external. The remedy is not the merge's — no shape can be aligned —
// so it carries its own header (ADR-119).
func (d *Declarations) validateExternalExchangeConflicts() error {
	if len(d.externalConflicts) == 0 {
		return nil
	}

	errs := []error{fmt.Errorf(
		"conflicting exchange declarations (%d conflict(s)) — a name is either declared by this "+
			"service or marked external with DeclareExternalExchange, never both; drop one call site",
		len(d.externalConflicts))}
	for _, name := range d.externalConflicts {
		errs = append(errs, fmt.Errorf("exchange %q: declared locally and marked external in the same declaration set", name))
	}
	return errors.Join(errs...)
}

// externalShapeFields names the fields set on a passive declaration. Naming them
// is the point: the operator has to find the call site that set one.
func externalShapeFields(e *ExchangeDeclaration) []string {
	var fields []string
	if len(e.Args) > 0 {
		fields = append(fields, "Args")
	}
	if e.AutoDelete {
		fields = append(fields, "AutoDelete")
	}
	if e.Durable {
		fields = append(fields, "Durable")
	}
	if e.Internal {
		fields = append(fields, "Internal")
	}
	if e.NoWait {
		fields = append(fields, "NoWait")
	}
	if e.Type != "" {
		fields = append(fields, "Type")
	}
	return fields
}

// ReplayToRegistry applies all declarations to a runtime registry.
// The order is important: exchanges first, then queues, then bindings, then publishers/consumers.
func (d *Declarations) ReplayToRegistry(reg RegistryInterface) error {
	if reg == nil {
		return errors.New("registry is nil")
	}

	for _, exchange := range d.Exchanges {
		reg.RegisterExchange(exchange)
	}

	for _, queue := range d.Queues {
		reg.RegisterQueue(queue)
	}

	// Register bindings (depend on exchanges and queues)
	for _, binding := range d.Bindings {
		reg.RegisterBinding(binding)
	}

	// Register publishers (depend on exchanges)
	for _, publisher := range d.Publishers {
		reg.RegisterPublisher(publisher)
	}

	// Register consumers (depend on queues)
	for _, consumer := range d.Consumers() {
		reg.RegisterConsumer(consumer)
	}

	return nil
}

// DeclarationStats holds counts of each declaration type.
type DeclarationStats struct {
	Exchanges  int
	Queues     int
	Bindings   int
	Publishers int
	Consumers  int
}

// Stats returns counts of each declaration type.
func (d *Declarations) Stats() DeclarationStats {
	return DeclarationStats{
		Exchanges:  len(d.Exchanges),
		Queues:     len(d.Queues),
		Bindings:   len(d.Bindings),
		Publishers: len(d.Publishers),
		Consumers:  len(d.consumerIndex),
	}
}

// IsEmpty reports whether no declarations have been registered. Comparing the
// whole zero value keeps a declaration kind added to Stats() later from being
// forgotten here.
func (d *Declarations) IsEmpty() bool {
	return d.Stats() == DeclarationStats{}
}

// Clone copies the declarations for per-tenant replay. Each declaration and its
// Args/Headers map is new, but the copy is one level deep: a map or slice stored
// as a VALUE inside one of those maps is shared with the original.
func (d *Declarations) Clone() *Declarations {
	clone := NewDeclarations()

	// Clone exchanges
	for name, exchange := range d.Exchanges {
		clone.Exchanges[name] = &ExchangeDeclaration{
			Name:       exchange.Name,
			Type:       exchange.Type,
			Durable:    exchange.Durable,
			AutoDelete: exchange.AutoDelete,
			Internal:   exchange.Internal,
			NoWait:     exchange.NoWait,
			Passive:    exchange.Passive,
			Args:       make(map[string]any),
		}
		if exchange.Args != nil {
			maps.Copy(clone.Exchanges[name].Args, exchange.Args)
		}
	}

	// Clone queues
	for name, queue := range d.Queues {
		clone.Queues[name] = &QueueDeclaration{
			Name:       queue.Name,
			Durable:    queue.Durable,
			AutoDelete: queue.AutoDelete,
			Exclusive:  queue.Exclusive,
			NoWait:     queue.NoWait,
			Args:       make(map[string]any),
		}
		if queue.Args != nil {
			maps.Copy(clone.Queues[name].Args, queue.Args)
		}
	}

	// A clone that passed a validation its source failed would be a trap.
	clone.exchangeConflicts = slices.Clone(d.exchangeConflicts)
	clone.externalConflicts = slices.Clone(d.externalConflicts)
	clone.queueConflicts = slices.Clone(d.queueConflicts)
	clone.queueTypeErrs = slices.Clone(d.queueTypeErrs)
	clone.atLeastOnceQueues = maps.Clone(d.atLeastOnceQueues)
	clone.sealErr = d.sealErr
	clone.seal = d.seal

	// Clone bindings
	for _, binding := range d.Bindings {
		cloneBinding := &BindingDeclaration{
			Queue:      binding.Queue,
			Exchange:   binding.Exchange,
			RoutingKey: binding.RoutingKey,
			NoWait:     binding.NoWait,
			Args:       make(map[string]any),
		}
		if binding.Args != nil {
			maps.Copy(cloneBinding.Args, binding.Args)
		}
		clone.Bindings = append(clone.Bindings, cloneBinding)
	}

	// Clone publishers
	for _, publisher := range d.Publishers {
		clonePublisher := &PublisherDeclaration{
			Exchange:    publisher.Exchange,
			RoutingKey:  publisher.RoutingKey,
			EventType:   publisher.EventType,
			Description: publisher.Description,
			Mandatory:   publisher.Mandatory,
			Immediate:   publisher.Immediate,
			Headers:     make(map[string]any),
		}
		if publisher.Headers != nil {
			maps.Copy(clonePublisher.Headers, publisher.Headers)
		}
		clone.Publishers = append(clone.Publishers, clonePublisher)
	}

	// Clone consumers (preserve registration order)
	for _, key := range d.consumerOrder {
		consumer := d.consumerIndex[key]
		cloneConsumer := &ConsumerDeclaration{
			Queue:          consumer.Queue,
			Consumer:       consumer.Consumer,
			AutoAck:        consumer.AutoAck,
			Exclusive:      consumer.Exclusive,
			NoLocal:        consumer.NoLocal,
			NoWait:         consumer.NoWait,
			EventType:      consumer.EventType,
			Description:    consumer.Description,
			Handler:        consumer.Handler, // Handlers are stateless, so shallow copy is fine
			Workers:        consumer.Workers,
			PrefetchCount:  consumer.PrefetchCount,
			TenantOptional: consumer.TenantOptional,
			OnRefused:      consumer.OnRefused,
			Args:           make(map[string]any),
		}
		if consumer.Args != nil {
			maps.Copy(cloneConsumer.Args, consumer.Args)
		}
		cloneKey := consumerKeyFor(consumer)
		clone.consumerIndex[cloneKey] = cloneConsumer
		clone.consumerOrder = append(clone.consumerOrder, cloneKey)
	}

	return clone
}

// Hash generates a deterministic hash of all declarations.
// This is used by Manager to detect duplicate replay attempts (idempotency).
// The hash is stable across multiple calls and does not include handler functions.
func (d *Declarations) Hash() uint64 {
	h := fnv.New64a()

	// Hash exchanges (deterministic via sorted keys)
	exchangeKeys := slices.Sorted(maps.Keys(d.Exchanges))
	for _, name := range exchangeKeys {
		ex := d.Exchanges[name]
		writeString(h, ex.Name)
		writeString(h, ex.Type)
		writeBool(h, ex.Durable)
		writeBool(h, ex.AutoDelete)
		writeBool(h, ex.Internal)
		writeBool(h, ex.NoWait)
		writeBool(h, ex.Passive)
		writeMapArgs(h, ex.Args)
	}

	// Hash queues (deterministic via sorted keys)
	queueKeys := slices.Sorted(maps.Keys(d.Queues))
	for _, name := range queueKeys {
		q := d.Queues[name]
		writeString(h, q.Name)
		writeBool(h, q.Durable)
		writeBool(h, q.AutoDelete)
		writeBool(h, q.Exclusive)
		writeBool(h, q.NoWait)
		writeMapArgs(h, q.Args)
	}

	// Hash bindings (already in insertion order)
	for _, b := range d.Bindings {
		writeString(h, b.Queue)
		writeString(h, b.Exchange)
		writeString(h, b.RoutingKey)
		writeBool(h, b.NoWait)
		writeMapArgs(h, b.Args)
	}

	// Hash publishers (already in insertion order)
	for _, p := range d.Publishers {
		writeString(h, p.Exchange)
		writeString(h, p.RoutingKey)
		writeString(h, p.EventType)
		writeString(h, p.Description)
		writeBool(h, p.Mandatory)
		writeBool(h, p.Immediate)
		writeMapArgs(h, p.Headers)
	}

	// Hash consumers (use consumerOrder for deterministic iteration)
	for _, key := range d.consumerOrder {
		c := d.consumerIndex[key]
		writeString(h, c.Queue)
		writeString(h, c.Consumer)
		writeString(h, c.EventType)
		writeString(h, c.Description)
		writeBool(h, c.AutoAck)
		writeBool(h, c.Exclusive)
		writeBool(h, c.NoLocal)
		writeBool(h, c.NoWait)
		// TenantOptional decides whether a delivery without a tenant runs or is
		// refused, so two declaration sets that differ only in it are not the same
		// set — the same reason AutoAck is hashed.
		writeBool(h, c.TenantOptional)
		// A refusal handler changes how a refused delivery settles, so its
		// presence is hashed; which function it is cannot be.
		writeBool(h, c.settlesRefusals())
		// Consumer Args change broker-visible behavior (x-stream-offset, ...), so
		// they must invalidate the replay-idempotency hash.
		writeMapArgs(h, c.Args)
		// NOTE: Handler functions are NOT hashable (intentional)
	}

	return h.Sum64()
}

// writeString writes s to the hash. hash.Hash.Write never returns an error.
func writeString(h hash.Hash, s string) {
	_, _ = h.Write([]byte(s))
}

// writeBool writes a boolean value to the hash as a single byte
func writeBool(h hash.Hash, value bool) {
	var b byte
	if value {
		b = 1
	}
	_, _ = h.Write([]byte{b})
}

// writeMapArgs writes a map[string]any to the hash in deterministic order
func writeMapArgs(h hash.Hash, args map[string]any) {
	if len(args) == 0 {
		return
	}

	// Sort keys for deterministic hashing
	keys := slices.Sorted(maps.Keys(args))
	for _, key := range keys {
		writeString(h, key)
		// Hash the value based on its type
		switch v := args[key].(type) {
		case string:
			writeString(h, v)
		case int:
			writeInt64(h, int64(v))
		case int64:
			writeInt64(h, v)
		case bool:
			writeBool(h, v)
		case float64:
			writeFloat64(h, v)
		default:
			// For other types, use fmt.Fprintf (not perfect but stable)
			fmt.Fprintf(h, "%v", v)
		}
	}
}

// writeInt64 writes an int64 to the hash
func writeInt64(h hash.Hash, value int64) {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint64(buf, uint64(value)) //#nosec G115 -- intentional bit reinterpretation for hash
	_, _ = h.Write(buf)
}

// writeFloat64 writes a float64 to the hash
func writeFloat64(h hash.Hash, value float64) {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint64(buf, math.Float64bits(value))
	_, _ = h.Write(buf)
}
