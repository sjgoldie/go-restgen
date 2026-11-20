package datastore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/mssqldialect"

	apperrors "github.com/sjgoldie/go-restgen/errors"
)

// SQL Server error numbers translated to application errors.
const (
	sqlServerConstraintConflict  int32 = 547  // statement conflicted with a FOREIGN KEY or REFERENCE constraint
	sqlServerDuplicateIndexKey   int32 = 2601 // duplicate key row in a unique index
	sqlServerDuplicateConstraint int32 = 2627 // violation of a UNIQUE or PRIMARY KEY constraint
)

const (
	sqlServerSetTenant   = "EXEC sp_set_session_context @key = N'app.tenant_id', @value = ?"
	sqlServerClearTenant = "EXEC sp_set_session_context @key = N'app.tenant_id', @value = NULL"
)

// SQLServer implements Store for Microsoft SQL Server databases
type SQLServer struct {
	sqlDB          *sql.DB
	db             *bun.DB
	ownsConnection bool
	timeout        time.Duration
}

// NewSQLServer creates a new SQL Server datastore from a go-mssqldb connection
// string (sqlserver:// URL, ADO or ODBC form).
// The datastore owns the connection and Cleanup() will close it.
// Pass WithTimeout to override the default per-query timeout.
//
// The driver's "guid conversion" setting is always enabled, so uniqueidentifier
// columns round-trip through uuid.UUID unchanged.
//
// Bun's SQL Server dialect reads the server version when the datastore is
// created, so unlike the other constructors this one contacts the server. A
// failure there is logged by Bun and is not fatal.
func NewSQLServer(dsn string, opts ...Option) (*SQLServer, error) {
	params, err := sqlServerConfig(dsn)
	if err != nil {
		return nil, err
	}

	sqlDB := sql.OpenDB(mssql.NewConnectorConfig(params))
	cfg := applyOptions(DefaultSQLServerTimeout, opts)

	return &SQLServer{
		sqlDB:          sqlDB,
		db:             bun.NewDB(sqlDB, mssqldialect.New()),
		ownsConnection: true,
		timeout:        cfg.timeout,
	}, nil
}

// sqlServerConfig parses dsn and enables GUID conversion on the result.
func sqlServerConfig(dsn string) (msdsn.Config, error) {
	params, err := msdsn.Parse(dsn)
	if err != nil {
		return msdsn.Config{}, fmt.Errorf("parse sql server connection string: %w", err)
	}
	params.Encoding.GuidConversion = true
	return params, nil
}

// NewSQLServerWithDB creates a SQL Server datastore from an existing *sql.DB.
// Use this when you need to manage the database connection externally,
// such as with Vault rotating credentials or custom connection pooling.
// Pass WithTimeout to override the default per-query timeout.
//
// The *sql.DB must be opened with the go-mssqldb "guid conversion=true"
// connection parameter when models use uuid.UUID fields; without it the driver
// returns uniqueidentifier values in SQL Server's byte order and IDs read back
// scrambled.
//
// IMPORTANT: The caller retains ownership of the *sql.DB connection.
// Cleanup() is a no-op for a datastore created this way; it closes neither
// the bun.DB wrapper nor the underlying *sql.DB. Close the *sql.DB yourself
// when done.
func NewSQLServerWithDB(sqlDB *sql.DB, opts ...Option) *SQLServer {
	cfg := applyOptions(DefaultSQLServerTimeout, opts)
	return &SQLServer{
		sqlDB:          sqlDB,
		db:             bun.NewDB(sqlDB, mssqldialect.New()),
		ownsConnection: false,
		timeout:        cfg.timeout,
	}
}

func (s *SQLServer) GetDB() *bun.DB {
	return s.db
}

func (s *SQLServer) GetTimeout() time.Duration {
	return s.timeout
}

// IlikeOp returns LIKE: SQL Server has no ILIKE, and whether LIKE is
// case-sensitive is decided by the column's collation.
func (s *SQLServer) IlikeOp() string {
	return "LIKE"
}

// TranslateError maps SQL Server duplicate key (2601, 2627) and constraint
// conflict (547) errors to application errors.
func (s *SQLServer) TranslateError(err error) error {
	var msErr mssql.Error
	if errors.As(err, &msErr) {
		switch msErr.Number {
		case sqlServerDuplicateIndexKey, sqlServerDuplicateConstraint:
			return apperrors.ErrDuplicate
		case sqlServerConstraintConflict:
			return apperrors.ErrInvalidReference
		}
	}
	return err
}

// BeginTenantTx begins a transaction and scopes it to tenantID with
// sp_set_session_context, so SQL Server security policies that read
// SESSION_CONTEXT(N'app.tenant_id') apply to every statement on the returned
// transaction.
//
// Session context belongs to the connection, not the transaction, so the
// transaction runs on a connection held out of the pool until it ends. Ending
// the transaction clears the tenant before the connection is returned; if it
// cannot be cleared the connection is closed instead of returned. The
// transaction is not tied to ctx's cancellation, because database/sql would then
// roll it back and return the connection to the pool itself, with the tenant
// still set. Statements run on the transaction still honour their own contexts.
func (s *SQLServer) BeginTenantTx(ctx context.Context, tenantID string) (TenantTx, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return TenantTx{}, fmt.Errorf("begin tenant transaction: %w", err)
	}
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		_ = conn.Close()
		return TenantTx{}, fmt.Errorf("begin tenant transaction: %w", err)
	}

	var once sync.Once
	finish := func(commit bool) error {
		err := sql.ErrTxDone
		once.Do(func() { err = s.endTenantTx(conn, tx, commit) })
		return err
	}

	if _, err := tx.ExecContext(ctx, sqlServerSetTenant, tenantID); err != nil {
		_ = finish(false)
		return TenantTx{}, fmt.Errorf("set tenant id: %w", err)
	}
	return NewTenantTx(tx, finish), nil
}

// endTenantTx ends tx, then removes the tenant from conn and returns it to the
// pool. The tenant is cleared after the transaction has ended so the clear
// cannot be undone with it. A connection whose tenant cannot be cleared is
// closed rather than returned.
func (s *SQLServer) endTenantTx(conn bun.Conn, tx bun.Tx, commit bool) error {
	var err error
	if commit {
		err = tx.Commit()
	} else {
		err = tx.Rollback()
	}

	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	if _, clearErr := conn.ExecContext(ctx, sqlServerClearTenant); clearErr != nil {
		slog.ErrorContext(ctx, "sql server: failed to clear tenant from connection; closing it", "error", clearErr)
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
	_ = conn.Close()
	return err
}

func (s *SQLServer) Cleanup() {
	if s.ownsConnection {
		if s.db != nil {
			_ = s.db.Close()
		}
		if s.sqlDB != nil {
			_ = s.sqlDB.Close()
		}
	}
}
