package app

import (
	"context"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/messaging"
	"github.com/gaborage/go-bricks/server"
)

const plantedSecret = "planted-secret-7f3a"

// writerModule runs write on the shared deps in Init.
type writerModule struct {
	name  string
	write func(*ModuleDeps)
}

func (m *writerModule) Name() string { return m.name }
func (m *writerModule) Init(deps *ModuleDeps) error {
	m.write(deps)
	return nil
}
func (*writerModule) Shutdown() error { return nil }

func guardedDeps() *ModuleDeps {
	cfg := defaultTestConfig()
	cfg.KeyStore.Keys = map[string]config.KeyPairConfig{"signing": {}}
	return &ModuleDeps{
		Logger: &recLogger{}, Config: cfg, MeterProvider: metricnoop.NewMeterProvider(),
		Tracer: tracenoop.NewTracerProvider().Tracer(""), KeyStore: namedKeyStore("wired"), DBConfigured: true,
	}
}

func TestRegisterRefusesAWriteToTheSharedDeps(t *testing.T) {
	cases := []struct {
		name  string
		write func(*ModuleDeps)
		want  []string
	}{
		{name: "keystore_map_entry", want: []string{`config section "keystore"`}, write: func(d *ModuleDeps) {
			pair := d.Config.KeyStore.Keys["signing"]
			pair.Secret = config.KeySourceConfig{Value: plantedSecret}
			d.Config.KeyStore.Keys["signing"] = pair
		}},
		{name: "database_host", want: []string{`config section "database"`}, write: func(d *ModuleDeps) { d.Config.Database.Host = plantedSecret }},
		{name: "keystore_field", want: []string{"ModuleDeps.KeyStore"}, write: func(d *ModuleDeps) { d.KeyStore = namedKeyStore("swapped") }},
		{name: "meter_provider_nil", want: []string{"ModuleDeps.MeterProvider"}, write: func(d *ModuleDeps) { d.MeterProvider = nil }},
		{name: "nil_field_set", want: []string{"ModuleDeps.Scheduler"}, write: func(d *ModuleDeps) { d.Scheduler = &MockSchedulerModule{} }},
		{name: "flag", want: []string{"ModuleDeps.DBConfigured"}, write: func(d *ModuleDeps) { d.DBConfigured = false }},
		{name: "config_pointer", want: []string{"ModuleDeps.Config"}, write: func(d *ModuleDeps) {
			cp := *d.Config
			d.Config = &cp
		}},
		{name: "several", want: []string{"ModuleDeps.Tracer", `config section "app", config section "auth"`}, write: func(d *ModuleDeps) {
			d.Tracer = nil
			d.Config.App.Name = plantedSecret
			d.Config.Auth.JWT.Issuer = plantedSecret
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registry := NewModuleRegistry(guardedDeps())

			err := registry.Register(&writerModule{name: "writer", write: tc.write})

			require.Error(t, err)
			for _, want := range append(tc.want, `after Init of module "writer"`) {
				assert.Contains(t, err.Error(), want)
			}
			assert.NotContains(t, err.Error(), plantedSecret)
			assert.Empty(t, registry.modules)
			assert.Error(t, registry.Register(&minimalModule{name: "next"}), "an ignored refusal does not clear the write")
		})
	}
}

// TestEveryModuleDepsFieldIsComparedOrNamed fails on a new field the comparison would pass
// over: a func always matches, and a pointer or struct is compared shallowly.
func TestEveryModuleDepsFieldIsComparedOrNamed(t *testing.T) {
	uncompared := []string{"DB", "DBByName", "Messaging", "Cache"}
	for _, field := range reflect.VisibleFields(reflect.TypeFor[ModuleDeps]()) {
		switch {
		case field.Type.Kind() == reflect.Interface, field.Type.Kind() == reflect.Bool:
		case field.Type == reflect.TypeFor[*config.Config](): // its sections are fingerprinted
		case field.Type.Kind() == reflect.Func:
			assert.Contains(t, uncompared, field.Name, "a func field is not compared: add it to ADR-205's limits")
		default:
			t.Errorf("ModuleDeps.%s is a %s: teach sameDependency to compare it", field.Name, field.Type)
		}
	}
}

// Another load carries the same sections but not the loaded tree the getters read.
func TestRegisterRefusesAReplacedConfigSource(t *testing.T) {
	cfg, err := config.Load()
	require.NoError(t, err)
	registry := NewModuleRegistry(&ModuleDeps{Logger: &recLogger{}, Config: cfg})
	require.NoError(t, registry.Register(&writerModule{name: "copier", write: func(d *ModuleDeps) {
		same := *d.Config
		*d.Config = same
	}}))

	err = registry.Register(&writerModule{name: "writer", write: func(d *ModuleDeps) {
		other, loadErr := config.Load()
		require.NoError(t, loadErr)
		*d.Config = *other
	}})

	require.EqualError(t, err, `module registry: shared dependencies changed: config source, `+
		`detected after Init of module "writer"; modules must not write to ModuleDeps or its Config`)
}

func TestRegisterExemptsItsOwnWiring(t *testing.T) {
	deps := guardedDeps()
	deps.KeyStore = nil
	registry := NewModuleRegistry(deps)
	for _, module := range []Module{
		&wiringModule{minimalModule: minimalModule{name: "providers"}},
		&minimalModule{name: "reader"},
	} {
		require.NoError(t, registry.Register(module))
	}
	assert.NotNil(t, deps.Scheduler)
	assert.NotNil(t, deps.Outbox)
	assert.NotNil(t, deps.Inbox)
	assert.NotNil(t, deps.KeyStore)
}

// wiringModule provides everything the registry wires.
type wiringModule struct {
	minimalModule
	JobRegistrar
}

type wiredOutbox struct{ OutboxPublisher }

func (*wiringModule) OutboxPublisher() OutboxPublisher { return &wiredOutbox{} }
func (*wiringModule) InboxProcessor() InboxProcessor   { return stubInboxProcessor{} }
func (*wiringModule) KeyStore() KeyStore               { return namedKeyStore("wired") }

func TestRegisterAcceptsHandBuiltDepsWithoutConfig(t *testing.T) {
	registry := NewModuleRegistry(&ModuleDeps{Logger: &recLogger{}})
	require.NoError(t, registry.Register(&minimalModule{name: "reader"}))
	err := registry.Register(&writerModule{name: "writer", write: func(d *ModuleDeps) { d.Config = &config.Config{} }})
	require.ErrorContains(t, err, "ModuleDeps.Config")
}

type valueMeter struct {
	metric.MeterProvider
	id int
}

type uncomparableMeter struct {
	metric.MeterProvider
	_ []int
}

type wrappingMeter struct {
	metric.MeterProvider
	inner any
}

func TestChangedDepsFieldsComparesInterfacesByTypeThenValue(t *testing.T) {
	pointer := &valueMeter{}
	cases := []struct {
		name    string
		was, is metric.MeterProvider
		changed bool
	}{
		{name: "both_nil"},
		{name: "nil_to_value", is: valueMeter{}, changed: true},
		{name: "value_to_nil", was: valueMeter{}, changed: true},
		{name: "same_pointer", was: pointer, is: pointer},
		{name: "other_pointer", was: pointer, is: &valueMeter{}, changed: true},
		{name: "pointer_to_value", was: pointer, is: *pointer, changed: true},
		{name: "equal_values", was: metricnoop.NewMeterProvider(), is: metricnoop.NewMeterProvider()},
		{name: "unequal_values", was: valueMeter{id: 1}, is: valueMeter{id: 2}, changed: true},
		{name: "uncomparable_type", was: uncomparableMeter{}, is: uncomparableMeter{}},
		{name: "uncomparable_to_other_type", was: uncomparableMeter{}, is: valueMeter{}, changed: true},
		{name: "uncomparable_content", was: wrappingMeter{inner: []int{1}}, is: wrappingMeter{inner: 1}},
		{name: "comparable_to_uncomparable_content", was: wrappingMeter{inner: 1}, is: wrappingMeter{inner: []int{1}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := changedDepsFields(&ModuleDeps{MeterProvider: tc.was}, &ModuleDeps{MeterProvider: tc.is})
			if tc.changed {
				assert.Equal(t, []string{"ModuleDeps.MeterProvider"}, got)
			} else {
				assert.Empty(t, got)
			}
		})
	}
}

// phaseWriterModule runs write on the shared deps in the callback of one startup phase.
type phaseWriterModule struct {
	recordingModule
	deps  *ModuleDeps
	phase string
	write func(*ModuleDeps)
}

func (m *phaseWriterModule) Init(deps *ModuleDeps) error {
	m.deps = deps
	return nil
}

func (m *phaseWriterModule) in(phase string) {
	if m.phase == phase {
		m.write(m.deps)
	}
}

func (m *phaseWriterModule) DeclareMessaging(*messaging.Declarations) { m.in("DeclareMessaging") }

func (m *phaseWriterModule) RegisterJobs(JobRegistrar) error {
	m.in("RegisterJobs")
	return nil
}

func (m *phaseWriterModule) GlobalMiddleware() []server.MiddlewareFunc {
	m.in("GlobalMiddleware")
	return nil
}

func (m *phaseWriterModule) RegisterRoutes(*server.HandlerRegistry, server.RouteRegistrar) {
	m.in("RegisterRoutes")
}

var sharedDepsWrites = []struct {
	name, want string
	write      func(*ModuleDeps)
}{
	{name: "config", want: `config section "database"`, write: func(d *ModuleDeps) { d.Config.Database.Host = plantedSecret }},
	{name: "field", want: "ModuleDeps.MeterProvider", write: func(d *ModuleDeps) { d.MeterProvider = &valueMeter{} }},
}

// guardedApp is an App with a scheduler wired, whose slots record their start in started.
func guardedApp(t *testing.T, started *[]string) *App {
	t.Helper()
	a := newLifecycleCheckApp(t, &config.Config{App: config.AppConfig{Name: testApp, Env: "test", Version: "1.0.0"}})
	a.registry.deps.Scheduler = &MockSchedulerModule{}
	a.slots = []resourceSlot{&recordingSlot{sealedReadiness: sealedReadiness{kind: componentDatabase}, order: started}}
	a.judge = readinessJudge{slots: a.slots}
	return a
}

func TestPrepareRuntimeRefusesAWriteToTheSharedDepsInEachPhase(t *testing.T) {
	for _, phase := range []string{"DeclareMessaging", "RegisterJobs", "GlobalMiddleware", "RegisterRoutes"} {
		for _, tc := range sharedDepsWrites {
			t.Run(phase+"_"+tc.name, func(t *testing.T) {
				var started []string
				a := guardedApp(t, &started)
				require.NoError(t, a.RegisterModule(&phaseWriterModule{phase: phase, write: tc.write}))

				err := a.prepareRuntime(context.Background())

				require.ErrorContains(t, err, tc.want)
				assert.Contains(t, err.Error(), "after "+phase+` of module "recording"`)
				assert.NotContains(t, err.Error(), plantedSecret)
				if phase == "DeclareMessaging" {
					assert.Empty(t, started, "no connection is dialed")
				}
			})
		}
	}
}

func TestPrepareRuntimeRefusesAWriteMadeAfterTheLastRegister(t *testing.T) {
	for _, tc := range sharedDepsWrites {
		t.Run(tc.name, func(t *testing.T) {
			var started []string
			a := guardedApp(t, &started)
			module := &phaseWriterModule{}
			require.NoError(t, a.RegisterModule(module))
			tc.write(module.deps)

			err := a.prepareRuntime(context.Background())

			require.ErrorContains(t, err, tc.want)
			assert.Contains(t, err.Error(), "at the start of runtime preparation")
			assert.NotContains(t, err.Error(), "recording")
			assert.Nil(t, a.messagingDeclarations)
			assert.Empty(t, started)
		})
	}
}

// TestPrepareRuntimeRefusesAWriteFromThePostRegisterRoutesHook covers the last write before the
// listeners read their config.
func TestPrepareRuntimeRefusesAWriteFromThePostRegisterRoutesHook(t *testing.T) {
	for _, tc := range sharedDepsWrites {
		t.Run(tc.name, func(t *testing.T) {
			var started []string
			a := guardedApp(t, &started)
			module := &phaseWriterModule{}
			require.NoError(t, a.RegisterModule(module))
			a.postRegisterRoutes = func([]server.RouteDescriptor) error {
				tc.write(module.deps)
				return nil
			}

			err := a.prepareRuntime(context.Background())

			require.ErrorContains(t, err, tc.want)
			assert.Contains(t, err.Error(), "at the end of runtime preparation")
		})
	}
}

// TestRegistryDoorsWithoutAnErrorPanicOnAWrite covers a registry driven without an App.
func TestRegistryDoorsWithoutAnErrorPanicOnAWrite(t *testing.T) {
	doors := map[string]func(*ModuleRegistry){
		"GlobalMiddleware": func(r *ModuleRegistry) { r.CollectGlobalMiddleware() },
		"RegisterRoutes":   func(r *ModuleRegistry) { r.RegisterRoutes(&stampingRegistrar{}) },
	}
	for phase, door := range doors {
		t.Run(phase, func(t *testing.T) {
			registry := NewModuleRegistry(guardedDeps())
			require.NoError(t, registry.Register(&phaseWriterModule{phase: phase, write: func(d *ModuleDeps) { d.Tracer = nil }}))
			assert.PanicsWithValue(t, "module registry: shared dependencies changed: ModuleDeps.Tracer, detected after "+phase+
				` of module "recording"; modules must not write to ModuleDeps or its Config`, func() { door(registry) })
		})
	}
}
