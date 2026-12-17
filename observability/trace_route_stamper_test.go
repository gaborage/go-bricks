package observability

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/log/logtest"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"

	"github.com/gaborage/go-bricks/logger"
)

// Keyed off semconv rather than literals so the fixtures track the keys provider.go
// actually puts on the resource.
const (
	serviceNameKey = semconv.ServiceNameKey
	serviceVerKey  = semconv.ServiceVersionKey
	deployEnvKey   = semconv.DeploymentEnvironmentNameKey
	hostNameKey    = semconv.HostNameKey
)

// fakeLogExporter records what the exporter receives.
type fakeLogExporter struct {
	batches [][]sdklog.Record
}

func (f *fakeLogExporter) Export(_ context.Context, records []sdklog.Record) error {
	batch := make([]sdklog.Record, len(records))
	copy(batch, records)
	f.batches = append(f.batches, batch)
	return nil
}

func (*fakeLogExporter) Shutdown(context.Context) error   { return nil }
func (*fakeLogExporter) ForceFlush(context.Context) error { return nil }

func newTestRecord(attrs ...attribute.KeyValue) sdklog.Record {
	factory := logtest.RecordFactory{Attributes: attrs}
	return factory.NewRecord()
}

func collectAttrs(rec *sdklog.Record) map[attribute.Key]attribute.Value {
	attrs := make(map[attribute.Key]attribute.Value, rec.AttributesLen())
	rec.WalkAttributes(func(kv attribute.KeyValue) bool {
		attrs[kv.Key] = kv.Value
		return true
	})
	return attrs
}

// recordingNext returns a capturingProcessor that keeps a copy of every record it receives.
func recordingNext() (next *capturingProcessor, records *[]sdklog.Record) {
	records = new([]sdklog.Record)
	next = &capturingProcessor{onEmitFunc: func(_ context.Context, rec *sdklog.Record) error {
		*records = append(*records, rec.Clone())
		return nil
	}}
	return next, records
}

func TestTraceRouteStamperOnEmit(t *testing.T) {
	tests := []struct {
		name        string
		recordAttrs []attribute.KeyValue
		wantAttrs   map[attribute.Key]attribute.Value
	}{
		{
			name:        "record_without_attributes_receives_the_stamp",
			recordAttrs: nil,
			wantAttrs: map[attribute.Key]attribute.Value{
				logTypeKey: attribute.StringValue(logTypeTrace),
			},
		},
		{
			name:        "record_without_the_key_keeps_its_own_attributes_and_gains_the_stamp",
			recordAttrs: []attribute.KeyValue{attribute.String("msg.id", "abc"), attribute.Int("attempt", 2)},
			wantAttrs: map[attribute.Key]attribute.Value{
				"msg.id":   attribute.StringValue("abc"),
				"attempt":  attribute.IntValue(2),
				logTypeKey: attribute.StringValue(logTypeTrace),
			},
		},
		{
			name:        "collision_leaves_the_record_value_in_place",
			recordAttrs: []attribute.KeyValue{attribute.String(logTypeKey, "audit"), attribute.Int("attempt", 2)},
			wantAttrs: map[attribute.Key]attribute.Value{
				logTypeKey: attribute.StringValue("audit"),
				"attempt":  attribute.IntValue(2),
			},
		},
		{
			name:        "non_string_value_is_a_collision_too",
			recordAttrs: []attribute.KeyValue{attribute.Int(logTypeKey, 7)},
			wantAttrs: map[attribute.Key]attribute.Value{
				logTypeKey: attribute.IntValue(7),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next, records := recordingNext()
			rec := newTestRecord(tt.recordAttrs...)

			require.NoError(t, traceRouteStamper{next: next}.OnEmit(context.Background(), &rec))

			require.Len(t, *records, 1, "the record must reach the shared processor")
			assert.Equal(t, tt.wantAttrs, collectAttrs(&(*records)[0]))
		})
	}
}

func TestTraceRouteStamperPropagatesTheSharedProcessorsEmitError(t *testing.T) {
	wantErr := errors.New("emit failed")
	rec := newTestRecord()

	err := traceRouteStamper{next: &errorMockProcessor{emitErr: wantErr}}.OnEmit(context.Background(), &rec)

	require.ErrorIs(t, err, wantErr)
}

// TestTraceRouteStamperAtTheAttributeCapDropsTheStamp pins the cap the provider sets: a record
// already holding maxLogRecordAttributes attributes and no log.type counts the stamp as dropped
// rather than growing past the cap, as the exporter-side stamp it replaces did.
func TestTraceRouteStamperAtTheAttributeCapDropsTheStamp(t *testing.T) {
	next, records := recordingNext()
	logProvider := sdklog.NewLoggerProvider(
		sdklog.WithProcessor(traceRouteStamper{next: next}),
		sdklog.WithAttributeCountLimit(maxLogRecordAttributes),
	)
	t.Cleanup(func() {
		require.NoError(t, logProvider.Shutdown(context.Background()))
	})

	var rec log.Record
	for i := range maxLogRecordAttributes {
		rec.AddAttributes(attribute.String(fmt.Sprintf("field.%03d", i), "v"))
	}
	logProvider.Logger("third-party").Emit(context.Background(), rec)

	require.Len(t, *records, 1)
	got := (*records)[0]
	assert.Equal(t, maxLogRecordAttributes, got.AttributesLen())
	assert.Equal(t, 1, got.DroppedAttributes())
	assert.NotContains(t, collectAttrs(&got), attribute.Key(logTypeKey))
}

func TestTraceRouteStamperEnabledDefersToTheSharedProcessor(t *testing.T) {
	stamper := traceRouteStamper{next: &mockProcessor{}}

	assert.True(t, stamper.Enabled(context.Background(), sdklog.EnabledParameters{}))
}

// actionLogRecord mirrors the framework's highest-volume record: the HTTP action log built in
// server/logger.go, which stamps its own log.type and carries ~16 attributes. Size matters here —
// sdklog.Record keeps 5 attributes inline and spills the rest to a heap-backed slice.
func actionLogRecord() sdklog.Record {
	return newTestRecord(
		attribute.String(logTypeKey, logTypeAction),
		attribute.String("request_id", "01J8ZC2K3M4N5P6Q7R8S9T0V1W"),
		attribute.String("correlation_id", "0af7651916cd43dd8448eb211c80319c"),
		attribute.String("http.request.method", "POST"),
		attribute.Int("http.response.status_code", 201),
		attribute.Int64("http.server.request.duration", 1_250_000),
		attribute.String("url.path", "/api/v1/payments"),
		attribute.String("http.route", "/api/v1/payments"),
		attribute.String("client.address", "10.0.0.7"),
		attribute.String("user_agent.original", "Go-http-client/2.0"),
		attribute.String("result_code", "OK"),
		attribute.Int64("amqp_published", 2),
		attribute.Int64("amqp_elapsed", 3_200),
		attribute.Int64("db_queries", 4),
		attribute.Int64("db_elapsed", 88_000),
		attribute.String("traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"),
	)
}

// unlabeledRecord is what third-party code emitting straight through the OTel API produces:
// no log.type, so the stamper performs one real injection.
func unlabeledRecord() sdklog.Record {
	return newTestRecord(
		attribute.String("http.method", "POST"),
		attribute.Int("http.status_code", 201),
	)
}

// BenchmarkTraceRouteStamperOnEmit measures the stamp on the emit path, where it now runs
// before the record is queued. Each iteration stamps a fresh value copy, so the unlabeled case
// injects every time.
func BenchmarkTraceRouteStamperOnEmit(b *testing.B) {
	stamper := traceRouteStamper{next: &mockProcessor{}}

	benchmarks := []struct {
		name   string
		record func() sdklog.Record
	}{
		{name: "action_log_record_collides_16_attrs", record: actionLogRecord},
		{name: "record_without_log_type", record: unlabeledRecord},
	}

	for _, bm := range benchmarks {
		b.Run(bm.name, func(b *testing.B) {
			rec := bm.record()
			b.ReportAllocs()
			for b.Loop() {
				r := rec
				_ = stamper.OnEmit(context.Background(), &r)
			}
		})
	}
}

// identityTestResource builds the resource from the same provider fixture logs_test.go wires its
// processors with. Sharing it is load-bearing: identityResourceKeys is asserted with NotContains
// against resources built in both files, so two fixtures that drifted apart — one dropping
// Environment, say — would turn those assertions vacuously green.
func identityTestResource(t *testing.T) *resource.Resource {
	t.Helper()
	res, err := batchProcessorTestProvider().createResource(context.Background())
	require.NoError(t, err)
	return res
}

// identityResourceKeys are the attributes createResource puts on every resource:
// the service identity plus the telemetry.sdk.* triplet from resource.Default.
var identityResourceKeys = []attribute.Key{
	serviceNameKey,
	serviceVerKey,
	deployEnvKey,
	"telemetry.sdk.name",
	"telemetry.sdk.language",
	"telemetry.sdk.version",
}

// TestLoggerProviderResourceCarriesServiceIdentity pins the premise the delta
// stamp rests on: the resource the provider is constructed with already
// reaches the exporter on every record, so identity never needs copying to
// record level to survive the wire.
func TestLoggerProviderResourceCarriesServiceIdentity(t *testing.T) {
	res := identityTestResource(t)

	wrapped := &fakeLogExporter{}
	logProvider := sdklog.NewLoggerProvider(
		sdklog.WithResource(res),
		sdklog.WithProcessor(sdklog.NewSimpleProcessor(wrapped)),
	)
	t.Cleanup(func() {
		require.NoError(t, logProvider.Shutdown(context.Background()))
	})

	bridge := logger.NewOTelBridge(logProvider)
	require.NotNil(t, bridge)
	_, err := bridge.Write([]byte(`{"level":"info","message":"m"}`))
	require.NoError(t, err)
	require.NoError(t, logProvider.ForceFlush(context.Background()))

	require.NotEmpty(t, wrapped.batches)
	require.NotEmpty(t, wrapped.batches[0])

	recordRes := wrapped.batches[0][0].Resource()
	require.NotNil(t, recordRes)

	resourceAttrs := make(map[attribute.Key]attribute.Value, len(recordRes.Attributes()))
	for _, kv := range recordRes.Attributes() {
		resourceAttrs[kv.Key] = kv.Value
	}
	for _, key := range identityResourceKeys {
		assert.Contains(t, resourceAttrs, key, "%s must ride the OTLP resource block", key)
	}
	assert.Equal(t, attribute.StringValue("real-svc"), resourceAttrs[serviceNameKey])
}

// exportThroughBridge runs one zerolog JSON line through the real OTel bridge with the
// production wiring shape: identity on the provider resource, the trace stamper adding only
// the log.type delta. Returns the records a backend would see.
func exportThroughBridge(t *testing.T, res *resource.Resource, line string) []sdklog.Record {
	t.Helper()

	wrapped := &fakeLogExporter{}
	simple := sdklog.NewSimpleProcessor(wrapped)
	logProvider := sdklog.NewLoggerProvider(
		sdklog.WithResource(res),
		sdklog.WithProcessor(traceRouteStamper{next: simple}),
	)
	// The stamper does not own simple, so the provider's Shutdown leaves it to the test.
	t.Cleanup(func() {
		require.NoError(t, logProvider.Shutdown(context.Background()))
		require.NoError(t, simple.Shutdown(context.Background()))
	})

	bridge := logger.NewOTelBridge(logProvider)
	require.NotNil(t, bridge)

	_, err := bridge.Write([]byte(line))
	require.NoError(t, err)
	require.NoError(t, logProvider.ForceFlush(context.Background()))

	var records []sdklog.Record
	for _, batch := range wrapped.batches {
		records = append(records, batch...)
	}
	return records
}

// The composed invariant behind the bridge's reserved-namespace remap (#915) after ADR-056:
// the bridge frees the reserved key, the caller's value survives under the app. prefix, and
// the framework's true identity reaches the backend on the resource block — not as a
// record-level duplicate.
func TestExportedRecordCarriesIdentityOnlyInResourceBlock(t *testing.T) {
	res := identityTestResource(t)

	records := exportThroughBridge(t, res, `{"level":"info","message":"m","service.name":"spoofed-svc"}`)
	require.NotEmpty(t, records)
	attrs := collectAttrs(&records[0])

	assert.NotContains(t, attrs, serviceNameKey,
		"service.name must not appear at record level: the bridge remapped the caller's value and the stamper never duplicates the resource's")

	require.Contains(t, attrs, attribute.Key("app.service.name"), "the caller's field must survive under the app. prefix")
	assert.Equal(t, attribute.StringValue("spoofed-svc"), attrs[attribute.Key("app.service.name")])

	recordRes := records[0].Resource()
	require.NotNil(t, recordRes)
	assert.Contains(t, recordRes.Attributes(), serviceNameKey.String("real-svc"),
		"the framework's true identity must still reach the backend on the resource block")
}

// TestExportedRecordCarriesNoIdentityDuplicates is the #914 regression pin: stamping
// the merged resource onto records again would put every identity key back on every record.
func TestExportedRecordCarriesNoIdentityDuplicates(t *testing.T) {
	res := identityTestResource(t)

	records := exportThroughBridge(t, res, `{"level":"info","message":"m"}`)
	require.NotEmpty(t, records)
	attrs := collectAttrs(&records[0])

	assert.Contains(t, attrs, attribute.Key(logTypeKey), "log.type is the one attribute the processor still stamps")
	for _, key := range identityResourceKeys {
		assert.NotContains(t, attrs, key,
			"%s must appear once per batch in ResourceLogs.resource, never as a record-level duplicate", key)
	}
}

// Drift guard: every identity key the real resource carries must be protected
// by the bridge's reserved-namespace guard. A new resource attribute added in
// createResource (or a semconv rename) that the bridge does not cover fails
// here instead of silently reopening the #915 shadowing hole.
func TestBridgeGuardCoversEveryResourceIdentityKey(t *testing.T) {
	res := identityTestResource(t)

	for _, kv := range res.Attributes() {
		key := string(kv.Key)
		t.Run(key, func(t *testing.T) {
			line := fmt.Sprintf(`{"level":"info","message":"m",%q:"spoofed"}`, key)
			records := exportThroughBridge(t, res, line)
			require.NotEmpty(t, records)
			attrs := collectAttrs(&records[0])

			assert.NotContains(t, attrs, kv.Key,
				"identity key %s appears at record level — either the bridge stopped reserving it or the stamper injects identity; extend the bridge's reserved namespaces or fix the stamper delta", key)

			remapped := attribute.Key("app." + key)
			require.Contains(t, attrs, remapped,
				"the caller's value for %s must be preserved under the app. prefix, not dropped", key)
			assert.Equal(t, attribute.StringValue("spoofed"), attrs[remapped])

			recordRes := records[0].Resource()
			require.NotNil(t, recordRes)
			assert.Contains(t, recordRes.Attributes(), kv,
				"the real value for %s must still reach the backend on the resource block", key)
		})
	}
}
