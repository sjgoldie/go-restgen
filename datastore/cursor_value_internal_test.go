package datastore

import (
	"reflect"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/uptrace/bun"
)

type cursorTimes struct {
	bun.BaseModel `bun:"table:cursor_times"`
	ID            int       `bun:"id,pk,autoincrement"`
	Legacy        time.Time `bun:"legacy"`
	Precise       time.Time `bun:"precise,type:datetime2"`
	Scaled        time.Time `bun:"scaled,type:DATETIME2(3)"`
	Zoned         time.Time `bun:"zoned,type:datetimeoffset"`
	Name          string    `bun:"name"`
}

func TestCursorValue_SQLServer(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	mock.ExpectQuery(`^SELECT @@VERSION$`).WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow("Microsoft SQL Server 2022 (RTM) - 16.0.1000.6 (X64)"))
	w := &Wrapper[cursorTimes]{Store: NewSQLServerWithDB(sqlDB)}

	modelType := reflect.TypeFor[cursorTimes]()
	at := time.Date(2026, 1, 2, 3, 4, 5, 123456700, time.FixedZone("ist", 5*3600+1800))
	precise := bun.Safe("CAST('2026-01-01T21:34:05.1234567' AS datetime2(7))")

	tests := []struct {
		name string
		col  string
		val  any
		want any
	}{
		{"datetime2 is written at full precision in UTC", "precise", at, precise},
		{"datetime2 with a scale", "scaled", at, precise},
		{"datetimeoffset", "zoned", at, precise},
		{"datetime keeps bun's millisecond literal", "legacy", at, at},
		{"a value that is not a time", "name", "x", "x"},
		{"an unknown column", "missing", at, at},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := w.cursorValue(modelType, tt.col, tt.val); got != tt.want {
				t.Errorf("cursorValue() = %v, want %v", got, tt.want)
			}
		})
	}
	if got := w.cursorValue(reflect.TypeFor[*cursorTimes](), "precise", at); got != precise {
		t.Errorf("pointer model type: cursorValue() = %v, want %v", got, precise)
	}
}

func TestCursorValue_OtherDialectsUnchanged(t *testing.T) {
	db, cleanup := setupHelperTestDB(t)
	defer cleanup()
	w := &Wrapper[cursorTimes]{Store: db}

	at := time.Date(2026, 1, 2, 3, 4, 5, 123456700, time.UTC)
	if got := w.cursorValue(reflect.TypeFor[cursorTimes](), "precise", at); got != at {
		t.Errorf("cursorValue() = %v, want the time unchanged", got)
	}
}
