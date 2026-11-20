# go-restgen Detailed Patterns

## All Route Registration Options

```go
router.RegisterRoutes[Model](builder, "/path",
    // Access control (pick one)
    router.AllPublic(),
    router.AllScoped("admin"),
    router.IsAuthenticated(),
    router.PublicList(),
    router.PublicGet(),
    router.PublicReadOnly(),
    router.AllPublicWithBatch(),
    router.AllScopedWithBatch("admin"),

    // Per-method auth
    router.AuthConfig{
        Methods: []string{router.MethodGet, router.MethodList},
        Scopes:  []string{router.ScopePublic},
    },

    // Ownership
    router.AllWithOwnershipUnless([]string{"UserID"}, "admin"),

    // Single resource for a belongs-to relation (nested under the parent only)
    router.AsSingleRoute("AuthorID"),
    router.AsSingleRouteWithUpdate("AuthorID"),
    // Routes nested under a single route are scoped to the row the parent points at

    // The caller's own row (e.g. /me): item routes at the path, ID from AuthInfo
    router.AsCurrentUser(),                     // primary key = AuthInfo.UserID
    router.AsCurrentUserExternal("ExternalID"), // unique field = AuthInfo.UserID

    // Query options (individual)
    router.WithFilters("Status", "Name"),
    router.WithSorts("Name", "CreatedAt"),
    router.WithPagination(20, 100),                // cursor-based (default)
    router.WithPagination(20, 100, router.OffsetMode), // offset-based (opt-in)
    router.WithDefaultSort("-CreatedAt"),
    router.WithSums("Price", "Stock"),

    // Query options (combined)
    router.WithQuery(router.QueryConfig{
        FilterableFields: []string{"Status", "Name"},
        SortableFields:   []string{"Name", "CreatedAt"},
        SummableFields:   []string{"Price"},
        DefaultSort:      "-CreatedAt",
        DefaultLimit:     20,
        MaxLimit:         100,
        Pagination:       router.CursorMode, // default; use router.OffsetMode for offset-based
    }),

    // Relations
    router.WithRelationName("Posts"),
    router.WithJoinOn("NMI", "NMI"),
    router.WithAlternatePK("MyPK"),

    // Custom CRUD handlers
    router.WithCustomGet(customGetFn),
    router.WithCustomGetAll(customGetAllFn),
    router.WithCustomCreate(customCreateFn),
    router.WithCustomUpdate(customUpdateFn),
    router.WithCustomPatch(customPatchFn),
    router.WithCustomDelete(customDeleteFn),

    // Custom batch handlers
    router.WithCustomBatchCreate(customBatchCreateFn),
    router.WithCustomBatchUpdate(customBatchUpdateFn),
    router.WithCustomBatchPatch(customBatchPatchFn),
    router.WithCustomBatchDelete(customBatchDeleteFn),
    router.WithBatchLimit(100),

    // Validation, audit, and after-commit side effects
    router.WithValidator(validatorFn),
    router.WithAudit(auditFn),
    router.WithAfterCommit(afterCommitFn),

    // File uploads (model must embed filestore.FileFields)
    router.AsFileResource(),

    // Multi-tenant isolation
    router.WithTenantScope("OrgID"),        // app-level filtering
    router.WithTenantScope("OrgID", true),  // app-level + database RLS on PostgreSQL or SQL Server (app.tenant_id)
    router.IsTenantTable(),

    // Scoped roles: rows divided by a partition; children inherit it through their parent
    router.WithPartition("region", "Region"),

    // Actions (POST /resource/{id}/{name})
    router.WithAction("publish", publishFn, router.AuthConfig{Scopes: []string{"user"}}),

    // Custom endpoints (any method, any return type)
    router.WithEndpoint("GET", "status", endpointFn, router.AuthConfig{Scopes: []string{router.ScopePublic}}),

    // SSE endpoints (always GET)
    router.WithSSE("events", sseFn, router.AuthConfig{Scopes: []string{router.ScopePublic}}),

    // Nesting callback
    func(b *router.Builder) {
        router.RegisterRoutes[Child](b, "/children", router.AllPublic())
    },
)

// Root-level (outside RegisterRoutes)
router.RegisterRootEndpoint(b, "GET", "/system/info", rootEndpointFn, router.AllPublic())
router.RegisterRootSSE(b, "/events/system", rootSSEFn, router.AllPublic())
```

## Handler Signatures

### Custom CRUD Handlers

```go
// GET /resource/{id}
type CustomGetFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
) (*T, error)

// GET /resource (list)
type CustomGetAllFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
) ([]*T, int, map[string]float64, *metadata.CursorInfo, error)

// POST /resource
type CustomCreateFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    item T,
    file io.Reader,
    fileMeta filestore.FileMetadata,
) (*T, error)

// PUT /resource/{id}
type CustomUpdateFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item T,
) (*T, error)

// PATCH /resource/{id} (partial update)
// Receives existing (before) and patched (after JSON overlay)
type CustomPatchFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    existing *T,
    patched T,
) (*T, error)

// DELETE /resource/{id}
type CustomDeleteFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
) error
```

### Action Handler

```go
// POST /resource/{id}/{name}
type ActionFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item *T,
    payload []byte,
) (*T, error)
```

### Endpoint Handlers (Anything Funcs)

```go
// Item-level: METHOD /resource/{id}/{name}
// Returns any type + explicit status code
type EndpointHandler[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item *T,
    payload []byte,
) (any, int, error)

// Root-level: METHOD /any/path
// No parent model, raw request access
type RootEndpointHandler func(
    ctx context.Context,
    auth *metadata.AuthInfo,
    r *http.Request,
) (any, int, error)
```

Endpoint response rules:
- `(result, statusCode, nil)` -> JSON + status code
- `(result, 0, nil)` -> 200 OK + JSON (0 defaults to 200)
- `(nil, _, nil)` -> 204 No Content
- `(_, _, error)` -> error response
- `(responder, _, nil)` where the result implements `handler.Responder` (`WriteResponse(w http.ResponseWriter) error`) -> it writes its own headers, status, and body (files, CSV, streams); the returned status is not used, and a `WriteResponse` error is logged because the response may be partly written

### SSE Handlers

```go
// Item-level: GET /resource/{id}/{name}
type SSEFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item *T,
    events chan<- handler.SSEEvent,
) error

// Root-level: GET /any/path
type RootSSEFunc func(
    ctx context.Context,
    auth *metadata.AuthInfo,
    r *http.Request,
    events chan<- handler.SSEEvent,
) error

// SSEEvent struct
type SSEEvent struct {
    Event string // Event type (omitted if empty)
    Data  any    // JSON-encoded by framework
    ID    string // Event ID (omitted if empty)
}
```

### Batch Handlers

```go
type CustomBatchCreateFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    items []T,
) ([]*T, error)

type CustomBatchUpdateFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    items []T,
) ([]*T, error)

type CustomBatchPatchFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    items []T,
) ([]*T, error)

type CustomBatchDeleteFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    items []T,
) error
```

### Validator, Audit, and After-Commit

```go
// Validator — return error to reject with 400
router.WithValidator(func(vc metadata.ValidationContext[T]) error {
    // vc.Operation: metadata.OpCreate, OpUpdate, OpPatch, OpDelete
    // vc.New: incoming item (nil for delete)
    // vc.Old: existing item (nil for create)
    // vc.Ctx: request context
    return nil
})

// Audit — return a model to insert in same transaction, nil to skip.
// Return []any to insert several rows in order (e.g. audit row + version row);
// nil elements are skipped, any insert failure rolls back the whole write.
router.WithAudit(func(ac metadata.AuditContext[T]) any {
    // ac.Operation, ac.New, ac.Old, ac.Ctx (same as validator)
    return &AuditLog{...}
})

// After-commit — side effects that must only see committed data (workflows, events).
// Runs once per item after the write commits; on RLS routes it gets a fresh
// tenant-scoped transaction in ac.Ctx. Errors are logged, never returned to the client.
router.WithAfterCommit(func(ac metadata.AfterCommitContext[T]) error {
    // ac.Operation, ac.New, ac.Old, ac.Ctx (cancellation removed, values kept)
    return workflows.Start(ac.Ctx, "thing-changed", ac.New.ID)
})
```

## Query Parameters

| Parameter | Example | Description |
|-----------|---------|-------------|
| Filter | `?filter[Status]=active` | Exact match |
| Filter ops | `?filter[Age][gt]=18` | Operators: eq, neq, gt, gte, lt, lte, like, ilike, in, nin, bt, nbt |
| Relation exists | `?filter[Comments][exists]=true` | Filter by child existence (true/false) |
| Relation count | `?filter[Comments][count_gt]=5` | Filter by child count (count_eq, count_neq, count_gt, count_gte, count_lt, count_lte) |
| Include count | `?include_count=Comments` | Return per-item child counts in `counts` object |
| Sort | `?sort=Name,-CreatedAt` | `-` prefix for descending |
| Limit | `?limit=10` | Max results per page |
| After | `?after=<cursor>` | Next page (cursor from `pagination.next_cursor`) |
| Before | `?before=<cursor>` | Previous page (cursor from `pagination.prev_cursor`) |
| Offset | `?offset=20` | Skip results (switches to offset pagination) |
| Count | `?count=true` | Include `total_count` in `pagination` |
| Include | `?include=Posts.Comments` | Load relations (dot notation for nested) |
| Sum | `?sum=Price,Stock` | Returns in `sums` object in response body |

**Response envelope (GetAll):** `{"data": [...], "pagination": {...}, "sums": {...}, "counts": {...}}`.
Cursor mode: `has_more`, `next_cursor`, `prev_cursor`, `total_count`. Offset mode: `limit`, `offset`, `total_count`.
Batch responses: `{"data": [...]}`. Single-item responses: raw object (no envelope).

**Nested includes:** child direction needs `WithRelationName` at each level. Parent direction (e.g., `?include=Author`) auto-derived from `rel:belongs-to` tags. Auth is cumulative AND, ownership is cumulative OR. A child route's ownership applies to its include whether or not the parent route is owned. A lookup nested with `AsSingleRoute` can be included; if the caller may not see it, it is omitted and the row is still returned.

**Relation filters and counts:** `filter[Relation][exists]` and `filter[Relation][count_*]` use correlated subqueries and require the relation to be in `AllowedIncludes`. `include_count` returns `counts: {"Relation": {"pk": count}}` in the response. Unauthorized relations are silently skipped.

## Error Handling

```go
import apperrors "github.com/sjgoldie/go-restgen/errors"

return nil, apperrors.ErrNotFound                          // 404
return nil, apperrors.ErrDuplicate                         // 400
return nil, apperrors.ErrInvalidReference                  // 400
return nil, apperrors.ErrUnavailable                       // 503
return nil, apperrors.NewValidationError("invalid input")  // 400 with message
```

## File Resources

Model embeds `filestore.FileFields` (StorageKey, Filename, ContentType, Size):

```go
type Document struct {
    bun.BaseModel    `bun:"table:documents"`
    ID               int    `bun:"id,pk,autoincrement" json:"id"`
    filestore.FileFields
    AltText          string `bun:"alt_text" json:"alt_text,omitempty"`
}
```

Upload: `POST /documents` with multipart form (`file` field + optional `metadata` JSON field).
Download: `GET /documents/{id}/download` (proxy streams, signed URL redirects 307).

## Multi-Tenant Isolation

```go
// Tenant entity: PK = tenant ID
router.RegisterRoutes[Organization](b, "/organizations",
    router.IsTenantTable(),
    router.IsAuthenticated(),
)

// Tenant-scoped: auto-filters + auto-sets tenant field
router.RegisterRoutes[Project](b, "/projects",
    router.WithTenantScope("OrgID"),
    router.AllWithOwnershipUnless([]string{"OwnerID"}, "admin"),
)
```

Auth middleware must set `TenantID` on `AuthInfo`.

For PostgreSQL and SQL Server deployments, pass `true` as the second arg to enable Row-Level Security (RLS) as defense-in-depth. The middleware wraps requests in a transaction that carries the tenant ID as `app.tenant_id`: `SELECT set_config('app.tenant_id', '<id>', true)` on PostgreSQL, `sp_set_session_context` on SQL Server. You configure RLS policies on your tables (PostgreSQL: `CREATE POLICY tenant_isolation ON projects USING (org_id = current_setting('app.tenant_id'))`; SQL Server: a security policy whose predicate reads `SESSION_CONTEXT(N'app.tenant_id')`). Application-level filtering still applies — RLS is additive. SQLite has no row-level security, so RLS-enabled routes fail on SQLite.

```go
router.WithTenantScope("OrgID", true)  // app filtering + database RLS
```

Audit inserts share the RLS transaction, so RLS policies on the audit table apply to audit records. Either leave audit tables without RLS, or ensure auditor records satisfy the policies — misconfigured RLS on the audit table fails the audit insert and rolls back the whole transaction.

## Scoped Roles

Narrow a scope to part of the data (regions, departments). The route declares a partition; the auth middleware grants scopes within partition values.

```go
router.RegisterRoutes[Project](b, "/projects",
    router.WithPartition("region", "Region"),
    router.AuthConfig{Methods: []string{router.MethodGet, router.MethodList}, Scopes: []string{"project:read"}},
    router.AuthConfig{Methods: []string{router.MethodPost, router.MethodPut, router.MethodPatch, router.MethodDelete}, Scopes: []string{"project:write"}},
    func(b *router.Builder) {
        // Inherits region through its project; no field needed
        router.RegisterRoutes[Task](b, "/tasks", router.AllScoped("task:read"), router.WithRelationName("Tasks"))
    },
)

authInfo := &router.AuthInfo{
    UserID: userID,
    Grants: []router.ScopedGrant{
        {Scope: "project:read", Partition: "region", Values: []string{"emea", "apac"}},
        {Scope: "project:write", Partition: "region", Values: []string{"emea"}},
    },
}
```

- Required scope in `Scopes` = unrestricted; grant for a required scope = narrowed to its values; neither = 403.
- Reads outside access are filtered (404 on GET); includes, counts, and relation filters use the related route's own scopes.
- Create: partition field required (400) and within access (403). Update: row within access (404) and new value within access (403).
- Every method on a partitioned route needs explicit scopes: public, auth-only, and scope-less configs are blocked.
- Declare `WithPartition` with the same name on a child to use its own field. The partition field cannot be the primary key.
- A top-level route reaches the value through belongs-to relations: `WithPartition("region", "Project.Region")`. Create requires the reference (400) to a row within access (403); updates may re-point it only within access (403).
- `OwnershipConfig.BypassScopes` accepts scoped grants: the bypass applies only within the grant's values.
- The middleware expands region hierarchies into the grant values.

## Sharing

Share individual rows with users. Shares are a normal model; each `AuthConfig` method says whether it accepts them.

```go
viewers := &router.ShareConfig{Model: (*ProjectShare)(nil), TargetField: "ProjectID", UserField: "UserID"}
editors := &router.ShareConfig{Model: (*ProjectShare)(nil), TargetField: "ProjectID", UserField: "UserID", LevelField: "Level", Levels: []string{"editor"}}
taskViewers := &router.ShareConfig{Model: (*ProjectShare)(nil), Target: (*Project)(nil), TargetField: "ProjectID", UserField: "UserID"}

router.RegisterRoutes[Project](b, "/projects",
    router.AuthConfig{Methods: []string{router.MethodGet, router.MethodList}, Ownership: owned, Share: viewers},
    router.AuthConfig{Methods: []string{router.MethodPut, router.MethodPatch}, Ownership: owned, Share: editors},
    router.AuthConfig{Methods: []string{router.MethodPost, router.MethodDelete}, Ownership: owned},
    func(b *router.Builder) {
        router.RegisterRoutes[Task](b, "/tasks",
            router.AuthConfig{Methods: []string{router.MethodGet, router.MethodList}, Scopes: []string{router.ScopeAuthOnly}, Share: taskViewers},
            router.WithRelationName("Tasks"),
        )
    },
)
```

- A method accepts shares only when its `AuthConfig` has `Share`, at its `Levels` (none = any share).
- Child routes accept parent shares only when their own config sets `Target` to the parent's model.
- Top-level routes referencing the shared model through belongs-to relations set `Via: "Project"` instead of `Target`; a shared row cannot be re-pointed.
- Owner OR shared; within partitions OR shared. Tenant scope and required scopes always apply.
- Shared rows outside the caller's partitions can be edited, but their partition value cannot change.
- Requires `AuthInfo.UserID`. Restgen reads shares per request; the middleware loads nothing.

## Database Setup

```go
// SQLite (in-memory for dev/test)
db, _ := datastore.NewSQLite(":memory:")

// PostgreSQL
db, _ := datastore.NewPostgres("postgres://user:pass@localhost:5432/dbname?sslmode=disable")

// SQL Server (UUID keys: bun:"id,pk,type:uniqueidentifier")
db, _ := datastore.NewSQLServer("sqlserver://user:pass@localhost:1433?database=dbname")

// External connection (you own the *sql.DB); also NewSQLServerWithDB, NewSQLiteWithDB
db := datastore.NewPostgresWithDB(sqlDB)

// Always:
datastore.Initialize(db)
defer datastore.Cleanup()
```

## Auth Method Constants

```go
router.MethodGet, router.MethodList, router.MethodPost, router.MethodPut, router.MethodPatch, router.MethodDelete
router.MethodAll           // Expands to Get, List, Post, Put, Patch, Delete (excludes batch)
router.MethodBatchCreate, router.MethodBatchUpdate, router.MethodBatchPatch, router.MethodBatchDelete
router.MethodAllWithBatch  // All including batch
router.ScopePublic         // No auth required
router.ScopeAuthOnly       // Auth required, no scope check
router.AuthInfoKey         // Typed context key for AuthInfo
```
