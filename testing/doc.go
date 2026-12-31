// Package testing provides comprehensive testing utilities for the go-bricks framework.
//
// This package contains mocks and fixtures that enable developers to write
// effective unit and integration tests for applications built with go-bricks.
//
// # Mocks
//
// The mocks subpackage provides testify-based mock implementations of the
// framework interfaces a module calls:
//   - Database operations (database.Interface, database.Tx)
//   - Messaging operations (messaging.Client, messaging.AMQPClient)
//
// # Fixtures
//
// The fixtures subpackage provides helper functions and pre-configured mocks
// for database tests:
//   - A healthy database, and transactions that commit or fail
//   - SQL rows and result builders for consistent test data
//
// # Usage
//
// Import the specific subpackages you need:
//
//	import (
//		"github.com/gaborage/go-bricks/testing/mocks"
//		"github.com/gaborage/go-bricks/testing/fixtures"
//	)
//
// For comprehensive examples and usage patterns, see the go-bricks-demo-project
// repository (https://github.com/gaborage/go-bricks-demo-project) and TESTING.md documentation.
package testing
