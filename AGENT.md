# go-restgen Quick Reference

Concise guide for implementing REST APIs with go-restgen.

## Minimal Working Example

```go
package main

import (
    "context"
    "log"
    "log/slog"
    "net/http"
    "os"
    "time"

    "github.com/go-chi/chi/v5"
    "github.com/sjgoldie/go-restgen/datastore"
    "github.com/sjgoldie/go-restgen/router"
    "github.com/uptrace/bun"
)

type User struct {
    bun.BaseModel `bun:"table:users"`
    ID            int       `bun:"id,pk,autoincrement" json:"id"`
    Name          string    `bun:"name,notnull" json:"name"`
    Email         string    `bun:"email,notnull" json:"email"`
    CreatedAt     time.Time `bun:"created_at,notnull,skipupdate" json:"created_at,omitempty"`
    UpdatedAt     time.Time `bun:"updated_at,notnull" json:"updated_at,omitempty"`
}

func (u *User) BeforeAppendModel(ctx context.Context, query bun.Query) error {
    now := time.Now()
    switch query.(type) {
    case *bun.InsertQuery:
        u.CreatedAt = now
        u.UpdatedAt = now
    case *bun.UpdateQuery:
        u.UpdatedAt = now
    }
    return nil
}

func main() {
    logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
    slog.SetDefault(logger)

    db, err := datastore.NewSQLite(":memory:")
    if err != nil {
        log.Fatal(err)
    }
    if err := datastore.Initialize(db); err != nil {
        log.Fatal(err)
    }
    defer datastore.Cleanup()

    db.GetDB().NewCreateTable().Model((*User)(nil)).IfNotExists().Exec(context.Background())

    r := chi.NewRouter()
    r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
        w.WriteHeader(http.StatusOK)
        w.Write([]byte("OK"))
    })

    b := router.NewBuilder(r)
    router.RegisterRoutes[User](b, "/users", router.AllPublic())

    log.Fatal(http.ListenAndServe(":8080", r))
}
```

## Defining Models

```go
type Post struct {
    bun.BaseModel `bun:"table:posts"`
    ID            int64     `bun:"id,pk,autoincrement" json:"id"`
    Title         string    `bun:"title,notnull" json:"title"`
    UserID        string    `bun:"user_id,notnull" json:"user_id"`           // ownership field
    BlogID        int64     `bun:"blog_id,notnull,skipupdate" json:"blog_id"` // FK for nesting
    CreatedAt     time.Time `bun:"created_at,notnull,skipupdate" json:"created_at,omitempty"`
    UpdatedAt     time.Time `bun:"updated_at,notnull" json:"updated_at,omitempty"`
}
```

**Key patterns:**
- Primary key: `bun:"id,pk,autoincrement"` for int, or use `uuid.UUID` type
- Foreign keys: include `skipupdate` to prevent modification
- Ownership: string field matching auth UserID
- Timestamps: use `BeforeAppendModel` hook (see example above)

## Route Registration

```go
router.RegisterRoutes[Model](builder, "/path",
    // Access control (pick one)
    router.AllPublic(),                    // No auth required
    router.AllScoped("admin"),             // Requires "admin" scope for all methods
    router.IsAuthenticated(),              // Just requires valid auth, no scope check
    router.PublicList(),                   // Only LIST (collection GET) is public

    // Per-method auth
    router.AuthConfig{
        Methods: []string{router.MethodGet, router.MethodList},
        Scopes:  []string{router.ScopePublic},
    },
    router.AuthConfig{
        Methods: []string{router.MethodPost, router.MethodPut, router.MethodDelete},
        Scopes:  []string{"admin"},
    },

    // Single resource for a belongs-to relation (nested under the parent only)
    router.AsSingleRouteWithUpdate("AuthorID"), // GET, PUT, and PATCH — ID from the parent's field

    // The caller's own row (e.g. /me), item routes at the path
    router.AsCurrentUser(),                      // row whose primary key is AuthInfo.UserID
    router.AsCurrentUserExternal("ExternalID"),  // row whose ExternalID is AuthInfo.UserID

    // Ownership (users only see their data, admins bypass)
    router.AllWithOwnershipUnless([]string{"UserID"}, "admin"),

    // Query options
    router.WithFilters("Status", "Name"),
    router.WithSorts("Name", "CreatedAt"),
    router.WithPagination(20, 100),                // cursor-based pagination (default)
    router.WithPagination(20, 100, router.OffsetMode), // offset-based pagination (opt-in)
    router.WithDefaultSort("-CreatedAt"),
    router.WithRelationName("Posts"),  // enables ?include=Posts on parent
    router.WithJoinOn("NMI", "NMI"),  // custom join: child.NMI = parent.NMI (no belongs-to tag needed)
    router.WithSums("Price", "Stock"),  // enables ?sum=Price,Stock in response body (works with any DB-numeric type including decimal.Decimal)
    router.WithAlternatePK("MyPK"),     // when PK field isn't named "ID"

    // Custom handlers
    router.WithCustomGet(customGetFn),
    router.WithCustomGetAll(customGetAllFn),
    router.WithCustomCreate(customCreateFn),
    router.WithCustomUpdate(customUpdateFn),
    router.WithCustomPatch(customPatchFn),
    router.WithCustomDelete(customDeleteFn),

    // File uploads (model must embed filestore.FileFields)
    router.AsFileResource(),
    router.WithMaxUploadSize(10 << 20),  // optional: max upload size in bytes (default: 32 MB)

    // Request body limits
    router.WithMaxBodySize(1024),        // optional: max JSON body size in bytes (default: 1 MB)

    // Batch operations (enabled via auth methods)
    router.AllScopedWithBatch("admin"),  // all methods + batch for admin scope
    router.WithBatchLimit(100),          // optional: limit items per batch

    // Multi-tenant isolation
    router.WithTenantScope("OrgID"),        // auto-filter + auto-set tenant field from AuthInfo.TenantID
    router.WithTenantScope("OrgID", true),  // also enable database Row-Level Security (PostgreSQL, SQL Server) via app.tenant_id
    router.IsTenantTable(),                 // marks route as the tenant entity (PK = tenant ID)

    // Scoped roles (partitioned access)
    router.WithPartition("region", "Region"), // narrow scopes by AuthInfo.Grants; children inherit

    // Sharing (per method): router.AuthConfig{..., Share: &router.ShareConfig{Model: (*ProjectShare)(nil), TargetField: "ProjectID", UserField: "UserID"}}

    // Custom actions
    router.WithAction("publish", publishFn, router.AuthConfig{Scopes: []string{"user"}}),

    // Custom endpoints (any HTTP method, any return type)
    router.WithEndpoint("GET", "wf-status", getWorkflowStatusFn, router.AuthConfig{Scopes: []string{router.ScopePublic}}),
    router.WithEndpoint("POST", "pay", processPaymentFn, router.AuthConfig{Scopes: []string{"user"}}),

    // SSE endpoints (item-level, always GET)
    router.WithSSE("events", streamEventsFn, router.AuthConfig{Scopes: []string{router.ScopePublic}}),

    // Query shorthand (alternative to individual WithFilters/WithSorts/etc)
    router.WithQuery(router.QueryConfig{
        FilterableFields: []string{"Status", "Name"},
        SortableFields:   []string{"Name", "CreatedAt"},
        SummableFields:   []string{"Price"},
        DefaultSort:      "-CreatedAt",
        DefaultLimit:     20,
        MaxLimit:         100,
        Pagination:       router.CursorMode, // default; use router.OffsetMode for offset-based
    }),
)

// Root-level endpoints (no parent model, registered outside RegisterRoutes)
router.RegisterRootEndpoint(b, "GET", "/system/info", getSystemInfoFn, router.AllPublic())
router.RegisterRootEndpoint(b, "POST", "/webhooks/notify", handleWebhookFn, router.AllScoped("admin"))

// Root-level SSE (no parent model, always GET)
router.RegisterRootSSE(b, "/events/system", streamSystemEventsFn, router.AllPublic())
```

## Pattern: Nested Resources

```go
type Blog struct {
    bun.BaseModel `bun:"table:blogs"`
    ID            int64  `bun:"id,pk,autoincrement" json:"id"`
    Name          string `bun:"name,notnull" json:"name"`
}

type Post struct {
    bun.BaseModel `bun:"table:posts"`
    ID            int64  `bun:"id,pk,autoincrement" json:"id"`
    BlogID        int64  `bun:"blog_id,notnull,skipupdate" json:"blog_id"`
    Title         string `bun:"title,notnull" json:"title"`
}

b := router.NewBuilder(r)
router.RegisterRoutes[Blog](b, "/blogs", router.AllPublic(), func(b *router.Builder) {
    router.RegisterRoutes[Post](b, "/posts", router.AllPublic())
})
```

Creates routes:
- `GET/POST /blogs`
- `GET/PUT/PATCH/DELETE /blogs/{blogId}`
- `GET/POST /blogs/{blogId}/posts`
- `GET/PUT/PATCH/DELETE /blogs/{blogId}/posts/{postId}`

## Pattern: Current User

```go
// Users keyed by the auth user ID
router.RegisterRoutes[Profile](b, "/me",
    router.AsCurrentUser(),
    router.AuthConfig{Methods: []string{router.MethodGet, router.MethodPatch}, Scopes: []string{router.ScopeAuthOnly}},
    func(b *router.Builder) {
        router.RegisterRoutes[Blog](b, "/blogs", router.IsAuthenticated(), router.WithRelationName("Blogs"))
    },
)

// Users keyed by an internal ID, with the auth user ID in a unique field
router.RegisterRoutes[User](b, "/me",
    router.AsCurrentUserExternal("ExternalID"),
    router.AuthConfig{Methods: []string{router.MethodGet, router.MethodPut}, Scopes: []string{router.ScopeAuthOnly}},
)
```

Behaviour: item routes (GET, PUT, PATCH, DELETE, actions, endpoints, SSE) are mounted at the path, with methods allowed by the auth configs; no list, create or batch. The ID always comes from `AuthInfo` (`/me/{id}` matches nothing; a body `id` is overwritten). Nested routes, including single routes, are scoped to the caller's row. No user ID = 401, no row = 404. `AsCurrentUserExternal` looks the row up by the field (tenant-scoped on tenant routes), writes `AuthInfo.UserID` to it on every update, and needs a unique field. `AsSingleRoute` must be nested under its parent with the parent's field; otherwise it is not registered.

The framework automatically validates parent exists and sets `BlogID` on create.

## Pattern: Authentication & Ownership

```go
// Auth middleware (implement your own token validation)
func authMiddleware(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        userID, scopes := validateToken(r.Header.Get("Authorization"))
        if userID != "" {
            authInfo := &router.AuthInfo{
                UserID:   userID,
                TenantID: tenantID, // For multi-tenant isolation (optional)
                Scopes:   scopes,
            }
            ctx := context.WithValue(r.Context(), router.AuthInfoKey, authInfo)
            r = r.WithContext(ctx)
        }
        next.ServeHTTP(w, r)
    })
}

r.Use(authMiddleware)

// Routes with ownership (users only see their own posts, admins see all)
router.RegisterRoutes[Post](b, "/posts",
    router.AllWithOwnershipUnless([]string{"AuthorID"}, "admin"),
)
```

Users only see/modify posts where `AuthorID` matches their auth `UserID`. Admins bypass.

## Pattern: Multi-Tenant Isolation

```go
// Tenant entity (PK = tenant ID)
type Organization struct {
    bun.BaseModel `bun:"table:organizations"`
    ID            string `bun:"id,pk" json:"id"`
    Name          string `bun:"name,notnull" json:"name"`
}

// Tenant-scoped model (has OrgID field)
type Project struct {
    bun.BaseModel `bun:"table:projects"`
    ID            int    `bun:"id,pk,autoincrement" json:"id"`
    OrgID         string `bun:"org_id,notnull" json:"org_id"`
    OwnerID       string `bun:"owner_id,notnull" json:"owner_id"`
    Name          string `bun:"name,notnull" json:"name"`
}

// Tenant entity route: WHERE id = tenantID
router.RegisterRoutes[Organization](b, "/organizations",
    router.IsTenantTable(),
    router.IsAuthenticated(),
)

// Tenant-scoped route: auto-filters by OrgID, auto-sets on create/update
router.RegisterRoutes[Project](b, "/projects",
    router.WithTenantScope("OrgID"),
    router.AllWithOwnershipUnless([]string{"OwnerID"}, "admin"),
    func(b *router.Builder) {
        // Children inherit tenant scope automatically
        router.RegisterRoutes[Task](b, "/tasks", router.IsAuthenticated())
    },
)
```

Auth middleware must set `TenantID`:
```go
authInfo := &router.AuthInfo{
    UserID:   userID,
    TenantID: tenantID,  // Required for WithTenantScope / IsTenantTable routes
    Scopes:   scopes,
}
```

Behaviour: CREATE auto-sets tenant field, GET/LIST auto-filters, UPDATE re-enforces tenant field, cross-tenant returns 404, missing TenantID returns 401. Children inherit from parent.

### Row-Level Security (RLS)

For PostgreSQL and SQL Server deployments, pass `true` as the second argument to `WithTenantScope` to enable defense-in-depth via RLS policies:

```go
router.WithTenantScope("OrgID", true)
```

When enabled, each request runs in a transaction that carries the tenant ID as `app.tenant_id`, so the database's RLS policies can scope queries. Application-level filtering still applies — RLS is purely additive. Configure the policies on your tables yourself. Children inherit the parent's RLS setting. SQLite has no row-level security: an RLS route on SQLite answers every request with 500.

- **PostgreSQL**: set with `SELECT set_config('app.tenant_id', '<id>', true)` (transaction-local). Policy: `CREATE POLICY tenant_isolation ON projects USING (org_id = current_setting('app.tenant_id'))`.
- **SQL Server**: set with `sp_set_session_context` and read with `SESSION_CONTEXT(N'app.tenant_id')` in a security policy's predicate function. Session context belongs to the connection, so the framework holds one connection for the request, clears the tenant when the transaction ends, and closes the connection if it cannot be cleared.

**Audit + RLS**: Audit inserts run in the same RLS transaction as the CRUD operation, so RLS policies on your audit table apply to the audit insert. Either leave audit tables without RLS (typical for global audit logs), or ensure your auditor builds records that satisfy the audit table's policies (e.g., set the tenant column to match the request's `app.tenant_id`). Misconfigured RLS on the audit table will fail the audit insert and roll back the whole transaction.

## Pattern: Scoped Roles

```go
type Project struct {
    bun.BaseModel `bun:"table:projects"`
    ID            int    `bun:"id,pk,autoincrement" json:"id"`
    Region        string `bun:"region,notnull" json:"region"` // partition field
    Name          string `bun:"name,notnull" json:"name"`
}

router.RegisterRoutes[Project](b, "/projects",
    router.WithPartition("region", "Region"),
    router.AuthConfig{Methods: []string{router.MethodGet, router.MethodList}, Scopes: []string{"project:read"}},
    router.AuthConfig{Methods: []string{router.MethodPost, router.MethodPut, router.MethodPatch, router.MethodDelete}, Scopes: []string{"project:write"}},
    func(b *router.Builder) {
        // Child inherits the partition through its parent row
        router.RegisterRoutes[Task](b, "/tasks", router.AllScoped("task:read"), router.WithRelationName("Tasks"))
    },
)
```

Auth middleware grants scopes within partition values:
```go
authInfo := &router.AuthInfo{
    UserID: userID,
    Scopes: []string{"order:read"}, // global: unrestricted
    Grants: []router.ScopedGrant{
        {Scope: "project:read", Partition: "region", Values: []string{"emea", "apac"}},
        {Scope: "project:write", Partition: "region", Values: []string{"emea"}},
    },
}
```

Behaviour: a required scope in `Scopes` is unrestricted; a grant for a required scope narrows to its values; neither returns 403. GET/LIST filter to visible rows (404 outside). CREATE requires the partition field (400) within access (403). UPDATE/PATCH require the row (404) and the new value (403) within access. Includes, counts, and relation filters use the related route's own scopes. Every method on a partitioned route needs explicit scopes (public, auth-only, and scope-less configs are blocked). `OwnershipConfig.BypassScopes` accepts scoped grants, lifting ownership only within the grant's values. Declare `WithPartition` with the same name on a child to use its own field. The partition field cannot be the primary key.

A route not nested under the row holding the value reaches it through belongs-to relations:
```go
// Assessment belongs to Project and is listed at the top level
router.RegisterRoutes[Assessment](b, "/assessments",
    router.WithPartition("region", "Project.Region"),
    router.AllScoped("assessment:read"),
)
```
Each step must be belongs-to with a single join column; multi-step paths work (`"Assessment.Project.Region"`). CREATE requires the reference (400) pointing at a row within access (403, also when missing). UPDATE may change the reference only to a row within access (403). The last field cannot be the related model's primary key. Invalid paths are logged and leave only global scopes with access.

## Pattern: Sharing

```go
type ProjectShare struct {
    bun.BaseModel `bun:"table:project_shares"`
    ID            int    `bun:"id,pk,autoincrement" json:"id"`
    ProjectID     int    `bun:"project_id,notnull" json:"project_id"`
    UserID        string `bun:"user_id,notnull" json:"user_id"`
    Level         string `bun:"level,notnull" json:"level"`
}

viewers := &router.ShareConfig{Model: (*ProjectShare)(nil), TargetField: "ProjectID", UserField: "UserID"}
editors := &router.ShareConfig{Model: (*ProjectShare)(nil), TargetField: "ProjectID", UserField: "UserID", LevelField: "Level", Levels: []string{"editor"}}
taskViewers := &router.ShareConfig{Model: (*ProjectShare)(nil), Target: (*Project)(nil), TargetField: "ProjectID", UserField: "UserID"}
owned := &router.OwnershipConfig{Fields: []string{"OwnerID"}}

router.RegisterRoutes[Project](b, "/projects",
    router.AuthConfig{Methods: []string{router.MethodGet, router.MethodList}, Ownership: owned, Share: viewers},
    router.AuthConfig{Methods: []string{router.MethodPut, router.MethodPatch}, Ownership: owned, Share: editors},
    router.AuthConfig{Methods: []string{router.MethodPost, router.MethodDelete}, Ownership: owned},
    func(b *router.Builder) {
        // Child routes accept parent shares only when their own config says so
        router.RegisterRoutes[Task](b, "/tasks",
            router.AuthConfig{Methods: []string{router.MethodGet, router.MethodList}, Scopes: []string{router.ScopeAuthOnly}, Share: taskViewers},
            router.WithRelationName("Tasks"),
        )
    },
)
```

Behaviour: a method accepts shares only when its `AuthConfig` has `Share`, at its `Levels` (none = any). A row is accessible to its owner or anyone it is shared with, and within the caller's partitions or shared with them; tenant scope and required scopes always apply. Shared rows outside the caller's partitions can be edited but their partition value cannot change. `Target` is nil for the route's own model or an ancestor's model on child routes. On a route that references the shared model through belongs-to relations instead of nesting, set `Via` (e.g. `Via: "Project"`) instead of `Target`; an editor share then also creates rows referencing the shared row, and a shared row cannot be pointed elsewhere. Requires `AuthInfo.UserID` (401). Shares are read on every request; the middleware loads nothing.

## Pattern: Custom Handlers

```go
// Get single item
func customGet(
    ctx context.Context,
    svc *service.Common[User],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
) (*User, error) {
    // Custom logic here
    return svc.Get(ctx, id)
}

// Get all items
func customGetAll(
    ctx context.Context,
    svc *service.Common[User],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
) ([]*User, int, map[string]float64, *metadata.CursorInfo, error) {
    // Custom logic here
    return svc.GetAll(ctx)
}

// Create item
func customCreate(
    ctx context.Context,
    svc *service.Common[User],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    item User,
    file io.Reader,
    fileMeta filestore.FileMetadata,
) (*User, error) {
    // Validation, side effects, etc.
    return svc.Create(ctx, item)
}

// Update item
func customUpdate(
    ctx context.Context,
    svc *service.Common[User],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item User,
) (*User, error) {
    return svc.Update(ctx, id, item)
}

// Patch item (partial update)
// Receives existing (before patch) and patched (after JSON overlay)
func customPatch(
    ctx context.Context,
    svc *service.Common[User],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    existing *User,
    patched User,
) (*User, error) {
    return svc.Patch(ctx, id, patched)
}

// Delete item
func customDelete(
    ctx context.Context,
    svc *service.Common[User],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
) error {
    return svc.Delete(ctx, id)
}

router.RegisterRoutes[User](b, "/users",
    router.AllScoped("user"),
    router.WithCustomGet(customGet),
    router.WithCustomCreate(customCreate),
)
```

## Pattern: File Uploads

```go
type Document struct {
    bun.BaseModel `bun:"table:documents"`
    ID            int64  `bun:"id,pk,autoincrement" json:"id"`
    Name          string `bun:"name,notnull" json:"name"`
    filestore.FileFields  // embeds StorageKey, Filename, ContentType, Size + getter/setters
}

// Implement FileStorage interface (your own storage backend)
type MyStorage struct {
    basePath string
}

func (s *MyStorage) Store(ctx context.Context, r io.Reader, meta filestore.FileMetadata) (string, error) {
    key := uuid.New().String()
    // save file to s.basePath/key
    return key, nil
}

func (s *MyStorage) Retrieve(ctx context.Context, key string) (io.ReadCloser, filestore.FileMetadata, error) {
    // return file reader and metadata
}

func (s *MyStorage) Delete(ctx context.Context, key string) error {
    // delete file
}

func (s *MyStorage) GenerateSignedURL(ctx context.Context, key string) (string, error) {
    return "", nil  // empty = proxy mode (download via /download endpoint)
    // or return URL for signed URL mode (direct download from storage)
}

// Initialize in main()
filestore.Initialize(&MyStorage{basePath: "./uploads"})

router.RegisterRoutes[Document](b, "/documents",
    router.AsFileResource(),
    router.AllScoped("user"),
)
```

Upload: `POST /documents` with multipart form (`file` field + optional `metadata` JSON field).
Download: `GET /documents/{id}/download` (proxy mode) or use `download_url` from response (signed URL mode).

## Pattern: Custom Actions

```go
func publishPost(
    ctx context.Context,
    svc *service.Common[Post],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item *Post,
    payload []byte,
) (*Post, error) {
    item.Status = "published"
    item.PublishedAt = time.Now()
    return svc.Update(ctx, id, *item)
}

router.RegisterRoutes[Post](b, "/posts",
    router.AllScoped("user"),
    router.WithAction("publish", publishPost, router.AuthConfig{Scopes: []string{"user"}}),
)
```

URL: `POST /posts/{id}/publish`

## Pattern: Custom Endpoints (Anything Funcs)

Custom endpoints support any HTTP method and any return type. SSE variants stream events.
Results are encoded as JSON, unless the result implements `handler.Responder` (`WriteResponse(w http.ResponseWriter) error`): then it writes its own headers, status and body — a file, CSV, image or stream. The item is fetched and authorized first; a handler error is the normal JSON error; a `WriteResponse` error is logged, since the response may be partly written.

```go
// Item-level endpoint: METHOD /resource/{id}/{name}
// Handler signature: EndpointHandler[T]
func getWorkflowStatus(
    ctx context.Context,
    svc *service.Common[Order],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item *Order,       // pre-fetched by framework
    payload []byte,    // raw request body
) (any, int, error) { // any return type + status code
    return &WorkflowStatus{OrderID: id, State: item.Status}, http.StatusOK, nil
}

router.RegisterRoutes[Order](b, "/orders",
    router.AllPublic(),
    router.WithEndpoint("GET", "wf-status", getWorkflowStatus, router.AuthConfig{
        Scopes: []string{router.ScopePublic},
    }),
)
// URL: GET /orders/{id}/wf-status

// Root-level endpoint: METHOD /any/path (no parent model)
// Handler signature: RootEndpointHandler
func getSystemInfo(
    ctx context.Context,
    auth *metadata.AuthInfo,
    r *http.Request,   // full request access
) (any, int, error) {
    return &SystemInfo{Version: "1.0.0"}, http.StatusOK, nil
}

router.RegisterRootEndpoint(b, "GET", "/system/info", getSystemInfo, router.AllPublic())

// Item-level SSE: GET /resource/{id}/{name}
// Handler signature: SSEFunc[T]
func streamOrderEvents(
    ctx context.Context,
    svc *service.Common[Order],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item *Order,
    events chan<- handler.SSEEvent,
) error {
    events <- handler.SSEEvent{Event: "status", Data: map[string]string{"state": item.Status}, ID: "1"}
    return nil
}

router.RegisterRoutes[Order](b, "/orders",
    router.AllPublic(),
    router.WithSSE("events", streamOrderEvents, router.AuthConfig{
        Scopes: []string{router.ScopePublic},
    }),
)
// URL: GET /orders/{id}/events

// Root-level SSE: GET /any/path (no parent model)
// Handler signature: RootSSEFunc
func streamSystemEvents(
    ctx context.Context,
    auth *metadata.AuthInfo,
    r *http.Request,
    events chan<- handler.SSEEvent,
) error {
    events <- handler.SSEEvent{Event: "heartbeat", Data: map[string]string{"status": "ok"}}
    return nil
}

router.RegisterRootSSE(b, "/events/system", streamSystemEvents, router.AllPublic())
```

**SSEEvent fields:** `Event` (string, optional), `Data` (any, JSON-encoded), `ID` (string, optional).

**Response:** `(result, statusCode, nil)` → JSON + status code. `(nil, _, nil)` → 204. Status `0` defaults to `200`.

## Query Parameters

Built-in support on GetAll endpoints:

| Parameter | Example | Description |
|-----------|---------|-------------|
| Filter | `?filter[status]=active` | Exact match |
| Filter ops | `?filter[age][gt]=18` | Operators: eq, neq, gt, gte, lt, lte, like, ilike, in, nin, bt, nbt |
| Child field filter | `?filter[Orders.Status][eq]=active` | Filter by child/grandchild field value (uses EXISTS subquery). Dot notation for nested chains. |
| Exists filter | `?filter[Orders][exists]=true` | Filter by existence of child relations. `true` = has children, `false` = has none. |
| Count filter | `?filter[Orders][count_gt]=5` | Filter by child relation count. Operators: count_eq, count_neq, count_gt, count_gte, count_lt, count_lte |
| Sort | `?sort=name,-created_at` | `-` prefix for descending |
| Limit | `?limit=10` | Max results per page |
| After | `?after=<cursor>` | Next page (cursor from `pagination.next_cursor`) |
| Before | `?before=<cursor>` | Previous page (cursor from `pagination.prev_cursor`) |
| Offset | `?offset=20` | Skip results (switches to offset pagination) |
| Count | `?count=true` | Include `total_count` in `pagination` |
| Include | `?include=Posts` or `?include=Posts.Comments` | Load relations (requires WithRelationName on child route). Dot notation for nested. |
| Include count | `?include_count=Orders` or `?include_count=Orders,Items` | Include per-item child relation counts in response envelope. Comma-separated for multiple. |
| Sum | `?sum=Price,Stock` | Sum fields, returns in `sums` object in response body (requires WithSums). Works with any DB-numeric type including `decimal.Decimal`. Bool fields return count of `true` values. DB validates types — non-numeric columns return a database error. |

**Response envelope (GetAll):**
```json
{
  "data": [...],
  "pagination": {"has_more": true, "next_cursor": "...", "prev_cursor": "...", "total_count": 42},
  "sums": {"Price": 1500.0, "Stock": 200.0},
  "counts": {"Orders": {"1": 3, "2": 0}, "Items": {"1": 12, "2": 5}}
}
```
Cursor mode fields: `has_more`, `next_cursor`, `prev_cursor`, `total_count` (if `count=true`).
Offset mode fields: `limit`, `offset`, `total_count` (if `count=true`).
`counts` maps relation name → item PK → count (only present when `?include_count=` is used).
Batch responses use `{"data": [...]}` envelope.
Single-item responses (Get, Create, Update, Patch, Delete) return the raw object (no envelope).

**Filter operator details:**
- `ilike` - Case-insensitive LIKE: `?filter[Name][ilike]=john%`
- `in` - In list: `?filter[Status][in]=active,pending`
- `nin` - Not in list: `?filter[Status][nin]=deleted,archived`
- `bt` - Between (inclusive): `?filter[Age][bt]=18,65`
- `nbt` - Not between: `?filter[Price][nbt]=100,500`

**Child relation filters:**
- Child field: `?filter[Orders.Status][eq]=shipped` — parents WHERE EXISTS child with Status=shipped
- Multi-level: `?filter[Orders.Items.SKU][eq]=ABC` — parents with grandchild matching
- Exists: `?filter[Orders][exists]=true` — parents that have at least one Order
- Count: `?filter[Orders][count_gt]=5` — parents with more than 5 Orders
- Count operators: `count_eq`, `count_neq`, `count_gt`, `count_gte`, `count_lt`, `count_lte`
- All relation filters require the child route to use `WithRelationName` (same as includes)
- Auth: relation filters respect AllowedIncludes — unauthorized relations are silently skipped
- Parent field: `?filter[Blog.Status]=published` on `/blogs/{id}/posts` — the parent route must list the field in `WithFilters`, and the caller must be authorized to include the parent, otherwise the filter is skipped

**Nested includes (dot notation):**
- Child direction: `?include=Posts.Comments` — each level needs `WithRelationName` on its route
- Parent direction: `?include=Author` — auto-derived from `rel:belongs-to` tags, no `WithRelationName` needed
- Auth is cumulative AND (deeper levels blocked if parent fails), ownership is cumulative OR
- Middle-level auth failure silently omits everything below
- A child route's ownership applies to its include, count, and relation filter whether or not the parent route has ownership
- A single route nested under its parent (`AsSingleRoute`) authorizes `?include=` of that lookup; a lookup the caller may not see is omitted from the row without hiding the row
- Routes nested under a single route are scoped to the row the parent points at (`/posts/{id}/author/books` = the books of the post's author)

## Error Handling

All errors are returned as structured JSON: `{"error": "not_found", "message": "Not Found"}`

```go
import apperrors "github.com/sjgoldie/go-restgen/errors"

// In custom handlers, return domain errors:
return nil, apperrors.ErrNotFound           // 404 {"error":"not_found"}
return nil, apperrors.ErrDuplicate          // 400 {"error":"duplicate"}
return nil, apperrors.ErrInvalidReference   // 400 {"error":"invalid_reference"}
return nil, apperrors.ErrUnavailable        // 503 {"error":"service_unavailable"}

// Custom validation error (message sent to client):
return nil, apperrors.NewValidationError("title cannot be empty")  // 400 {"error":"validation_error","message":"title cannot be empty"}
```

For custom middleware, use `handler.WriteError(w, statusCode, errorCode, message)`.

## Logging

Framework uses context-aware `slog`. You configure the level in your application.

```go
import "log/slog"

func main() {
    logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
        Level: slog.LevelWarn,
    }))
    slog.SetDefault(logger)
    // ...
}
```

Log levels: Error (DB failures), Warn (auth rejections, validation), Debug (client 4xx errors).

## Testing Checklist

For each resource:
- [ ] `GET /resources` returns list
- [ ] `GET /resources/{id}` returns single item
- [ ] `POST /resources` creates item
- [ ] `PUT /resources/{id}` updates item (full replace)
- [ ] `PATCH /resources/{id}` partially updates item (only sent fields)
- [ ] `DELETE /resources/{id}` deletes item
- [ ] Unauthorized requests are rejected
- [ ] Ownership filters work correctly
- [ ] Nested routes validate parent exists
- [ ] Query params (filter, sort, limit) work
- [ ] Tenant isolation prevents cross-tenant access (if using WithTenantScope/IsTenantTable)
- [ ] Scoped grants see and write only their partition values (if using WithPartition)

## External Database Connections

Use `NewPostgresWithDB`, `NewSQLServerWithDB` or `NewSQLiteWithDB` when you need to manage the database connection externally (e.g., Vault rotating credentials, custom connection pooling):

```go
// Create your own *sql.DB with custom configuration
sqlDB, err := sql.Open("pgx", connString)
if err != nil {
    log.Fatal(err)
}
// Configure pooling, timeouts, etc.
sqlDB.SetMaxOpenConns(25)
sqlDB.SetMaxIdleConns(5)

// Pass to go-restgen
db := datastore.NewPostgresWithDB(sqlDB)
if err := datastore.Initialize(db); err != nil {
    log.Fatal(err)
}

// IMPORTANT: Cleanup() will NOT close your *sql.DB
// You must close it yourself when done
defer sqlDB.Close()
```

**Key difference from `NewPostgres(dsn)`:**
- `NewPostgres(dsn)`: go-restgen owns the connection; `Cleanup()` closes it
- `NewPostgresWithDB(sqlDB)`: you own the connection; `Cleanup()` does nothing to it

Same pattern applies for SQLite with `NewSQLiteWithDB(sqlDB)` and SQL Server with `NewSQLServerWithDB(sqlDB)`.

## SQL Server

```go
db, err := datastore.NewSQLServer("sqlserver://user:pass@localhost:1433?database=dbname")
```

- `NewSQLServer` contacts the server when called (Bun reads the server version); a failure is logged, not returned.
- UUID primary keys: `bun:"id,pk,type:uniqueidentifier"`. `NewSQLServer` enables the driver's `guid conversion`; with `NewSQLServerWithDB` open the `*sql.DB` with `guid conversion=true` yourself or IDs read back scrambled.
- `ilike` behaves as `like`; the column collation decides case sensitivity.
- Store UTC times (Bun writes them with no offset). Bun's default time column is `datetime`; declare any other type in the tag (`bun:"created_at,type:datetime2"`), or cursor pagination sorted on that column pages incorrectly.
- `?sum=` on a `bool` (`bit`) field returns a database error.
