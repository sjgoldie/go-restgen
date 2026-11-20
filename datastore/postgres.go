package datastore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"

	apperrors "github.com/sjgoldie/go-restgen/errors"
)

// PostgreSQL implements Store for PostgreSQL databases
type PostgreSQL struct {
	sqlDB          *sql.DB
	db             *bun.DB
	ownsConnection bool
	timeout        time.Duration
}

// NewPostgres creates a new PostgreSQL datastore.
// The datastore owns the connection and Cleanup() will close it.
// Pass WithTimeout to override the default per-query timeout.
func NewPostgres(dsn string, opts ...Option) (*PostgreSQL, error) {
	connector := pgdriver.NewConnector(pgdriver.WithDSN(dsn))
	sqlDB := sql.OpenDB(connector)

	db := bun.NewDB(sqlDB, pgdialect.New())
	cfg := applyOptions(DefaultPostgresTimeout, opts)

	return &PostgreSQL{
		sqlDB:          sqlDB,
		db:             db,
		ownsConnection: true,
		timeout:        cfg.timeout,
	}, nil
}

// NewPostgresWithDB creates a PostgreSQL datastore from an existing *sql.DB.
// Use this when you need to manage the database connection externally,
// such as with Vault rotating credentials or custom connection pooling.
// Pass WithTimeout to override the default per-query timeout.
//
// IMPORTANT: The caller retains ownership of the *sql.DB connection.
// Cleanup() is a no-op for a datastore created this way; it closes neither
// the bun.DB wrapper nor the underlying *sql.DB. Close the *sql.DB yourself
// when done.
func NewPostgresWithDB(sqlDB *sql.DB, opts ...Option) *PostgreSQL {
	cfg := applyOptions(DefaultPostgresTimeout, opts)
	return &PostgreSQL{
		sqlDB:          sqlDB,
		db:             bun.NewDB(sqlDB, pgdialect.New()),
		ownsConnection: false,
		timeout:        cfg.timeout,
	}
}

func (p *PostgreSQL) GetDB() *bun.DB {
	return p.db
}

func (p *PostgreSQL) GetTimeout() time.Duration {
	return p.timeout
}

func (p *PostgreSQL) IlikeOp() string {
	return "ILIKE"
}

// TranslateError maps PostgreSQL unique_violation (23505) and
// foreign_key_violation (23503) errors to application errors.
func (p *PostgreSQL) TranslateError(err error) error {
	var pgErr pgdriver.Error
	if errors.As(err, &pgErr) {
		switch pgErr.Field('C') {
		case "23505":
			return apperrors.ErrDuplicate
		case "23503":
			return apperrors.ErrInvalidReference
		}
	}
	return err
}

// BeginTenantTx begins a transaction and scopes it to tenantID with
// SELECT set_config('app.tenant_id', tenantID, true), so PostgreSQL row-level
// security policies apply to every statement on the returned transaction.
// The setting is transaction-local and dies with the transaction.
func (p *PostgreSQL) BeginTenantTx(ctx context.Context, tenantID string) (TenantTx, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return TenantTx{}, fmt.Errorf("begin tenant transaction: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "SELECT set_config('app.tenant_id', ?, true)", tenantID); err != nil {
		_ = tx.Rollback()
		return TenantTx{}, fmt.Errorf("set tenant id: %w", err)
	}
	return NewTenantTx(tx, nil), nil
}

func (p *PostgreSQL) Cleanup() {
	if p.ownsConnection {
		if p.db != nil {
			_ = p.db.Close()
		}
		if p.sqlDB != nil {
			_ = p.sqlDB.Close()
		}
	}
}
