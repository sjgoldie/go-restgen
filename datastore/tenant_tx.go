package datastore

import (
	"errors"

	"github.com/uptrace/bun"
)

// ErrRLSNotSupported is returned by Store.BeginTenantTx when the store has no
// row-level security.
var ErrRLSNotSupported = errors.New("datastore: row-level security is not supported by this store")

// TenantTx is a transaction scoped to one tenant for row-level security, as
// returned by Store.BeginTenantTx. Run statements on Tx, and end the transaction
// with Commit or Rollback on the TenantTx itself, never on Tx: a store may have
// to remove the tenant from the connection before it returns to the pool.
type TenantTx struct {
	tx     bun.Tx
	finish func(commit bool) error
}

// NewTenantTx wraps tx as a TenantTx. finish ends the transaction, committing
// when commit is true and rolling back otherwise, and releases anything else the
// store holds for it. A nil finish commits or rolls back tx directly.
func NewTenantTx(tx bun.Tx, finish func(commit bool) error) TenantTx {
	return TenantTx{tx: tx, finish: finish}
}

// Tx returns the underlying transaction for running statements. Place it in
// context under metadata.RLSTxKey to route datastore calls through it.
func (t TenantTx) Tx() bun.Tx {
	return t.tx
}

// Commit commits the transaction.
func (t TenantTx) Commit() error {
	if t.finish != nil {
		return t.finish(true)
	}
	return t.tx.Commit()
}

// Rollback rolls the transaction back.
func (t TenantTx) Rollback() error {
	if t.finish != nil {
		return t.finish(false)
	}
	return t.tx.Rollback()
}
