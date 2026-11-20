package datastore_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	mssql "github.com/microsoft/go-mssqldb"
	"github.com/uptrace/bun"

	"github.com/sjgoldie/go-restgen/datastore"
	apperrors "github.com/sjgoldie/go-restgen/errors"
	"github.com/sjgoldie/go-restgen/metadata"
)

// testSQLServerDSN points at a closed local port with a one second dial timeout:
// bun's SQL Server dialect reads the server version when the store is created,
// and that attempt must fail fast without a server.
const testSQLServerDSN = "sqlserver://user:pass@127.0.0.1:1?database=testdb&dial+timeout=1" // #nosec G101 -- test DSN, not real credentials

const (
	setTenantOrgASQL  = `^EXEC sp_set_session_context @key = N'app\.tenant_id', @value = N'org-a'$`
	clearTenantSQL    = `^EXEC sp_set_session_context @key = N'app\.tenant_id', @value = NULL$`
	sqlServerVersion  = "Microsoft SQL Server 2022 (RTM) - 16.0.1000.6 (X64)"
	insertAuditOutput = `^INSERT INTO "test_audit_items" .* OUTPUT INSERTED\.`
)

// newSQLServerMockStore returns a SQL Server store backed by go-sqlmock, so the
// statements the store sends can be asserted without a live SQL Server.
func newSQLServerMockStore(t *testing.T) (*datastore.SQLServer, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal("sqlmock.New:", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	mock.ExpectQuery(`^SELECT @@VERSION$`).WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(sqlServerVersion))
	return datastore.NewSQLServerWithDB(sqlDB), mock
}

func expectationsMet(t *testing.T, mock sqlmock.Sqlmock) {
	t.Helper()
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("sqlmock expectations not met: %v", err)
	}
}

func TestNewSQLServer(t *testing.T) {
	db, err := datastore.NewSQLServer(testSQLServerDSN)
	if err != nil {
		t.Fatal("NewSQLServer() error:", err)
	}
	defer db.Cleanup()

	if db.GetDB() == nil {
		t.Error("Expected non-nil bun.DB")
	}
	if db.GetTimeout() != datastore.DefaultSQLServerTimeout {
		t.Errorf("Expected default timeout %v, got %v", datastore.DefaultSQLServerTimeout, db.GetTimeout())
	}
}

func TestNewSQLServer_InvalidDSN(t *testing.T) {
	if _, err := datastore.NewSQLServer("sqlserver://user:pass@localhost:notaport"); err == nil {
		t.Error("Expected an error for an unparseable connection string")
	}
}

func TestNewSQLServer_WithTimeout(t *testing.T) {
	db, err := datastore.NewSQLServer(testSQLServerDSN, datastore.WithTimeout(7*time.Second))
	if err != nil {
		t.Fatal("NewSQLServer() error:", err)
	}
	defer db.Cleanup()

	if db.GetTimeout() != 7*time.Second {
		t.Errorf("Expected timeout 7s, got %v", db.GetTimeout())
	}
}

func TestSQLServer_CleanupIsRepeatable(t *testing.T) {
	db, err := datastore.NewSQLServer(testSQLServerDSN)
	if err != nil {
		t.Fatal("NewSQLServer() error:", err)
	}
	db.Cleanup()
	db.Cleanup()
}

func TestSQLServer_StoreInterface(t *testing.T) {
	var _ datastore.Store = (*datastore.SQLServer)(nil)

	store, mock := newSQLServerMockStore(t)
	if store.GetDB() == nil {
		t.Error("Expected non-nil DB")
	}
	if store.GetTimeout() != datastore.DefaultSQLServerTimeout {
		t.Errorf("Expected default timeout, got %v", store.GetTimeout())
	}
	if store.IlikeOp() != "LIKE" {
		t.Errorf("Expected SQL Server IlikeOp() = \"LIKE\", got %q", store.IlikeOp())
	}
	expectationsMet(t, mock)
}

func TestSQLServerWithDB_CleanupDoesNotCloseExternalConnection(t *testing.T) {
	sqlDB, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal("sqlmock.New:", err)
	}
	defer func() { _ = sqlDB.Close() }()
	mock.ExpectQuery(`^SELECT @@VERSION$`).WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(sqlServerVersion))

	store := datastore.NewSQLServerWithDB(sqlDB, datastore.WithTimeout(3*time.Second))
	if store.GetTimeout() != 3*time.Second {
		t.Errorf("Expected timeout 3s, got %v", store.GetTimeout())
	}
	store.Cleanup()

	mock.ExpectPing()
	if err := sqlDB.Ping(); err != nil {
		t.Errorf("external *sql.DB must stay open after Cleanup(): %v", err)
	}
}

func TestSQLServer_TranslateError(t *testing.T) {
	store := &datastore.SQLServer{}

	translated := []struct {
		name string
		err  error
		want error
	}{
		{"unique constraint violation", mssql.Error{Number: 2627}, apperrors.ErrDuplicate},
		{"duplicate key in unique index", mssql.Error{Number: 2601}, apperrors.ErrDuplicate},
		{"foreign key conflict", mssql.Error{Number: 547}, apperrors.ErrInvalidReference},
		{"wrapped driver error", fmt.Errorf("insert: %w", mssql.Error{Number: 2627}), apperrors.ErrDuplicate},
	}
	for _, tt := range translated {
		t.Run(tt.name, func(t *testing.T) {
			if got := store.TranslateError(tt.err); !errors.Is(got, tt.want) {
				t.Errorf("TranslateError() = %v, want %v", got, tt.want)
			}
		})
	}

	passedThrough := []struct {
		name string
		err  error
	}{
		{"other driver error", mssql.Error{Number: 1205, Message: "deadlock victim"}},
		{"non-driver error", errors.New("some other error")},
	}
	for _, tt := range passedThrough {
		t.Run(tt.name, func(t *testing.T) {
			got := store.TranslateError(tt.err)
			if errors.Is(got, apperrors.ErrDuplicate) || errors.Is(got, apperrors.ErrInvalidReference) {
				t.Fatalf("TranslateError() = %v, want the error unchanged", got)
			}
			if got.Error() != tt.err.Error() {
				t.Errorf("TranslateError() = %v, want %v", got, tt.err)
			}
		})
	}
}

// The statements below are pinned because SQL Server rejects the forms the
// other dialects accept: OUTPUT must name the INSERTED pseudo-table, and a
// DELETE has no table alias to qualify the key with.
func TestSQLServer_WriteStatements(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	wrapper := &datastore.Wrapper[TestAuditItem]{Store: store}
	ctx := context.WithValue(context.Background(), metadata.MetadataKey, afterCommitMeta(nil))

	mock.ExpectQuery(`^INSERT INTO "test_audit_items" \("name", "status"\) OUTPUT INSERTED\.\* VALUES \(N'Test', N'pending'\)$`).
		WillReturnRows(auditItemRows())
	created, err := wrapper.Create(ctx, TestAuditItem{Name: "Test", Status: "pending"})
	if err != nil {
		t.Fatal("create:", err)
	}
	if created.ID != 1 {
		t.Errorf("created row not read back: %+v", created)
	}

	mock.ExpectQuery(`^SELECT .* FROM "test_audit_items"`).WillReturnRows(auditItemRows())
	mock.ExpectQuery(`^UPDATE "test_audit_items" SET "name" = N'Test', "status" = N'done' OUTPUT INSERTED\.\* WHERE \("id" = 1\)$`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "status"}).AddRow(1, "Test", "done"))
	updated, err := wrapper.Update(ctx, "1", TestAuditItem{ID: 1, Name: "Test", Status: "done"})
	if err != nil {
		t.Fatal("update:", err)
	}
	if updated.Status != "done" {
		t.Errorf("updated row not read back: %+v", updated)
	}

	mock.ExpectQuery(`^SELECT .* FROM "test_audit_items"`).WillReturnRows(auditItemRows())
	mock.ExpectExec(`^DELETE FROM "test_audit_items" WHERE \("id" = N'1'\)$`).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := wrapper.Delete(ctx, "1"); err != nil {
		t.Fatal("delete:", err)
	}
	expectationsMet(t, mock)
}

func TestSQLServer_BeginTenantTx_CommitClearsTenant(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))

	tx, err := store.BeginTenantTx(context.Background(), "org-a")
	if err != nil {
		t.Fatal("BeginTenantTx:", err)
	}
	if err := tx.Commit(); err != nil {
		t.Errorf("Commit: %v", err)
	}
	expectationsMet(t, mock)
}

func TestSQLServer_BeginTenantTx_RollbackClearsTenant(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))

	tx, err := store.BeginTenantTx(context.Background(), "org-a")
	if err != nil {
		t.Fatal("BeginTenantTx:", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Errorf("Rollback: %v", err)
	}
	expectationsMet(t, mock)
}

func TestSQLServer_BeginTenantTx_EscapesTenantID(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(`^EXEC sp_set_session_context @key = N'app\.tenant_id', @value = N'o''rg; DROP TABLE x'$`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))

	tx, err := store.BeginTenantTx(context.Background(), "o'rg; DROP TABLE x")
	if err != nil {
		t.Fatal("BeginTenantTx:", err)
	}
	_ = tx.Rollback()
	expectationsMet(t, mock)
}

func TestSQLServer_BeginTenantTx_ConnectionReturnsToPool(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	// With a single connection, a held connection would block the second transaction.
	store.GetDB().SetMaxOpenConns(1)

	for range 2 {
		mock.ExpectBegin()
		mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()
		mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		tx, err := store.BeginTenantTx(ctx, "org-a")
		if err != nil {
			cancel()
			t.Fatal("BeginTenantTx:", err)
		}
		if err := tx.Commit(); err != nil {
			t.Errorf("Commit: %v", err)
		}
		cancel()
	}
	expectationsMet(t, mock)
}

func TestSQLServer_BeginTenantTx_BeginFailure(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	// With a single connection, a held connection would block the second transaction.
	store.GetDB().SetMaxOpenConns(1)
	mock.ExpectBegin().WillReturnError(errors.New("begin failed"))
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))

	if _, err := store.BeginTenantTx(context.Background(), "org-a"); err == nil {
		t.Fatal("expected an error when the transaction cannot begin")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tx, err := store.BeginTenantTx(ctx, "org-a")
	if err != nil {
		t.Fatalf("connection must be released after a failed begin: %v", err)
	}
	_ = tx.Rollback()
	expectationsMet(t, mock)
}

func TestSQLServer_BeginTenantTx_SetFailureRollsBackAndClears(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnError(errors.New("set failed"))
	mock.ExpectRollback()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))

	if _, err := store.BeginTenantTx(context.Background(), "org-a"); err == nil {
		t.Fatal("expected an error when the tenant cannot be set")
	}
	expectationsMet(t, mock)
}

func TestSQLServer_BeginTenantTx_ClearFailureClosesConnection(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectExec(clearTenantSQL).WillReturnError(errors.New("clear failed"))
	mock.ExpectClose()

	tx, err := store.BeginTenantTx(context.Background(), "org-a")
	if err != nil {
		t.Fatal("BeginTenantTx:", err)
	}
	if err := tx.Commit(); err != nil {
		t.Errorf("the commit itself succeeded, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("a connection whose tenant cannot be cleared must be closed, not pooled: %v", err)
	}
	if open := store.GetDB().Stats().OpenConnections; open != 0 {
		t.Errorf("expected no pooled connections after a failed clear, got %d", open)
	}
}

func TestSQLServer_BeginTenantTx_EndsOnlyOnce(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))

	tx, err := store.BeginTenantTx(context.Background(), "org-a")
	if err != nil {
		t.Fatal("BeginTenantTx:", err)
	}
	if err := tx.Commit(); err != nil {
		t.Errorf("Commit: %v", err)
	}
	if err := tx.Rollback(); !errors.Is(err, sql.ErrTxDone) {
		t.Errorf("ending a finished tenant transaction again must return sql.ErrTxDone, got %v", err)
	}
	expectationsMet(t, mock)
}

// A cancelled request context must not let database/sql roll the transaction
// back and pool the connection by itself, which would skip clearing the tenant.
func TestSQLServer_BeginTenantTx_SurvivesContextCancellation(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))

	ctx, cancel := context.WithCancel(context.Background())
	tx, err := store.BeginTenantTx(ctx, "org-a")
	if err != nil {
		cancel()
		t.Fatal("BeginTenantTx:", err)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)

	if err := tx.Rollback(); err != nil {
		t.Errorf("the store must still own the transaction after the context is cancelled, got %v", err)
	}
	expectationsMet(t, mock)
}

func TestSQLServer_AfterCommitHookRunsInFreshTenantTx(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(insertAuditOutput).WillReturnRows(auditItemRows())
	mock.ExpectCommit()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))

	calls := 0
	var hookTxPresent bool
	hook := metadata.AfterCommitFunc[TestAuditItem](func(ac metadata.AfterCommitContext[TestAuditItem]) error {
		calls++
		_, hookTxPresent = ac.Ctx.Value(metadata.RLSTxKey).(bun.Tx)
		return nil
	})

	runCreateUnderRLS(t, store, hook)

	if calls != 1 {
		t.Fatalf("expected 1 hook call, got %d", calls)
	}
	if !hookTxPresent {
		t.Error("hook context must carry a tenant-scoped transaction on an RLS route")
	}
	expectationsMet(t, mock)
}

func TestSQLServer_AfterCommitHookErrorRollsBackAndClears(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(insertAuditOutput).WillReturnRows(auditItemRows())
	mock.ExpectCommit()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))

	hook := metadata.AfterCommitFunc[TestAuditItem](func(metadata.AfterCommitContext[TestAuditItem]) error {
		return errors.New("workflow unavailable")
	})

	runCreateUnderRLS(t, store, hook)
	expectationsMet(t, mock)
}

func TestSQLServer_AfterCommitHookSkippedWhenTenantCannotBeSet(t *testing.T) {
	store, mock := newSQLServerMockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(insertAuditOutput).WillReturnRows(auditItemRows())
	mock.ExpectCommit()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectBegin()
	mock.ExpectExec(setTenantOrgASQL).WillReturnError(errors.New("set failed"))
	mock.ExpectRollback()
	mock.ExpectExec(clearTenantSQL).WillReturnResult(sqlmock.NewResult(0, 0))

	calls := 0
	hook := metadata.AfterCommitFunc[TestAuditItem](func(metadata.AfterCommitContext[TestAuditItem]) error {
		calls++
		return nil
	})

	runCreateUnderRLS(t, store, hook)

	if calls != 0 {
		t.Errorf("hook must never run unscoped, ran %d times", calls)
	}
	expectationsMet(t, mock)
}
