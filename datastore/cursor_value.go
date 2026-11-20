package datastore

import (
	"reflect"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
)

// sqlServerTimeLayout renders a time at the full precision of datetime2(7).
const sqlServerTimeLayout = "2006-01-02T15:04:05.0000000"

// cursorValue returns the value to compare column col against in a cursor
// condition. Keyset pagination needs the comparison to be exact: a value that
// loses precision on the way back to the database never moves past the row it
// came from.
//
// Bun's SQL Server dialect writes times as millisecond literals, which is exact
// for datetime columns and too coarse for datetime2 and datetimeoffset. For
// columns declared as one of those in the model's bun tag, the time is written
// at full precision instead. The declared type decides because the literal that
// is exact for one is inexact for the other.
func (w *Wrapper[T]) cursorValue(modelType reflect.Type, col string, v any) any {
	t, ok := v.(time.Time)
	if !ok {
		return v
	}
	db := w.Store.GetDB()
	if db.Dialect().Name() != dialect.MSSQL {
		return v
	}
	field, ok := db.Table(derefType(modelType)).FieldMap[col]
	if !ok {
		return v
	}
	sqlType := strings.ToLower(field.UserSQLType)
	if !strings.HasPrefix(sqlType, "datetime2") && !strings.HasPrefix(sqlType, "datetimeoffset") {
		return v
	}
	return bun.Safe("CAST('" + t.UTC().Format(sqlServerTimeLayout) + "' AS datetime2(7))")
}
