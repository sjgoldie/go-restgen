package metadata

import (
	"context"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	apperrors "github.com/sjgoldie/go-restgen/errors"

	"github.com/google/uuid"
)

// Operation represents the type of mutation being performed
type Operation string

const (
	OpCreate Operation = "create"
	OpUpdate Operation = "update"
	OpPatch  Operation = "patch"
	OpDelete Operation = "delete"
)

// ValidationContext provides context for validation functions
// For Create: Old is nil, New contains the item to be created
// For Update: Old contains the existing item, New contains the updated item
// For Delete: Old contains the item to be deleted, New is nil
type ValidationContext[T any] struct {
	Operation Operation
	New       *T              // The incoming item (nil for delete)
	Old       *T              // The existing item (nil for create)
	Ctx       context.Context // Contains AuthInfo, parentIDs, etc.
}

// ValidatorFunc is a function that validates a mutation operation
// Return nil to allow the operation, or an error to reject it
// The error message will be returned to the client as a 400 Bad Request
type ValidatorFunc[T any] func(ValidationContext[T]) error

// AuditContext provides context for audit functions
// For Create: Old is nil, New contains the created item (with ID populated)
// For Update: Old contains the previous state, New contains the updated item
// For Delete: Old contains the deleted item, New is nil
type AuditContext[T any] struct {
	Operation Operation
	New       *T              // The item after operation (nil for delete)
	Old       *T              // The item before operation (nil for create)
	Ctx       context.Context // Contains AuthInfo, parentIDs, etc.
}

// AuditFunc is a function that creates audit records for a mutation operation.
// Return nil to skip audit for this operation.
// Return a single bun model, or a []any of bun models, to be inserted in the
// same transaction as the operation. A []any is inserted in slice order and nil
// elements (including typed nil pointers) are skipped, so a route can write an
// audit row and, when applicable, a version row from one function.
type AuditFunc[T any] func(AuditContext[T]) any

// AfterCommitContext provides context for after-commit hooks.
// For Create: Old is nil, New contains the created item (with ID populated)
// For Update/Patch: Old contains the previous state, New contains the updated item
// For Delete: Old contains the deleted item, New is nil
//
// Ctx is derived from the request context: all request values (AuthInfo, tenant,
// parent IDs, metadata) are preserved, request cancellation and deadlines are
// removed, and the committed transaction is no longer present. When the route
// uses RLS, Ctx carries a fresh tenant-scoped transaction for the hook's duration.
type AfterCommitContext[T any] struct {
	Operation Operation
	New       *T              // The item after operation (nil for delete)
	Old       *T              // The item before operation (nil for create)
	Ctx       context.Context // Derived request context, safe for datastore calls
}

// AfterCommitFunc is a function that runs after a mutation has been durably committed.
// It runs synchronously, once per item, only when the write succeeded.
// A returned error is logged; it cannot affect the already-committed operation or the response.
type AfterCommitFunc[T any] func(AfterCommitContext[T]) error

// AuthInfo contains authentication and authorization information.
// Developers populate this in their auth middleware and add to context.
type AuthInfo struct {
	UserID   string        // External user ID (e.g., Auth0 ID, Firebase UID, JWT sub claim)
	TenantID string        // Tenant/organisation ID (e.g., Auth0 org_id). Used with WithTenantScope.
	Scopes   []string      // List of scopes/permissions the user has, across all partitions
	Grants   []ScopedGrant // Scopes the user has only within specific partition values. Used with WithPartition.
}

// ScopedGrant grants a scope within a partition only, e.g. "project:write" in the
// "emea" region. A grant applies only on routes that declare the named partition;
// elsewhere it is ignored. A grant with no Values grants access to nothing.
type ScopedGrant struct {
	Scope     string   // Scope granted (matched against a route's required scopes)
	Partition string   // Partition the grant is limited to (e.g., "region")
	Values    []string // Partition values the scope applies to (e.g., "emea", "apac")
}

// Share is a resolved share setting for one method on a route: rows are also visible
// to the caller when a row of the share model links the caller's user ID to the shared
// row. The shared row is the route's own row, one of its ancestors, or, when Via is set,
// the row reached from the route's row through belongs-to relations.
type Share struct {
	ModelType   reflect.Type   // Share model type (e.g., ProjectShare)
	TargetType  reflect.Type   // Shared model type (e.g., Project)
	TargetField string         // Share model field holding the shared row's primary key
	UserField   string         // Share model field holding the user ID
	LevelField  string         // Share model field holding the share level; empty when levels are not used
	Levels      []string       // Levels accepted; empty accepts any share
	BaseType    reflect.Type   // Model the Via path starts from; set only with Via
	Via         []RelationStep // Belongs-to relations from BaseType to TargetType; empty for the route's own or an ancestor's rows
}

// RelationStep is one belongs-to relation in a resolved relation path: rows of the previous
// model reference rows of ModelType.
type RelationStep struct {
	Name       string       // Relation field on the previous model (e.g., "Project")
	ModelType  reflect.Type // Related model
	Table      string       // Related model's table
	FKColumn   string       // Column on the previous model holding the reference
	JoinColumn string       // Column on the related model that FKColumn references
	PKColumn   string       // Related model's primary key column
}

// shareKeyType is the context key type for the current method's share setting
type shareKeyType string

// ShareKey is the context key for the current route method's *Share.
// Set by the auth middleware when the method's AuthConfig accepts shares.
const ShareKey shareKeyType = "restgen_share"

// includeSharesKeyType is the context key type for relation share settings
type includeSharesKeyType string

// IncludeSharesKey is the context key for a map of relation path to *Share, used for
// ?include=, include counts, and relation filters. A relation with no entry accepts no shares.
const IncludeSharesKey includeSharesKeyType = "restgen_include_shares"

// Partition declares that the rows of a type are divided by a named partition.
// When Field is set without Via, the model holds the partition value itself. With Via,
// Field is held by the model reached through those belongs-to relations. When Field is
// empty, the value is inherited through the parent route's row. Field is never the
// primary key of the model holding it.
type Partition struct {
	Name  string         // Partition name, matched against ScopedGrant.Partition
	Field string         // Go field holding the partition value; empty when inherited from the parent
	Via   []RelationStep // Belongs-to relations to the model holding Field; empty when this model holds it
}

// PartitionAccess is the caller's access to one partition for the current operation.
// Unrestricted is only ever set by a global scope; an empty Values list with
// Unrestricted false grants access to nothing.
type PartitionAccess struct {
	Unrestricted bool     // Caller holds a global scope for the operation: no narrowing
	Values       []string // Partition values the caller may read and write when not Unrestricted
}

// Allows reports whether value is within this access.
func (a PartitionAccess) Allows(value string) bool {
	return a.Unrestricted || slices.Contains(a.Values, value)
}

// PartitionScope maps partition name to the caller's access for the current operation.
type PartitionScope map[string]PartitionAccess

// partitionScopeKeyType is the context key type for the route's partition scope
type partitionScopeKeyType string

// PartitionScopeKey is the context key for the current route's PartitionScope.
// Set by the auth middleware on routes that declare partitions.
const PartitionScopeKey partitionScopeKeyType = "restgen_partition_scope"

// includePartitionScopesKeyType is the context key type for relation partition scopes
type includePartitionScopesKeyType string

// IncludePartitionScopesKey is the context key for a map of relation path to PartitionScope,
// used for ?include=, include counts, and relation filters. Set by the auth middleware
// on every authorized request; a partitioned relation with no entry sees no rows.
const IncludePartitionScopesKey includePartitionScopesKeyType = "restgen_include_partition_scopes"

// authInfoKeyType is the context key type for storing AuthInfo
type authInfoKeyType string

// AuthInfoKey is the context key for storing AuthInfo
const AuthInfoKey authInfoKeyType = "restgen_auth_info"

// parentIDsKeyType is the context key type for storing parent IDs
type parentIDsKeyType string

// ParentIDsKey is the context key for storing parent IDs in nested routes
const ParentIDsKey parentIDsKeyType = "restgen_parent_ids"

// ownershipEnforcedKeyType is the context key type for ownership enforcement flag
type ownershipEnforcedKeyType string

// OwnershipEnforcedKey is the context key for the ownership enforcement flag
const OwnershipEnforcedKey ownershipEnforcedKeyType = "restgen_ownership_enforced"

// ownershipUserIDKeyType is the context key type for ownership user ID
type ownershipUserIDKeyType string

// OwnershipUserIDKey is the context key for the ownership user ID
const OwnershipUserIDKey ownershipUserIDKeyType = "restgen_ownership_user_id"

// ownershipFieldsKeyType is the context key type for ownership fields
type ownershipFieldsKeyType string

// OwnershipFieldsKey is the context key for the ownership fields
const OwnershipFieldsKey ownershipFieldsKeyType = "restgen_ownership_fields"

// OwnershipScope is the ownership policy in force for the current request's
// HTTP method: the model fields that identify an owner and the scopes that
// bypass ownership filtering. The auth middleware stores the method's own
// OwnershipConfig here so the datastore can honour per-method ownership.
type OwnershipScope struct {
	Fields       []string
	BypassScopes []string
}

// ownershipScopeKeyType is the context key type for the ownership scope
type ownershipScopeKeyType string

// OwnershipScopeKey is the context key for the current method's *OwnershipScope
const OwnershipScopeKey ownershipScopeKeyType = "restgen_ownership_scope"

// ResourceName is a mutable holder that an outer middleware can seed in context
// so go-restgen's metadata middleware, which runs later, can report the
// registered type name outward. Context values only flow inward, so this is how
// the metrics middleware learns the resource name after the handler returns.
type ResourceName struct {
	Name string
}

// resourceNameKeyType is the context key type for the resource name holder
type resourceNameKeyType string

// ResourceNameKey is the context key for a *ResourceName holder
const ResourceNameKey resourceNameKeyType = "restgen_resource_name"

// parentOwnershipKeyType is the context key type for parent ownership metadata
type parentOwnershipKeyType string

// ParentOwnershipKey is the context key for storing parent metadata that need ownership filtering
// Value is []*TypeMetadata - list of parent types in the chain that require ownership checks
const ParentOwnershipKey parentOwnershipKeyType = "restgen_parent_ownership"

// tenantScopedKeyType is the context key type for tenant scoping enforcement flag
type tenantScopedKeyType string

// TenantScopedKey is the context key for whether tenant scoping is active
const TenantScopedKey tenantScopedKeyType = "restgen_tenant_scoped"

// tenantIDValueKeyType is the context key type for the active tenant ID value
type tenantIDValueKeyType string

// TenantIDValueKey is the context key for the active tenant ID from AuthInfo
const TenantIDValueKey tenantIDValueKeyType = "restgen_tenant_id_value"

// parentTenantKeyType is the context key type for parent tenant metadata
type parentTenantKeyType string

// ParentTenantKey is the context key for storing parent metadata that need tenant filtering
// Value is []*TypeMetadata - list of parent types in the chain that require tenant checks
const ParentTenantKey parentTenantKeyType = "restgen_parent_tenant"

// rlsTxKeyType is the context key type for the RLS transaction
type rlsTxKeyType string

// RLSTxKey is the context key for storing the RLS transaction.
// When set, the datastore wrapper uses this transaction instead of the connection pool.
const RLSTxKey rlsTxKeyType = "restgen_rls_tx"

// PaginationMode controls whether cursor-based or offset-based pagination is used.
// Zero value means no pagination mode configured.
type PaginationMode int

const (
	// NoPagination means pagination is not configured (zero value).
	NoPagination PaginationMode = iota
	// CursorPagination uses cursor-based (keyset) pagination.
	CursorPagination
	// OffsetPagination uses traditional offset-based pagination.
	OffsetPagination
)

// DefaultMaxBodySize is the default maximum size for JSON request bodies (1 MB).
const DefaultMaxBodySize int64 = 1 << 20

// DefaultMaxUploadSize is the default maximum size for multipart file uploads (32 MB).
const DefaultMaxUploadSize int64 = 32 << 20

// TypeMetadata contains all metadata for a registered type
type TypeMetadata struct {
	TypeID          string        // Unique UUID for this type
	TypeName        string        // Go type name (e.g., "User")
	TableName       string        // Database table name
	URLParamUUID    string        // UUID used as chi URL parameter name (e.g., "abc-123")
	PKField         string        // Primary key field name (default: "ID", use WithAlternatePK to override)
	ModelType       reflect.Type  // Go type of this model
	ParentType      reflect.Type  // Go type of parent (nil if root)
	ParentMeta      *TypeMetadata // Direct pointer to parent metadata (nil if root)
	ForeignKeyCol   string        // Column in THIS table that references parent (e.g., "user_id")
	ParentJoinCol   string        // Parent column for JOIN SQL (default: "id"). Overridden by WithJoinOn().
	ParentJoinField string        // Parent Go field name for JOIN (default: "ID"). Used by setForeignKey for custom joins.
	OwnershipFields []string      // Model field names for ownership validation (OR logic)
	BypassScopes    []string      // Scopes that bypass ownership validation (e.g., "admin")

	// Multi-tenant scoping
	TenantField   string // Go field name holding tenant ID (e.g., "OrgID"). Set by WithTenantScope, inherited by children.
	IsTenantTable bool   // If true, this IS the tenant entity — filter by PK instead of TenantField.
	UseRLS        bool   // If true, wrap requests in a transaction scoped to the tenant for database RLS (PostgreSQL, SQL Server).

	// Partitioned access (scoped grants)
	Partitions []Partition // Partitions this type is divided by. Set by WithPartition, inherited by children.

	// Child routes for relation loading via ?include=
	ChildMeta map[string]*TypeMetadata // relation name -> child type metadata

	// Single route configuration (for belongs-to relations like /posts/{id}/author)
	IsSingleRoute    bool   // True for AsSingleRoute registrations, where the path ID identifies the parent, not this item
	RelationName     string // Field name on parent for relation loading (e.g., "Author")
	ParentFKField    string // Field name on parent that holds this object's ID (e.g., "AuthorID")
	CurrentUser      bool   // True for AsCurrentUser routes: the row is the caller's own, identified from AuthInfo
	CurrentUserField string // For AsCurrentUserExternal routes: the field matched against AuthInfo.UserID

	// Query options for GetAll
	FilterableFields []string       // Field names allowed for filtering (empty = no filtering)
	SortableFields   []string       // Field names allowed for sorting (empty = no sorting)
	SummableFields   []string       // Field names allowed for sum aggregation (empty = no sums)
	DefaultSort      string         // Default sort field (prefix with - for descending)
	DefaultLimit     int            // Default page size (0 = no limit)
	MaxLimit         int            // Maximum allowed limit (0 = no max)
	Pagination       PaginationMode // Pagination strategy (CursorPagination or OffsetPagination)

	// Validation
	Validator any // ValidatorFunc[T] stored as any for type erasure

	// Audit
	Auditor any // AuditFunc[T] stored as any for type erasure

	// After-commit hook
	AfterCommit any // AfterCommitFunc[T] stored as any for type erasure

	// File resource
	IsFileResource bool // Whether this type is a file resource (uses multipart upload)

	// Batch operations
	BatchLimit int // Maximum items in batch operations (0 = no limit)

	// Request body limits
	MaxBodySize   int64 // Max JSON request body size in bytes (default: DefaultMaxBodySize)
	MaxUploadSize int64 // Max multipart file upload size in bytes (default: DefaultMaxUploadSize)
}

// Clone returns a deep copy of the TypeMetadata.
// Slices and maps are fully copied; pointer fields (ParentMeta) reference the same object.
func (m *TypeMetadata) Clone() *TypeMetadata {
	result := &TypeMetadata{
		TypeID:           m.TypeID,
		TypeName:         m.TypeName,
		TableName:        m.TableName,
		URLParamUUID:     m.URLParamUUID,
		PKField:          m.PKField,
		ModelType:        m.ModelType,
		ParentType:       m.ParentType,
		ParentMeta:       m.ParentMeta, // Intentionally shared - parent is not owned by this metadata
		ForeignKeyCol:    m.ForeignKeyCol,
		ParentJoinCol:    m.ParentJoinCol,
		ParentJoinField:  m.ParentJoinField,
		IsSingleRoute:    m.IsSingleRoute,
		RelationName:     m.RelationName,
		ParentFKField:    m.ParentFKField,
		CurrentUser:      m.CurrentUser,
		CurrentUserField: m.CurrentUserField,
		DefaultSort:      m.DefaultSort,
		DefaultLimit:     m.DefaultLimit,
		MaxLimit:         m.MaxLimit,
		Pagination:       m.Pagination,
		Validator:        m.Validator,
		Auditor:          m.Auditor,
		AfterCommit:      m.AfterCommit,
		IsFileResource:   m.IsFileResource,
		BatchLimit:       m.BatchLimit,
		MaxBodySize:      m.MaxBodySize,
		MaxUploadSize:    m.MaxUploadSize,
		TenantField:      m.TenantField,
		IsTenantTable:    m.IsTenantTable,
		UseRLS:           m.UseRLS,
	}

	// Deep copy slices
	if len(m.OwnershipFields) > 0 {
		result.OwnershipFields = make([]string, len(m.OwnershipFields))
		copy(result.OwnershipFields, m.OwnershipFields)
	}
	if len(m.BypassScopes) > 0 {
		result.BypassScopes = make([]string, len(m.BypassScopes))
		copy(result.BypassScopes, m.BypassScopes)
	}
	if len(m.Partitions) > 0 {
		result.Partitions = make([]Partition, len(m.Partitions))
		for i, p := range m.Partitions {
			result.Partitions[i] = Partition{Name: p.Name, Field: p.Field, Via: slices.Clone(p.Via)}
		}
	}
	if len(m.FilterableFields) > 0 {
		result.FilterableFields = make([]string, len(m.FilterableFields))
		copy(result.FilterableFields, m.FilterableFields)
	}
	if len(m.SortableFields) > 0 {
		result.SortableFields = make([]string, len(m.SortableFields))
		copy(result.SortableFields, m.SortableFields)
	}
	if len(m.SummableFields) > 0 {
		result.SummableFields = make([]string, len(m.SummableFields))
		copy(result.SummableFields, m.SummableFields)
	}

	// Deep copy map
	if m.ChildMeta != nil {
		result.ChildMeta = make(map[string]*TypeMetadata, len(m.ChildMeta))
		for k, v := range m.ChildMeta {
			result.ChildMeta[k] = v // Values are pointers to other metadata, intentionally shared
		}
	}

	return result
}

// QueryOptions holds parsed query parameters for filtering, sorting, and pagination
type QueryOptions struct {
	Filters       map[string]FilterValue // field -> value/operator
	Sort          []SortField            // ordered list of sort fields
	Limit         int                    // 0 means use default
	Offset        int                    // 0 means start from beginning
	After         string                 // cursor for forward pagination (next page)
	Before        string                 // cursor for backward pagination (previous page)
	CountTotal    bool                   // whether to return total count
	Include       []string               // relation names to include via ?include=
	Sums          []string               // field names to compute sum aggregates via ?sum=
	IncludeCounts []string               // relation names to include counts via ?include_count=
}

// AllowedIncludes maps relation names to whether ownership filtering should be applied.
// If a relation name is in the map, the user is authorized to include it.
// The bool value indicates whether to apply ownership filtering:
//   - true:  apply ownership filter (user is authorized but doesn't have bypass scope)
//   - false: skip ownership filter (user has bypass scope for this child type)
type AllowedIncludes map[string]bool

// allowedIncludesKeyType is the context key type for storing AllowedIncludes
type allowedIncludesKeyType string

// AllowedIncludesKey is the context key for storing allowed includes
const AllowedIncludesKey allowedIncludesKeyType = "restgen_allowed_includes"

// AllowedIncludesFromContext retrieves allowed includes from context.
// Returns nil if not present.
func AllowedIncludesFromContext(ctx context.Context) AllowedIncludes {
	includes, _ := ctx.Value(AllowedIncludesKey).(AllowedIncludes)
	return includes
}

// Filter operators
const (
	OpEq    = "eq"    // Equals (default)
	OpNeq   = "neq"   // Not equals
	OpGt    = "gt"    // Greater than
	OpGte   = "gte"   // Greater than or equal
	OpLt    = "lt"    // Less than
	OpLte   = "lte"   // Less than or equal
	OpLike  = "like"  // SQL LIKE pattern (case-sensitive on PostgreSQL)
	OpIlike = "ilike" // Case-insensitive LIKE pattern
	OpIn    = "in"    // In list
	OpNin   = "nin"   // Not in list
	OpBt    = "bt"    // Between (inclusive)
	OpNbt   = "nbt"   // Not between

	// Relation-level operators (applied to child relations, not fields)
	OpExists   = "exists"    // Existence filter: ?filter[Relation][exists]=true/false
	OpCountEq  = "count_eq"  // Count equals: ?filter[Relation][count_eq]=5
	OpCountNeq = "count_neq" // Count not equals
	OpCountGt  = "count_gt"  // Count greater than
	OpCountGte = "count_gte" // Count greater than or equal
	OpCountLt  = "count_lt"  // Count less than
	OpCountLte = "count_lte" // Count less than or equal
)

// FilterValue represents a filter with value and operator
type FilterValue struct {
	Value    string
	Operator string // One of Op* constants (OpEq is default)
}

// SortField represents a single sort field with direction
type SortField struct {
	Field string
	Desc  bool
}

// queryOptionsKeyType is the context key type for storing QueryOptions
type queryOptionsKeyType string

// QueryOptionsKey is the context key for storing QueryOptions
const QueryOptionsKey queryOptionsKeyType = "restgen_query_options"

// QueryOptionsFromContext retrieves QueryOptions from context
// Returns nil if not present (not an error - query options are optional)
func QueryOptionsFromContext(ctx context.Context) *QueryOptions {
	opts, _ := ctx.Value(QueryOptionsKey).(*QueryOptions)
	return opts
}

// metadataKeyType is the context key type for storing TypeMetadata
type metadataKeyType string

// MetadataKey is the context key for storing TypeMetadata
const MetadataKey metadataKeyType = "restgen_metadata"

// FromContext retrieves TypeMetadata from context
func FromContext(ctx context.Context) (*TypeMetadata, error) {
	meta, ok := ctx.Value(MetadataKey).(*TypeMetadata)
	if !ok || meta == nil {
		return nil, apperrors.ErrMetadataNotFound
	}
	return meta, nil
}

// GenerateTypeID creates a unique ID for a type registration
// Returns a UUID with hyphens replaced by underscores to be compatible with chi URL parameters
func GenerateTypeID() string {
	return strings.ReplaceAll(uuid.New().String(), "-", "_")
}

// ParseQueryOptions extracts filtering, sorting, and pagination options from query parameters.
// This is called by middleware so all handlers have access to parsed query options via context.
func ParseQueryOptions(query url.Values) *QueryOptions {
	opts := &QueryOptions{
		Filters: make(map[string]FilterValue),
	}

	// Parse filters: filter[field]=value or filter[field][op]=value
	for key, values := range query {
		if len(values) == 0 {
			continue
		}
		value := values[0]

		// Check for filter[field] or filter[field][op] pattern
		if strings.HasPrefix(key, "filter[") && strings.HasSuffix(key, "]") {
			// Remove "filter[" prefix and "]" suffix
			inner := key[7 : len(key)-1]

			// Check for nested operator: field][op
			if idx := strings.Index(inner, "]["); idx != -1 {
				field := inner[:idx]
				op := inner[idx+2:]
				opts.Filters[field] = FilterValue{Value: value, Operator: op}
			} else {
				// Simple filter: filter[field]=value (default eq operator)
				opts.Filters[inner] = FilterValue{Value: value, Operator: OpEq}
			}
		}
	}

	// Parse sort: sort=field1,-field2
	if sortStr := query.Get("sort"); sortStr != "" {
		fields := strings.Split(sortStr, ",")
		for _, field := range fields {
			field = strings.TrimSpace(field)
			if field == "" {
				continue
			}
			desc := false
			if strings.HasPrefix(field, "-") {
				desc = true
				field = field[1:]
			}
			opts.Sort = append(opts.Sort, SortField{Field: field, Desc: desc})
		}
	}

	// Parse pagination
	if limitStr := query.Get("limit"); limitStr != "" {
		if limit, err := strconv.Atoi(limitStr); err == nil && limit > 0 {
			opts.Limit = limit
		}
	}

	if offsetStr := query.Get("offset"); offsetStr != "" {
		if offset, err := strconv.Atoi(offsetStr); err == nil && offset >= 0 {
			opts.Offset = offset
		}
	}

	// Parse cursor pagination
	opts.After = query.Get("after")
	opts.Before = query.Get("before")

	// Parse count flag
	if countStr := query.Get("count"); countStr == "true" || countStr == "1" {
		opts.CountTotal = true
	}

	// Parse include: include=Relation1,Relation2
	if includeStr := query.Get("include"); includeStr != "" {
		for _, rel := range strings.Split(includeStr, ",") {
			rel = strings.TrimSpace(rel)
			if rel != "" {
				opts.Include = append(opts.Include, rel)
			}
		}
	}

	// Parse sum: sum=Field1,Field2
	if sumStr := query.Get("sum"); sumStr != "" {
		for _, field := range strings.Split(sumStr, ",") {
			field = strings.TrimSpace(field)
			if field != "" {
				opts.Sums = append(opts.Sums, field)
			}
		}
	}

	// Parse include_count: include_count=Relation1,Relation2
	if includeCountStr := query.Get("include_count"); includeCountStr != "" {
		for _, rel := range strings.Split(includeCountStr, ",") {
			rel = strings.TrimSpace(rel)
			if rel != "" {
				opts.IncludeCounts = append(opts.IncludeCounts, rel)
			}
		}
	}

	return opts
}
