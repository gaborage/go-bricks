# Testing Guide for Go-Bricks

This guide provides comprehensive information on testing applications built with the go-bricks framework, including mock usage, testing patterns, and best practices.

## Table of Contents

1. [Overview](#overview)
2. [Testing Package Structure](#testing-package-structure)
3. [Database Testing](#database-testing)
4. [Messaging Testing](#messaging-testing)
5. [Module Testing](#module-testing)
6. [Best Practices](#best-practices)
7. [Migration Guide](#migration-guide)

## Overview

Go-bricks provides a comprehensive testing framework that includes:

- **Mocks**: Testify-based mock implementations of the database and messaging interfaces
- **Fixtures**: Pre-configured database mocks and result builders
- **Demo Repository**: Real-world testing patterns and integration examples in [go-bricks-demo-project](https://github.com/gaborage/go-bricks-demo-project)

The testing utilities are designed to make testing go-bricks applications straightforward and consistent.

## Testing Package Structure

```text
github.com/gaborage/go-bricks/testing/
├── mocks/           # Mock implementations
│   ├── database.go      # Database interface mocks
│   ├── transaction.go   # Transaction interface mocks
│   ├── messaging.go     # Messaging client mocks
│   ├── amqp.go          # AMQP client mocks
│   └── query_builder.go # Query builder interface mocks
├── fixtures/        # Helper functions and pre-configured mocks
│   └── database.go      # Database fixtures and builders
└── containers/      # Testcontainers helpers (integration tests)
    ├── docker.go        # Docker availability detection
    ├── postgresql.go    # PostgreSQL container
    ├── oracle.go        # Oracle container
    ├── rabbitmq.go      # RabbitMQ container
    └── redis.go         # Redis container
```

## Database Testing

### Basic Mock Usage

```go
import (
    "context"
    "testing"

    "github.com/stretchr/testify/assert"
    "github.com/stretchr/testify/mock"

    "github.com/gaborage/go-bricks/testing/mocks"
    "github.com/gaborage/go-bricks/testing/fixtures"
)

func TestUserService_GetUser(t *testing.T) {
    // Create a mock database
    mockDB := &mocks.MockDatabase{}

    // Set up expectations
    expectedRows := fixtures.NewMockRows(
        []string{"id", "name", "email"},
        [][]any{
            {1, "John Doe", "john@example.com"},
        },
    )
    mockDB.ExpectQuery("SELECT * FROM users WHERE id = ?", expectedRows, nil)

    // Test your service
    service := NewUserService(mockDB)
    user, err := service.GetUser(context.Background(), 1)

    // Assertions
    assert.NoError(t, err)
    assert.Equal(t, "John Doe", user.Name)
    mockDB.AssertExpectations(t)
}
```

`ExpectQuery` and `ExpectExec`, on `MockDatabase` and `MockTx` alike, match the exact SQL text and
exactly one bound argument. For any other number of arguments, call `On` with one
`mock.Anything` (from `github.com/stretchr/testify/mock`) per argument, after the context and the SQL.

### Using Database Fixtures

```go
func TestUserService_HealthyDatabase(t *testing.T) {
    // Use a pre-configured healthy database
    mockDB := fixtures.NewHealthyDatabase()

    service := NewUserService(mockDB)
    err := service.CheckHealth(context.Background())

    assert.NoError(t, err)
}

func TestUserService_FailingDatabase(t *testing.T) {
    mockDB := &mocks.MockDatabase{}
    mockDB.ExpectHealthCheck(false)

    service := NewUserService(mockDB)
    err := service.CheckHealth(context.Background())

    assert.Error(t, err)
}
```

### Transaction Testing

```go
func TestUserService_CreateUser(t *testing.T) {
    mockDB := &mocks.MockDatabase{}
    mockTx := fixtures.NewSuccessfulTransaction()

    // Expect transaction to be started
    mockDB.ExpectTransaction(mockTx, nil)

    // Expect operations within transaction
    result := fixtures.NewMockResult(1, 1) // lastInsertId=1, rowsAffected=1
    const insert = "INSERT INTO users (name, email) VALUES ($1, $2)"
    mockTx.On("Exec", mock.Anything, insert, mock.Anything, mock.Anything).Return(result, nil)

    service := NewUserService(mockDB)
    user, err := service.CreateUser(context.Background(), "John", "john@example.com")

    assert.NoError(t, err)
    assert.Equal(t, int64(1), user.ID)
    mockDB.AssertExpectations(t)
    mockTx.AssertExpectations(t)
}
```

`NewSuccessfulTransaction` expects `Commit` alone. If the service defers `tx.Rollback(ctx)`, add
`mockTx.ExpectRollback(sql.ErrTxDone)`, or the unexpected call panics.

### Database-Specific Testing

```go
func TestUserServicePostgreSQL(t *testing.T) {
    mockDB := &mocks.MockDatabase{}
    mockDB.ExpectDatabaseType(database.PostgreSQL)

    // PostgreSQL-specific behavior testing
    service := NewUserService(mockDB)
    assert.Equal(t, database.PostgreSQL, service.GetDatabaseType())
}
```

Use `database.Oracle` for the Oracle case.

## Messaging Testing

### Testing a Publish

No exported client publishes bytes, so assert on the typed publisher. The service stores it as a
`messaging.EventPublisher[T]`, and the test injects `CapturePublisher[T]` from
`github.com/gaborage/go-bricks/messaging/testing`:

```go
func TestEventServicePublishEvent(t *testing.T) {
    capture := messagingtesting.NewCapturePublisher[UserCreated]()

    service := NewEventService(capture)
    err := service.PublishUserCreated(context.Background(), 1)

    assert.NoError(t, err)
    evt, ok := capture.Last()
    require.True(t, ok)
    assert.Equal(t, 1, evt.UserID)
}
```

### Message Simulation

```go
func TestSimulatedMessageReachesConsumer(t *testing.T) {
    mockClient := mocks.NewMockAMQPClient()
    mockClient.ExpectConsumeFromQueueAny(nil)

    const queue = "user.notifications"
    deliveries, err := mockClient.ConsumeFromQueue(context.Background(), messaging.ConsumeOptions{Queue: queue})
    require.NoError(t, err)

    mockClient.SimulateMessage(queue, []byte(`{"event": "user.created", "user_id": 1}`))

    first := <-deliveries
    assert.JSONEq(t, `{"event": "user.created", "user_id": 1}`, string(first.Body))
    // ... your test logic here
}
```

### AMQP Infrastructure Testing

```go
func TestModuleDeclareMessaging(t *testing.T) {
    // DeclareMessaging only populates a *messaging.Declarations value. Validate it as
    // startup does, then replay it into a registry to read back what was declared.
    module := &UserModule{}
    decls := messaging.NewDeclarations()
    module.DeclareMessaging(decls)
    require.NoError(t, decls.Validate())

    registry := messaging.NewRegistry(mocks.NewMockAMQPClient(), logger.New("info", true))
    require.NoError(t, decls.ReplayToRegistry(registry))

    assert.Contains(t, registry.Exchanges(), "user.events")
    assert.Contains(t, registry.Queues(), "user.notifications")
}
```

**Don't call `AssertExpectations` on `NewHealthyDatabase`.** It registers Health, DatabaseType and
Stats with no `.Maybe()`, so testify fails every expectation your test doesn't happen to exercise.
To verify calls, build a bare `&mocks.MockDatabase{}` and set the expectations you want.

### Testing Message Handlers

```go
func TestUserMessageHandler_HandleUserCreated(t *testing.T) {
    handler := &UserMessageHandler{}

    // amqp is github.com/rabbitmq/amqp091-go
    delivery := &amqp.Delivery{
        ContentType: "application/json",
        Body:        []byte(`{"event": "user.created", "user_id": 1, "user_name": "John Doe"}`),
    }

    err := handler.Handle(context.Background(), delivery)

    assert.NoError(t, err)
    // Assert side effects of message processing
}
```

### Failure Scenarios

```go
func TestEventServicePublishFailure(t *testing.T) {
    capture := messagingtesting.NewCapturePublisher[UserCreated]()
    service := NewEventService(capture)
    assert.NoError(t, service.PublishUserCreated(context.Background(), 1))

    // Every later publish fails; the attempt is still recorded
    capture.Fail(errors.New("broker unavailable"))

    assert.Error(t, service.PublishUserCreated(context.Background(), 2))
    assert.Len(t, capture.Events(), 2)
}
```

## Module Testing

### Complete Module Testing

```go
func TestUserModule_Integration(t *testing.T) {
    // Set up mocks
    mockDB := fixtures.NewHealthyDatabase()
    mockMessaging := mocks.NewMockAMQPClient()
    mockLogger := logger.New("info", true) // Use a real logger (no framework logger mock exists)
    mockConfig := &config.Config{}         // Use real config or mock

    // Create module dependencies. DB and Messaging are accessor functions
    // (tenant-aware), so wrap the mocks in closures rather than assigning directly.
    deps := &app.ModuleDeps{
        DB:        func(context.Context) (database.Interface, error) { return mockDB, nil },
        Messaging: func(context.Context) (messaging.AMQPClient, error) { return mockMessaging, nil },
        Logger:    mockLogger,
        Config:    mockConfig,
    }

    // Initialize module
    module := &UserModule{}
    err := module.Init(deps)
    assert.NoError(t, err)

    // Test route registration. NewHandlerRegistry needs a *config.Config, and
    // RegisterRoutes takes a server.RouteRegistrar (from srv.ModuleGroup()) — the
    // raw HTTP engine is never exposed to modules.
    srv := server.New(mockConfig, mockLogger)
    hr := server.NewHandlerRegistry(mockConfig)
    module.RegisterRoutes(hr, srv.ModuleGroup())

    // Test messaging registration (replay pattern as above).
    decls := messaging.NewDeclarations()
    module.DeclareMessaging(decls)
    registry := messaging.NewRegistry(mockMessaging, mockLogger)
    require.NoError(t, decls.ReplayToRegistry(registry))

    // Verify registrations
    assert.NotEmpty(t, registry.Exchanges())

    // Test cleanup
    err = module.Shutdown()
    assert.NoError(t, err)

    // No AssertExpectations here: NewHealthyDatabase registers Health, DatabaseType and
    // Stats with no .Maybe(), so asserting it fails for every call this example does not make.
}
```

### HTTP Handler Testing

```go
func TestUserHandlerGetUser(t *testing.T) {
    rows := fixtures.NewMockRows(
        []string{"id", "name", "email"},
        [][]any{{1, "John Doe", "john@example.com"}},
    )
    mockDB := &mocks.MockDatabase{}
    mockDB.ExpectQuery("SELECT * FROM users WHERE id = ?", rows, nil)

    cfg := &config.Config{}
    handler := &UserHandler{db: mockDB}

    // Create test request. NewHandlerContextForTest builds a server.HandlerContext
    // backed by a real (server-internal) echo context — tests never touch echo.
    // Nothing is routed here, so this example drives the handler through the query
    // string; for a handler that reads path params, inject them with
    // ctx.SetPathParams([]server.PathParam{{Name: "id", Value: "1"}}).
    req := httptest.NewRequest(http.MethodGet, "/users?id=1", nil)
    rec := httptest.NewRecorder()
    ctx := server.NewHandlerContextForTest(rec, req, cfg)

    // Execute handler (GetUser is now a server.Handler: func(server.HandlerContext) error)
    err := handler.GetUser(ctx)
    assert.NoError(t, err)

    // Verify response
    assert.Equal(t, http.StatusOK, rec.Code)
    assert.Contains(t, rec.Body.String(), "John Doe")
}
```

## Best Practices

### 1. Use Fixtures for Common Scenarios

```go
// Good: Use fixtures for common scenarios
mockDB := fixtures.NewHealthyDatabase()

// Less ideal: Set up every expectation manually
mockDB := &mocks.MockDatabase{}
mockDB.On("Health", mock.Anything).Return(nil)
mockDB.On("DatabaseType").Return("mock")
// ... many more setup calls
```

### 2. Test Both Success and Failure Paths

```go
func TestUserService_GetUser(t *testing.T) {
    t.Run("success", func(t *testing.T) {
        mockDB := fixtures.NewHealthyDatabase()
        // ... test success case
    })

    t.Run("database_failure", func(t *testing.T) {
        mockDB := &mocks.MockDatabase{}
        mockDB.ExpectQuery("SELECT * FROM users", nil, sql.ErrConnDone)
        // ... test failure case
    })

    t.Run("user_not_found", func(t *testing.T) {
        mockDB := fixtures.NewHealthyDatabase()
        mockDB.ExpectQuery("SELECT * FROM users", nil, sql.ErrNoRows)
        // ... test not found case
    })
}
```

### 3. Assert Mock Expectations

Always call `AssertExpectations(t)` to verify that all expected calls were made:

```go
func TestExample(t *testing.T) {
    mockDB := &mocks.MockDatabase{}
    // ... set up expectations and test

    mockDB.AssertExpectations(t) // This is important!
}
```

### 4. Use Context in Tests

Always use context in your tests, even if it's just `context.Background()`:

```go
func TestExample(t *testing.T) {
    ctx := context.Background()
    result, err := service.DoSomething(ctx)
    // ...
}
```

### 5. Test Configuration Injection

`config.Config` has no runtime `Set` method — supply test values through a
source the loader reads (an env var or a test YAML) before calling `config.Load`:

```go
func TestService_ConfigInjection(t *testing.T) {
    // Provide the value via an env var the loader reads (CUSTOM_SERVICE_TIMEOUT
    // maps to the config key "custom.service.timeout").
    t.Setenv("CUSTOM_SERVICE_TIMEOUT", "30s")

    cfg, err := config.Load()
    require.NoError(t, err)

    deps := &app.ModuleDeps{Config: cfg}

    service := &MyService{}
    err = service.Init(deps) // This should inject config
    assert.NoError(t, err)

    assert.Equal(t, 30*time.Second, service.config.Timeout)
}
```

## Migration Guide

### From Internal Mocks to Framework Mocks

If you're currently using internal mock implementations, here's how to migrate:

**Before (internal mocks):**

```go
type MockDB struct {
    // custom implementation
}

func TestExample(t *testing.T) {
    mockDB := &MockDB{}
    // custom setup
}
```

**After (framework mocks):**

```go
import "github.com/gaborage/go-bricks/testing/mocks"

func TestExample(t *testing.T) {
    mockDB := &mocks.MockDatabase{}
    mockDB.ExpectHealthCheck(true)
}
```

### From sqlmock to Framework Database Mocks

**Before (sqlmock):**

```go
db, mock, err := sqlmock.New()
require.NoError(t, err)

rows := sqlmock.NewRows([]string{"id", "name"}).AddRow(1, "John")
mock.ExpectQuery("SELECT").WillReturnRows(rows)
```

**After (framework mocks):**

```go
mockDB := &mocks.MockDatabase{}
rows := fixtures.NewMockRows([]string{"id", "name"}, [][]any{{1, "John"}})
mockDB.ExpectQuery("SELECT id, name FROM users WHERE id = $1", rows, nil)
```

sqlmock treats the query as a regular expression. `ExpectQuery` compares the whole text and expects one bound argument.

### Updating Test Dependencies

Update your `go.mod` to include the testing package:

```go
// go.mod
require (
    github.com/gaborage/go-bricks v1.x.x
    github.com/stretchr/testify v1.x.x
)
```

Update your imports:

```go
import (
    "github.com/gaborage/go-bricks/testing/mocks"
    "github.com/gaborage/go-bricks/testing/fixtures"
)
```

## Examples

For more comprehensive examples, see the [go-bricks-demo-project](https://github.com/gaborage/go-bricks-demo-project) repository which contains:

- Complete module testing examples, in `*_test.go` files beside the code under `internal/modules/` and `cmd/`
- Integration test patterns
- HTTP handler testing
- Message handler testing
- Configuration testing
- Error scenario testing

## Troubleshooting

### Common Issues

1. **Mock expectations not met**: Always call `AssertExpectations(t)` and check that your test actually calls the expected methods.

2. **Interface compatibility**: Ensure your mocks implement the correct interfaces by checking compilation errors.

3. **Context handling**: Make sure you're passing context consistently in both your code and tests.

4. **Resource cleanup**: Use `defer` statements or test teardown functions to clean up resources and close mocks properly.

### Getting Help

- Check the `*_test.go` files in the [go-bricks-demo-project](https://github.com/gaborage/go-bricks-demo-project)
- Review this documentation
- Look at existing tests in the framework for patterns
- Open an issue in the go-bricks repository for framework-specific questions
