package router

import (
	"context"
	"database/sql"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/uptrace/bun"

	"github.com/sjgoldie/go-restgen/datastore"
)

// switchableStore is test-only Store infrastructure that wraps a real SQLite
// store by default but can be temporarily swapped to a sqlmock-backed store
// for tests that need to verify exact SQL and transaction lifecycle.
//
// This exists because the datastore singleton is locked by sync.Once, so
// individual tests can't replace it. The switchable wrapper is registered
// once in TestMain; tests opt into mock mode via useSqlmock(t) or
// useSqlmockSQLServer(t), which set the mock backend for the test's duration
// and restore SQLite via t.Cleanup.
type switchableStore struct {
	mu     sync.Mutex
	sqlite datastore.Store
	mock   datastore.Store
}

// active returns the store currently backing the switchable store.
func (s *switchableStore) active() datastore.Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mock != nil {
		return s.mock
	}
	return s.sqlite
}

func (s *switchableStore) GetDB() *bun.DB { return s.active().GetDB() }

func (s *switchableStore) GetTimeout() time.Duration { return 30 * time.Second }

func (s *switchableStore) IlikeOp() string { return s.active().IlikeOp() }

func (s *switchableStore) TranslateError(err error) error { return s.active().TranslateError(err) }

func (s *switchableStore) BeginTenantTx(ctx context.Context, tenantID string) (datastore.TenantTx, error) {
	return s.active().BeginTenantTx(ctx, tenantID)
}

func (s *switchableStore) Cleanup() {
	if s.sqlite != nil {
		s.sqlite.Cleanup()
	}
}

// testStore is the package-level switchable store registered in TestMain.
var testStore *switchableStore

// useSqlmock installs a sqlmock-backed PostgreSQL store as the active backend
// for the duration of the test, returning the mock controller. Call
// mock.ExpectXxx() to script expected queries. The mock and any expectations
// are cleaned up automatically when the test completes.
func useSqlmock(t *testing.T) sqlmock.Sqlmock {
	t.Helper()
	sqlDB, mock := newSqlmockDB(t)
	installMockStore(t, datastore.NewPostgresWithDB(sqlDB))
	return mock
}

// useSqlmockSQLServer is useSqlmock with a SQL Server store.
func useSqlmockSQLServer(t *testing.T) sqlmock.Sqlmock {
	t.Helper()
	sqlDB, mock := newSqlmockDB(t)
	// Bun's SQL Server dialect reads the server version when the store is created.
	mock.ExpectQuery(`^SELECT @@VERSION$`).WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow("Microsoft SQL Server 2022 - 16.0.1000.6 (X64)"))
	installMockStore(t, datastore.NewSQLServerWithDB(sqlDB))
	return mock
}

// newSqlmockDB returns a sqlmock-backed *sql.DB that is closed when the test completes.
func newSqlmockDB(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()

	// Regexp matcher: bun's query layer inlines ? placeholders into the SQL
	// string before reaching the driver, so tests assert against the rendered
	// SQL via regex rather than parameter binding.
	sqlDB, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlDB, mock
}

// installMockStore makes store the active backend until the test completes.
func installMockStore(t *testing.T, store datastore.Store) {
	t.Helper()

	testStore.mu.Lock()
	testStore.mock = store
	testStore.mu.Unlock()

	t.Cleanup(func() {
		testStore.mu.Lock()
		testStore.mock = nil
		testStore.mu.Unlock()
	})
}

func TestMain(m *testing.M) {
	sqlite, err := datastore.NewSQLite(":memory:")
	if err != nil {
		panic("failed to create test sqlite database: " + err.Error())
	}

	testStore = &switchableStore{sqlite: sqlite}

	if err := datastore.Initialize(testStore); err != nil {
		sqlite.Cleanup()
		panic("failed to initialize datastore: " + err.Error())
	}

	code := m.Run()

	datastore.Cleanup()

	os.Exit(code)
}
