//go:build integration

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"

	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/messaging"
	"github.com/gaborage/go-bricks/observability"
	obtest "github.com/gaborage/go-bricks/observability/testing"
	"github.com/gaborage/go-bricks/server"
)

const (
	correlationQueue     = "correlation.e2e"
	correlationEventType = "CorrelationProbe"
	correlationRoute     = "/correlation"
	correlationDeadline  = 30 * time.Second
	consumedOKMsg        = "Message processed successfully"
	consumedFailedMsg    = "Message processing failed - discarding without requeue"
)

type correlationEvent struct {
	Fail bool `json:"fail"`
}

// correlationModule publishes one event per request through deps.Messaging and consumes it on
// the classic lane. Fail makes both the HTTP handler and the message handler return an error.
type correlationModule struct {
	messaging func(context.Context) (messaging.AMQPClient, error)
	pub       *messaging.Publisher[correlationEvent]
}

func (m *correlationModule) Name() string    { return "correlation-e2e" }
func (m *correlationModule) Shutdown() error { return nil }

func (m *correlationModule) Init(deps *ModuleDeps) error {
	m.messaging = deps.Messaging
	return nil
}

func (m *correlationModule) DeclareMessaging(decls *messaging.Declarations) {
	queue := decls.DeclareQueue(correlationQueue)
	m.pub = messaging.DeclareTypedPublisher[correlationEvent](decls, &messaging.PublisherOptions{
		Exchange: "", RoutingKey: queue.Name, EventType: correlationEventType,
	})
	decls.DeclareConsumer(&messaging.ConsumerOptions{
		Queue: queue.Name, Consumer: "correlation-e2e", EventType: correlationEventType, Handler: correlationHandler{},
	}, nil)
}

func (m *correlationModule) RegisterRoutes(hr *server.HandlerRegistry, r server.RouteRegistrar) {
	server.POST(hr, r, correlationRoute, m.publish)
}

func (m *correlationModule) publish(req correlationEvent, ctx server.HandlerContext) (server.Result[correlationEvent], server.IAPIError) {
	rctx := ctx.RequestContext()
	client, err := m.messaging(rctx)
	if err == nil {
		err = m.pub.Publish(rctx, client, req)
	}
	if err != nil || req.Fail {
		return server.Result[correlationEvent]{}, server.NewInternalServerError("correlation handler failed")
	}
	return server.Accepted(req), nil
}

type correlationHandler struct{}

func (correlationHandler) EventType() string { return correlationEventType }

func (correlationHandler) Handle(_ context.Context, d *amqp.Delivery) error {
	var evt correlationEvent
	if err := json.Unmarshal(d.Body, &evt); err != nil {
		return err
	}
	if evt.Fail {
		return errors.New("correlation consumer failed")
	}
	return nil
}

// attrExporter keeps each exported record as its body plus attributes rendered to strings,
// copied inside Export because the SDK reuses a record after Export returns.
type attrExporter struct {
	mu      sync.Mutex
	records []map[string]string
}

func (e *attrExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range records {
		rec := map[string]string{"body": records[i].Body().AsString()}
		records[i].WalkAttributes(func(kv attribute.KeyValue) bool {
			rec[string(kv.Key)] = kv.Value.String()
			return true
		})
		e.records = append(e.records, rec)
	}
	return nil
}

func (e *attrExporter) Shutdown(context.Context) error   { return nil }
func (e *attrExporter) ForceFlush(context.Context) error { return nil }

// matching returns the records carrying correlation id that satisfy match.
func (e *attrExporter) matching(id string, match func(map[string]string) bool) []map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []map[string]string
	for _, rec := range e.records {
		if rec[logger.FieldCorrelationID] == id && match(rec) {
			out = append(out, rec)
		}
	}
	return out
}

// httpActionRecord is the request's action record: log.type=action plus the route. Startup
// lines are stamped action too but carry neither the route nor a correlation id.
func httpActionRecord(rec map[string]string) bool {
	return rec["log.type"] == "action" && rec["http.route"] == correlationRoute
}

func consumerRecord(body string) func(map[string]string) bool {
	return func(rec map[string]string) bool {
		return rec["log.type"] == "action" && rec["action"] == "consume:"+correlationQueue && rec["body"] == body
	}
}

// startCorrelationApp runs a real App against the shared broker, with its logger exporting to
// the returned exporter. The provider routes records through NewDualModeLogProcessor with a 0
// trace sampling rate, so an INFO record survives only on the action route, as in production.
func startCorrelationApp(t *testing.T) (exporter *attrExporter, url string) {
	t.Helper()
	broker := pkgBroker.Get(t)
	server.DefaultRouteRegistry.Clear()
	t.Cleanup(server.DefaultRouteRegistry.Clear)
	// A seam-injected provider skips global registration, so the server and delivery
	// tracers need a real global provider of their own.
	obtest.InstallTestTraceProvider(t)

	exporter = &attrExporter{}
	lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(observability.NewDualModeLogProcessor(
		sdklog.NewSimpleProcessor(exporter), sdklog.NewSimpleProcessor(exporter), 0)))
	t.Cleanup(func() { _ = lp.Shutdown(context.Background()) })

	cfg := loadConfigFromYAML(t, fmt.Sprintf(`
app: {name: correlation-e2e, version: 1.0.0, env: development}
server: {host: 127.0.0.1, port: %d}
messaging: {broker: {url: %q}}
log: {level: info}
observability: {enabled: true, service: {name: correlation-e2e}}
`, testutil.ReserveFreePort(t), broker.BrokerURL()))
	sig := newQuitSignalHandler()
	a, _, err := bootstrappedBuilder(t, cfg, &Options{SignalHandler: sig}, &testObservabilityProvider{loggerProvider: lp}).
		ResolveDependencies().CreateApp().InitializeRegistry().ConfigureRuntimeHelpers().
		CreateHealthProbes().RegisterClosers().RegisterReadyHandler().Build()
	require.NoError(t, err)

	// Build has started resources, so the App is shut down from here on: directly while Run
	// never started, through Run's signal while it runs, not at all once Run returned after
	// registering its signal handler (every exit past that point runs Shutdown), and directly once
	// Run returned without registering it: a runtime-preparation failure (consumer startup, for
	// one) returns before the handler and without Shutdown.
	var done <-chan error
	returned := make(chan struct{})
	var runErr error
	t.Cleanup(func() {
		shutDown := func() {
			ctx, cancel := context.WithTimeout(context.Background(), correlationDeadline)
			defer cancel()
			assert.NoError(t, a.Shutdown(ctx))
		}
		if done == nil {
			shutDown()
			return
		}
		// Run may still be preparing, so wait for whichever comes first: the registration (signal
		// it; Run's quit channel is buffered, so the send never blocks) or its return.
		select {
		case <-returned:
		case quit := <-sig.registered:
			quit <- os.Interrupt
			assert.NoError(t, awaitRunWithin(t, done, correlationDeadline))
			return
		case <-time.After(correlationDeadline):
			t.Error("Run neither registered its signal handler nor returned")
			return
		}
		assert.NoError(t, runErr, "Run returned before shutdown was requested")
		select {
		case <-sig.registered:
		default:
			shutDown()
		}
	})
	require.NoError(t, a.RegisterModule(&correlationModule{}))

	srv, ok := a.server.(*server.Server)
	require.True(t, ok, "the App must build the real server")
	// returned closes before the result is sent, so a cleanup that runs after a reader took the
	// result still sees that Run has returned.
	runDone := make(chan error, 1)
	go func() {
		runErr = a.Run()
		close(returned)
		runDone <- runErr
		close(runDone)
	}()
	done = runDone
	awaitReadyCommitOrExit(t, srv, done, correlationDeadline)

	return exporter, "http://" + srv.BoundAddr().String() + correlationRoute
}

// postProbe sends one probe request and returns the response's status and request id.
func postProbe(t *testing.T, client *http.Client, url, requestID string, fail bool) (status int, id string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(fmt.Sprintf(`{"fail":%t}`, fail)))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if requestID != "" {
		req.Header.Set("X-Request-ID", requestID)
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return resp.StatusCode, resp.Header.Get("X-Request-ID")
}

// TestCorrelationIDReachesConsumedMessageActionRecord proves end to end, through a real App, a
// real listener and a real broker, that the request id lands as correlation_id on both the
// HTTP request's action record and the consumed message's action record that reached the log
// exporter. The managers log through the exporting logger (ADR-194); with the stdout-only
// logger the consumer's record never reaches the exporter.
func TestCorrelationIDReachesConsumedMessageActionRecord(t *testing.T) {
	exporter, url := startCorrelationApp(t)
	client := probeRunClient()

	// The publisher dials the broker on first use, which can push that request past the
	// server's 1s slow-request threshold and stamp its result_code WARN, so one warm-up
	// request pays the dial before the cases assert their result codes.
	status, _ := postProbe(t, client, url, "", false)
	require.Equal(t, http.StatusAccepted, status, "the warm-up request must succeed")

	tests := []struct {
		name         string
		requestID    string
		fail         bool
		wantStatus   int
		wantConsumed string
		wantResult   string
	}{
		{name: "request_id_header", requestID: "e2e-run-0001", wantStatus: http.StatusAccepted, wantConsumed: consumedOKMsg, wantResult: "INFO"},
		{name: "generated_request_id", wantStatus: http.StatusAccepted, wantConsumed: consumedOKMsg, wantResult: "INFO"},
		{name: "handler_error", requestID: "e2e-run-0003", fail: true, wantStatus: http.StatusInternalServerError, wantConsumed: consumedFailedMsg, wantResult: "ERROR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, id := postProbe(t, client, url, tt.requestID, tt.fail)
			require.Equal(t, tt.wantStatus, status)
			if tt.requestID != "" {
				require.Equal(t, tt.requestID, id, "the response must echo the caller's request id")
			}
			require.NotEmpty(t, id, "the response must carry the request id")

			consumed := consumerRecord(tt.wantConsumed)
			require.Eventually(t, func() bool {
				return len(exporter.matching(id, consumed)) > 0 && len(exporter.matching(id, httpActionRecord)) > 0
			}, correlationDeadline, 50*time.Millisecond,
				"the HTTP and %q action records with correlation_id=%s never both reached the log exporter", tt.wantConsumed, id)

			consumerRecs := exporter.matching(id, consumed)
			require.Len(t, consumerRecs, 1, "one action record per consumed message")
			assert.Equal(t, tt.wantResult, consumerRecs[0]["result_code"])

			httpRecs := exporter.matching(id, httpActionRecord)
			require.Len(t, httpRecs, 1, "one action record per request")
			if tt.fail {
				assert.Equal(t, tt.wantResult, httpRecs[0]["result_code"])
			} else {
				// A successful request slower than the access logger's fixed 1s threshold is
				// recorded as WARN; on a loaded host that is latency, not a correlation failure.
				assert.Contains(t, []any{tt.wantResult, "WARN"}, httpRecs[0]["result_code"])
			}
			assert.Equal(t, id, httpRecs[0]["request_id"])
		})
	}
}
