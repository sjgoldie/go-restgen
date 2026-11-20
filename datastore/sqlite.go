package datastore

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/sqliteshim"

	apperrors "github.com/sjgoldie/go-restgen/errors"
)

// SQLite implements Store for SQLite databases
type SQLite struct {
	sqlDB          *sql.DB
	db             *bun.DB
	ownsConnection bool
	timeout        time.Duration
}

// NewSQLite creates a new SQLite datastore.
// Use ":memory:" for in-memory database, or provide a file path.
// The datastore owns the connection and Cleanup() will close it.
// Pass WithTimeout to override the default per-query timeout.
func NewSQLite(dsn string, opts ...Option) (*SQLite, error) {
	sqlDB, err := sql.Open(sqliteshim.ShimName, dsn)
	if err != nil {
		return nil, err
	}

	db := bun.NewDB(sqlDB, sqlitedialect.New())
	cfg := applyOptions(DefaultSQLiteTimeout, opts)

	return &SQLite{
		sqlDB:          sqlDB,
		db:             db,
		ownsConnection: true,
		timeout:        cfg.timeout,
	}, nil
}

// NewSQLiteWithDB creates a SQLite datastore from an existing *sql.DB.
// Use this when you need to manage the database connection externally,
// such as with Vault rotating credentials or custom connection pooling.
// Pass WithTimeout to override the default per-query timeout.
//
// IMPORTANT: The caller retains ownership of the *sql.DB connection.
// Cleanup() is a no-op for a datastore created this way; it closes neither
// the bun.DB wrapper nor the underlying *sql.DB. Close the *sql.DB yourself
// when done.
func NewSQLiteWithDB(sqlDB *sql.DB, opts ...Option) *SQLite {
	cfg := applyOptions(DefaultSQLiteTimeout, opts)
	return &SQLite{
		sqlDB:          sqlDB,
		db:             bun.NewDB(sqlDB, sqlitedialect.New()),
		ownsConnection: false,
		timeout:        cfg.timeout,
	}
}

func (s *SQLite) GetDB() *bun.DB {
	return s.db
}

func (s *SQLite) GetTimeout() time.Duration {
	return s.timeout
}

func (s *SQLite) IlikeOp() string {
	return "LIKE"
}

// TranslateError maps SQLite UNIQUE and FOREIGN KEY constraint failures to
// application errors.
func (s *SQLite) TranslateError(err error) error {
	if strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return apperrors.ErrDuplicate
	}
	if strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		return apperrors.ErrInvalidReference
	}
	return err
}

// BeginTenantTx always fails: SQLite has no row-level security.
func (s *SQLite) BeginTenantTx(context.Context, string) (TenantTx, error) {
	return TenantTx{}, ErrRLSNotSupported
}

func (s *SQLite) Cleanup() {
	if s.ownsConnection {
		if s.db != nil {
			_ = s.db.Close()
		}
		if s.sqlDB != nil {
			_ = s.sqlDB.Close()
		}
	}
}
