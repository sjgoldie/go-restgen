// Package datastore provides database abstraction and generic CRUD operations
// for different database backends including PostgreSQL, SQL Server and SQLite.
package datastore

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// Store defines the contract for any data store implementation
type Store interface {
	GetDB() *bun.DB
	GetTimeout() time.Duration
	IlikeOp() string

	// TranslateError maps the store's driver errors for unique and foreign-key
	// violations to errors.ErrDuplicate and errors.ErrInvalidReference. Any other
	// error is returned unchanged.
	TranslateError(err error) error

	// BeginTenantTx begins a transaction scoped to tenantID, so the database's
	// row-level security policies apply to every statement run on it. If scoping
	// fails no transaction is left open and the error is returned, so a caller
	// never receives an unscoped transaction. A store without row-level security
	// returns ErrRLSNotSupported.
	BeginTenantTx(ctx context.Context, tenantID string) (TenantTx, error)

	Cleanup()
}
