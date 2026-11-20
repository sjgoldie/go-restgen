package datastore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/feature"
	"github.com/uptrace/bun/schema"

	apperrors "github.com/sjgoldie/go-restgen/errors"
	"github.com/sjgoldie/go-restgen/internal/common"
	"github.com/sjgoldie/go-restgen/metadata"
)

var (
	singleValueOps = map[string]bool{
		metadata.OpEq: true, "": true,
		metadata.OpNeq: true, metadata.OpGt: true, metadata.OpGte: true,
		metadata.OpLt: true, metadata.OpLte: true, metadata.OpLike: true, metadata.OpIlike: true,
	}
	rangeOps  = map[string]bool{metadata.OpBt: true, metadata.OpNbt: true}
	filterOps = map[string]string{
		metadata.OpEq: "=", "": "=", metadata.OpNeq: "!=",
		metadata.OpGt: ">", metadata.OpGte: ">=", metadata.OpLt: "<", metadata.OpLte: "<=",
		metadata.OpLike: "LIKE", metadata.OpIn: "IN", metadata.OpNin: "NOT IN",
		metadata.OpBt: "BETWEEN", metadata.OpNbt: "NOT BETWEEN",
	}
	relationOps = map[string]bool{
		metadata.OpExists:  true,
		metadata.OpCountEq: true, metadata.OpCountNeq: true,
		metadata.OpCountGt: true, metadata.OpCountGte: true,
		metadata.OpCountLt: true, metadata.OpCountLte: true,
	}
	countFilterOps = map[string]string{
		metadata.OpCountEq: "=", metadata.OpCountNeq: "!=",
		metadata.OpCountGt: ">", metadata.OpCountGte: ">=",
		metadata.OpCountLt: "<", metadata.OpCountLte: "<=",
	}
)

// Wrapper is a generic struct that wraps a Store interface to provide CRUD operations
type Wrapper[T any] struct {
	Store Store
}

// preFetchResult holds the result of pre-fetching items for batch operations
type preFetchResult[T any] struct {
	ids           []string
	existingItems []*T
}

// getDB returns the RLS transaction from context if available, otherwise the connection pool.
// When RLS middleware wraps a request in a tenant-scoped transaction,
// the transaction is stored in context. This ensures all queries in the request
// execute within that transaction and see the RLS-scoped data.
func (w *Wrapper[T]) getDB(ctx context.Context) bun.IDB {
	if tx, ok := ctx.Value(metadata.RLSTxKey).(bun.Tx); ok {
		return tx
	}
	return w.Store.GetDB()
}

// runInTx runs fn in a transaction. If an RLS transaction is already in context,
// fn runs directly on that transaction (avoiding a nested transaction).
// Otherwise, a new transaction is started via the connection pool.
func (w *Wrapper[T]) runInTx(ctx context.Context, fn func(ctx context.Context, tx bun.Tx) error) error {
	if tx, ok := ctx.Value(metadata.RLSTxKey).(bun.Tx); ok {
		return fn(ctx, tx)
	}
	return w.Store.GetDB().RunInTx(ctx, nil, fn)
}

// returningAll is the expression that reads back every column of a written row.
// A dialect that returns rows through an OUTPUT clause (SQL Server) has to name
// the INSERTED pseudo-table; the others take a plain RETURNING *.
func (w *Wrapper[T]) returningAll() string {
	if w.Store.GetDB().HasFeature(feature.Output) {
		return "INSERTED.*"
	}
	return "*"
}

// defaultParentJoinCol returns the parent join column, defaulting to "id" if empty.
func defaultParentJoinCol(col string) string {
	if col == "" {
		return "id"
	}
	return col
}

// derefType unwraps a pointer type to its element type.
func derefType(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Pointer {
		return t.Elem()
	}
	return t
}

// isRelationAuthorized checks if a relation path is authorized in AllowedIncludes.
// Returns true if allowedIncludes is nil (no auth configured) or the path is explicitly authorized.
func isRelationAuthorized(allowedIncludes metadata.AllowedIncludes, relPath string) bool {
	if allowedIncludes == nil {
		return true
	}
	_, authorized := allowedIncludes[relPath]
	return authorized
}

// GetAll retrieves all items of type T from the datastore
// Filters from context are applied automatically
// Relations can be loaded via ?include= query parameter (parsed into QueryOptions.Include)
// Returns items, total count (0 if not requested), sums (nil if not requested), cursor info (nil if not cursor mode), and error
func (w *Wrapper[T]) GetAll(ctx context.Context) ([]*T, int, map[string]float64, *metadata.CursorInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, w.Store.GetTimeout())
	defer cancel()

	items := []*T{}
	query := w.getDB(ctx).NewSelect().Model(&items)

	// Get metadata from context
	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return nil, 0, nil, nil, err
	}

	// Apply parent chain, ownership, tenant, partition, and share scoping
	query, err = w.rowAccess(ctx, query, meta)
	if err != nil {
		return nil, 0, nil, nil, err
	}

	// Get query options from context (optional)
	opts := metadata.QueryOptionsFromContext(ctx)

	// Apply filters from query options
	query = w.applyQueryFilters(ctx, query, opts, meta)

	// Compute aggregates (count and/or sums) BEFORE sorting/pagination
	var totalCount int
	var sums map[string]float64
	if opts != nil && (opts.CountTotal || len(opts.Sums) > 0) {
		totalCount, sums, err = w.computeAggregates(ctx, query, opts, meta)
		if err != nil {
			return nil, 0, nil, nil, err
		}
	}

	// Apply sorting from query options (or default sort)
	query = w.applyQuerySorting(query, opts, meta)

	// Determine if cursor pagination is active
	cursorMode := meta.Pagination == metadata.CursorPagination &&
		(opts == nil || (opts.After != "" || opts.Before != "" || opts.Offset == 0))

	// Apply cursor WHERE clause for keyset pagination
	if cursorMode && opts != nil {
		query, err = w.applyCursorWhere(query, opts, meta)
		if err != nil {
			return nil, 0, nil, nil, err
		}
	}

	// Apply pagination AFTER aggregates (uses N+1 for cursor mode)
	requestedLimit := w.applyQueryPagination(query, opts, meta)

	// Apply relation includes from query options
	query = w.applyRelationIncludes(ctx, query, opts, meta)

	if err := query.Scan(ctx); err != nil {
		// Pass through context errors unchanged
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, 0, nil, nil, err
		}
		// Check for connection issues
		if errors.Is(err, sql.ErrConnDone) {
			return nil, 0, nil, nil, apperrors.ErrUnavailable
		}
		return nil, 0, nil, nil, err
	}

	// Build cursor info for cursor pagination
	var cursorInfo *metadata.CursorInfo
	if cursorMode && requestedLimit > 0 {
		cursorInfo = w.buildCursorInfo(items, opts, meta, requestedLimit)
		// Trim N+1 extra item
		if len(items) > requestedLimit {
			items = items[:requestedLimit]
		}
	}

	// For backward pagination, reverse the results to restore natural order
	if cursorMode && opts != nil && opts.Before != "" {
		slices.Reverse(items)
	}

	return items, totalCount, sums, cursorInfo, nil
}

// Get retrieves a single item of type T by ID from the datastore
// Filters from context (parent IDs) are applied automatically
// Relations can be loaded via ?include= query parameter (parsed into QueryOptions.Include)
// The id parameter is a string to support both integer and UUID primary keys
func (w *Wrapper[T]) Get(ctx context.Context, id string) (*T, error) {
	// Get metadata from context
	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	item, err := w.getWithMeta(ctx, meta, id)
	if err != nil {
		return nil, err
	}
	return item.(*T), nil
}

// Create inserts a new item of type T into the datastore
func (w *Wrapper[T]) Create(ctx context.Context, item T) (*T, error) {
	ctx, cancel := context.WithTimeout(ctx, w.Store.GetTimeout())
	defer cancel()

	// Get metadata from context
	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	// If this type has a parent, validate parent exists and set foreign key
	if meta.ParentMeta != nil {
		parentMeta := meta.ParentMeta

		// Extract parent ID from context
		parentIDs, ok := ctx.Value(metadata.ParentIDsKey).(map[string]string)
		if !ok || parentIDs == nil {
			return nil, fmt.Errorf("parent context missing for nested resource")
		}

		parentID, exists := parentIDs[parentMeta.URLParamUUID]
		if !exists {
			return nil, fmt.Errorf("parent ID not found in context")
		}

		// Validate parent exists by calling getByType on it
		// This validates the full parent chain automatically
		// Parent validation will use the parent's own ownership config from metadata
		parentItem, err := w.getWithMeta(ctx, parentMeta, parentID)
		if err != nil {
			return nil, err
		}

		// Set the foreign key field on the item using the parent's join field value.
		// For standard FK relationships (ParentJoinField="ID"), this copies parent.ID into child.FK.
		// For custom joins (e.g., ParentJoinField="NMI"), this copies parent.NMI into child.NMI.
		parentField := meta.ParentJoinField
		if parentField == "" {
			parentField = parentMeta.PKField
		}
		if err := w.setForeignKey(&item, meta.ForeignKeyCol, parentItem, parentField); err != nil {
			return nil, err
		}
	}

	// Set ownership field if enforced
	if err := w.setOwnershipField(ctx, &item); err != nil {
		return nil, err
	}

	// Set tenant field if enforced
	if err := w.setTenantField(ctx, &item); err != nil {
		return nil, err
	}

	// On the tenant entity itself, the PK must be the caller's own tenant
	if err := w.enforceTenantTablePK(ctx, meta, &item); err != nil {
		return nil, err
	}

	// Partition fields must be set and within the caller's access
	if err := w.enforcePartitionWrite(ctx, meta, nil, &item); err != nil {
		return nil, err
	}

	// Run custom validation (after ownership and tenant are set so validator sees final state)
	if err := w.runValidation(ctx, meta, metadata.OpCreate, nil, &item); err != nil {
		return nil, err
	}

	// If audit is configured, wrap in transaction
	if meta.Auditor != nil {
		err = w.runInTx(ctx, func(ctx context.Context, tx bun.Tx) error {
			// Insert the item
			_, err := tx.NewInsert().Model(&item).Returning(w.returningAll()).Exec(ctx)
			if err != nil {
				return err
			}
			// Run audit (item now has ID populated)
			return w.runAudit(ctx, tx, meta, metadata.OpCreate, nil, &item)
		})
	} else {
		// No audit, just insert directly
		_, err = w.getDB(ctx).NewInsert().Model(&item).Returning(w.returningAll()).Exec(ctx)
	}

	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, w.translateError(err)
	}

	w.afterCommit(ctx, meta, metadata.OpCreate, nil, &item)

	return &item, nil
}

// Update updates an existing item of type T in the datastore
// The id parameter is a string to support both integer and UUID primary keys
func (w *Wrapper[T]) Update(ctx context.Context, id string, item T) (*T, error) {
	return w.updateWithOp(ctx, id, item, metadata.OpUpdate)
}

// Patch partially updates an existing item of type T in the datastore.
// Identical to Update but passes OpPatch to validators and auditors
// so they can distinguish partial updates from full replacements.
func (w *Wrapper[T]) Patch(ctx context.Context, id string, item T) (*T, error) {
	return w.updateWithOp(ctx, id, item, metadata.OpPatch)
}

// updateWithOp is the shared implementation for Update and Patch.
func (w *Wrapper[T]) updateWithOp(ctx context.Context, id string, item T, op metadata.Operation) (*T, error) {
	ctx, cancel := context.WithTimeout(ctx, w.Store.GetTimeout())
	defer cancel()

	// Get metadata from context
	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	// Validate item exists (and belongs to parent chain if applicable)
	// This also provides the old value for validation
	existing, err := w.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	// Re-enforce tenant field on update (prevents cross-tenant moves)
	if err := w.setTenantField(ctx, &item); err != nil {
		return nil, err
	}

	// Re-enforce ownership fields on update (prevents reassigning or orphaning the row)
	w.reassertOwnership(ctx, meta, existing, &item)

	// Re-enforce the parent link (prevents moving the row to another parent or orphaning it)
	w.reassertParentKey(meta, existing, &item)

	// The identity field of the caller's own row always holds the caller's user ID
	if err := setCurrentUserField(ctx, meta, &item); err != nil {
		return nil, err
	}

	// Partition fields must stay within the caller's access (prevents moving the row out of it)
	if err := w.enforcePartitionWrite(ctx, meta, existing, &item); err != nil {
		return nil, err
	}

	// Run custom validation with old and new values
	if err := w.runValidation(ctx, meta, op, existing, &item); err != nil {
		return nil, err
	}

	// If audit is configured, wrap in transaction
	if meta.Auditor != nil {
		err = w.runInTx(ctx, func(ctx context.Context, tx bun.Tx) error {
			// Update the item
			err := tx.NewUpdate().Model(&item).WherePK().Returning(w.returningAll()).Scan(ctx)
			if err != nil {
				return err
			}
			// Run audit with old and new values
			return w.runAudit(ctx, tx, meta, op, existing, &item)
		})
	} else {
		// No audit, just update directly
		err = w.getDB(ctx).NewUpdate().Model(&item).WherePK().Returning(w.returningAll()).Scan(ctx)
	}

	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, w.translateError(err)
	}

	w.afterCommit(ctx, meta, op, existing, &item)

	return &item, nil
}

// Delete removes an item of type T from the datastore by ID
// The id parameter is a string to support both integer and UUID primary keys
func (w *Wrapper[T]) Delete(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, w.Store.GetTimeout())
	defer cancel()

	// Get metadata from context
	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return err
	}

	// Validate item exists (and belongs to parent chain if applicable)
	// This also provides the item for validation
	existing, err := w.Get(ctx, id)
	if err != nil {
		return err
	}

	// Run custom validation with old value (new is nil for delete)
	if err := w.runValidation(ctx, meta, metadata.OpDelete, existing, nil); err != nil {
		return err
	}

	var item T
	var result sql.Result

	// If audit is configured, wrap in transaction
	if meta.Auditor != nil {
		err = w.runInTx(ctx, func(ctx context.Context, tx bun.Tx) error {
			// Delete the item using ?PKs to support any PK type. The column is left
			// unqualified because not every dialect aliases the table in a DELETE.
			var txErr error
			result, txErr = tx.NewDelete().Model(&item).Where("?PKs = ?", id).Exec(ctx)
			if txErr != nil {
				return txErr
			}
			// Run audit with old value (new is nil for delete)
			return w.runAudit(ctx, tx, meta, metadata.OpDelete, existing, nil)
		})
	} else {
		// No audit, just delete directly using ?PKs to support any PK type
		result, err = w.getDB(ctx).NewDelete().Model(&item).Where("?PKs = ?", id).Exec(ctx)
	}

	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return w.translateError(err)
	}

	// Check if any rows were affected
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return apperrors.ErrNotFound
	}

	w.afterCommit(ctx, meta, metadata.OpDelete, existing, nil)

	return nil
}

// getWithMeta retrieves a single item by ID using metadata
// This allows validating parent existence with full chain validation
// Relations can be loaded via ?include= query parameter (parsed into QueryOptions.Include)
// The id parameter is a string to support both integer and UUID primary keys
func (w *Wrapper[T]) getWithMeta(ctx context.Context, meta *metadata.TypeMetadata, id string) (interface{}, error) {
	ctx, cancel := context.WithTimeout(ctx, w.Store.GetTimeout())
	defer cancel()

	// Create new instance of the type from metadata
	item := reflect.New(meta.ModelType).Interface()
	query := w.getDB(ctx).NewSelect().Model(item)

	// Apply parent chain, ownership, tenant, partition, and share scoping
	query, err := w.rowAccess(ctx, query, meta)
	if err != nil {
		return nil, err
	}

	// Get query options from context and apply relation includes
	opts := metadata.QueryOptionsFromContext(ctx)
	query = w.applyRelationIncludes(ctx, query, opts, meta)

	// Filter by ID using Bun's table primary key placeholder
	query = query.Where("?TablePKs = ?", id)

	if err := query.Scan(ctx); err != nil {
		// Pass through context errors unchanged
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apperrors.ErrNotFound
		}
		// Check for connection issues
		if errors.Is(err, sql.ErrConnDone) {
			return nil, apperrors.ErrUnavailable
		}
		return nil, err
	}

	return item, nil
}

// setForeignKey sets the foreign key field on the item using reflection.
// parentItem is the parent object from which we extract the primary key value.
// parentPKField specifies the parent's primary key field name (from parentMeta.PKField).
func (w *Wrapper[T]) setForeignKey(item *T, foreignKeyCol string, parentItem interface{}, parentPKField string) error {
	itemValue := reflect.ValueOf(item).Elem()
	fieldName := w.goNameFromColumn(itemValue.Type(), foreignKeyCol)
	if fieldName == "" {
		return fmt.Errorf("no field found for column %s", foreignKeyCol)
	}
	fkField := itemValue.FieldByName(fieldName)
	if !fkField.IsValid() || !fkField.CanSet() {
		return fmt.Errorf("cannot set foreign key field %s", fieldName)
	}

	// Extract the PK from the parent item
	parentValue := reflect.ValueOf(parentItem)
	if parentValue.Kind() == reflect.Pointer {
		parentValue = parentValue.Elem()
	}
	parentIDField := parentValue.FieldByName(parentPKField)
	if !parentIDField.IsValid() {
		return fmt.Errorf("parent item has no %s field", parentPKField)
	}

	// Set the foreign key based on its type
	switch fkField.Kind() {
	case reflect.Int, reflect.Int64:
		// FK is int, parent ID should be int
		if parentIDField.Kind() == reflect.Int || parentIDField.Kind() == reflect.Int64 {
			fkField.SetInt(parentIDField.Int())
		} else {
			return fmt.Errorf("foreign key field %s is int but parent %s is %s", fieldName, parentPKField, parentIDField.Type())
		}
	case reflect.String:
		// FK is string (for UUID stored as string)
		fkField.SetString(fmt.Sprintf("%v", parentIDField.Interface()))
	default:
		// For uuid.UUID or other types, try direct assignment if types match
		if fkField.Type() == parentIDField.Type() {
			fkField.Set(parentIDField)
		} else {
			return fmt.Errorf("cannot set foreign key field %s: type mismatch (field: %s, parent: %s)",
				fieldName, fkField.Type(), parentIDField.Type())
		}
	}

	return nil
}

// hasColumn checks if a model type has a field matching the given SQL column name.
func (w *Wrapper[T]) hasColumn(t reflect.Type, colName string) bool {
	if colName == "" {
		return false
	}
	return w.Store.GetDB().Table(t).HasField(colName)
}

// goNameFromColumn resolves a SQL column name to its Go struct field name using Bun's schema.
func (w *Wrapper[T]) goNameFromColumn(t reflect.Type, colName string) string {
	field := w.Store.GetDB().Table(t).LookupField(colName)
	if field == nil {
		return ""
	}
	return field.GoName
}

// applyParentFiltersWithMeta applies parent ID filters, JOINs, and parent tenant filters using
// the metadata chain. Parent ownership and partition conditions are returned rather than
// applied, so the caller can combine them with the row's own access and any share setting.
func (w *Wrapper[T]) applyParentFiltersWithMeta(ctx context.Context, query *bun.SelectQuery, currentMeta *metadata.TypeMetadata) (*bun.SelectQuery, []clause, error) {
	// Metadata is required - nil means programming error
	if currentMeta == nil {
		return nil, nil, fmt.Errorf("metadata is nil for type")
	}

	// If no parent, this is a root resource - no filters needed
	if currentMeta.ParentMeta == nil {
		return query, nil, nil
	}

	// On a request evaluated by the auth middleware, a nested type is only reachable through its
	// parent: a level without its parent's ID matches no rows rather than every row. Callers
	// without a request context (internal service use) are not scoped by parent, as with
	// partitions.
	parentIDs, _ := ctx.Value(metadata.ParentIDsKey).(map[string]string)
	_, enforced := ctx.Value(metadata.IncludePartitionScopesKey).(map[string]metadata.PartitionScope)
	if parentIDs == nil && !enforced {
		return query, nil, nil
	}

	// Walk up the parent chain to collect all join info
	// Build list from child -> parent -> grandparent
	type joinInfo struct {
		childType     reflect.Type
		childTable    string
		childFKCol    string
		parentJoinCol string
		parentTable   string
		parentURLUUID string
		parentMeta    *metadata.TypeMetadata
	}

	var joins []joinInfo
	childMeta := currentMeta
	parentMeta := currentMeta.ParentMeta

	// Walk up the chain using ParentMeta pointers
	for parentMeta != nil {
		joins = append(joins, joinInfo{
			childType:     childMeta.ModelType,
			childTable:    childMeta.TableName,
			childFKCol:    childMeta.ForeignKeyCol,
			parentJoinCol: defaultParentJoinCol(childMeta.ParentJoinCol),
			parentTable:   parentMeta.TableName,
			parentURLUUID: parentMeta.URLParamUUID,
			parentMeta:    parentMeta,
		})

		// Move up the chain
		childMeta = parentMeta
		parentMeta = parentMeta.ParentMeta
	}

	// Get parents needing ownership filtering (set by auth middleware)
	parentsNeedingOwnership, _ := ctx.Value(metadata.ParentOwnershipKey).([]*metadata.TypeMetadata)

	// Get parents needing tenant filtering (set by auth middleware)
	parentsNeedingTenant, _ := ctx.Value(metadata.ParentTenantKey).([]*metadata.TypeMetadata)

	// Get UserID and TenantID from AuthInfo for parent filtering
	var ownershipUserID string
	var tenantID string
	if authInfo, ok := ctx.Value(metadata.AuthInfoKey).(*metadata.AuthInfo); ok && authInfo != nil {
		ownershipUserID = authInfo.UserID
		tenantID = authInfo.TenantID
	}

	// Now build the JOINs and WHERE clauses
	var restrict []clause
	baseType := currentMeta.ModelType
	for _, join := range joins {
		parentID, exists := parentIDs[join.parentURLUUID]
		if !exists {
			if enforced {
				return query, []clause{noRows}, nil
			}
			continue
		}

		// Determine if FK is on child or parent by checking if child has the FK field
		fkOnChild := w.hasColumn(join.childType, join.childFKCol)

		// Check if child is the base model being queried
		if join.childType == baseType {
			// Child is the base model, use ?TableAlias
			if fkOnChild {
				// Normal case: child.FK = parent.joinCol
				query = query.Join("JOIN ? ON ?TableAlias.? = ?.?", bun.Ident(join.parentTable), bun.Ident(join.childFKCol), bun.Ident(join.parentTable), bun.Ident(join.parentJoinCol))
			} else {
				// Inverted case: parent.FK = child.joinCol
				query = query.Join("JOIN ? ON ?.? = ?TableAlias.?", bun.Ident(join.parentTable), bun.Ident(join.parentTable), bun.Ident(join.childFKCol), bun.Ident(join.parentJoinCol))
			}
		} else {
			// Child is a previously joined table, use table name
			if fkOnChild {
				// Normal case: child.FK = parent.joinCol
				query = query.Join("JOIN ? ON ?.? = ?.?", bun.Ident(join.parentTable), bun.Ident(join.childTable), bun.Ident(join.childFKCol), bun.Ident(join.parentTable), bun.Ident(join.parentJoinCol))
			} else {
				// Inverted case: parent.FK = child.joinCol
				query = query.Join("JOIN ? ON ?.? = ?.?", bun.Ident(join.parentTable), bun.Ident(join.parentTable), bun.Ident(join.childFKCol), bun.Ident(join.childTable), bun.Ident(join.parentJoinCol))
			}
		}

		// WHERE parent_table.<pk> = ? (the parent's real PK column, not literally "id")
		query = query.Where("?.? = ?", bun.Ident(join.parentTable), bun.Ident(w.pkColumn(join.parentMeta)), parentID)

		// Issue #28 fix: ownership condition for this parent if needed
		if slices.Contains(parentsNeedingOwnership, join.parentMeta) && ownershipUserID != "" && len(join.parentMeta.OwnershipFields) > 0 {
			ref := columnRef{table: join.parentMeta.TableName}
			bypass := w.scopedBypassClauses(ctx, join.parentMeta, ref, join.parentMeta.BypassScopes)
			restrict = append(restrict, w.ownedClause(join.parentMeta, ref, join.parentMeta.OwnershipFields, ownershipUserID, bypass))
		}

		// Issue #64: Apply tenant filter for this parent if needed
		if slices.Contains(parentsNeedingTenant, join.parentMeta) && tenantID != "" {
			query = w.applyParentTenantFilter(query, join.parentMeta, tenantID)
		}

		// The parent in the URL must be within the caller's partition access
		restrict = append(restrict, w.partitionRestrict(ctx, join.parentMeta, columnRef{table: join.parentTable}, "")...)
	}

	return query, restrict, nil
}

// ownedClause builds a single grouped condition that a row of meta at ref is owned by userID
// through any of fields, or is covered by one of the bypass clauses. The OR is grouped so
// it cannot split the surrounding AND conditions (parent, tenant, filters, primary key).
// Fields that do not resolve to a column are skipped; if none resolve and there is no
// bypass, no rows match.
func (w *Wrapper[T]) ownedClause(meta *metadata.TypeMetadata, ref columnRef, fields []string, userID string, bypass []clause) clause {
	itemType := derefType(meta.ModelType)

	var conditions []clause
	for _, fieldName := range fields {
		colName, err := ColumnName(itemType, fieldName)
		if err != nil {
			continue
		}
		col, args := ref.column(colName)
		conditions = append(conditions, clause{query: col + " = ?", args: append(args, userID)})
	}
	conditions = append(conditions, bypass...)

	if len(conditions) == 0 {
		return noRows
	}
	return joinClauses(conditions, " OR ")
}

// ownershipClauses returns the ownership condition for the rows of meta when ownership is
// enforced in context, or nil when it does not apply (not enforced, no fields, or a bypass scope).
// Uses the provided metadata for ownership configuration.
func (w *Wrapper[T]) ownershipClauses(ctx context.Context, meta *metadata.TypeMetadata) ([]clause, error) {
	// Check if ownership is enforced
	enforced, ok := ctx.Value(metadata.OwnershipEnforcedKey).(bool)
	if !ok || !enforced {
		return nil, nil
	}

	// Get ownership information from context
	userID, ok := ctx.Value(metadata.OwnershipUserIDKey).(string)
	if !ok || userID == "" {
		return nil, fmt.Errorf("ownership enforced but user ID missing from context")
	}

	// Ownership fields and bypass scopes for this request's method (or the type-wide config)
	ownershipFields, bypassScopes := ownershipScope(ctx, meta)
	if len(ownershipFields) == 0 {
		return nil, nil
	}

	// User has a bypass scope, don't apply ownership filter
	if hasBypassScope(ctx, bypassScopes) {
		return nil, nil
	}

	itemType := derefType(meta.ModelType)
	for _, fieldName := range ownershipFields {
		if _, err := ColumnName(itemType, fieldName); err != nil {
			return nil, fmt.Errorf("failed to get column name for ownership field: %w", err)
		}
	}

	// (field1 = ? OR field2 = ? OR <scoped bypass>), qualified with ?TableAlias so JOINs don't clash
	bypass := w.scopedBypassClauses(ctx, meta, columnRef{}, bypassScopes)
	return []clause{w.ownedClause(meta, columnRef{}, ownershipFields, userID, bypass)}, nil
}

// setOwnershipField sets the ownership field on an item if enforced in context
// Uses metadata from context to determine which field to set. When several
// ownership fields are configured only the first, OwnershipFields[0], is set.
// Always sets the field when ownership is configured, regardless of bypass scopes
// (Bypass scopes only affect filtering on reads, not field population on creates)
func (w *Wrapper[T]) setOwnershipField(ctx context.Context, item *T) error {
	// Check if ownership is enforced
	enforced, ok := ctx.Value(metadata.OwnershipEnforcedKey).(bool)
	if !ok || !enforced {
		return nil
	}

	// Get ownership information from context
	userID, ok := ctx.Value(metadata.OwnershipUserIDKey).(string)
	if !ok || userID == "" {
		return fmt.Errorf("ownership enforced but user ID missing from context")
	}

	// Get metadata from context
	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return nil
	}
	ownershipFields, _ := ownershipScope(ctx, meta)
	if len(ownershipFields) == 0 {
		// No ownership configured for this type
		return nil
	}

	// Always set the ownership field when creating, even if user has bypass scope
	// Bypass scopes only affect read filtering, not field population on create
	// This ensures admins still "own" resources they create by default
	itemValue := reflect.ValueOf(item).Elem()
	field := itemValue.FieldByName(ownershipFields[0])
	if !field.IsValid() || !field.CanSet() {
		return fmt.Errorf("cannot set ownership field %s", ownershipFields[0])
	}

	// Set as string (ownership fields should be string type)
	if field.Kind() != reflect.String {
		return fmt.Errorf("ownership field %s must be string type, got %s", ownershipFields[0], field.Kind())
	}

	field.SetString(userID)
	return nil
}

// applyTenantFilter applies tenant scoping to a query if enforced in context.
// For IsTenantTable types, filters by PK = tenantID.
// For WithTenantScope types, filters by tenant_field = tenantID.
func (w *Wrapper[T]) applyTenantFilter(ctx context.Context, query *bun.SelectQuery, meta *metadata.TypeMetadata) (*bun.SelectQuery, error) {
	// Check if tenant scoping is active
	enforced, ok := ctx.Value(metadata.TenantScopedKey).(bool)
	if !ok || !enforced {
		return query, nil
	}

	// Get tenant ID from context
	tenantID, ok := ctx.Value(metadata.TenantIDValueKey).(string)
	if !ok || tenantID == "" {
		return nil, fmt.Errorf("tenant scoped but tenant ID missing from context")
	}

	// Skip if this type has no tenant configuration
	if meta == nil || (meta.TenantField == "" && !meta.IsTenantTable) {
		return query, nil
	}

	if meta.IsTenantTable {
		// IsTenantTable: the PK IS the tenant ID
		query = query.Where("?TableAlias.? = ?", bun.Ident(w.pkColumn(meta)), tenantID)
	} else {
		// WithTenantScope: filter by the named tenant field
		colName, err := ColumnName(derefType(meta.ModelType), meta.TenantField)
		if err != nil {
			return nil, fmt.Errorf("failed to get column name for tenant field: %w", err)
		}
		query = query.Where("?TableAlias.? = ?", bun.Ident(colName), tenantID)
	}

	return query, nil
}

// applyParentTenantFilter adds tenant WHERE clause for a parent table (used during parent chain JOINs)
func (w *Wrapper[T]) applyParentTenantFilter(query *bun.SelectQuery, parentMeta *metadata.TypeMetadata, tenantID string) *bun.SelectQuery {
	if parentMeta.TenantField == "" {
		return query
	}

	colName, err := ColumnName(derefType(parentMeta.ModelType), parentMeta.TenantField)
	if err != nil {
		return query
	}

	query = query.Where("?.? = ?", bun.Ident(parentMeta.TableName), bun.Ident(colName), tenantID)
	return query
}

// setTenantField sets the tenant field on an item if tenant scoping is active in context.
// Does not set for IsTenantTable types (the PK is the tenant ID, not a separate field).
func (w *Wrapper[T]) setTenantField(ctx context.Context, item *T) error {
	// Check if tenant scoping is active
	enforced, ok := ctx.Value(metadata.TenantScopedKey).(bool)
	if !ok || !enforced {
		return nil
	}

	// Get tenant ID from context
	tenantID, ok := ctx.Value(metadata.TenantIDValueKey).(string)
	if !ok || tenantID == "" {
		return fmt.Errorf("tenant scoped but tenant ID missing from context")
	}

	// Get metadata from context
	meta, err := metadata.FromContext(ctx)
	if err != nil || meta.TenantField == "" || meta.IsTenantTable {
		return nil
	}

	// Set the tenant field via reflection
	itemValue := reflect.ValueOf(item).Elem()
	field := itemValue.FieldByName(meta.TenantField)
	if !field.IsValid() || !field.CanSet() {
		return fmt.Errorf("cannot set tenant field %s", meta.TenantField)
	}

	if field.Kind() != reflect.String {
		return fmt.Errorf("tenant field %s must be string type, got %s", meta.TenantField, field.Kind())
	}

	field.SetString(tenantID)
	return nil
}

// convertFilterValues converts a string filter value to the appropriate Go type(s)
// based on the model field's type. For non-string types, comma-separated values
// are split and each value is converted. For string types, the value is kept intact
// since commas could be part of the string value itself.
// Returns a slice of converted values.
func convertFilterValues(ctx context.Context, modelType reflect.Type, fieldName string, val string) []any {
	field, found := modelType.FieldByName(fieldName)
	if !found {
		return []any{val}
	}

	// String fields: don't split - comma could be part of the value
	if field.Type.Kind() == reflect.String {
		return []any{val}
	}

	// Non-string fields: split by comma and convert each
	parts := strings.Split(val, ",")
	result := make([]any, len(parts))
	for i, part := range parts {
		result[i] = convertSingleValue(ctx, field.Type.Kind(), fieldName, strings.TrimSpace(part))
	}
	return result
}

// convertSingleValue converts a single string value to the appropriate Go type
func convertSingleValue(ctx context.Context, kind reflect.Kind, fieldName string, val string) any {
	switch kind {
	case reflect.Bool:
		return val == "true" || val == "1"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		i, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			slog.DebugContext(ctx, "failed to parse filter value as int", "field", fieldName, "value", val, "error", err)
			return val
		}
		return i
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		u, err := strconv.ParseUint(val, 10, 64)
		if err != nil {
			slog.DebugContext(ctx, "failed to parse filter value as uint", "field", fieldName, "value", val, "error", err)
			return val
		}
		return u
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(val, 64)
		if err != nil {
			slog.DebugContext(ctx, "failed to parse filter value as float", "field", fieldName, "value", val, "error", err)
			return val
		}
		return f
	}
	return val
}

// getZeroValue returns the zero value for a field type
func getZeroValue(modelType reflect.Type, fieldName string) any {
	field, found := modelType.FieldByName(fieldName)
	if !found {
		return ""
	}
	return reflect.Zero(field.Type).Interface()
}

// splitStringValues splits a single comma-separated string value into multiple trimmed values
func splitStringValues(vals []any) []any {
	if len(vals) != 1 {
		return vals
	}
	strVal, ok := vals[0].(string)
	if !ok || !strings.Contains(strVal, ",") {
		return vals
	}
	parts := strings.Split(strVal, ",")
	result := make([]any, len(parts))
	for i, p := range parts {
		result[i] = strings.TrimSpace(p)
	}
	return result
}

// computeAggregates computes count and/or sum aggregates for the query.
// When both count and sums are requested, they're combined into a single query.
// Fields not in the SummableFields allowlist or without a valid column mapping return 0 with slog warning.
// The database handles type validation — SUM on non-numeric columns will return a database error.
func (w *Wrapper[T]) computeAggregates(ctx context.Context, query *bun.SelectQuery, opts *metadata.QueryOptions, meta *metadata.TypeMetadata) (int, map[string]float64, error) {
	var totalCount int
	var sums map[string]float64

	// Build aggregation query - clone the base query to preserve WHERE conditions
	aggQuery := w.getDB(ctx).NewSelect().
		TableExpr("(?) AS subq", query.Clone())

	// Track which fields to actually sum (valid ones)
	validSumFields := make(map[string]string) // fieldName -> colName

	// Initialize sums map if any sums requested
	if len(opts.Sums) > 0 {
		sums = make(map[string]float64)

		for _, field := range opts.Sums {
			// Initialize all requested fields to 0 (security: don't reveal which fields are valid)
			sums[field] = 0

			// Check if field is in allowlist
			if !slices.Contains(meta.SummableFields, field) {
				slog.WarnContext(ctx, "sum requested for field not in SummableFields", "field", field, "type", meta.TypeName)
				continue
			}

			// Get column name
			colName, err := ColumnName(meta.ModelType, field)
			if err != nil {
				slog.WarnContext(ctx, "sum requested for field with invalid column mapping", "field", field, "type", meta.TypeName, "error", err)
				continue
			}

			validSumFields[field] = colName
		}
	}

	// Build the SELECT clause with aggregates
	hasCount := opts.CountTotal
	hasSums := len(validSumFields) > 0

	switch {
	case hasCount && hasSums:
		aggQuery = aggQuery.ColumnExpr("COUNT(*) AS count")
		for field, colName := range validSumFields {
			aggQuery = aggQuery.ColumnExpr("COALESCE(SUM(?), 0) AS ?", bun.Ident(colName), bun.Ident("sum_"+field))
		}
	case hasCount:
		aggQuery = aggQuery.ColumnExpr("COUNT(*) AS count")
	case hasSums:
		for field, colName := range validSumFields {
			aggQuery = aggQuery.ColumnExpr("COALESCE(SUM(?), 0) AS ?", bun.Ident(colName), bun.Ident("sum_"+field))
		}
	default:
		// No valid aggregates - return early
		return 0, sums, nil
	}

	// Execute the aggregate query
	rows, err := aggQuery.Rows(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = rows.Close() }()

	if rows.Next() {
		// Build scan destinations based on what we're selecting
		cols, _ := rows.Columns()
		scanDests := make([]any, len(cols))
		results := make(map[string]float64)

		for i, col := range cols {
			var val float64
			scanDests[i] = &val
			results[col] = 0
		}

		if err := rows.Scan(scanDests...); err != nil {
			return 0, nil, err
		}

		// Extract results
		for i, col := range cols {
			results[col] = *scanDests[i].(*float64)
		}

		if opts.CountTotal {
			totalCount = int(results["count"])
		}

		for field := range validSumFields {
			if val, ok := results["sum_"+field]; ok {
				sums[field] = val
			}
		}
	}

	return totalCount, sums, nil
}

// applyQueryFilters applies filters from QueryOptions to the query
// Only fields in metadata.FilterableFields are allowed (others silently ignored)
// Supports relation paths like "Account.Status" or "Account.User.Email"
// Supports relation-level operators: exists, count_eq, count_neq, count_gt, count_gte, count_lt, count_lte
//
// Single-value operators (eq, neq, gt, gte, lt, lte, like, ilike): use first value if multiple provided
// Multi-value operators (in, nin): use all values
// Range operators (bt, nbt): require exactly 2 values; if fewer provided, zero value is used for missing
func (w *Wrapper[T]) applyQueryFilters(ctx context.Context, query *bun.SelectQuery, opts *metadata.QueryOptions, meta *metadata.TypeMetadata) *bun.SelectQuery {
	if opts == nil || len(opts.Filters) == 0 {
		return query
	}

	allowedIncludes := metadata.AllowedIncludesFromContext(ctx)

	for field, filter := range opts.Filters {
		// Relation-level operators (exists, count_*) — the entire field key is a relation path
		if relationOps[filter.Operator] {
			query = w.applyRelationFilter(ctx, query, meta, field, filter, allowedIncludes)
			continue
		}

		path := parseRelationPath(field)

		// Relation path filter (child or parent field)
		if len(path.relations) > 0 {
			firstRel := path.relations[0]
			if meta.ChildMeta != nil {
				if _, isChild := meta.ChildMeta[firstRel]; isChild {
					if !isRelationAuthorized(allowedIncludes, strings.Join(path.relations, ".")) {
						continue
					}
					query = w.applyChildFieldFilter(ctx, query, meta, path, filter)
					continue
				}
			}
			if !isRelationAuthorized(allowedIncludes, strings.Join(path.relations, ".")) {
				continue
			}
			query = w.applyParentFieldFilter(ctx, query, meta, path, filter)
			continue
		}

		// Direct field filter - skip fields not in allowlist
		if !slices.Contains(meta.FilterableFields, field) {
			continue
		}

		colName, err := ColumnName(meta.ModelType, field)
		if err != nil {
			continue
		}

		vals := prepareFilterValues(ctx, meta.ModelType, field, filter)
		query = applyFilter(query, "", colName, filter.Operator, vals, w.Store.IlikeOp())
	}
	return query
}

// prepareFilterValues converts and validates filter values, handling operator-specific requirements
func prepareFilterValues(ctx context.Context, modelType reflect.Type, field string, filter metadata.FilterValue) []interface{} {
	vals := convertFilterValues(ctx, modelType, field, filter.Value)

	if len(vals) > 1 && singleValueOps[filter.Operator] {
		slog.WarnContext(ctx, "filter operator expects single value, using first", "operator", filter.Operator, "field", field, "values", len(vals))
	}

	if rangeOps[filter.Operator] && len(vals) != 2 {
		slog.WarnContext(ctx, "filter operator expects exactly 2 values, padding with zero value", "operator", filter.Operator, "field", field, "values", len(vals))
		for len(vals) < 2 {
			vals = append(vals, getZeroValue(modelType, field))
		}
	}

	if filter.Operator == metadata.OpIn || filter.Operator == metadata.OpNin {
		vals = splitStringValues(vals)
	}

	return vals
}

// applyFilter applies a filter to a query. Pass "" for tableName to use ?TableAlias (base query).
func applyFilter(query *bun.SelectQuery, tableName, colName, operator string, vals []interface{}, ilikeOp string) *bun.SelectQuery {
	if len(vals) == 0 {
		return query
	}

	// Build table.column reference - either "?TableAlias.?" or "?.?" with table ident
	var tblCol string
	var args []interface{}
	if tableName == "" {
		tblCol = "?TableAlias.?"
		args = []interface{}{bun.Ident(colName)}
	} else {
		tblCol = "?.?"
		args = []interface{}{bun.Ident(tableName), bun.Ident(colName)}
	}

	switch operator {
	case metadata.OpIlike:
		return query.Where(tblCol+" "+ilikeOp+" ?", append(args, vals[0])...)
	case metadata.OpIn:
		return query.Where(tblCol+" IN (?)", append(args, bun.List(vals))...)
	case metadata.OpNin:
		return query.Where(tblCol+" NOT IN (?)", append(args, bun.List(vals))...)
	case metadata.OpBt:
		if len(vals) < 2 {
			return query
		}
		return query.Where(tblCol+" BETWEEN ? AND ?", append(args, vals[0], vals[1])...)
	case metadata.OpNbt:
		if len(vals) < 2 {
			return query
		}
		return query.Where(tblCol+" NOT BETWEEN ? AND ?", append(args, vals[0], vals[1])...)
	default:
		op := filterOps[operator]
		if op == "" {
			op = "="
		}
		return query.Where(tblCol+" "+op+" ?", append(args, vals[0])...)
	}
}

// applyQuerySorting applies sorting from QueryOptions to the query.
// Falls back to metadata.DefaultSort if no sort specified.
// Only fields in metadata.SortableFields are allowed (others silently ignored).
// Always appends the PK as a final tie-breaker to guarantee deterministic ordering.
// For backward cursor pagination (?before=), all sort directions are reversed.
func (w *Wrapper[T]) applyQuerySorting(query *bun.SelectQuery, opts *metadata.QueryOptions, meta *metadata.TypeMetadata) *bun.SelectQuery {
	hasPKSort := false
	reverseDir := opts != nil && opts.Before != "" && meta.Pagination == metadata.CursorPagination

	// Use sort from options if provided
	if opts != nil && len(opts.Sort) > 0 {
		for _, sort := range opts.Sort {
			if !slices.Contains(meta.SortableFields, sort.Field) {
				continue // skip invalid sort fields
			}

			if sort.Field == meta.PKField {
				hasPKSort = true
			}

			colName, err := ColumnName(meta.ModelType, sort.Field)
			if err != nil {
				continue
			}

			desc := sort.Desc
			if reverseDir {
				desc = !desc
			}

			if desc {
				query = query.OrderExpr("?TableAlias.? DESC", bun.Ident(colName))
			} else {
				query = query.OrderExpr("?TableAlias.? ASC", bun.Ident(colName))
			}
		}
	} else if meta.DefaultSort != "" {
		// Fall back to default sort from metadata
		field := meta.DefaultSort
		desc := false
		if strings.HasPrefix(field, "-") {
			desc = true
			field = field[1:]
		}

		if field == meta.PKField {
			hasPKSort = true
		}

		if reverseDir {
			desc = !desc
		}

		colName, err := ColumnName(meta.ModelType, field)
		if err == nil {
			if desc {
				query = query.OrderExpr("?TableAlias.? DESC", bun.Ident(colName))
			} else {
				query = query.OrderExpr("?TableAlias.? ASC", bun.Ident(colName))
			}
		}
	}

	// Always append PK as final tie-breaker for deterministic ordering
	if !hasPKSort && meta.PKField != "" {
		pkCol, err := ColumnName(meta.ModelType, meta.PKField)
		if err == nil {
			desc := reverseDir // normally ASC, reversed for backward
			if desc {
				query = query.OrderExpr("?TableAlias.? DESC", bun.Ident(pkCol))
			} else {
				query = query.OrderExpr("?TableAlias.? ASC", bun.Ident(pkCol))
			}
		}
	}

	return query
}

// applyQueryPagination applies limit/offset from QueryOptions to the query.
// Uses metadata defaults if not specified in options.
// For cursor mode, fetches limit+1 items (N+1 trick) to detect has_more.
// Returns the requested limit (before N+1 adjustment) so the caller can trim.
func (w *Wrapper[T]) applyQueryPagination(query *bun.SelectQuery, opts *metadata.QueryOptions, meta *metadata.TypeMetadata) int {
	limit := meta.DefaultLimit
	offset := 0

	if opts != nil {
		if opts.Limit > 0 {
			limit = opts.Limit
		}
		if opts.Offset > 0 {
			offset = opts.Offset
		}
	}

	// Enforce max limit if configured
	if meta.MaxLimit > 0 && limit > meta.MaxLimit {
		limit = meta.MaxLimit
	}

	requestedLimit := limit

	// N+1 trick for cursor mode: fetch one extra to detect has_more
	cursorMode := meta.Pagination == metadata.CursorPagination &&
		(opts == nil || (opts.After != "" || opts.Before != "" || opts.Offset == 0))
	if cursorMode && limit > 0 {
		_ = query.Limit(int64(limit) + 1)
	} else if limit > 0 {
		_ = query.Limit(int64(limit))
	}

	if offset > 0 {
		_ = query.Offset(int64(offset))
	}

	return requestedLimit
}

// applyCursorWhere adds a keyset WHERE clause for cursor-based pagination.
// It builds a disjunctive condition that respects per-column sort direction,
// which is necessary because SQL row-value comparison applies a single
// comparison direction uniformly and cannot handle mixed ASC/DESC sorts.
//
// For columns (A DESC, B ASC, PK ASC) with cursor values (a, b, pk),
// the forward ("after") condition expands to:
//
//	(A < a) OR (A = a AND B > b) OR (A = a AND B = b AND PK > pk)
func (w *Wrapper[T]) applyCursorWhere(query *bun.SelectQuery, opts *metadata.QueryOptions, meta *metadata.TypeMetadata) (*bun.SelectQuery, error) {
	cursorStr := opts.After
	backward := opts.Before != ""
	if backward {
		cursorStr = opts.Before
	}

	if cursorStr == "" {
		return query, nil
	}

	cursor, err := metadata.DecodeCursor(cursorStr)
	if err != nil {
		return nil, err
	}

	sortCols := w.effectiveSortColumns(opts, meta)

	if len(cursor.Values) != len(sortCols) {
		return nil, fmt.Errorf("%w: expected %d sort values, got %d", apperrors.ErrInvalidCursor, len(sortCols), len(cursor.Values))
	}

	pkCol, err := ColumnName(meta.ModelType, meta.PKField)
	if err != nil {
		return nil, fmt.Errorf("invalid cursor: cannot resolve PK column: %w", err)
	}

	// Build per-column operators based on effective sort direction.
	// applyQuerySorting already reverses directions for "before", so the
	// effective directions here account for backward navigation.
	type colInfo struct {
		col string // column name, will be wrapped in bun.Ident
		val any
		op  string // ">" for ASC, "<" for DESC
	}

	cols := make([]colInfo, 0, len(sortCols)+1)
	for i, sc := range sortCols {
		op := ">"
		if sc.desc {
			op = "<"
		}
		if backward {
			if op == ">" {
				op = "<"
			} else {
				op = ">"
			}
		}
		cols = append(cols, colInfo{
			col: sc.col,
			val: w.cursorValue(meta.ModelType, sc.col, cursor.Values[i]),
			op:  op,
		})
	}

	// PK tie-breaker: normally ASC (>), reversed for backward (<)
	pkOp := ">"
	if backward {
		pkOp = "<"
	}
	cols = append(cols, colInfo{
		col: pkCol,
		val: cursor.PK,
		op:  pkOp,
	})

	// Build disjunctive normal form:
	// (c0 op v0) OR (c0 = v0 AND c1 op v1) OR ... OR (c0 = v0 AND ... AND cN op vN)
	var orClauses []string
	var allVals []any

	for i := range cols {
		var andParts []string
		for j := 0; j < i; j++ {
			andParts = append(andParts, "?TableAlias.? = ?")
			allVals = append(allVals, bun.Ident(cols[j].col), cols[j].val)
		}
		andParts = append(andParts, "?TableAlias.? "+cols[i].op+" ?")
		allVals = append(allVals, bun.Ident(cols[i].col), cols[i].val)

		orClauses = append(orClauses, "("+strings.Join(andParts, " AND ")+")")
	}

	whereExpr := "(" + strings.Join(orClauses, " OR ") + ")"
	query = query.Where(whereExpr, allVals...)

	return query, nil
}

// sortColumn holds a resolved sort column name and direction
type sortColumn struct {
	col  string
	desc bool
}

// effectiveSortColumns returns the resolved column names and directions for the current sort,
// excluding the PK tie-breaker (which is handled separately).
func (w *Wrapper[T]) effectiveSortColumns(opts *metadata.QueryOptions, meta *metadata.TypeMetadata) []sortColumn {
	var cols []sortColumn

	if opts != nil && len(opts.Sort) > 0 {
		for _, sort := range opts.Sort {
			if !slices.Contains(meta.SortableFields, sort.Field) {
				continue
			}
			if sort.Field == meta.PKField {
				continue // PK is handled as tie-breaker
			}
			colName, err := ColumnName(meta.ModelType, sort.Field)
			if err != nil {
				continue
			}
			cols = append(cols, sortColumn{col: colName, desc: sort.Desc})
		}
	} else if meta.DefaultSort != "" {
		field := meta.DefaultSort
		desc := false
		if strings.HasPrefix(field, "-") {
			desc = true
			field = field[1:]
		}
		if field != meta.PKField {
			colName, err := ColumnName(meta.ModelType, field)
			if err == nil {
				cols = append(cols, sortColumn{col: colName, desc: desc})
			}
		}
	}

	return cols
}

// buildCursorInfo generates CursorInfo from the fetched items.
// Uses N+1 detection: if len(items) > requestedLimit, there are more items.
func (w *Wrapper[T]) buildCursorInfo(items []*T, opts *metadata.QueryOptions, meta *metadata.TypeMetadata, requestedLimit int) *metadata.CursorInfo {
	info := &metadata.CursorInfo{}

	hasMore := len(items) > requestedLimit
	info.HasMore = hasMore

	// Trim to view for cursor generation (don't modify the slice yet, caller does that)
	viewItems := items
	if len(viewItems) > requestedLimit {
		viewItems = viewItems[:requestedLimit]
	}

	if len(viewItems) == 0 {
		return info
	}

	sortCols := w.effectiveSortColumns(opts, meta)

	// Build next cursor from the last item
	if hasMore || (opts != nil && opts.Before != "") {
		last := viewItems[len(viewItems)-1]
		if cursor, err := w.buildCursorFromItem(last, sortCols, meta); err == nil {
			info.NextCursor = cursor
		}
	}

	// Build prev cursor from the first item (only if we came from a cursor)
	if opts != nil && (opts.After != "" || opts.Before != "") {
		first := viewItems[0]
		if cursor, err := w.buildCursorFromItem(first, sortCols, meta); err == nil {
			info.PrevCursor = cursor
		}
	}

	return info
}

// buildCursorFromItem extracts sort field values and PK from an item to create a cursor.
func (w *Wrapper[T]) buildCursorFromItem(item *T, sortCols []sortColumn, meta *metadata.TypeMetadata) (string, error) {
	v := reflect.ValueOf(item).Elem()

	// Collect sort field values using the Go field name (not column name)
	var values []any
	for _, sc := range sortCols {
		// Reverse-lookup: column name → Go field name
		goField, err := FieldName(meta.ModelType, sc.col)
		if err != nil {
			continue
		}
		field := v.FieldByName(goField)
		if !field.IsValid() {
			continue
		}
		values = append(values, field.Interface())
	}

	// Get PK value
	pkField := v.FieldByName(meta.PKField)
	if !pkField.IsValid() {
		return "", fmt.Errorf("PK field %s not found", meta.PKField)
	}

	cursor := metadata.Cursor{
		Values: values,
		PK:     pkField.Interface(),
	}
	return metadata.EncodeCursor(cursor)
}

// runValidation executes the validator function if one is configured in metadata
// Returns a ValidationError if validation fails, nil otherwise
func (w *Wrapper[T]) runValidation(ctx context.Context, meta *metadata.TypeMetadata, op metadata.Operation, old, new *T) error {
	if meta.Validator == nil {
		return nil
	}

	// Type assert the validator function
	validator, ok := meta.Validator.(metadata.ValidatorFunc[T])
	if !ok {
		return nil // validator type mismatch, skip (shouldn't happen)
	}

	// Build validation context
	vc := metadata.ValidationContext[T]{
		Operation: op,
		Old:       old,
		New:       new,
		Ctx:       ctx,
	}

	// Run the validator
	if err := validator(vc); err != nil {
		slog.WarnContext(ctx, "validation rejected", "type", meta.TypeName, "operation", op, "reason", err.Error())
		// Wrap the error in a ValidationError to preserve the message
		return apperrors.NewValidationError(err.Error())
	}

	return nil
}

// runAudit executes the audit function if one is configured in metadata.
// The auditor returns either a single model or a []any of models; each is
// inserted in order using the provided database handle (can be tx or db).
// nil results and nil elements are skipped. Returns the first insert error.
func (w *Wrapper[T]) runAudit(ctx context.Context, db bun.IDB, meta *metadata.TypeMetadata, op metadata.Operation, old, new *T) error {
	if meta.Auditor == nil {
		return nil
	}

	// Type assert the auditor function
	auditor, ok := meta.Auditor.(metadata.AuditFunc[T])
	if !ok {
		return nil // auditor type mismatch, skip (shouldn't happen)
	}

	// Build audit context
	ac := metadata.AuditContext[T]{
		Operation: op,
		Old:       old,
		New:       new,
		Ctx:       ctx,
	}

	// Run the auditor to get the audit record(s)
	auditRecord := auditor(ac)
	if auditRecord == nil {
		return nil // nil means skip audit for this operation
	}

	records, ok := auditRecord.([]any)
	if !ok {
		records = []any{auditRecord}
	}

	for _, record := range records {
		if isNilModel(record) {
			continue
		}
		if _, err := db.NewInsert().Model(record).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// isNilModel reports whether an audit record is nil, including a typed nil
// pointer such as a conditionally built version row that was never populated.
func isNilModel(record any) bool {
	if record == nil {
		return true
	}
	v := reflect.ValueOf(record)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

// GetByParentRelation retrieves a single item of type T via the parent's foreign key field
// Fetches the parent, extracts the FK value, then calls normal Get (preserving security checks)
func (w *Wrapper[T]) GetByParentRelation(ctx context.Context, parentID string) (*T, error) {
	childID, err := w.resolveChildIDFromParent(ctx, parentID)
	if err != nil {
		return nil, err
	}
	return w.Get(ctx, childID)
}

// UpdateByParentRelation updates a single item of type T via the parent's foreign key field
// Fetches the parent, extracts the FK value, sets it on the item struct (so WherePK targets
// the correct row), then calls normal Update (preserving security checks).
func (w *Wrapper[T]) UpdateByParentRelation(ctx context.Context, parentID string, item T) (*T, error) {
	childID, err := w.resolveChildIDFromParent(ctx, parentID)
	if err != nil {
		return nil, err
	}

	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	if err := common.SetFieldFromString(&item, meta.PKField, childID); err != nil {
		return nil, fmt.Errorf("failed to set child PK: %w", err)
	}

	return w.Update(ctx, childID, item)
}

// PatchByParentRelation patches a single item of type T via the parent's foreign key field.
// Fetches the parent, extracts the FK value, sets it on the item struct (so WherePK targets
// the correct row), then calls normal Patch (preserving security checks and OpPatch propagation).
func (w *Wrapper[T]) PatchByParentRelation(ctx context.Context, parentID string, item T) (*T, error) {
	childID, err := w.resolveChildIDFromParent(ctx, parentID)
	if err != nil {
		return nil, err
	}

	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	if err := common.SetFieldFromString(&item, meta.PKField, childID); err != nil {
		return nil, fmt.Errorf("failed to set child PK: %w", err)
	}

	return w.Patch(ctx, childID, item)
}

// resolveChildIDFromParent fetches the parent and extracts the foreign key value
// For belongs-to relations like /posts/{id}/author, Post.AuthorID points to User.ID
func (w *Wrapper[T]) resolveChildIDFromParent(ctx context.Context, parentID string) (string, error) {
	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return "", err
	}

	if meta.ParentMeta == nil {
		return "", fmt.Errorf("resolveChildIDFromParent requires parent metadata")
	}

	if meta.ParentFKField == "" {
		return "", fmt.Errorf("resolveChildIDFromParent requires ParentFKField to be set")
	}

	// Fetch the parent using getWithMeta (reuses existing logic)
	parent, err := w.getWithMeta(ctx, meta.ParentMeta, parentID)
	if err != nil {
		return "", err
	}

	// Extract the FK field value from the parent
	parentValue := reflect.ValueOf(parent).Elem()
	fkField := parentValue.FieldByName(meta.ParentFKField)
	if !fkField.IsValid() {
		return "", fmt.Errorf("FK field %s not found on parent", meta.ParentFKField)
	}

	return fmt.Sprintf("%v", fkField.Interface()), nil
}

// applyRelationIncludes adds relation loading for includes specified in query options.
// Authorization is checked via AllowedIncludes from context (set by wrapWithAuth middleware).
// Supports:
// - Simple child includes: "Accounts" (via ChildMeta)
// - Nested child includes: "Accounts.Sites.Bills" (via ChildMeta chain)
// - Parent includes: "Account" (via ParentMeta)
// - Nested parent includes: "Account.User" (via ParentMeta chain)
// The bool value in AllowedIncludes indicates whether to apply ownership filtering.
func (w *Wrapper[T]) applyRelationIncludes(ctx context.Context, query *bun.SelectQuery, opts *metadata.QueryOptions, meta *metadata.TypeMetadata) *bun.SelectQuery {
	if opts == nil || len(opts.Include) == 0 || meta == nil {
		return query
	}

	// Get allowed includes from context (set by wrapWithAuth based on child auth configs)
	allowedIncludes := metadata.AllowedIncludesFromContext(ctx)

	for _, relationName := range opts.Include {
		// Check if this relation is authorized
		applyOwnership, authorized := allowedIncludes[relationName]
		if !authorized {
			continue
		}

		// Nested path (contains dots)
		if strings.Contains(relationName, ".") {
			query = w.applyNestedInclude(ctx, query, meta, relationName, applyOwnership)
			continue
		}

		// Simple child include
		if childMeta, exists := meta.ChildMeta[relationName]; exists {
			query = w.childRelationsWithAccess(ctx, query, meta, []string{relationName}, []*metadata.TypeMetadata{childMeta}, func(*metadata.TypeMetadata) bool { return applyOwnership })
			continue
		}

		// Simple parent include (belongs-to)
		if meta.ParentMeta != nil && strings.EqualFold(relationName, w.getRelationNameForParent(meta, meta.ParentMeta)) {
			query = w.relationWithAccess(ctx, query, meta, []string{relationName}, []*metadata.TypeMetadata{meta.ParentMeta})
		}
	}

	return query
}

// childIncludeAccess returns the relation query hook that scopes an included child relation
// at path: its partitions and, when applyOwnership is set, its ownership, widened by the
// share setting resolved for that path.
func (w *Wrapper[T]) childIncludeAccess(ctx context.Context, childMeta *metadata.TypeMetadata, path string, applyOwnership bool) func(*bun.SelectQuery) *bun.SelectQuery {
	return func(q *bun.SelectQuery) *bun.SelectQuery {
		restrict := w.partitionRestrict(ctx, childMeta, columnRef{}, path)
		if applyOwnership {
			restrict = append(restrict, w.relationOwnershipClauses(ctx, childMeta, columnRef{})...)
		}
		return accessQuery(q, restrict, w.shareClause(ctx, childMeta, columnRef{}, shareFor(ctx, path)))
	}
}

// childRelationsWithAccess adds a child relation path, one relation per level, each scoped to the
// access for its own path, with ownership where applyOwnership reports it for the level. A
// has-many level is loaded by its own query and narrowed there. A joined level (belongs-to or
// has-one, such as a lookup registered with AsSingleRoute) is narrowed in its JOIN ON condition
// against the join's alias, so a joined row the caller may not see is left empty rather than
// narrowing the query it is joined to.
func (w *Wrapper[T]) childRelationsWithAccess(ctx context.Context, query *bun.SelectQuery, baseMeta *metadata.TypeMetadata, parts []string, chain []*metadata.TypeMetadata, applyOwnership func(*metadata.TypeMetadata) bool) *bun.SelectQuery {
	alias := ""
	current := baseMeta
	for i, childMeta := range chain {
		path := strings.Join(parts[:i+1], ".")
		ownership := applyOwnership(childMeta)

		rel := w.Store.GetDB().Table(derefType(current.ModelType)).Relations[parts[i]]
		if rel == nil || (rel.Type != schema.BelongsToRelation && rel.Type != schema.HasOneRelation) {
			alias = ""
			query = query.Relation(path, w.childIncludeAccess(ctx, childMeta, path, ownership))
			current = childMeta
			continue
		}

		if alias != "" {
			alias += "__"
		}
		alias += rel.Field.Name
		ref := columnRef{table: alias}

		restrict := w.partitionRestrict(ctx, childMeta, ref, path)
		if ownership {
			restrict = append(restrict, w.relationOwnershipClauses(ctx, childMeta, ref)...)
		}
		conditions := accessJoinConditions(restrict, w.shareClause(ctx, childMeta, ref, shareFor(ctx, path)))
		query = query.RelationWithOpts(path, bun.RelationOpts{AdditionalJoinOnConditions: conditions})
		current = childMeta
	}
	return query
}

// relationWithAccess adds a belongs-to relation path (one join per level) with each joined
// level restricted to the partition access and share setting for its include path. A parent
// the caller may not see is left empty rather than removing the base row.
func (w *Wrapper[T]) relationWithAccess(ctx context.Context, query *bun.SelectQuery, baseMeta *metadata.TypeMetadata, parts []string, chain []*metadata.TypeMetadata) *bun.SelectQuery {
	aliases := make([]string, 0, len(parts))
	current := baseMeta
	for i, part := range parts {
		path := strings.Join(parts[:i+1], ".")
		alias := w.relationAlias(current, part)
		if alias == "" {
			return query.Relation(strings.Join(parts, "."))
		}
		aliases = append(aliases, alias)

		ref := columnRef{table: strings.Join(aliases, "__")}
		restrict := w.partitionRestrict(ctx, chain[i], ref, path)
		conditions := accessJoinConditions(restrict, w.shareClause(ctx, chain[i], ref, shareFor(ctx, path)))
		query = query.RelationWithOpts(path, bun.RelationOpts{AdditionalJoinOnConditions: conditions})
		current = chain[i]
	}
	return query
}

// relationAlias returns the SQL name Bun uses for a relation field on meta, which forms
// the joined table's alias.
func (w *Wrapper[T]) relationAlias(meta *metadata.TypeMetadata, relationName string) string {
	table := w.Store.GetDB().Table(derefType(meta.ModelType))
	for name, rel := range table.Relations {
		if strings.EqualFold(name, relationName) {
			return rel.Field.Name
		}
	}
	return ""
}

// applyNestedInclude handles nested include paths like "Accounts.Sites.Bills" or "Account.User"
func (w *Wrapper[T]) applyNestedInclude(ctx context.Context, query *bun.SelectQuery, meta *metadata.TypeMetadata, includePath string, applyOwnership bool) *bun.SelectQuery {
	parts := strings.Split(includePath, ".")
	if len(parts) < 2 {
		return query
	}

	firstRel := parts[0]

	// Determine direction: check if first part is a child or parent relation
	if meta.ChildMeta != nil {
		if _, isChild := meta.ChildMeta[firstRel]; isChild {
			// Nested child include (e.g., Accounts.Sites.Bills)
			return w.applyNestedChildInclude(ctx, query, meta, parts, applyOwnership)
		}
	}

	// Check if it's a parent include
	if meta.ParentMeta != nil {
		parentName := w.getRelationNameForParent(meta, meta.ParentMeta)
		if strings.EqualFold(firstRel, parentName) {
			// Nested parent include (e.g., Account.User)
			return w.applyNestedParentInclude(ctx, query, meta, parts)
		}
	}

	return query
}

// applyNestedChildInclude handles nested child includes like "Accounts.Sites.Bills"
// Applies ownership filtering at each level that has it configured
func (w *Wrapper[T]) applyNestedChildInclude(ctx context.Context, query *bun.SelectQuery, meta *metadata.TypeMetadata, parts []string, applyOwnership bool) *bun.SelectQuery {
	chain := w.resolveChildChain(meta, parts)
	if len(chain) == 0 {
		return query
	}

	// Add a relation for each level, applying partitions, shares and, where configured, ownership
	return w.childRelationsWithAccess(ctx, query, meta, parts, chain, func(childMeta *metadata.TypeMetadata) bool {
		return applyOwnership && len(childMeta.OwnershipFields) > 0
	})
}

// applyNestedParentInclude handles nested parent includes like "Account.User". Parents are
// ancestors in the URL, whose ownership the parent chain already enforces.
func (w *Wrapper[T]) applyNestedParentInclude(ctx context.Context, query *bun.SelectQuery, meta *metadata.TypeMetadata, parts []string) *bun.SelectQuery {
	// Validate the entire chain exists in ParentMeta
	chain := make([]*metadata.TypeMetadata, 0, len(parts))
	currentMeta := meta
	for range parts {
		if currentMeta.ParentMeta == nil {
			return query
		}
		currentMeta = currentMeta.ParentMeta
		chain = append(chain, currentMeta)
	}

	// For parent chain, Bun uses the actual field names (e.g., "Account.User")
	return w.relationWithAccess(ctx, query, meta, parts, chain)
}

// getRelationNameForParent finds the belongs-to relation field name on the child
// that references the parent type, using Bun's schema
func (w *Wrapper[T]) getRelationNameForParent(childMeta, parentMeta *metadata.TypeMetadata) string {
	parentType := derefType(parentMeta.ModelType)

	table := w.Store.GetDB().Table(childMeta.ModelType)
	for name, rel := range table.Relations {
		if rel.Type == schema.BelongsToRelation && rel.JoinTable.Type == parentType {
			return name
		}
	}

	// Fallback: derive from type name (for backwards compatibility)
	name := parentMeta.TypeName
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		name = name[idx+1:]
	}
	return strings.TrimPrefix(name, "Rel")
}

// BatchCreate creates multiple items in a single transaction.
// All-or-nothing: if any item fails, the entire batch is rolled back.
// Parent is validated once (all items share the same URL-derived parent).
// FK, ownership, tenant, and validation are applied per-item.
func (w *Wrapper[T]) BatchCreate(ctx context.Context, items []T) ([]*T, error) {
	ctx, cancel := context.WithTimeout(ctx, w.Store.GetTimeout())
	defer cancel()

	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	// Validate parent once before the transaction — all items in a batch share the
	// same URL-derived parent. The FK is still set per-item inside the loop.
	var parentItem interface{}
	var parentField string
	if meta.ParentMeta != nil {
		parentMeta := meta.ParentMeta
		parentIDs, ok := ctx.Value(metadata.ParentIDsKey).(map[string]string)
		if !ok || parentIDs == nil {
			return nil, fmt.Errorf("parent context missing for nested resource")
		}
		parentID, exists := parentIDs[parentMeta.URLParamUUID]
		if !exists {
			return nil, fmt.Errorf("parent ID not found in context")
		}
		parentItem, err = w.getWithMeta(ctx, parentMeta, parentID)
		if err != nil {
			return nil, err
		}
		parentField = meta.ParentJoinField
		if parentField == "" {
			parentField = parentMeta.PKField
		}
	}

	results := make([]*T, 0, len(items))

	err = w.runInTx(ctx, func(ctx context.Context, tx bun.Tx) error {
		for i := range items {
			item := &items[i]

			// Set FK per-item using the already-validated parent
			if meta.ParentMeta != nil {
				if err := w.setForeignKey(item, meta.ForeignKeyCol, parentItem, parentField); err != nil {
					return err
				}
			}

			// Set ownership field
			if err := w.setOwnershipField(ctx, item); err != nil {
				return err
			}

			// Set tenant field
			if err := w.setTenantField(ctx, item); err != nil {
				return err
			}

			// On the tenant entity itself, the PK must be the caller's own tenant
			if err := w.enforceTenantTablePK(ctx, meta, item); err != nil {
				return err
			}

			// Partition fields must be set and within the caller's access (checked inside the transaction)
			if err := w.enforcePartitionWrite(context.WithValue(ctx, metadata.RLSTxKey, tx), meta, nil, item); err != nil {
				return err
			}

			// Run validation
			if err := w.runValidation(ctx, meta, metadata.OpCreate, nil, item); err != nil {
				return err
			}

			// Insert the item
			_, err := tx.NewInsert().Model(item).Returning(w.returningAll()).Exec(ctx)
			if err != nil {
				return w.translateError(err)
			}

			// Run audit
			if err := w.runAudit(ctx, tx, meta, metadata.OpCreate, nil, item); err != nil {
				return err
			}

			results = append(results, item)
		}
		return nil
	})

	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, err
	}

	for _, created := range results {
		w.afterCommit(ctx, meta, metadata.OpCreate, nil, created)
	}

	return results, nil
}

// BatchUpdate updates multiple items in a single transaction.
// All-or-nothing: if any item fails, the entire batch is rolled back.
// Ownership validation is applied per-item via Get before the transaction starts.
func (w *Wrapper[T]) BatchUpdate(ctx context.Context, items []T) ([]*T, error) {
	return w.batchUpdateWithOp(ctx, items, metadata.OpUpdate)
}

// BatchPatch partially updates multiple items in a single transaction.
// Identical to BatchUpdate but passes OpPatch to validators and auditors.
func (w *Wrapper[T]) BatchPatch(ctx context.Context, items []T) ([]*T, error) {
	return w.batchUpdateWithOp(ctx, items, metadata.OpPatch)
}

// batchUpdateWithOp is the shared implementation for BatchUpdate and BatchPatch.
func (w *Wrapper[T]) batchUpdateWithOp(ctx context.Context, items []T, op metadata.Operation) ([]*T, error) {
	ctx, cancel := context.WithTimeout(ctx, w.Store.GetTimeout())
	defer cancel()

	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	results := make([]*T, 0, len(items))
	var preFetch *preFetchResult[T]

	err = w.runInTx(ctx, func(ctx context.Context, tx bun.Tx) error {
		// Fetch and validate inside the transaction, in one query for the whole
		// batch, so nothing can change between the check and the write.
		txCtx := context.WithValue(ctx, metadata.RLSTxKey, tx)
		var err error
		preFetch, err = w.preFetchItems(txCtx, meta, items, op)
		if err != nil {
			return err
		}

		for i := range items {
			item := &items[i]

			// Re-enforce tenant and ownership fields (prevents cross-tenant moves and owner reassignment)
			if err := w.setTenantField(ctx, item); err != nil {
				return err
			}
			w.reassertOwnership(ctx, meta, preFetch.existingItems[i], item)
			w.reassertParentKey(meta, preFetch.existingItems[i], item)

			// Partition fields must stay within the caller's access
			if err := w.enforcePartitionWrite(txCtx, meta, preFetch.existingItems[i], item); err != nil {
				return err
			}

			// Update the item
			err := tx.NewUpdate().Model(item).WherePK().Returning(w.returningAll()).Scan(ctx)
			if err != nil {
				return w.translateError(err)
			}

			// Run audit within transaction
			if err := w.runAudit(ctx, tx, meta, op, preFetch.existingItems[i], item); err != nil {
				return err
			}

			results = append(results, item)
		}
		return nil
	})

	if err != nil {
		return nil, err
	}

	for i, updated := range results {
		w.afterCommit(ctx, meta, op, preFetch.existingItems[i], updated)
	}

	return results, nil
}

// BatchDelete deletes multiple items in a single transaction.
// All-or-nothing: if any item fails, the entire batch is rolled back.
// Items must have at least an ID field set.
func (w *Wrapper[T]) BatchDelete(ctx context.Context, items []T) error {
	ctx, cancel := context.WithTimeout(ctx, w.Store.GetTimeout())
	defer cancel()

	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return err
	}

	var preFetch *preFetchResult[T]

	err = w.runInTx(ctx, func(ctx context.Context, tx bun.Tx) error {
		// Fetch and validate inside the transaction, in one query for the whole batch
		txCtx := context.WithValue(ctx, metadata.RLSTxKey, tx)
		var err error
		preFetch, err = w.preFetchItems(txCtx, meta, items, metadata.OpDelete)
		if err != nil {
			return err
		}

		for i := range items {
			item := &items[i]

			// Delete the item
			result, err := tx.NewDelete().Model(item).Where("?PKs = ?", preFetch.ids[i]).Exec(ctx)
			if err != nil {
				return w.translateError(err)
			}

			rowsAffected, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if rowsAffected == 0 {
				return apperrors.ErrNotFound
			}

			// Run audit within transaction
			if err := w.runAudit(ctx, tx, meta, metadata.OpDelete, preFetch.existingItems[i], nil); err != nil {
				return err
			}
		}
		return nil
	})

	if err != nil {
		return err
	}

	for _, deleted := range preFetch.existingItems {
		w.afterCommit(ctx, meta, metadata.OpDelete, deleted, nil)
	}

	return nil
}

// preFetchItems fetches the existing rows for a batch in one query and runs
// validation for each item. Existence, ownership, tenant, and parent chain are
// all enforced by the fetch: any row that is missing or not visible to the
// caller yields ErrNotFound. Update and patch pass the new item to validators;
// delete passes nil.
func (w *Wrapper[T]) preFetchItems(ctx context.Context, meta *metadata.TypeMetadata, items []T, op metadata.Operation) (*preFetchResult[T], error) {
	result := &preFetchResult[T]{
		ids: make([]string, len(items)),
	}

	for i := range items {
		id := common.GetFieldAsString(&items[i], meta.PKField)
		if id == "" {
			return nil, fmt.Errorf("item at index %d missing ID", i)
		}
		result.ids[i] = id
	}

	existing, err := w.fetchByIDs(ctx, meta, result.ids)
	if err != nil {
		return nil, err
	}
	result.existingItems = existing

	for i := range items {
		var newItem *T
		if op == metadata.OpUpdate || op == metadata.OpPatch {
			newItem = &items[i]
		}
		if err := w.runValidation(ctx, meta, op, existing[i], newItem); err != nil {
			return nil, err
		}
	}

	return result, nil
}

// ============================================================================
// Relation Filter Helpers (Issue #35)
// ============================================================================

// relationPath represents a parsed relation path like "Account.User.Email"
type relationPath struct {
	relations []string // ["Account", "User"] - empty for direct fields
	field     string   // "Email"
}

// parseRelationPath splits a filter key into relation chain and final field
// Always returns a valid struct; relations is empty for direct fields
func parseRelationPath(key string) *relationPath {
	parts := strings.Split(key, ".")
	if len(parts) == 1 {
		return &relationPath{field: key}
	}
	return &relationPath{
		relations: parts[:len(parts)-1],
		field:     parts[len(parts)-1],
	}
}

// applyParentFieldFilter applies a filter on a parent relation field using JOINs
func (w *Wrapper[T]) applyParentFieldFilter(ctx context.Context, query *bun.SelectQuery, meta *metadata.TypeMetadata, path *relationPath, filter metadata.FilterValue) *bun.SelectQuery {
	joinChain := w.resolveParentChain(meta, path.relations)
	if len(joinChain) == 0 {
		return query
	}

	targetMeta := joinChain[len(joinChain)-1]
	if !slices.Contains(targetMeta.FilterableFields, path.field) {
		return query
	}

	colName, err := ColumnName(targetMeta.ModelType, path.field)
	if err != nil {
		return query
	}

	parentIDs, _ := ctx.Value(metadata.ParentIDsKey).(map[string]string)
	query = w.buildParentJoins(query, meta, joinChain, parentIDs)
	for i, parent := range joinChain {
		relPath := strings.Join(path.relations[:i+1], ".")
		ref := columnRef{table: parent.TableName}
		query = accessQuery(query, w.partitionRestrict(ctx, parent, ref, relPath), w.shareClause(ctx, parent, ref, shareFor(ctx, relPath)))
	}
	vals := prepareFilterValues(ctx, targetMeta.ModelType, path.field, filter)
	return applyFilter(query, targetMeta.TableName, colName, filter.Operator, vals, w.Store.IlikeOp())
}

// resolveParentChain walks up ParentMeta to resolve a relation path
func (w *Wrapper[T]) resolveParentChain(meta *metadata.TypeMetadata, relations []string) []*metadata.TypeMetadata {
	var chain []*metadata.TypeMetadata
	current := meta

	for _, relName := range relations {
		if current.ParentMeta == nil {
			return nil
		}
		parent := current.ParentMeta
		if !w.matchesParentName(current, parent, relName) {
			return nil
		}
		chain = append(chain, parent)
		current = parent
	}
	return chain
}

// matchesParentName checks if a relation name matches the parent relation field on the child
func (w *Wrapper[T]) matchesParentName(child, parent *metadata.TypeMetadata, relName string) bool {
	// First try: find via Bun's schema
	actualName := w.getRelationNameForParent(child, parent)
	if strings.EqualFold(relName, actualName) {
		return true
	}
	// Also check explicit RelationName if set
	return parent.RelationName != "" && strings.EqualFold(relName, parent.RelationName)
}

// buildParentJoins adds JOINs for a parent chain. A parent whose ID is in the URL has
// already been joined by applyParentFiltersWithMeta, so it is not joined again.
func (w *Wrapper[T]) buildParentJoins(query *bun.SelectQuery, baseMeta *metadata.TypeMetadata, chain []*metadata.TypeMetadata, parentIDs map[string]string) *bun.SelectQuery {
	if len(chain) == 0 {
		return query
	}

	// First join: from base table using ?TableAlias
	if _, joined := parentIDs[chain[0].URLParamUUID]; !joined {
		fkOnChild := w.hasColumn(baseMeta.ModelType, baseMeta.ForeignKeyCol)
		query = w.joinParentFromBase(query, baseMeta, chain[0], fkOnChild)
	}

	// Remaining joins: from previously joined tables
	for i := 1; i < len(chain); i++ {
		child, parent := chain[i-1], chain[i]
		if _, joined := parentIDs[parent.URLParamUUID]; joined {
			continue
		}
		fkOnChild := w.hasColumn(child.ModelType, child.ForeignKeyCol)
		query = w.joinParentFromTable(query, child, parent, fkOnChild)
	}
	return query
}

func (w *Wrapper[T]) joinParentFromBase(query *bun.SelectQuery, child, parent *metadata.TypeMetadata, fkOnChild bool) *bun.SelectQuery {
	parentJoinCol := defaultParentJoinCol(child.ParentJoinCol)
	if fkOnChild {
		return query.Join("JOIN ? ON ?TableAlias.? = ?.?", bun.Ident(parent.TableName), bun.Ident(child.ForeignKeyCol), bun.Ident(parent.TableName), bun.Ident(parentJoinCol))
	}
	return query.Join("JOIN ? ON ?.? = ?TableAlias.?", bun.Ident(parent.TableName), bun.Ident(parent.TableName), bun.Ident(child.ForeignKeyCol), bun.Ident(parentJoinCol))
}

func (w *Wrapper[T]) joinParentFromTable(query *bun.SelectQuery, child, parent *metadata.TypeMetadata, fkOnChild bool) *bun.SelectQuery {
	parentJoinCol := defaultParentJoinCol(child.ParentJoinCol)
	if fkOnChild {
		return query.Join("JOIN ? ON ?.? = ?.?", bun.Ident(parent.TableName), bun.Ident(child.TableName), bun.Ident(child.ForeignKeyCol), bun.Ident(parent.TableName), bun.Ident(parentJoinCol))
	}
	return query.Join("JOIN ? ON ?.? = ?.?", bun.Ident(parent.TableName), bun.Ident(parent.TableName), bun.Ident(child.ForeignKeyCol), bun.Ident(child.TableName), bun.Ident(parentJoinCol))
}

// applyChildFieldFilter applies a filter on a child relation field using EXISTS subqueries
func (w *Wrapper[T]) applyChildFieldFilter(ctx context.Context, query *bun.SelectQuery, meta *metadata.TypeMetadata, path *relationPath, filter metadata.FilterValue) *bun.SelectQuery {
	childChain := w.resolveChildChain(meta, path.relations)
	if len(childChain) == 0 {
		return query
	}

	targetMeta := childChain[len(childChain)-1]
	if !slices.Contains(targetMeta.FilterableFields, path.field) {
		return query
	}

	colName, err := ColumnName(targetMeta.ModelType, path.field)
	if err != nil {
		return query
	}

	vals := prepareFilterValues(ctx, targetMeta.ModelType, path.field, filter)
	if len(vals) == 0 {
		return query
	}

	applyOwnership := metadata.AllowedIncludesFromContext(ctx)[strings.Join(path.relations, ".")]
	existsSubq := w.buildExistsChain(ctx, meta, childChain, path.relations, applyOwnership, func(q *bun.SelectQuery) *bun.SelectQuery {
		return applyFilter(q, targetMeta.TableName, colName, filter.Operator, vals, w.Store.IlikeOp())
	})

	return query.Where("EXISTS (?)", existsSubq)
}

// resolveChildChain walks down ChildMeta to resolve a relation path
func (w *Wrapper[T]) resolveChildChain(meta *metadata.TypeMetadata, relations []string) []*metadata.TypeMetadata {
	var chain []*metadata.TypeMetadata
	current := meta

	for _, relName := range relations {
		if current.ChildMeta == nil {
			return nil
		}
		child, exists := current.ChildMeta[relName]
		if !exists {
			return nil
		}
		chain = append(chain, child)
		current = child
	}
	return chain
}

// applyRelationFilter applies existence or count-based filters on child relations.
// The field key is the full relation path (e.g., "Orders" or "Orders.Items").
func (w *Wrapper[T]) applyRelationFilter(ctx context.Context, query *bun.SelectQuery, meta *metadata.TypeMetadata, field string, filter metadata.FilterValue, allowedIncludes metadata.AllowedIncludes) *bun.SelectQuery {
	if !isRelationAuthorized(allowedIncludes, field) {
		return query
	}

	// Resolve the child chain
	relations := strings.Split(field, ".")
	childChain := w.resolveChildChain(meta, relations)
	if len(childChain) == 0 {
		return query
	}

	// Same ownership scoping ?include= applies, so a caller cannot learn about rows they cannot list
	applyOwnership := allowedIncludes[field]

	switch filter.Operator {
	case metadata.OpExists:
		existsSubq := w.buildExistsChain(ctx, meta, childChain, relations, applyOwnership, nil)
		if existsSubq == nil {
			return query
		}
		val := strings.ToLower(strings.TrimSpace(filter.Value))
		if val == "false" || val == "0" {
			return query.Where("NOT EXISTS (?)", existsSubq)
		}
		return query.Where("EXISTS (?)", existsSubq)

	default:
		op, ok := countFilterOps[filter.Operator]
		if !ok {
			return query
		}
		countVal, err := strconv.Atoi(filter.Value)
		if err != nil {
			slog.DebugContext(ctx, "count filter value is not an integer", "field", field, "value", filter.Value)
			return query
		}
		countSubq := w.buildCountChain(ctx, meta, childChain, relations, applyOwnership)
		if countSubq == nil {
			return query
		}
		return query.Where("(?) "+op+" ?", countSubq, countVal)
	}
}

// childLink returns the columns linking a child relation level to its parent, as the child's
// column and the parent's column that must be equal. The foreign key is on the child for
// has-many and has-one children, and on the parent for a lookup the parent points at.
func (w *Wrapper[T]) childLink(child *metadata.TypeMetadata) (childCol, parentCol string) {
	joinCol := defaultParentJoinCol(child.ParentJoinCol)
	if w.hasColumn(child.ModelType, child.ForeignKeyCol) {
		return child.ForeignKeyCol, joinCol
	}
	return joinCol, child.ForeignKeyCol
}

// buildCountChain builds a correlated COUNT(*) subquery for a child relation chain.
// For single-level chains, returns a direct COUNT. For multi-level chains, uses nested
// subqueries to resolve intermediate IDs before counting at the leaf level.
// Every level is scoped to rows the caller may see (ownership when applyOwnership, tenant and
// partitions always, each level using the access for its own relation path).
func (w *Wrapper[T]) buildCountChain(ctx context.Context, baseMeta *metadata.TypeMetadata, chain []*metadata.TypeMetadata, relations []string, applyOwnership bool) *bun.SelectQuery {
	if len(chain) == 0 {
		return nil
	}

	db := w.Store.GetDB()
	baseAlias := db.Table(baseMeta.ModelType).Alias

	leaf := chain[len(chain)-1]
	leafPath := strings.Join(relations[:len(chain)], ".")

	leafCol, leafParentCol := w.childLink(leaf)
	if len(chain) == 1 {
		q := db.NewSelect().
			Table(leaf.TableName).
			ColumnExpr("COUNT(*)").
			Where("?.? = ?.?", bun.Ident(leaf.TableName), bun.Ident(leafCol), bun.Ident(baseAlias), bun.Ident(leafParentCol))
		return w.applyChildScopeFilters(ctx, q, leaf, leaf.TableName, leafPath, applyOwnership)
	}

	// Multi-level: build nested subqueries from base outward, count at leaf
	var subq *bun.SelectQuery
	for i := 0; i < len(chain)-1; i++ {
		child := chain[i]
		childCol, parentCol := w.childLink(child)
		_, selectCol := w.childLink(chain[i+1])

		if i == 0 {
			subq = db.NewSelect().
				Table(child.TableName).
				ColumnExpr("?.?", bun.Ident(child.TableName), bun.Ident(selectCol)).
				Where("?.? = ?.?", bun.Ident(child.TableName), bun.Ident(childCol), bun.Ident(baseAlias), bun.Ident(parentCol))
		} else {
			subq = db.NewSelect().
				Table(child.TableName).
				ColumnExpr("?.?", bun.Ident(child.TableName), bun.Ident(selectCol)).
				Where("?.? IN (?)", bun.Ident(child.TableName), bun.Ident(childCol), subq)
		}
		subq = w.applyChildScopeFilters(ctx, subq, child, child.TableName, strings.Join(relations[:i+1], "."), applyOwnership)
	}

	q := db.NewSelect().
		Table(leaf.TableName).
		ColumnExpr("COUNT(*)").
		Where("?.? IN (?)", bun.Ident(leaf.TableName), bun.Ident(leafCol), subq)
	return w.applyChildScopeFilters(ctx, q, leaf, leaf.TableName, leafPath, applyOwnership)
}

// ComputeIncludeCounts computes per-item child relation counts for the given items.
// Returns a map of relation name → {pk_string → count}. Items with zero counts are omitted.
// Auth is checked via AllowedIncludes from context.
func (w *Wrapper[T]) ComputeIncludeCounts(ctx context.Context, items []*T, includeCounts []string) (map[string]map[string]int, error) {
	if len(items) == 0 || len(includeCounts) == 0 {
		return nil, nil
	}

	meta, err := metadata.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	allowedIncludes := metadata.AllowedIncludesFromContext(ctx)

	pks := make([]interface{}, len(items))
	for i, item := range items {
		pk := common.GetFieldAsString(item, meta.PKField)
		if pk == "" {
			return nil, fmt.Errorf("PK field %s not found", meta.PKField)
		}
		pks[i] = pk
	}

	result := make(map[string]map[string]int)

	for _, relPath := range includeCounts {
		relations := strings.Split(relPath, ".")

		if !isRelationAuthorized(allowedIncludes, relPath) {
			continue
		}
		childChain := w.resolveChildChain(meta, relations)
		if len(childChain) == 0 {
			continue
		}

		// Same ownership scoping ?include= applies, so counts cannot reveal rows the caller cannot list
		counts, err := w.queryRelationCounts(ctx, meta, childChain, relations, pks, allowedIncludes[relPath])
		if err != nil {
			slog.WarnContext(ctx, "failed to compute include count", "relation", relPath, "error", err)
			continue
		}

		if len(counts) > 0 {
			result[relPath] = counts
		}
	}

	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

// queryRelationCounts runs a grouped count query for a child relation chain.
// Returns a map of parent PK (as string) → count of matching child records.
// Every level is scoped to rows the caller may see (ownership when applyOwnership, tenant and
// partitions always, each level using the access for its own relation path).
func (w *Wrapper[T]) queryRelationCounts(ctx context.Context, baseMeta *metadata.TypeMetadata, chain []*metadata.TypeMetadata, relations []string, pks []interface{}, applyOwnership bool) (map[string]int, error) {
	ctx, cancel := context.WithTimeout(ctx, w.Store.GetTimeout())
	defer cancel()

	db := w.getDB(ctx)

	firstChild := chain[0]
	leaf := chain[len(chain)-1]
	query := db.NewSelect().Table(leaf.TableName)

	// Add JOINs for intermediate levels (from leaf back to first child)
	for i := len(chain) - 1; i > 0; i-- {
		child := chain[i]
		parent := chain[i-1]
		childCol, parentCol := w.childLink(child)
		query = query.Join("JOIN ? ON ?.? = ?.?", bun.Ident(parent.TableName), bun.Ident(child.TableName), bun.Ident(childCol), bun.Ident(parent.TableName), bun.Ident(parentCol))
	}

	// Counts are grouped by the base row they belong to. A first level holding the foreign key
	// carries that value itself; for a lookup the base row holds it, so the base table is joined.
	refTable, refCol := firstChild.TableName, firstChild.ForeignKeyCol
	if firstCol, baseCol := w.childLink(firstChild); firstCol != firstChild.ForeignKeyCol {
		refTable, refCol = "restgen_base", w.pkColumn(baseMeta)
		query = query.Join("JOIN ? AS ? ON ?.? = ?.?", bun.Ident(baseMeta.TableName), bun.Ident(refTable), bun.Ident(refTable), bun.Ident(baseCol), bun.Ident(firstChild.TableName), bun.Ident(firstCol))
	}
	query = query.
		ColumnExpr("?.? AS parent_ref", bun.Ident(refTable), bun.Ident(refCol)).
		ColumnExpr("COUNT(*) AS cnt")

	for i, level := range chain {
		query = w.applyChildScopeFilters(ctx, query, level, level.TableName, strings.Join(relations[:i+1], "."), applyOwnership)
	}

	query = query.Where("?.? IN (?)", bun.Ident(refTable), bun.Ident(refCol), bun.List(pks))
	query = query.GroupExpr("?.?", bun.Ident(refTable), bun.Ident(refCol))

	rows, err := query.Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	counts := make(map[string]int)
	for rows.Next() {
		var parentRef interface{}
		var cnt int
		if err := rows.Scan(&parentRef, &cnt); err != nil {
			return nil, err
		}
		counts[fmt.Sprintf("%v", parentRef)] = cnt
	}

	return counts, nil
}

// buildExistsChain builds nested EXISTS subqueries using Bun's query builder.
// Each level correlates to its parent via FK = parent PK.
// The optional innerFilter applies additional conditions to the deepest level's subquery.
// Every level is scoped to rows the caller may see (ownership when applyOwnership, tenant and
// partitions always, each level using the access for its own relation path).
func (w *Wrapper[T]) buildExistsChain(ctx context.Context, baseMeta *metadata.TypeMetadata, chain []*metadata.TypeMetadata, relations []string, applyOwnership bool, innerFilter func(q *bun.SelectQuery) *bun.SelectQuery) *bun.SelectQuery {
	if len(chain) == 0 {
		return nil
	}

	db := w.Store.GetDB()

	parents := make([]string, len(chain))
	parents[0] = db.Table(baseMeta.ModelType).Alias
	for i := 1; i < len(chain); i++ {
		parents[i] = chain[i-1].TableName
	}

	var innerSubq *bun.SelectQuery
	for i := len(chain) - 1; i >= 0; i-- {
		child := chain[i]
		childCol, parentCol := w.childLink(child)

		subq := db.NewSelect().
			Table(child.TableName).
			ColumnExpr("1").
			Where("?.? = ?.?", bun.Ident(child.TableName), bun.Ident(childCol), bun.Ident(parents[i]), bun.Ident(parentCol))
		subq = w.applyChildScopeFilters(ctx, subq, child, child.TableName, strings.Join(relations[:i+1], "."), applyOwnership)

		if i == len(chain)-1 && innerFilter != nil {
			subq = innerFilter(subq)
		}

		if innerSubq != nil {
			subq = subq.Where("EXISTS (?)", innerSubq)
		}

		innerSubq = subq
	}

	return innerSubq
}

// translateError converts database errors to application errors. Constraint
// violations are driver-specific, so the store translates those.
func (w *Wrapper[T]) translateError(err error) error {
	if errors.Is(err, sql.ErrConnDone) {
		return apperrors.ErrUnavailable
	}
	if errors.Is(err, sql.ErrNoRows) {
		return apperrors.ErrNotFound
	}
	return w.Store.TranslateError(err)
}
