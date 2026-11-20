---
name: go-restgen
description: go-restgen REST API framework patterns — model definitions, route registration, auth, nesting, custom endpoints, SSE, file uploads, tenancy, validation, audit, after-commit hooks, and query configuration.
---

# go-restgen Framework Guide

You are working with go-restgen, a type-safe REST API framework for Go using generics. It auto-generates CRUD endpoints from model definitions. Built on Chi (router) and Bun (ORM).

Read `patterns.md` in this skill directory for complete handler signatures, all route options, and detailed examples.

## Core Pattern

```go
// 1. Define model with Bun tags
type Product struct {
    bun.BaseModel `bun:"table:products"`
    ID            int       `bun:"id,pk,autoincrement" json:"id"`
    Name          string    `bun:"name,notnull" json:"name"`
    Price         float64   `bun:"price,notnull" json:"price"`
    CreatedAt     time.Time `bun:"created_at,notnull,skipupdate" json:"created_at,omitempty"`
    UpdatedAt     time.Time `bun:"updated_at,notnull" json:"updated_at,omitempty"`
}

// 2. Timestamp hook
func (p *Product) BeforeAppendModel(ctx context.Context, query bun.Query) error {
    now := time.Now()
    switch query.(type) {
    case *bun.InsertQuery:
        p.CreatedAt = now
        p.UpdatedAt = now
    case *bun.UpdateQuery:
        p.UpdatedAt = now
    }
    return nil
}

// 3. Setup: datastore, chi router, builder
db, _ := datastore.NewSQLite(":memory:")
datastore.Initialize(db)
defer datastore.Cleanup()
db.GetDB().NewCreateTable().Model((*Product)(nil)).IfNotExists().Exec(context.Background())

r := chi.NewRouter()
b := router.NewBuilder(r)

// 4. Register routes with options
router.RegisterRoutes[Product](b, "/products",
    router.AllPublic(),
    router.WithFilters("Name", "Price"),
    router.WithSorts("Name", "Price", "CreatedAt"),
    router.WithPagination(20, 100),  // cursor-based pagination (default)
)
```

This generates: `GET/POST /products`, `GET/PUT/PATCH/DELETE /products/{id}`.

## Auth Patterns

```go
router.AllPublic()                                          // No auth
router.AllScoped("admin")                                   // Require scope
router.IsAuthenticated()                                    // Any valid auth
router.AllWithOwnershipUnless([]string{"UserID"}, "admin")  // Owner-only + admin bypass

// Per-method
router.AuthConfig{
    Methods: []string{router.MethodGet, router.MethodList},
    Scopes:  []string{router.ScopePublic},
},
router.AuthConfig{
    Methods: []string{router.MethodPost, router.MethodPut, router.MethodPatch, router.MethodDelete},
    Scopes:  []string{"admin"},
},
```

Auth middleware sets `AuthInfo` on context:
```go
authInfo := &router.AuthInfo{UserID: userID, TenantID: tenantID, Scopes: scopes, Grants: grants}
ctx := context.WithValue(r.Context(), router.AuthInfoKey, authInfo)
```

`Grants` (`[]router.ScopedGrant{Scope, Partition, Values}`) hold scopes the user has only within some partition values; see Scoped Roles in patterns.md.

## Nesting

```go
router.RegisterRoutes[Blog](b, "/blogs", router.AllPublic(), func(b *router.Builder) {
    router.RegisterRoutes[Post](b, "/posts",
        router.AllPublic(),
        router.WithRelationName("Posts"),  // enables ?include=Posts on parent
    )
})
```

Child model needs FK + belongs-to tag:
```go
BlogID int `bun:"blog_id,notnull,skipupdate" json:"blog_id"`
Blog  *Blog `bun:"rel:belongs-to,join:blog_id=id" json:"-"`
```

## Child Relation Filters and Counts

Filter parent resources by child relation existence or count, and request per-item child counts. Relations must be registered with `WithRelationName` and authorized via `AllowedIncludes`.

```bash
# Posts that have comments
GET /posts?filter[Comments][exists]=true

# Posts with no comments
GET /posts?filter[Comments][exists]=false

# Posts with more than 5 comments
GET /posts?filter[Comments][count_gt]=5

# Count operators: count_eq, count_neq, count_gt, count_gte, count_lt, count_lte

# Get per-item comment counts in the response
GET /posts?include_count=Comments

# Combine filter and count
GET /posts?filter[Comments][exists]=true&include_count=Comments
```

Response with `include_count`:
```json
{
  "data": [...],
  "counts": {"Comments": {"1": 5, "2": 3}}
}
```

Unauthorized relations are silently skipped (filter ignored, count excluded).

## Current User

```go
// Users keyed by the auth user ID: GET/PATCH /me, plus the caller's blogs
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

- Item routes (GET, PUT, PATCH, DELETE, actions, endpoints, SSE) are mounted at the path; the auth configs decide which methods are allowed. No list, create or batch.
- The ID always comes from `AuthInfo`: `/me/{id}` matches nothing and a body `id` is overwritten. No user ID = 401, no row = 404.
- Nested routes are scoped to the caller's row, like children under `/{id}`, including single routes (`/me/settings` with `AsSingleRouteWithUpdate("SettingsID")`).
- `AsCurrentUserExternal` finds the row by the field (tenant-scoped on tenant routes) and writes `AuthInfo.UserID` to it on every update.
- Don't use `AsSingleRoute("")` for `/me`: a single route must be nested under its parent with the parent's field, or it is not registered.

## Custom Endpoints (Anything Funcs)

```go
// Item-level: METHOD /resource/{id}/{name}
router.WithEndpoint("GET", "status", handlerFn, router.AuthConfig{...})

// Root-level: METHOD /any/path (no parent model)
router.RegisterRootEndpoint(b, "GET", "/system/info", handlerFn, router.AllPublic())

// Item-level SSE: GET /resource/{id}/{name}
router.WithSSE("events", sseFn, router.AuthConfig{...})

// Root-level SSE: GET /any/path
router.RegisterRootSSE(b, "/events/system", sseFn, router.AllPublic())
```

Endpoint results are encoded as JSON. To return a file, CSV, stream or anything else, return a value implementing `handler.Responder` (`WriteResponse(w http.ResponseWriter) error`): it sets its own headers, status and body, after the framework has fetched and authorized the item.

## Mutation Hooks

```go
router.WithValidator(validatorFn)     // before write, return error => 400
router.WithAudit(auditFn)             // inside the write transaction, return a model (or []any of models) to insert
router.WithAfterCommit(afterCommitFn) // after the write has committed, once per item
```

Use `WithAfterCommit` for side effects that must only see committed data (start a workflow, publish an event). Never do that from a custom handler on an RLS route: the request transaction commits after the handler returns. On RLS routes the hook's `ac.Ctx` carries a fresh tenant-scoped transaction, so datastore and service calls from it are policy-scoped. Errors are logged, not returned to the client.

## Key Conventions

- **PK field**: named `ID` by default, override with `router.WithAlternatePK("MyPK")`
- **FK fields**: include `skipupdate` to prevent modification
- **Ownership fields**: string type matching `AuthInfo.UserID`
- **Timestamps**: use `BeforeAppendModel` hook
- **UUID PKs**: use `uuid.UUID` type with `bun:"id,pk,type:uuid"`
- **Routes blocked by default**: must explicitly configure auth
- **Path IDs take precedence**: JSON body IDs and FKs are ignored
- **Query timeout**: `datastore.NewPostgres(dsn, datastore.WithTimeout(10*time.Second))` (also on `NewSQLServer`, `NewSQLite` and the `WithDB` variants); defaults 30s PostgreSQL and SQL Server, 5s SQLite
- **Ownership is per method and re-enforced on update**: each `AuthConfig`'s ownership applies to its own methods; PUT/PATCH cannot change owner fields without a bypass scope
