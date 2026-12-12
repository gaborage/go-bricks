package database

import (
	"errors"
	"fmt"
	"slices"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/database/internal/tracking"
	"github.com/gaborage/go-bricks/database/oracle"
	"github.com/gaborage/go-bricks/database/postgresql"
	"github.com/gaborage/go-bricks/internal/saferender"
	"github.com/gaborage/go-bricks/logger"
)

// NewConnection creates a tracked database connection based on the provided configuration.
//
// It initializes a concrete driver connection for the configured database type, wraps it with
// performance/tracing tracking, and attaches server metadata (host, port and an OTel namespace)
// to the tracking wrapper when available.
//
// Errors are returned if cfg is nil, cfg.Type is not supported (supported: "postgresql", "oracle"),
// or if the underlying driver initialization fails.
//
// Every unrecognized type is an error here, including the empty string. Classifying a
// database as intentionally absent is a config-layer verdict, made by the resolver that
// knows WHICH database it is resolving (config.TenantStore.DBConfig) — the factory sees
// no key, so it cannot tell a deliberately database-free service from a half-provisioned
// tenant, where absence is never legitimate. See ADR-047.
func NewConnection(cfg *config.DatabaseConfig, log logger.Logger) (Interface, error) {
	if cfg == nil {
		return nil, errors.New("database configuration is nil")
	}

	var conn Interface
	var err error

	switch cfg.Type {
	case PostgreSQL:
		conn, err = postgresql.NewConnection(cfg, log)
	case Oracle:
		conn, err = oracle.NewConnection(cfg, log)
	default:
		return nil, fmt.Errorf("unsupported database type: %q (supported: postgresql, oracle)", saferender.PlainToken(cfg.Type))
	}

	if err != nil {
		return nil, err
	}

	trackedConn := tracking.NewConnection(conn, log, cfg)

	// Set server metadata for OTel attributes based on database type
	var namespace string
	switch cfg.Type {
	case PostgreSQL:
		namespace = tracking.BuildPostgreSQLNamespace(cfg.Database, cfg.PostgreSQL.Schema)
	case Oracle:
		namespace = tracking.BuildOracleNamespace(cfg.Oracle.Service.Name, cfg.Oracle.Service.SID, cfg.Database)
	}

	if tc, ok := trackedConn.(*tracking.Connection); ok {
		tc.SetServerInfo(cfg.Host, cfg.Port, namespace)
	}

	return trackedConn, nil
}

// ValidateDatabaseType reports an error when dbType is not among the supported database types.
func ValidateDatabaseType(dbType string) error {
	supportedTypes := GetSupportedDatabaseTypes()
	if !slices.Contains(supportedTypes, dbType) {
		return fmt.Errorf("unsupported database type: %q (supported: %v)", saferender.PlainToken(dbType), supportedTypes)
	}
	return nil
}

// GetSupportedDatabaseTypes returns a list of supported database types
func GetSupportedDatabaseTypes() []string {
	return []string{PostgreSQL, Oracle}
}
