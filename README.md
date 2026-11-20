# go-restgen

[![Go Reference](https://pkg.go.dev/badge/github.com/sjgoldie/go-restgen.svg)](https://pkg.go.dev/github.com/sjgoldie/go-restgen)
[![Go Report Card](https://goreportcard.com/badge/github.com/sjgoldie/go-restgen)](https://goreportcard.com/report/github.com/sjgoldie/go-restgen)
[![codecov](https://codecov.io/github/sjgoldie/go-restgen/graph/badge.svg?token=Q2FFGVF0WH)](https://codecov.io/github/sjgoldie/go-restgen)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

<p align="center">
  <img src="restgen-gopher.png" alt="go-restgen gopher" width="300">
</p>

A lightweight, type-safe REST API framework for Go that leverages generics to automatically generate CRUD endpoints. Build production-ready REST APIs with minimal boilerplate while maintaining full type safety.

## Disclosure

I have leaned heavily on Claude Code (https://www.claude.com/product/claude-code) to build out this package, especially to do test and document generation, though the concept, architecture, and design are my own. If you are morally against AI assistance in coding and thus do not want to use this package, no problems.

## Features

- 🚀 **Zero boilerplate** - Generate full CRUD APIs with minimal code
- 🔒 **Type-safe** - Leverage Go generics for compile-time type checking
- 🔐 **Granular auth** - Flexible authentication, authorization, and ownership controls
- 🌳 **Nested resources** - Automatic parent-child relationships with full chain validation
- 🗄️ **Database agnostic** - Supports PostgreSQL, SQL Server and SQLite out of the box
- 🏗️ **Production-ready** - Built on battle-tested libraries (Chi router, Bun ORM)
- 📦 **Composable** - Mix generated routes with custom handlers
- 🧪 **Testable** - SQLite in-memory database for fast tests
- 🏢 **Multi-tenant** - Automatic data isolation with tenant scoping and cross-tenant protection
- 🗂️ **Scoped roles and sharing** - Grant a scope within specific regions or other partitions, and share individual rows with users
- 🛡️ **Secure by default** - Blocked unless explicitly configured, path IDs always take precedence

## Installation

```bash
go get github.com/sjgoldie/go-restgen
```

## Quick Start

See the [simple example](./examples/simple) for a simple working example to get started.

## Using with AI Coding Agents

### Claude Code / Cursor (Auto-Install)

Install go-restgen rules so your AI agent automatically knows the framework patterns:

```bash
# Claude Code (default)
go run github.com/sjgoldie/go-restgen/cmd/install-skill@latest

# Cursor
go run github.com/sjgoldie/go-restgen/cmd/install-skill@latest --agent=cursor

# Both
go run github.com/sjgoldie/go-restgen/cmd/install-skill@latest --agent=all
```

This writes rule files into your project's agent-specific directory (`.claude/skills/go-restgen/` or `.cursor/rules/`). The agent auto-detects them and loads framework context whenever you work on the project — no manual prompting needed.

### Other Agents

For agents that support project-level instruction files (Codex CLI, Cline, etc.), copy the contents of [AGENT.md](./AGENT.md) into your agent's instructions file. For detailed handler signatures and all route options, also include [cmd/install-skill/skill/patterns.md](./cmd/install-skill/skill/patterns.md).

### Manual Prompting

For any AI agent, you can point it directly to the reference file:

**Sample prompt:**
```
Read AGENT.md, then create a REST API with these resources:
- Products (name, price, category, in_stock boolean)
- Reviews (belongs to Product, rating 1-5, comment, author_name)

Requirements:
- Products: public read, admin-only write
- Reviews: public read, authenticated users can create
- Support filtering by category and in_stock
- Support sorting by price and name
```

## Database Setup

### PostgreSQL

```go
import "github.com/sjgoldie/go-restgen/datastore"

db, err := datastore.NewPostgres("postgres://user:pass@localhost:5432/dbname?sslmode=disable")
if err != nil {
    log.Fatal(err)
}
if err := datastore.Initialize(db); err != nil {
    log.Fatal(err)
}
defer datastore.Cleanup()
```

### SQL Server

```go
import "github.com/sjgoldie/go-restgen/datastore"

db, err := datastore.NewSQLServer("sqlserver://user:pass@localhost:1433?database=dbname")
if err != nil {
    log.Fatal(err)
}
if err := datastore.Initialize(db); err != nil {
    log.Fatal(err)
}
defer datastore.Cleanup()
```

The connection string is any form [go-mssqldb](https://github.com/microsoft/go-mssqldb) accepts (`sqlserver://` URL, ADO or ODBC). Things that differ from the other databases:

- **Connects on startup.** Bun's SQL Server dialect reads the server version when the datastore is created, so `NewSQLServer` contacts the server. If it cannot, Bun logs the failure and startup continues.
- **UUID primary keys.** Declare the column as `uniqueidentifier` (`bun:"id,pk,type:uniqueidentifier"`). `NewSQLServer` always enables the driver's `guid conversion` setting so the IDs round-trip through `uuid.UUID` unchanged.
- **`ilike`.** SQL Server has no `ILIKE`. Both `like` and `ilike` use `LIKE`, and the column's collation decides whether it is case-sensitive.
- **Time columns.** Bun writes times with no UTC offset, so store UTC times. Bun's default column type is `datetime`; declare any other type in the model's tag (`bun:"created_at,type:datetime2"`). Cursor pagination uses the declared type to compare at the column's precision, so a `datetime2` or `datetimeoffset` column left undeclared pages incorrectly when it is the sort field.
- **Sums.** `bit` columns cannot be summed; `?sum=` on a `bool` field returns a database error.
- **Foreign keys.** Error 547 (a statement conflicted with a constraint) is returned as `invalid_reference`.

### SQLite

```go
import "github.com/sjgoldie/go-restgen/datastore"

// In-memory database (perfect for testing)
db, err := datastore.NewSQLite(":memory:")
if err != nil {
    log.Fatal(err)
}
if err := datastore.Initialize(db); err != nil {
    log.Fatal(err)
}
defer datastore.Cleanup()

// Or file-based database
db, err := datastore.NewSQLite("./data.db")
```

### Query Timeout

Every datastore operation runs under a per-query timeout: 30 seconds on PostgreSQL and SQL Server, 5 seconds on SQLite. Override it with `WithTimeout` on any constructor, including the `WithDB` variants:

```go
db, err := datastore.NewPostgres(dsn, datastore.WithTimeout(10*time.Second))
db := datastore.NewPostgresWithDB(sqlDB, datastore.WithTimeout(10*time.Second))
```

Zero or negative values are ignored and the default applies. A query that exceeds the timeout returns `504 request_timeout`.

### Using an External Database Connection

Use `NewPostgresWithDB`, `NewSQLServerWithDB` or `NewSQLiteWithDB` when you need to manage the database connection externally, such as with Vault rotating credentials or custom connection pooling:

```go
import (
    "database/sql"
    "github.com/sjgoldie/go-restgen/datastore"
    _ "github.com/jackc/pgx/v5/stdlib"
)

// Create and configure your own *sql.DB
sqlDB, err := sql.Open("pgx", "postgres://user:pass@localhost:5432/dbname")
if err != nil {
    log.Fatal(err)
}
sqlDB.SetMaxOpenConns(25)
sqlDB.SetMaxIdleConns(5)

// Pass to go-restgen
db := datastore.NewPostgresWithDB(sqlDB)
if err := datastore.Initialize(db); err != nil {
    log.Fatal(err)
}

// IMPORTANT: You own the connection - close it yourself when done
defer sqlDB.Close()
```

**Connection ownership:**
- `NewPostgres(dsn)` / `NewSQLServer(dsn)` / `NewSQLite(dsn)`: go-restgen owns the connection; `Cleanup()` closes it
- `NewPostgresWithDB(sqlDB)` / `NewSQLServerWithDB(sqlDB)` / `NewSQLiteWithDB(sqlDB)`: you own the connection; `Cleanup()` does NOT close it - you must close it yourself

**SQL Server:** open the `*sql.DB` you pass to `NewSQLServerWithDB` with the driver's `guid conversion=true` connection parameter if your models use `uuid.UUID`. Without it the driver returns `uniqueidentifier` values in SQL Server's byte order and IDs read back scrambled.

```go
sqlDB, err := sql.Open("sqlserver", "sqlserver://user:pass@localhost:1433?database=dbname&guid+conversion=true")
```

## Primary Key Types

go-restgen supports both integer and UUID primary keys. The framework automatically detects and handles the PK type based on your model definition.

### Integer Primary Keys (Default)

```go
type Blog struct {
    bun.BaseModel `bun:"table:blogs"`
    ID            int       `bun:"id,pk,autoincrement" json:"id"`
    Name          string    `bun:"name,notnull" json:"name"`
}
```

### UUID Primary Keys

```go
import "github.com/google/uuid"

type Blog struct {
    bun.BaseModel `bun:"table:blogs"`
    ID            uuid.UUID `bun:"id,pk,type:uuid" json:"id"`
    Name          string    `bun:"name,notnull" json:"name"`
}

// Use BeforeAppendModel hook to generate UUIDs
func (b *Blog) BeforeAppendModel(ctx context.Context, query bun.Query) error {
    if _, ok := query.(*bun.InsertQuery); ok {
        if b.ID == uuid.Nil {
            b.ID = uuid.New()
        }
    }
    return nil
}
```

**Important for nested resources with UUID foreign keys:**

Foreign key fields must include `skipupdate` to prevent them being overwritten during updates:

```go
type Post struct {
    bun.BaseModel `bun:"table:posts"`
    ID            uuid.UUID `bun:"id,pk,type:uuid" json:"id"`
    BlogID        uuid.UUID `bun:"blog_id,notnull,type:uuid,skipupdate" json:"blog_id"`  // Note: skipupdate
    Blog          *Blog     `bun:"rel:belongs-to,join:blog_id=id" json:"blog,omitempty"`
    Title         string    `bun:"title,notnull" json:"title"`
}
```

See the [UUID example](./examples/uuid_pk) for a complete working example with UUID primary keys and nested routes.

### Alternate Primary Key Field Name

By convention, go-restgen assumes the primary key field is named `ID`. Use `WithAlternatePK` when your model uses a different field name:

```go
type MyModel struct {
    bun.BaseModel `bun:"table:my_models"`
    MyPK          int    `bun:"my_pk,pk,autoincrement" json:"my_pk"`
    Name          string `bun:"name" json:"name"`
}

router.RegisterRoutes[MyModel](b, "/models",
    router.AllPublic(),
    router.WithAlternatePK("MyPK"),
)
```

## Nested Resources

go-restgen automatically handles parent-child relationships with full chain validation:

**Security Features:**
- Foreign keys are automatically set from the URL path
- Foreign keys in JSON body are ignored on create and update (path takes precedence), so a nested row cannot be moved to another parent or orphaned
- IDs in JSON body are ignored (path takes precedence)
- Parent chain is validated at database level with JOINs
- Returns 404 if resource doesn't belong to parent chain
- A request that reaches a nested type without its parent's ID matches no rows, rather than every row

See the [nested routes example](./examples/nested_routes) for a complete working example with 3-level nesting.

## Custom Join Columns

By default, go-restgen discovers parent-child relationships from Bun `rel:belongs-to` tags. For relationships that join on a non-primary-key column (e.g., a shared NMI identifier), use `WithJoinOn()`:

```go
type Site struct {
    bun.BaseModel `bun:"table:sites"`
    ID            int    `bun:"id,pk,autoincrement" json:"id"`
    NMI           string `bun:"nmi,notnull" json:"nmi"`
    Name          string `bun:"name" json:"name"`
}

type UsageData struct {
    bun.BaseModel `bun:"table:usage_data"`
    ID            int    `bun:"id,pk,autoincrement" json:"id"`
    NMI           string `bun:"nmi,notnull" json:"nmi"`
    Reading       int    `bun:"reading" json:"reading"`
}

b := router.NewBuilder(r)
router.RegisterRoutes[Site](b, "/sites", router.AllPublic(), func(b *router.Builder) {
    router.RegisterRoutes[UsageData](b, "/usage",
        router.AllPublic(),
        router.WithJoinOn("NMI", "NMI"),  // child.NMI = parent.NMI
    )
})
```

This creates routes:
- `GET/POST /sites/{siteId}/usage` — filtered by `usage_data.nmi = sites.nmi`
- `GET/PUT/DELETE /sites/{siteId}/usage/{usageId}` — validated against parent NMI

**When to use `WithJoinOn`:**
- The child model has no `rel:belongs-to` tag pointing to the parent
- The relationship joins on a shared attribute rather than the parent's primary key

Both field names are Go struct field names (e.g., `"NMI"`, not `"nmi"`). The framework resolves them to SQL column names via the Bun schema.

See the [custom join example](./examples/custom_join) for a complete working example.

## Relation Includes

Load related resources in a single request using the `?include=` query parameter. This avoids N+1 queries when you need parent and child data together.

### Enabling Includes with WithRelationName

Use `WithRelationName()` when registering child routes to enable the `?include=` parameter:

```go
type Author struct {
    bun.BaseModel `bun:"table:authors"`
    ID            int     `bun:"id,pk,autoincrement" json:"id"`
    Name          string  `bun:"name" json:"name"`
    Posts         []*Post `bun:"rel:has-many,join:id=author_id" json:"posts,omitempty"`
}

type Post struct {
    bun.BaseModel `bun:"table:posts"`
    ID            int     `bun:"id,pk,autoincrement" json:"id"`
    AuthorID      int     `bun:"author_id,notnull" json:"author_id"`
    Author        *Author `bun:"rel:belongs-to,join:author_id=id" json:"-"`
    OwnerID       string  `bun:"owner_id,notnull" json:"owner_id"`
    Title         string  `bun:"title" json:"title"`
}

router.RegisterRoutes[Author](b, "/authors",
    router.AllPublic(),
    func(b *router.Builder) {
        router.RegisterRoutes[Post](b, "/posts",
            router.AllWithOwnershipUnless([]string{"OwnerID"}, "admin"),
            router.WithRelationName("Posts"),  // Enables ?include=Posts on parent
        )
    },
)
```

### Using ?include=

```bash
# Get author with their posts
GET /authors/1?include=Posts

# Response includes the relation
{
    "id": 1,
    "name": "Alice",
    "posts": [
        {"id": 1, "title": "First Post", "owner_id": "alice"},
        {"id": 2, "title": "Second Post", "owner_id": "alice"}
    ]
}

# Multiple includes (comma-separated)
GET /authors/1?include=Posts,Comments
```

### Security: Same Auth as Direct Access

**Includes respect the child route's auth configuration.** The same security rules that apply when accessing the child route directly also apply when including it:

- **Unauthorized relations are silently omitted** - no error, just not included
- **Ownership filtering applies** - users only see their own child records, whether or not the parent route has ownership
- **Bypass scopes work** - admins see all child records if configured
- **A hidden single relation leaves the row** - a belongs-to or has-one relation the caller may not see, such as a lookup registered with `AsSingleRoute`, is omitted from the row; the row itself is still returned
- **Counts and relation filters match** - `?include_count=` and `?filter[Relation][exists|count_*]` see the same related rows as `?include=`

```go
// Parent is public, child has ownership
router.RegisterRoutes[Author](b, "/authors",
    router.AllPublic(),
    func(b *router.Builder) {
        router.RegisterRoutes[Post](b, "/posts",
            router.AllWithOwnershipUnless([]string{"OwnerID"}, "admin"),
            router.WithRelationName("Posts"),
        )
    },
)
```

| Request | Result |
|---------|--------|
| No auth + `?include=Posts` | Author returned, posts omitted (not authorized) |
| Alice + `?include=Posts` | Author + only Alice's posts (ownership filtered) |
| Admin + `?include=Posts` | Author + all posts (bypass scope) |

### Nested Includes (Dot Notation)

Use dot notation to load deeper relations in a single request:

```bash
# Load author's posts and each post's comments
GET /authors/1?include=Posts.Comments

# Multiple nested paths
GET /authors/1?include=Posts.Comments,Posts.Tags
```

**Requirements for child includes (downward):**
- Each level in the chain must have `WithRelationName` configured on its route registration
- The struct must have matching relation fields (e.g., `Posts []*Post` with `bun:"rel:has-many"`)

```go
router.RegisterRoutes[Author](b, "/authors",
    router.AllPublic(),
    func(b *router.Builder) {
        router.RegisterRoutes[Post](b, "/posts",
            router.AllPublic(),
            router.WithRelationName("Posts"),  // Enables ?include=Posts on Author
            func(b *router.Builder) {
                router.RegisterRoutes[Comment](b, "/comments",
                    router.AllPublic(),
                    router.WithRelationName("Comments"),  // Enables ?include=Posts.Comments on Author
                )
            },
        )
    },
)
```

**Parent includes (upward)** work automatically from `rel:belongs-to` tags — no `WithRelationName` needed:

```go
type Post struct {
    bun.BaseModel `bun:"table:posts"`
    ID            int     `bun:"id,pk,autoincrement" json:"id"`
    AuthorID      int     `bun:"author_id,notnull" json:"author_id"`
    Author        *Author `bun:"rel:belongs-to,join:author_id=id" json:"author,omitempty"`
    Title         string  `bun:"title" json:"title"`
}

// GET /posts/1?include=Author  — loads the parent Author automatically
```

**Auth is cumulative across levels:**
- **Access (AND):** a deeper level is only reachable if every level above it passes auth
- **Ownership (OR):** if any level in the chain has ownership configured, ownership filtering applies to the dotted path
- If a middle level fails auth, everything below it is silently omitted

### Key Points

- **Relation name must match the struct field** - `WithRelationName("Posts")` maps to `Posts []*Post` field
- **Unknown relation names are silently ignored** - for security, no error is returned
- **Works with GET, LIST, and Actions** - `/authors/1?include=Posts`, `/authors?include=Posts`, and `/orders/1/complete?include=Items`
- **Does not work with Batch operations** - batch create/update return items without relations (reload separately if needed)

See the [relations example](./examples/relations) for a complete working example.

## Single Routes and the Current User

Single routes serve one object instead of a collection, at a path with no `{id}` segment.

### Use Cases

- **Nested belongs-to**: `/posts/{id}/author` - Get the author of a post (`AsSingleRoute`)
- **Current user**: `/me` - The caller's own row (`AsCurrentUser`, `AsCurrentUserExternal`)

### Nested Single Route (Parent FK Field)

When a parent has a foreign key to a child (e.g., `Post.AuthorID` → `User.ID`), use `AsSingleRoute()` or `AsSingleRouteWithUpdate()`:

```go
type Post struct {
    bun.BaseModel `bun:"table:posts"`
    ID            int   `bun:"id,pk,autoincrement" json:"id"`
    AuthorID      int   `bun:"author_id,notnull" json:"author_id"`
    Author        *User `bun:"rel:belongs-to,join:author_id=id" json:"author,omitempty"`
    Title         string `bun:"title" json:"title"`
}

router.RegisterRoutes[Post](b, "/posts",
    router.AllPublic(),
    func(b *router.Builder) {
        // GET /posts/{id}/author - returns the User referenced by Post.AuthorID
        router.RegisterRoutes[User](b, "/author",
            router.AsSingleRoute("AuthorID"),  // Field on Post that holds User.ID
            router.AllPublic(),
        )
    },
)
```

Registering the single route under the parent also authorizes `?include=Author` on posts, using the single route's auth. It inherits the parent's partitions like any child route: the author is included when it is referenced by a post within the caller's access for the author route, and left out otherwise without hiding the post.

Routes nested under a single route are scoped to the row the parent points at. With books nested under `/posts/{id}/author`, `GET /posts/1/author/books` lists the books of post 1's author, and a book created there belongs to that author. The author's key is read from the post once per request on those routes; a post with no author returns `404`, and access to the post still applies.

To also allow PUT and PATCH on the single route:

```go
router.RegisterRoutes[User](b, "/author",
    router.AsSingleRouteWithUpdate("AuthorID"),  // Enables GET, PUT, and PATCH
    router.AllPublic(),
)
```

A single route must be nested under its parent and name the parent's field. A top-level `AsSingleRoute`, or one with an empty field, is logged as a warning at registration and not registered, together with its nested routes. Use `AsCurrentUser` for the caller's own row.

### Current User (`AsCurrentUser`)

`AsCurrentUser()` serves the caller's own row at the route's path: the row whose primary key is `AuthInfo.UserID`. Use it when users are keyed by the ID your auth middleware puts in `AuthInfo.UserID` (`WithAlternatePK` when the key field is not `ID`).

```go
type Profile struct {
    bun.BaseModel `bun:"table:profiles"`
    ID            string  `bun:"id,pk" json:"id"` // The auth user ID
    DisplayName   string  `bun:"display_name,notnull" json:"display_name"`
    Blogs         []*Blog `bun:"rel:has-many,join:id=author_id" json:"blogs,omitempty"`
}

router.RegisterRoutes[Profile](b, "/me",
    router.AsCurrentUser(),
    router.AuthConfig{Methods: []string{router.MethodGet, router.MethodPatch}, Scopes: []string{router.ScopeAuthOnly}},
    func(b *router.Builder) {
        // GET /me/blogs, POST /me/blogs - the caller's blogs
        router.RegisterRoutes[Blog](b, "/blogs", router.IsAuthenticated(), router.WithRelationName("Blogs"))
    },
)
```

- The route's item routes (GET, PUT, PATCH, DELETE, actions, endpoints, SSE) are mounted at the path itself instead of under `/{id}`, and the route's auth configs decide which methods are allowed. Collection routes (list, create, batch) are not mounted.
- The row's ID always comes from `AuthInfo`, never from the path or the body. `/me/{id}` matches no route, and an `id` in a PUT or PATCH body is overwritten.
- Nested routes are scoped to the caller's row as they would be under `/{id}`: `/me/blogs` lists only the caller's blogs, and a blog created there belongs to the caller. Single routes nest too: `/me/settings` with `AsSingleRouteWithUpdate("SettingsID")` serves the settings the caller's row points at.
- No user ID returns `401`; no row for the caller returns `404`.
- The route can be nested under a parent: `/businessunits/{id}/user` serves the caller's row only if it belongs to that business unit, and `404` otherwise.

### Current User by Another Field (`AsCurrentUserExternal`)

When users are keyed by their own ID and `AuthInfo.UserID` is held in another field, such as an identity provider's subject, use `AsCurrentUserExternal` with that field:

```go
type User struct {
    bun.BaseModel `bun:"table:users"`
    ID            int    `bun:"id,pk,autoincrement" json:"id"`
    ExternalID    string `bun:"external_id,unique,notnull" json:"external_id"` // The auth user ID
    Name          string `bun:"name,notnull" json:"name"`
}

router.RegisterRoutes[User](b, "/me",
    router.AsCurrentUserExternal("ExternalID"),
    router.AuthConfig{Methods: []string{router.MethodGet, router.MethodPut}, Scopes: []string{router.ScopeAuthOnly}},
)
```

It behaves like `AsCurrentUser`, with these additions:

- The caller's row is the one whose field equals `AuthInfo.UserID`, looked up once per request on the route and its nested routes. On a tenant route the lookup is scoped to the caller's tenant (and runs in a tenant transaction on RLS routes), and a request without a tenant ID returns `401`.
- Updates always write `AuthInfo.UserID` to the field, so the caller cannot change which user the row belongs to.
- The field must be unique. A field not declared `unique` is logged as a warning at registration; if more than one row matches the caller, the request returns `404`.
- A field that is not a column, or is the primary key, is logged as a warning at registration and the route is not registered.

### Key Differences from Collection Routes

| Feature | Collection Route | Single Route | Current User |
|---------|-----------------|--------------|--------------|
| Response | Array `[...]` | Single object `{...}` | Single object `{...}` |
| Endpoints | GET, POST, PUT, PATCH, DELETE | GET only (or GET + PUT + PATCH with `WithUpdate`) | Item routes, allowed by auth config |
| ID source | URL parameter | Parent's FK field | `AuthInfo.UserID` |
| Use case | Has-many relations | Belongs-to relations | The caller's own row |

### Security

Single routes inherit the same security features as collection routes:
- Auth and scope checks apply
- Ownership filtering works (if configured)
- Parent chain validation is performed

See the [relations example](./examples/relations) for a complete working example with both nested and root-level single routes.

## Authentication & Authorization

go-restgen provides flexible, granular authentication and authorization controls. **Routes are blocked by default** (secure by default) unless explicitly configured.

### Developer Provides Auth Middleware

The framework doesn't implement auth itself - you provide your own middleware:

```go
// Example: JWT auth middleware
func authMiddleware(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        // Your auth logic (JWT, OAuth, session, etc.)
        token := extractToken(r)
        userID, scopes := validateToken(token)  // Your implementation

        // Populate AuthInfo for the framework
        authInfo := &router.AuthInfo{
            UserID:   userID,   // External user ID (e.g., "auth0|123", Firebase UID)
            TenantID: tenantID, // Tenant/org ID for multi-tenant isolation (optional)
            Scopes:   scopes,   // User's permissions/scopes, across all partitions
            Grants:   grants,   // Scopes held only within partition values (optional, see Scoped Roles)
        }

        ctx := context.WithValue(r.Context(), router.AuthInfoKey, authInfo)
        next.ServeHTTP(w, r.WithContext(ctx))
    })
}

r := chi.NewRouter()
r.Use(authMiddleware)  // Apply globally
```

### Public Routes

No authentication required:

```go
router.RegisterRoutes[Article](b, "/articles", router.AuthConfig{
    Methods: []string{router.MethodAll},
    Scopes:  []string{router.ScopePublic},
})
```

### Authentication Required (No Scope Check)

Any authenticated user can access:

```go
router.RegisterRoutes[Profile](b, "/profile", router.AuthConfig{
    Methods: []string{router.MethodAll},
    Scopes:  []string{router.ScopeAuthOnly},
})
```

### Scope-Based Authorization

Require specific scopes (user must have at least one):

```go
router.RegisterRoutes[User](b, "/admin/users", router.AuthConfig{
    Methods: []string{router.MethodAll},
    Scopes:  []string{"admin", "superuser"},  // Needs admin OR superuser
})
```

### Method-Specific Auth

Different auth requirements per HTTP method:

```go
router.RegisterRoutes[Post](b, "/posts",
    router.AuthConfig{
        Methods: []string{router.MethodGet},
        Scopes:  []string{router.ScopePublic},  // Public reads
    },
    router.AuthConfig{
        Methods: []string{router.MethodPost, router.MethodPut, router.MethodPatch, router.MethodDelete},
        Scopes:  []string{"user"},  // Authenticated writes
    },
)
```

### MethodAll Override Pattern

Set a default for all methods, then override specific ones:

```go
router.RegisterRoutes[Post](b, "/posts",
    router.AuthConfig{
        Methods: []string{router.MethodAll},
        Scopes:  []string{"user"},  // Default: require "user" scope
    },
    router.AuthConfig{
        Methods: []string{router.MethodGet},
        Scopes:  []string{router.ScopePublic},  // Override: GET is public
    },
)
```

### Ownership-Based Access Control

Automatically scope resources to the authenticated user:

```go
type Post struct {
    bun.BaseModel `bun:"table:posts"`
    ID            int    `bun:"id,pk,autoincrement" json:"id"`
    UserID        string `bun:"user_id,notnull" json:"user_id"`  // External user ID
    Title         string `bun:"title,notnull" json:"title"`
}

router.RegisterRoutes[Post](b, "/posts", router.AuthConfig{
    Methods: []string{router.MethodAll},
    Ownership: &router.OwnershipConfig{
        Fields:       []string{"UserID"},  // Field(s) to check for ownership
        BypassScopes: []string{},  // No bypass
    },
})
```

**How Ownership Works:**
- **CREATE**: Automatically sets `UserID` from `AuthInfo.UserID` (ignores JSON body value)
- **GET/LIST**: Auto-applies `WHERE user_id = <authUserID>` filter
- **UPDATE/PATCH/DELETE**: Validates resource belongs to user before allowing operation
- **Returns 404** if resource doesn't belong to user (doesn't leak existence)

### Ownership with Admin Bypass

Allow admins to access all resources:

```go
router.RegisterRoutes[Post](b, "/posts", router.AuthConfig{
    Methods: []string{router.MethodAll},
    Ownership: &router.OwnershipConfig{
        Fields:       []string{"UserID"},
        BypassScopes: []string{"admin", "moderator"},  // Admins bypass ownership
    },
})
```

### Multiple Owner Fields (OR Logic)

Allow access if user owns via any of the specified fields. On create, only the first field in `Fields` is auto-populated from `AuthInfo.UserID`; the others are left as sent by the client (or empty), so set them in a validator or custom create handler if they must also default to the caller:

```go
type Post struct {
    ID           int    `bun:"id,pk,autoincrement" json:"id"`
    AuthorID     string `bun:"author_id,notnull" json:"author_id"`
    AssignedToID string `bun:"assigned_to_id" json:"assigned_to_id"`
    Title        string `bun:"title" json:"title"`
}

router.RegisterRoutes[Post](b, "/posts",
    router.AuthConfig{
        Methods: []string{router.MethodGet, router.MethodPut},
        Ownership: &router.OwnershipConfig{
            Fields:       []string{"AuthorID", "AssignedToID"},  // Author OR assigned
            BypassScopes: []string{"admin"},
        },
    },
    router.AuthConfig{
        Methods: []string{router.MethodDelete},
        Ownership: &router.OwnershipConfig{
            Fields:       []string{"AuthorID"},  // Only author can delete
            BypassScopes: []string{"admin"},
        },
    },
)
```

Ownership is evaluated per method. Each `AuthConfig`'s `Fields` and `BypassScopes` apply exactly to the methods it names, so in the example above an assignee can read and update but not delete. Relation includes, relation counts, and nested-route parent filtering use the type's own ownership configuration, since they are not tied to a single method.

The owner fields are matched as a single grouped condition, so every other condition on the query — the parent in the URL, tenant scope, partitions, client filters, and the requested ID — applies to a row regardless of which field made the caller its owner.

### Ownership Is Re-Enforced on Update

PUT and PATCH cannot reassign or orphan a row. The ownership fields are copied from the existing row onto the incoming item for any caller without a bypass scope, mirroring how the tenant field is re-enforced. A caller holding a bypass scope may change the owner, which is how an admin transfers a resource.

### Complex Example: Mixed Auth Patterns

```go
router.RegisterRoutes[Post](b, "/posts",
    // Public reads
    router.AuthConfig{
        Methods: []string{router.MethodGet},
        Scopes:  []string{router.ScopePublic},
    },
    // Authenticated users can create (ownership auto-set)
    router.AuthConfig{
        Methods: []string{router.MethodPost},
        Ownership: &router.OwnershipConfig{
            Fields:       []string{"UserID"},
            BypassScopes: []string{},
        },
    },
    // Owners can update/patch/delete their own, admins can do any
    router.AuthConfig{
        Methods: []string{router.MethodPut, router.MethodPatch, router.MethodDelete},
        Ownership: &router.OwnershipConfig{
            Fields:       []string{"UserID"},
            BypassScopes: []string{"admin"},
        },
    },
)
```

### Auth Constants Reference

```go
// HTTP Methods
router.MethodGet     // Single item: GET /resources/{id}
router.MethodList    // Collection: GET /resources
router.MethodPost, router.MethodPut, router.MethodPatch, router.MethodDelete
router.MethodAll     // Expands to Get, List, Post, Put, Patch, Delete (excludes batch)

// Special Scopes
router.ScopePublic    // "__restgen_public__" - No auth required
router.ScopeAuthOnly  // "__restgen_auth_only__" - Auth required, no scope check

// Context Key
router.AuthInfoKey  // Typed context key for AuthInfo (use the constant, not the raw string)
```

### Auth Helper Functions

```go
router.AllPublic()                                          // All methods public
router.AllScoped("admin")                                   // All methods require scope
router.IsAuthenticated()                                    // All methods require auth, no scope check
router.AllWithOwnershipUnless([]string{"UserID"}, "admin")  // Ownership with bypass

router.PublicReadOnly()    // GET + LIST public
router.PublicGet()         // GET single item public
router.PublicList()        // LIST collection public

router.AllPublicWithBatch()          // All methods + batch public
router.AllScopedWithBatch("admin")   // All methods + batch require scope
```

## Multi-Tenant Data Isolation

go-restgen supports automatic multi-tenant data isolation, ensuring each tenant's data is completely invisible to other tenants. This is a hard security boundary — not a filter you can bypass.

### How It Works

Multi-tenancy is configured per-route using two options:

- **`WithTenantScope(field, useRLS...)`** — Scopes all queries by the tenant ID stored in the named field. Auto-sets the field on create and update. Child routes inherit automatically. Pass `true` as the optional second argument to enable database Row-Level Security on PostgreSQL or SQL Server (see [Row-Level Security](#row-level-security-rls)).
- **`IsTenantTable()`** — Marks the route as the tenant entity itself (e.g., Organization). The model's primary key IS the tenant ID, so queries filter on the primary key column (whatever it is named) equalling the tenant ID. A create on this route targets the caller's own tenant: an omitted primary key is filled with `AuthInfo.TenantID`, and a different one is rejected with `400 validation_error`, so one tenant cannot pre-create another tenant's record.

The tenant ID comes from `AuthInfo.TenantID`, which you populate in your auth middleware.

### Defining Models

```go
// The tenant entity itself
type Organization struct {
    bun.BaseModel `bun:"table:organizations"`
    ID            string    `bun:"id,pk" json:"id"`
    Name          string    `bun:"name,notnull" json:"name"`
}

// A tenant-scoped resource
type Project struct {
    bun.BaseModel `bun:"table:projects"`
    ID            int       `bun:"id,pk,autoincrement" json:"id"`
    OrgID         string    `bun:"org_id,notnull" json:"org_id"`       // Tenant field
    OwnerID       string    `bun:"owner_id,notnull" json:"owner_id"`   // Ownership field
    Name          string    `bun:"name,notnull" json:"name"`
}

// Child inherits tenant scope from parent
type Task struct {
    bun.BaseModel `bun:"table:tasks"`
    ID            int       `bun:"id,pk,autoincrement" json:"id"`
    ProjectID     int       `bun:"project_id,notnull,skipupdate" json:"project_id"`
    Project       *Project  `bun:"rel:belongs-to,join:project_id=id" json:"-"`
    OrgID         string    `bun:"org_id,notnull" json:"org_id"`       // Same tenant field
    Title         string    `bun:"title,notnull" json:"title"`
}
```

### Registering Routes

```go
b := router.NewBuilder(r)

// Tenant entity: PK = tenant ID, filtered by WHERE id = tenantID
router.RegisterRoutes[Organization](b, "/organizations",
    router.IsTenantTable(),
    router.IsAuthenticated(),
)

// Tenant-scoped resource with ownership
router.RegisterRoutes[Project](b, "/projects",
    router.WithTenantScope("OrgID"),
    router.AllWithOwnershipUnless([]string{"OwnerID"}, "admin"),
    func(b *router.Builder) {
        // Child inherits tenant scope automatically
        router.RegisterRoutes[Task](b, "/tasks",
            router.IsAuthenticated(),
            router.WithRelationName("Tasks"),
        )
    },
)
```

### Auth Middleware

Populate `TenantID` in your auth middleware:

```go
func authMiddleware(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        userID, tenantID, scopes := validateToken(r)

        if userID != "" {
            authInfo := &router.AuthInfo{
                UserID:   userID,
                TenantID: tenantID,  // Required for tenant-scoped routes
                Scopes:   scopes,
            }
            ctx := context.WithValue(r.Context(), router.AuthInfoKey, authInfo)
            r = r.WithContext(ctx)
        }
        next.ServeHTTP(w, r)
    })
}
```

### Security Guarantees

| Operation | Behavior |
|-----------|----------|
| **CREATE** | Tenant field auto-set from `AuthInfo.TenantID` (ignores JSON body value) |
| **CREATE (tenant table)** | Primary key filled with `AuthInfo.TenantID` when omitted; a different key is rejected with 400 |
| **GET/LIST** | Auto-applies `WHERE org_id = <tenantID>` filter |
| **Relation counts and filters** | `?include_count=` and `?filter[Relation][exists|count_*]` apply the same tenant and ownership scoping as `?include=` |
| **UPDATE/PATCH** | Re-enforces tenant field (prevents cross-tenant moves via PUT/PATCH) |
| **DELETE** | Validates resource belongs to tenant before deletion |
| **Cross-tenant access** | Returns 404 (doesn't leak existence) |
| **Missing TenantID** | Returns 401 Unauthorized |
| **Child routes** | Inherit tenant scope from parent automatically |

### Combining with Other Features

Tenant scoping works with all other go-restgen features:

- **Ownership** — Tenant filter + ownership filter stack (e.g., Alice in org-a only sees her projects in org-a)
- **Nested routes** — Children inherit tenant scope; parent chain validation includes tenant filtering
- **Relation includes** — `?include=Tasks` respects tenant boundaries
- **Batch operations** — Tenant field enforced on every item in batch create/update/patch
- **Query parameters** — Filters, sorts, and pagination apply within tenant scope

See the [tenant example](./examples/tenant) for a complete working example with organizations, projects, tasks, and comprehensive cross-tenant isolation tests.

### Row-Level Security (RLS)

For applications running on PostgreSQL or SQL Server, `WithTenantScope` accepts an optional second argument that enables defense-in-depth at the database level via Row-Level Security policies.

```go
// Application-level filtering only (default)
router.WithTenantScope("OrgID")

// Application-level filtering + database RLS
router.WithTenantScope("OrgID", true)
```

When RLS is enabled, each request is wrapped in a transaction that carries the tenant ID as `app.tenant_id`, so your RLS policies can scope queries to the tenant. The transaction commits on 2xx/3xx responses and rolls back on 4xx/5xx.

**Important:**
- Application-level tenant filtering still applies — RLS is purely additive.
- You must configure RLS policies on your tables yourself (examples below).
- SQLite has no row-level security. An RLS route on SQLite answers every request with 500.
- Child routes inherit the parent's RLS setting along with the tenant scope.

#### PostgreSQL

The tenant is set with `SELECT set_config('app.tenant_id', '<id>', true)`. The setting is local to the transaction.

```sql
ALTER TABLE projects ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON projects
    USING (org_id = current_setting('app.tenant_id'));
```

#### SQL Server

The tenant is set with `sp_set_session_context` under the key `app.tenant_id`, and policies read it with `SESSION_CONTEXT(N'app.tenant_id')`.

```sql
CREATE FUNCTION dbo.fn_tenant(@org_id varchar(255))
    RETURNS TABLE WITH SCHEMABINDING
    AS RETURN SELECT 1 AS ok
       WHERE @org_id = CAST(SESSION_CONTEXT(N'app.tenant_id') AS varchar(255));

CREATE SECURITY POLICY dbo.tenant_isolation
    ADD FILTER PREDICATE dbo.fn_tenant(org_id) ON dbo.projects,
    ADD BLOCK PREDICATE dbo.fn_tenant(org_id) ON dbo.projects
    WITH (STATE = ON);
```

Session context belongs to the connection, not the transaction, so go-restgen holds one connection for the request, clears the tenant when the transaction ends (commit, rollback or panic), and only then returns the connection to the pool. A connection whose tenant cannot be cleared is closed instead of returned. A connection with no tenant set sees no rows of a protected table.

#### Audit and RLS

When `WithAudit` is configured, the audit insert runs inside the same RLS transaction as the CRUD operation. This means any RLS policies on your audit table will apply to the audit insert. There are three scenarios:

1. **Audit table has no RLS** — works normally. Recommended for global audit logs.
2. **Audit table has matching per-tenant RLS** — works as defense-in-depth. The audit record's tenant column must match the request's `app.tenant_id`, otherwise the insert fails. This *prevents* writing audit records to the wrong tenant.
3. **Audit table has RLS policies that the audit record doesn't satisfy** — the audit insert fails, which rolls back the entire transaction (including the CRUD operation). Configure your audit table's policies to match how your auditor function builds records.

The atomicity guarantee (CRUD + audit succeed or fail together) is preserved either way.

#### After-Commit Hooks and RLS

When `WithAfterCommit` is configured on an RLS route, the hook runs after the request transaction commits, inside a fresh transaction scoped to the same tenant in the same way as the request's. Every datastore or service call made with `ac.Ctx` is therefore subject to your RLS policies exactly as it is during the request. If that transaction cannot be opened the hook is skipped and the failure logged; it is never run unscoped. The hook's transaction commits when the hook returns `nil` and rolls back if it returns an error or panics.

If you manage your own transaction under `metadata.RLSTxKey`, open it with the store's `BeginTenantTx`, put its `Tx()` in context, and end it with `Commit` or `Rollback` on the returned `TenantTx` so the store can release the tenant. Wrap the context with `datastore.WithAfterCommitQueue` before running datastore operations and call `datastore.RunAfterCommit` once you have committed. Hooks scheduled on a transaction without a queue are skipped with an error log rather than run before commit.

## Scoped Roles (Partitioned Access)

Scopes are global: a user with `project:read` can read every project. Scoped roles narrow a scope to part of the data — "EMEA staff read EMEA projects", "Charlie writes EMEA but reads EMEA and APAC". Rows are divided by a named **partition** (a region, a department, a channel), and the auth middleware grants scopes within partition values.

### How It Works

- **`WithPartition(name, field)`** — Divides a route's rows by the partition `name`, whose value is held in the model's `field`, or in a related model's field reached through belongs-to relations (`"Project.Region"`, see [Partitions Through Relations](#partitions-through-relations)). Child routes inherit the partition and are narrowed through their parent row, so they need no field of their own. Declare `WithPartition` with the same name on a child to narrow it by its own field instead.
- **`AuthInfo.Grants`** — Your middleware adds a `ScopedGrant{Scope, Partition, Values}` for each scope the user holds only within some partition values.

For each request, the method's required scopes decide access to each partition the route declares:

| Caller holds | Access |
|--------------|--------|
| A required scope in `AuthInfo.Scopes` | Unrestricted |
| A `ScopedGrant` for a required scope on the partition | Narrowed to the values of all such grants |
| Neither, for any declared partition | `403 Forbidden` |

A grant with no values grants access to nothing. A grant naming a partition the route does not declare is ignored — it never acts as a global scope. With several partitions on one route, the caller needs access to each, and a row must be within all of them.

### Defining Models and Routes

```go
type Project struct {
    bun.BaseModel `bun:"table:projects"`
    ID            int     `bun:"id,pk,autoincrement" json:"id"`
    Region        string  `bun:"region,notnull" json:"region"` // Partition field
    Name          string  `bun:"name,notnull" json:"name"`
    Tasks         []*Task `bun:"rel:has-many,join:id=project_id" json:"tasks,omitempty"`
}

// Task has no region field: it is within the region of its project
type Task struct {
    bun.BaseModel `bun:"table:tasks"`
    ID            int      `bun:"id,pk,autoincrement" json:"id"`
    ProjectID     int      `bun:"project_id,notnull,skipupdate" json:"project_id"`
    Project       *Project `bun:"rel:belongs-to,join:project_id=id" json:"project,omitempty"`
    Title         string   `bun:"title,notnull" json:"title"`
}

router.RegisterRoutes[Project](b, "/projects",
    router.WithPartition("region", "Region"),
    router.AuthConfig{Methods: []string{router.MethodGet, router.MethodList}, Scopes: []string{"project:read"}},
    router.AuthConfig{Methods: []string{router.MethodPost, router.MethodPut, router.MethodPatch, router.MethodDelete}, Scopes: []string{"project:write"}},
    func(b *router.Builder) {
        router.RegisterRoutes[Task](b, "/tasks",
            router.AllScoped("task:read"),
            router.WithRelationName("Tasks"),
        )
    },
)
```

Every method on a partitioned route must require explicit scopes. `ScopePublic`, `ScopeAuthOnly`, and scope-less ownership configs cannot be resolved against partitions, so they are logged as a warning at registration and blocked at request time.

The partition field cannot be the primary key. Such a declaration is logged as a warning at registration, and only callers with a global scope can use the route.

### Partitions Through Relations

A route that is not nested under the row holding the partition value can reach it through belongs-to relations. Write the field as a path: relation names, then the field on the last related model.

```go
// Assessment is listed at the top level, across projects; its region is its project's region
type Assessment struct {
    bun.BaseModel `bun:"table:assessments"`
    ID            int      `bun:"id,pk,autoincrement" json:"id"`
    ProjectID     int      `bun:"project_id,notnull" json:"project_id"`
    Project       *Project `bun:"rel:belongs-to,join:project_id=id" json:"project,omitempty"`
    Title         string   `bun:"title,notnull" json:"title"`
}

router.RegisterRoutes[Assessment](b, "/assessments",
    router.WithPartition("region", "Project.Region"),
    router.AuthConfig{Methods: []string{router.MethodGet, router.MethodList}, Scopes: []string{"assessment:read"}},
    router.AuthConfig{Methods: []string{router.MethodPost, router.MethodPut, router.MethodPatch, router.MethodDelete}, Scopes: []string{"assessment:write"}},
)
```

- Each step must be a belongs-to relation with a single join column; paths can be several steps long (`"Assessment.Project.Region"`).
- Reads are narrowed to rows whose related row is within access.
- CREATE requires the reference (`project_id`, `400` when missing), and the referenced row must be within access (`403` otherwise, including when it does not exist).
- UPDATE/PATCH may change the reference only to a row within access (`403` otherwise).
- Child routes inherit the partition through their parent row, as with a plain field.
- The field on the last related model cannot be its primary key. An invalid path (unknown relation, a has-many or many-to-many step, unknown field) is logged as a warning at registration, and only callers with a global scope can use the route.

### Auth Middleware

Your middleware resolves the user's roles into global scopes and scoped grants. A region → sub-region hierarchy is expanded here: grant the region and every descendant.

```go
authInfo := &router.AuthInfo{
    UserID: userID,
    Scopes: []string{"order:read"},
    Grants: []router.ScopedGrant{
        {Scope: "project:read", Partition: "region", Values: []string{"emea", "apac"}},
        {Scope: "project:write", Partition: "region", Values: []string{"emea"}},
    },
}
```

This user reads projects in EMEA and APAC, but writes EMEA only.

### Security Guarantees

| Operation | Behavior |
|-----------|----------|
| **GET/LIST** | Rows outside the caller's access are filtered out; `total_count`, sums, and cursors only cover visible rows |
| **Get outside access** | Returns 404 (doesn't leak existence) |
| **CREATE** | The partition field must be set (`400 validation_error` when missing — it is never filled in for the caller) and within access (`403` otherwise) |
| **CREATE (child)** | The parent must be within access (`404` otherwise) |
| **UPDATE/PATCH** | The row must be within access (`404` otherwise) and the new partition value must be too (`403` otherwise); a child's parent comes from the path, so it cannot be moved to another parent |
| **DELETE** | The row must be within access (`404` otherwise) |
| **Batch operations** | Every item is checked; the batch is all-or-nothing |
| **Actions, endpoints, SSE** | The item is fetched with the access of the endpoint's own scopes |
| **Nested routes** | The parent in the URL must be within access |
| **Relations** | `?include=`, `?include_count=`, relation filters, and parent field filters use the access resolved from the related route's own scopes |

Tenant scoping, ownership, and partitions combine with AND. Shares widen ownership and partitions (see [Sharing](#sharing)).

### Scoped Ownership Bypass

`OwnershipConfig.BypassScopes` also accepts scoped grants. A global bypass scope lifts ownership everywhere; a scoped grant for a bypass scope lifts it only within the grant's values:

```go
router.RegisterRoutes[Order](b, "/orders",
    router.WithPartition("region", "Region"),
    router.AuthConfig{
        Methods:   []string{router.MethodAll},
        Scopes:    []string{"order:read"},
        Ownership: &router.OwnershipConfig{Fields: []string{"CustomerID"}, BypassScopes: []string{"support"}},
    },
)

// Customers see the orders they placed; this support agent also sees every EMEA order
authInfo := &router.AuthInfo{
    UserID: "alice",
    Scopes: []string{"order:read"},
    Grants: []router.ScopedGrant{{Scope: "support", Partition: "region", Values: []string{"emea"}}},
}
```

A bypass grant only lifts ownership; it never widens the caller's partition access.

### Known Limits

- Partition values are matched exactly. Range rules ("amount under 10,000") are not partitions.
- Separation of duties (for example, "support agents cannot refund their own orders") belongs in a validator or action.
- Access is per row, not per field.
- `RegisterRootEndpoint` and `RegisterRootSSE` have no model, so partitions do not apply to them.

See the [scoped roles example](./examples/scoped) for a complete working example.

## Sharing

Sharing gives a user access to specific rows — "Alice shares her project with Bob as a viewer". Shares are stored as a normal model in your app, and a route's `AuthConfig` says which of its methods accept them. Restgen reads the current shares on every request, so the auth middleware only needs to provide the user ID.

### Share Model and Route Settings

```go
// ProjectShare is a normal model managed through its own route
type ProjectShare struct {
    bun.BaseModel `bun:"table:project_shares"`
    ID            int    `bun:"id,pk,autoincrement" json:"id"`
    ProjectID     int    `bun:"project_id,notnull" json:"project_id"`
    UserID        string `bun:"user_id,notnull" json:"user_id"`
    Level         string `bun:"level,notnull" json:"level"` // "viewer" or "editor"
}

projectShares := func(target any, levels ...string) *router.ShareConfig {
    return &router.ShareConfig{
        Model:       (*ProjectShare)(nil),
        Target:      target, // nil for the project route; (*Project)(nil) on its child routes
        TargetField: "ProjectID",
        UserField:   "UserID",
        LevelField:  "Level",
        Levels:      levels, // accepted levels; none accepts any share
    }
}
owned := &router.OwnershipConfig{Fields: []string{"OwnerID"}}

router.RegisterRoutes[Project](b, "/projects",
    router.AuthConfig{Methods: []string{router.MethodGet, router.MethodList}, Ownership: owned, Share: projectShares(nil)},
    router.AuthConfig{Methods: []string{router.MethodPut, router.MethodPatch}, Ownership: owned, Share: projectShares(nil, "editor")},
    router.AuthConfig{Methods: []string{router.MethodPost, router.MethodDelete}, Ownership: owned},
    func(b *router.Builder) {
        router.RegisterRoutes[Task](b, "/tasks",
            router.AuthConfig{Methods: []string{router.MethodGet, router.MethodList}, Scopes: []string{router.ScopeAuthOnly}, Share: projectShares((*Project)(nil))},
            router.AuthConfig{Methods: []string{router.MethodPost, router.MethodPut, router.MethodPatch}, Scopes: []string{router.ScopeAuthOnly}, Share: projectShares((*Project)(nil), "editor")},
            router.AuthConfig{Methods: []string{router.MethodDelete}, Scopes: []string{router.ScopeAuthOnly}},
            router.WithRelationName("Tasks"),
        )
    },
)

router.RegisterRoutes[ProjectShare](b, "/project-shares", router.AllScoped("project:share"))
```

Here any share reads a project and its tasks, an editor share also updates the project and creates and updates its tasks, and deletes never go through a share.

### How Shares Combine

- **Per method:** a method accepts shares only when its `AuthConfig` has a `Share` setting, at the levels it lists.
- **Child routes:** a child route accepts shares on a parent only when its own `AuthConfig` says so, with `Target` set to the parent's model. A child route with no share setting is not reached through parent shares.
- **Relation paths:** a route that references the shared row through belongs-to relations, rather than being nested under it, sets `Via` to the relation path instead of `Target`. See [Shares Through Relations](#shares-through-relations).
- **Ownership:** a row is accessible to its owner or to anyone it is shared with.
- **Partitions:** shares widen partition access. A row is accessible within the caller's partitions or when it is shared with them. A shared row outside the caller's partitions can be edited but its partition value cannot change.
- **Tenant scope and scopes:** always apply. A share never crosses tenants, and the caller still needs the method's required scopes — on a partitioned route, a user whose only access is through shares holds the scope as a grant with no values.
- **Relations:** `?include=`, `?include_count=`, and relation filters use the share setting of the related route's GET config.

A share setting requires a user ID (`401` without one). An invalid setting (unknown model field, a `Target` that is not the route's model or an ancestor, an invalid `Via` path, or both `Target` and `Via` set) is logged at registration and grants nothing.

### Shares Through Relations

```go
router.RegisterRoutes[Assessment](b, "/assessments",
    router.WithPartition("region", "Project.Region"),
    router.AuthConfig{
        Methods: []string{router.MethodGet, router.MethodList},
        Scopes:  []string{"assessment:read"},
        Share:   &router.ShareConfig{Model: (*ProjectShare)(nil), Via: "Project", TargetField: "ProjectID", UserField: "UserID"},
    },
    router.AuthConfig{
        Methods: []string{router.MethodPost, router.MethodPut, router.MethodPatch},
        Scopes:  []string{"assessment:write"},
        Share:   &router.ShareConfig{Model: (*ProjectShare)(nil), Via: "Project", TargetField: "ProjectID", UserField: "UserID", LevelField: "Level", Levels: []string{"editor"}},
    },
    router.AuthConfig{Methods: []string{router.MethodDelete}, Scopes: []string{"assessment:write"}},
)
```

`Via` follows belongs-to relations from the route's model to the shared model, the same way as a partition path. Here a share on a project reaches every assessment that references it: any share reads them, and an editor share updates them and creates assessments that reference the shared project. An assessment reached through a share cannot be pointed at another project, and a restricted caller cannot point an assessment at a shared project outside their partitions.

See the [scoped roles example](./examples/scoped) for sharing combined with regions.

## Query Parameters: Filtering, Sorting & Pagination

go-restgen supports query parameters for filtering, sorting, and paginating results on `GET /resource` (list) endpoints.

### Configuration

Configure allowed fields when registering routes:

```go
router.RegisterRoutes[User](b, "/users",
    router.AllPublic(),
    router.WithFilters("Name", "Email", "Status"),      // Allow filtering by these fields
    router.WithSorts("Name", "Email", "CreatedAt"),     // Allow sorting by these fields
    router.WithPagination(20, 100),                     // Cursor-based pagination (default), 20 items, max 100
    router.WithDefaultSort("-CreatedAt"),               // Default sort (- prefix = descending)
)
```

Alternatively, use `WithQuery` to configure all query options in a single struct:

```go
router.RegisterRoutes[User](b, "/users",
    router.AllPublic(),
    router.WithQuery(router.QueryConfig{
        FilterableFields: []string{"Name", "Email", "Status"},
        SortableFields:   []string{"Name", "Email", "CreatedAt"},
        SummableFields:   []string{"Score"},
        DefaultSort:      "-CreatedAt",
        DefaultLimit:     20,
        MaxLimit:         100,
        Pagination:       router.CursorMode, // default; use router.OffsetMode for offset-based
    }),
)
```

**Security Note**: Only fields explicitly listed in `WithFilters`/`WithSorts` (or `QueryConfig`) can be used. Invalid fields are silently ignored.

### Filtering

Filter results using the `filter[field]` query parameter:

```bash
# Simple equality filter
GET /users?filter[Name]=Alice

# With operator
GET /users?filter[Status][neq]=inactive
GET /users?filter[Age][gte]=18
GET /users?filter[Name][like]=John%

# Multiple filters (AND logic)
GET /users?filter[Status]=active&filter[Role]=admin
```

**Supported Operators:**
| Operator | Description | Example |
|----------|-------------|---------|
| `eq` (default) | Equals | `filter[Status]=active` or `filter[Status][eq]=active` |
| `neq` | Not equals | `filter[Status][neq]=inactive` |
| `gt` | Greater than | `filter[Age][gt]=18` |
| `gte` | Greater than or equal | `filter[Age][gte]=18` |
| `lt` | Less than | `filter[Age][lt]=65` |
| `lte` | Less than or equal | `filter[Age][lte]=65` |
| `like` | SQL LIKE pattern (case-sensitive on PostgreSQL; decided by the column collation on SQL Server) | `filter[Name][like]=John%` |
| `ilike` | Case-insensitive LIKE pattern (same as `like` on SQL Server) | `filter[Name][ilike]=john%` |
| `in` | In list | `filter[Status][in]=active,pending` |
| `nin` | Not in list | `filter[Status][nin]=deleted,archived` |
| `bt` | Between (inclusive) | `filter[Age][bt]=18,65` |
| `nbt` | Not between | `filter[Price][nbt]=100,500` |

**Child Relation Filters:**

Filter parent resources based on child relation existence or count. Requires `WithRelationName` on the child route and the relation must be in `AllowedIncludes`.

| Operator | Description | Example |
|----------|-------------|---------|
| `exists` | Has/doesn't have children | `filter[Comments][exists]=true` |
| `count_eq` | Exact child count | `filter[Comments][count_eq]=3` |
| `count_neq` | Child count not equal | `filter[Comments][count_neq]=0` |
| `count_gt` | Child count greater than | `filter[Comments][count_gt]=5` |
| `count_gte` | Child count greater than or equal | `filter[Comments][count_gte]=1` |
| `count_lt` | Child count less than | `filter[Comments][count_lt]=10` |
| `count_lte` | Child count less than or equal | `filter[Comments][count_lte]=2` |

```bash
# Posts that have at least one comment
GET /posts?filter[Comments][exists]=true

# Posts with no comments
GET /posts?filter[Comments][exists]=false

# Posts with more than 5 comments
GET /posts?filter[Comments][count_gt]=5

# Combine with field filters
GET /posts?filter[Status]=published&filter[Comments][count_gte]=1
```

Relation filters use correlated subqueries, so they respect tenant scoping, partitions, and parent filtering automatically. Unauthorized relations are silently ignored (the filter is skipped and the broader result set is returned).

**Parent Field Filters:**

Filter by a field on a parent in the route chain using dot notation, e.g. `GET /blogs/1/posts?filter[Blog.Status]=published`. The parent route must list the field in `WithFilters`, and the caller must be authorized to `?include=` that parent; otherwise the filter is ignored, so a caller cannot probe a parent's values they cannot read.

### Sorting

Sort results using the `sort` query parameter:

```bash
# Single field ascending
GET /users?sort=Name

# Single field descending (- prefix)
GET /users?sort=-CreatedAt

# Multiple fields (comma-separated)
GET /users?sort=Status,-CreatedAt
```

### Pagination

go-restgen supports two pagination modes. **Cursor-based** is the default when using `WithPagination`.

#### Cursor-Based Pagination (Default)

Cursor pagination uses opaque cursors for efficient, consistent page navigation:

```bash
# First page
GET /users?limit=10

# Next page (use next_cursor from previous response)
GET /users?limit=10&after=<cursor>

# Previous page (use prev_cursor from previous response)
GET /users?limit=10&before=<cursor>
```

Cursors are opaque and carry their sort values with type information, so `int64` keys beyond 2^53 and `time.Time` sort columns round-trip exactly. Treat them as short-lived: a cursor that is malformed, or was issued by an earlier go-restgen version with a different encoding, is rejected with `400 bad_request`.

**Response body** includes pagination metadata:
```json
{
  "data": [...],
  "pagination": {
    "has_more": true,
    "next_cursor": "eyJ2IjpbIkFsaWNlIl0sInBrIjoxfQ==",
    "prev_cursor": "eyJ2IjpbIkJvYiJdLCJwayI6Mn0=",
    "total_count": 47
  }
}
```

- `has_more` — whether more items exist beyond the current page
- `next_cursor` — pass to `?after=` for the next page (absent on last page)
- `prev_cursor` — pass to `?before=` for the previous page (absent on first page)
- `total_count` — included whenever `?count=true` is requested, `0` when nothing matches

#### Offset-Based Pagination (Opt-In)

Use `?offset=` to switch to traditional offset pagination, or configure it as the default:

```go
router.WithPagination(20, 100, router.OffsetMode) // offset-based as default
```

```bash
GET /users?limit=10&offset=20&count=true
```

**Response body:**
```json
{
  "data": [...],
  "pagination": {
    "limit": 10,
    "offset": 20,
    "total_count": 47
  }
}
```

### Total Count

Request total count (useful for pagination UI) with `count=true`:

```bash
GET /users?limit=10&count=true
```

The count is returned in `pagination.total_count` in the response body. It is present whenever `count=true` was sent, including `0` when no rows match, so a client can tell "none" from "not requested".

### Sum Aggregation

Request sum totals using the `sum` query parameter. Any field with a numeric database column type can be summed, including struct-based types like `decimal.Decimal`:

```go
router.RegisterRoutes[Product](b, "/products",
    router.AllPublic(),
    router.WithFilters("Category", "Price"),
    router.WithSums("Price", "Stock", "TotalAmount"),  // Allow summing these fields
)
```

```bash
# Sum a single field
GET /products?sum=Price

# Sum multiple fields
GET /products?sum=Price,Stock

# Combine with filters
GET /products?filter[Category]=Electronics&sum=Price,Stock&count=true
```

**Response body** includes sums alongside data:
```json
{
  "data": [...],
  "sums": {"Price": 1500.0, "Stock": 200.0}
}
```

Fields not listed in `WithSums` are silently ignored (returns 0). Bool fields return the count of `true` values. The database validates types — summing a non-numeric column (e.g. a string) returns a database error.

### Relation Counts

Request child relation counts per item using the `include_count` query parameter. The relation must be registered with `WithRelationName` and authorized via `AllowedIncludes`.

```bash
# Count comments per post
GET /posts?include_count=Comments

# Multiple relations
GET /posts?include_count=Comments,Tags

# Combine with filters and pagination
GET /posts?filter[Status]=published&include_count=Comments&limit=10
```

**Response body** includes counts alongside data:
```json
{
  "data": [
    {"id": 1, "title": "First Post"},
    {"id": 2, "title": "Second Post"}
  ],
  "counts": {
    "Comments": {"1": 5, "2": 0},
    "Tags": {"1": 3, "2": 1}
  }
}
```

The `counts` object maps relation name to a map of item primary key (as string) to count. Unauthorized relations are silently excluded from the response.

See the [query example](./examples/query) for a complete working example with all filter operators, sorting, pagination, and sum aggregation.

### Complete Example

```bash
# Cursor pagination: first page of active users, sorted by newest first, with total count
curl 'http://localhost:8080/users?filter[Status]=active&sort=-CreatedAt&limit=10&count=true'

# Response body:
# {"data": [...], "pagination": {"has_more": true, "next_cursor": "...", "total_count": 47}}

# Next page using cursor from previous response
curl 'http://localhost:8080/users?filter[Status]=active&sort=-CreatedAt&limit=10&after=<next_cursor>'

# Offset pagination (opt-in via offset parameter)
curl 'http://localhost:8080/users?filter[Status]=active&sort=-CreatedAt&limit=10&offset=10&count=true'

# Response body:
# {"data": [...], "pagination": {"limit": 10, "offset": 10, "total_count": 47}}
```

## Request Body Size Limits

All JSON request bodies are limited to prevent denial-of-service via oversized payloads. The default limit is **1 MB** per request.

### Configuration

Set a custom limit per resource:

```go
router.RegisterRoutes[User](b, "/users",
    router.AllPublic(),
    router.WithMaxBodySize(1024),  // 1 KB limit
)
```

The limit applies to all JSON-consuming endpoints for the resource: Create, Update, Patch, Batch Create, Batch Update, Batch Patch, Batch Delete, Actions, and Endpoints.

Requests exceeding the limit receive `413 Request Entity Too Large`.

### Multipart Uploads

File upload endpoints using `multipart/form-data` are **not** affected by `WithMaxBodySize`. They default to a 32 MB limit. Use `WithMaxUploadSize` to configure per route:

```go
router.RegisterRoutes[Image](b, "/images",
    router.AsFileResource(),
    router.AllPublic(),
    router.WithMaxUploadSize(10 << 20), // 10 MB limit
)
```

## Error Responses

All error responses are returned as structured JSON with a consistent format:

```json
{"error": "not_found", "message": "Not Found"}
```

| HTTP Status | Error Code | Message |
|-------------|-----------|---------|
| 400 | `bad_request` | Bad Request |
| 400 | `validation_error` | Custom message from validator |
| 400 | `duplicate` | Bad Request |
| 400 | `invalid_reference` | Bad Request |
| 401 | `unauthorized` | Unauthorized |
| 403 | `forbidden` | Forbidden |
| 404 | `not_found` | Not Found |
| 504 | `request_timeout` | Gateway Timeout |
| 413 | `request_too_large` | Request Entity Too Large |
| 500 | `internal_error` | Internal Server Error |
| 501 | `not_implemented` | Not Implemented |
| 503 | `service_unavailable` | Service Unavailable |

The `error` field is a machine-readable code for programmatic error handling. The `message` field uses `http.StatusText()` — the standard HTTP status text for the response code. For validation errors, the `message` contains the custom message from your validator function. Error code constants are exported as `handler.ErrCodeBadRequest`, `handler.ErrCodeNotFound`, etc.

Client input that cannot be interpreted is a `400 bad_request`, never a 500: a malformed JSON body, an oversized body, or a malformed `?after=` / `?before=` cursor.

`handler.WriteError` is exported for use in custom middleware and handlers:

```go
handler.WriteError(w, http.StatusBadRequest, "bad_request", "custom error message")
```

## Multi-Registration

go-restgen supports registering the same model type at multiple routes with different configurations. This is useful when:
- You need different auth/ownership rules for the same resource at different endpoints
- A resource should appear both as a root resource and nested under a parent

### Same Model at Root and Nested

```go
// Item can be accessed at both /items (root) and /projects/{id}/items (nested)
type Item struct {
    bun.BaseModel `bun:"table:items"`
    ID            int    `bun:"id,pk,autoincrement" json:"id"`
    ProjectID     int    `bun:"project_id" json:"project_id"`
    Project       *Project `bun:"rel:belongs-to,join:project_id=id" json:"-"`
    Name          string `bun:"name" json:"name"`
}

b := router.NewBuilder(r)

// Root registration - public read, admin write
router.RegisterRoutes[Item](b, "/items",
    router.PublicReadOnly(),
    router.AllScoped("admin"),
)

// Nested registration - filtered by project with ownership
router.RegisterRoutes[Project](b, "/projects",
    router.AllWithOwnershipUnless([]string{"OwnerID"}, "admin"),
    func(b *router.Builder) {
        router.RegisterRoutes[Item](b, "/items",
            router.AllWithOwnershipUnless([]string{"OwnerID"}, "admin"),
        )
    },
)
```

### Different Ownership per Registration

```go
// Same Item model with different ownership rules per parent
router.RegisterRoutes[User](b, "/users",
    router.IsAuthenticated(),
    func(b *router.Builder) {
        // User's items - ownership filtered by user
        router.RegisterRoutes[Item](b, "/items",
            router.AllWithOwnershipUnless([]string{"OwnerID"}, "admin"),
        )
    },
)

router.RegisterRoutes[Project](b, "/projects",
    router.IsAuthenticated(),
    func(b *router.Builder) {
        // Project's items - different ownership, moderator bypass
        router.RegisterRoutes[Item](b, "/items",
            router.AllWithOwnershipUnless([]string{"OwnerID"}, "moderator"),
        )
    },
)
```

**How It Works:**
- Each registration creates independent metadata stored in request context
- Parent filtering is based on the URL path, not a global registry
- Ownership and auth configs are per-registration
- No conflicts between registrations of the same type

## Validation

go-restgen supports custom validation for create, update, and delete operations. Validation runs **after** authentication and authorization checks, ensuring validators only see authorized requests.

### Basic Usage

```go
router.RegisterRoutes[Task](b, "/tasks",
    router.AllPublic(),
    router.WithValidator(func(vc metadata.ValidationContext[Task]) error {
        switch vc.Operation {
        case metadata.OpCreate:
            if vc.New.Priority < 1 || vc.New.Priority > 5 {
                return errors.New("priority must be between 1 and 5")
            }
        case metadata.OpUpdate:
            // Access both old and new values for transition validation
            if vc.Old.Status == "completed" {
                return errors.New("cannot modify completed tasks")
            }
        case metadata.OpDelete:
            if vc.Old.Status == "completed" {
                return errors.New("cannot delete completed tasks")
            }
        }
        return nil
    }),
)
```

### ValidationContext

The validator receives a `ValidationContext[T]` with:

| Field | Type | Description |
|-------|------|-------------|
| `Operation` | `metadata.Operation` | One of `OpCreate`, `OpUpdate`, `OpDelete` |
| `New` | `*T` | The incoming item (nil for delete) |
| `Old` | `*T` | The existing item (nil for create) |
| `Ctx` | `context.Context` | Request context (contains AuthInfo, parent IDs, etc.) |

### State Machine Example

Validate status transitions using the old and new values:

```go
var validTransitions = map[string][]string{
    "pending":     {"in_progress", "cancelled"},
    "in_progress": {"completed", "cancelled"},
    "completed":   {},  // Final state
    "cancelled":   {},  // Final state
}

func isValidTransition(from, to string) bool {
    if from == to { return true }
    for _, allowed := range validTransitions[from] {
        if allowed == to { return true }
    }
    return false
}

router.WithValidator(func(vc metadata.ValidationContext[Task]) error {
    if vc.Operation == metadata.OpUpdate {
        if !isValidTransition(vc.Old.Status, vc.New.Status) {
            return fmt.Errorf("invalid transition from '%s' to '%s'",
                vc.Old.Status, vc.New.Status)
        }
    }
    return nil
})
```

### Error Handling

- Return an `error` to reject the operation with a 400 Bad Request
- The error message is returned to the client
- Return `nil` to allow the operation to proceed

**Important Notes:**
- Validators are **read-only** - they cannot modify the input
- Validators run **after** auth checks (so you know the request is authorized)
- For create operations, ownership fields are already set when the validator runs
- Validators should be fast (no database queries) as they run on every mutation

See the [validator example](./examples/validator) for a complete working example with state machine validation.

## Audit

go-restgen supports custom audit logging for create, update, and delete operations. Audit records are inserted within the same database transaction as the main operation, ensuring consistency.

### Basic Usage

```go
// Define your audit log model
type JobAuditLog struct {
    bun.BaseModel `bun:"table:job_audit_logs"`
    ID            int       `bun:"id,pk,autoincrement" json:"id"`
    JobID         int       `bun:"job_id,notnull" json:"job_id"`
    Operation     string    `bun:"operation,notnull" json:"operation"`
    OldData       string    `bun:"old_data" json:"old_data"`
    NewData       string    `bun:"new_data" json:"new_data"`
    CreatedAt     time.Time `bun:"created_at,notnull" json:"created_at"`
}

// Register routes with audit
router.RegisterRoutes[Job](b, "/jobs",
    router.AllPublic(),
    router.WithAudit(func(ac metadata.AuditContext[Job]) any {
        return &JobAuditLog{
            JobID:     ac.New.ID,  // or ac.Old.ID for delete
            Operation: string(ac.Operation),
            OldData:   toJSON(ac.Old),
            NewData:   toJSON(ac.New),
            CreatedAt: time.Now(),
        }
    }),
)
```

### AuditContext

The audit function receives an `AuditContext[T]` with:

| Field | Type | Description |
|-------|------|-------------|
| `Operation` | `metadata.Operation` | One of `OpCreate`, `OpUpdate`, `OpDelete` |
| `New` | `*T` | The item after operation (nil for delete) |
| `Old` | `*T` | The item before operation (nil for create) |
| `Ctx` | `context.Context` | Request context (contains AuthInfo, parent IDs, etc.) |

### How It Works

- **Transaction**: Audit insert runs in the same transaction as the main operation
- **Rollback**: If audit insert fails, the main operation is rolled back
- **Skip Audit**: Return `nil` from the audit function to skip audit for that operation
- **Flexible**: You define the audit model - can include user info, timestamps, JSON snapshots, etc.
- **Multiple rows**: Return `[]any` to insert several models in slice order, all in the same transaction

### Multiple Records per Operation

Return `[]any` when one operation needs more than one row written with it, such as an audit row plus a version snapshot. Rows are inserted in slice order. `nil` elements, including typed nil pointers, are skipped, so a conditionally built row can be included unconditionally. If any insert fails, everything rolls back together.

```go
router.WithAudit(func(ac metadata.AuditContext[Document]) any {
    var version *DocumentVersion
    if ac.Operation != metadata.OpDelete {
        version = &DocumentVersion{DocumentID: ac.New.ID, Body: ac.New.Body}
    }
    return []any{
        &DocumentAuditLog{DocumentID: docID(ac), Operation: string(ac.Operation)},
        version, // nil on delete, skipped
    }
})
```

A pointer to a typed slice, such as `&[]*JobAuditLog{...}`, is also accepted and is inserted as one multi-row insert, as Bun has always allowed. A bare slice is not a valid Bun model and fails the transaction, so use `[]any` for mixed rows and `&[]*T{}` for many rows of one type.

### Conditional Auditing

Skip audit for certain operations by returning `nil`:

```go
router.WithAudit(func(ac metadata.AuditContext[Job]) any {
    // Only audit status changes
    if ac.Operation == metadata.OpUpdate {
        if ac.Old.Status == ac.New.Status {
            return nil  // Skip audit - no status change
        }
    }

    return &JobAuditLog{
        JobID:     getJobID(ac),
        Operation: string(ac.Operation),
        OldStatus: getStatus(ac.Old),
        NewStatus: getStatus(ac.New),
    }
})
```

### Accessing User Info

Access the authenticated user from the context:

```go
router.WithAudit(func(ac metadata.AuditContext[Job]) any {
    // Get user ID from auth context
    var userID string
    if authInfo, ok := ac.Ctx.Value(router.AuthInfoKey).(*router.AuthInfo); ok {
        userID = authInfo.UserID
    }

    return &JobAuditLog{
        JobID:     ac.New.ID,
        Operation: string(ac.Operation),
        UserID:    userID,
        CreatedAt: time.Now(),
    }
})
```

See the [audit example](./examples/audit) for a complete working example.

## After-Commit Hooks

`WithAfterCommit` runs a function after a Create, Update, Patch, or Delete has been durably committed. Use it for side effects that must only ever observe committed data: starting a workflow, publishing an event, invalidating a cache. A custom handler cannot do this reliably on an RLS route, because the request transaction commits after the handler returns.

```go
router.RegisterRoutes[Order](b, "/orders",
    router.AllScoped("user"),
    router.WithAfterCommit(func(ac metadata.AfterCommitContext[Order]) error {
        if ac.Operation == metadata.OpUpdate && ac.Old.Status != ac.New.Status {
            return workflows.Start(ac.Ctx, "order-status-changed", ac.New.ID)
        }
        return nil
    }),
)
```

### AfterCommitContext

| Field | Type | Description |
|-------|------|-------------|
| `Operation` | `metadata.Operation` | One of `OpCreate`, `OpUpdate`, `OpPatch`, `OpDelete` |
| `New` | `*T` | The item after operation (nil for delete) |
| `Old` | `*T` | The item before operation (nil for create) |
| `Ctx` | `context.Context` | Derived request context, safe for datastore and service calls |

### How It Works

- **After commit, always**: the hook runs once per item, only after a successful write. Batch operations call it once per item after the whole batch commits.
- **Without RLS** it runs as soon as the datastore write has committed, before the response is written.
- **With RLS** (`WithTenantScope(field, true)`) the framework owns the request transaction, so the hook runs after that transaction commits, which is after the response has been written. See [After-Commit Hooks and RLS](#after-commit-hooks-and-rls) for the tenant scoping the hook receives.
- **Synchronous**: it runs in the request goroutine. A returned error or a panic is logged and cannot affect the committed operation or the response. Spawn a goroutine inside the hook if you want fire-and-forget.
- **Context**: `Ctx` keeps every request value (auth, tenant, parent IDs, metadata) but drops request cancellation, so a client disconnect after commit does not abort the hook. Calls made with `Ctx` see the committed state, including from `service.New[T]()`.

### Delivery Guarantee

At-most-once. If the process dies between the commit and the hook, the hook is lost. When the side effect must happen, write an outbox row from `WithAudit` in the same transaction and have a worker deliver it; the after-commit hook can then simply nudge that worker.

See the [audit example](./examples/audit) for a hook that records what it observed after each commit.

## Custom Handlers

go-restgen allows you to override the default CRUD behavior with custom handler functions while still benefiting from the framework's request parsing, authentication, error handling, and response formatting.

### Use Cases

- **Auto-set ownership**: Automatically set `owner_id` from authenticated user on create
- **Custom filtering**: Filter GetAll results based on the authenticated user
- **Custom validation**: Add business logic validation in the handler
- **Prevent operations**: Block certain operations (e.g., prevent deletion of audit logs)

### Custom Function Signatures

Each custom function receives the service, metadata, auth info, and parsed inputs:

```go
// CustomGetFunc - for GET /resource/{id}
type CustomGetFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,  // nil if not authenticated
    id string,
) (*T, error)

// CustomGetAllFunc - for GET /resource
// Query options are available via metadata.QueryOptionsFromContext(ctx) if needed.
type CustomGetAllFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
) ([]*T, int, map[string]float64, *metadata.CursorInfo, error)

// CustomCreateFunc - for POST /resource
// Includes file parameters for file resource support (nil for regular JSON requests).
type CustomCreateFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    item T,
    file io.Reader,
    fileMeta filestore.FileMetadata,
) (*T, error)

// CustomUpdateFunc - for PUT /resource/{id}
type CustomUpdateFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item T,
) (*T, error)

// CustomPatchFunc - for PATCH /resource/{id}
// Receives both the existing item (before patch) and the patched item (after JSON overlay).
type CustomPatchFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    existing *T,
    patched T,
) (*T, error)

// CustomDeleteFunc - for DELETE /resource/{id}
type CustomDeleteFunc[T any] func(
    ctx context.Context,
    svc *service.Common[T],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
) error
```

### Example: Auto-Set Owner on Create

```go
func customCreateTask(ctx context.Context, svc *service.Common[Task], meta *metadata.TypeMetadata, auth *metadata.AuthInfo, item Task, _ io.Reader, _ filestore.FileMetadata) (*Task, error) {
    if auth == nil {
        return nil, fmt.Errorf("not authenticated")
    }
    // Auto-set owner to current user
    item.OwnerID = auth.UserID
    return svc.Create(ctx, item)
}

router.RegisterRoutes[Task](b, "/tasks",
    router.IsAuthenticated(),
    router.WithCustomCreate(customCreateTask),
)
```

### Example: Filter GetAll by Owner

```go
func customGetMyTasks(ctx context.Context, svc *service.Common[Task], meta *metadata.TypeMetadata, auth *metadata.AuthInfo) ([]*Task, int, map[string]float64, *metadata.CursorInfo, error) {
    if auth == nil {
        return nil, 0, nil, nil, fmt.Errorf("not authenticated")
    }
    // Return only tasks owned by current user
    tasks := []*Task{}
    err := db.GetDB().NewSelect().Model(&tasks).Where("owner_id = ?", auth.UserID).Scan(ctx)
    return tasks, len(tasks), nil, nil, err
}

router.RegisterRoutes[Task](b, "/my-tasks",
    router.IsAuthenticated(),
    router.WithCustomGetAll(customGetMyTasks),
)
```

### Example: Prevent Deletion

```go
func customDeleteAuditLog(ctx context.Context, svc *service.Common[AuditLog], meta *metadata.TypeMetadata, auth *metadata.AuthInfo, id string) error {
    return fmt.Errorf("audit logs cannot be deleted")
}

router.RegisterRoutes[AuditLog](b, "/audit-logs",
    router.IsAuthenticated(),
    router.WithCustomDelete(customDeleteAuditLog),
)
```

### Combining Custom Handlers

You can mix custom handlers with standard behavior and other options:

```go
router.RegisterRoutes[Project](b, "/projects",
    router.IsAuthenticated(),
    router.WithCustomCreate(customCreateProject),  // Custom create
    router.WithFilters("Status", "Name"),          // Standard filtering
    func(b *router.Builder) {
        router.RegisterRoutes[Item](b, "/items",
            router.IsAuthenticated(),
            router.WithCustomUpdate(customUpdateItem),  // Custom update with validation
        )
    },
)
```

**Key Points:**
- Custom handlers receive the service (`svc`) so you can still use standard operations
- Auth info is passed explicitly - check for `nil` if the route allows unauthenticated access
- The framework handles JSON parsing, response encoding, and error formatting
- Custom handlers work with nested routes, auth configs, validators, and auditors

See the [custom handlers example](./examples/custom) for a complete working example.

## Action Endpoints

go-restgen supports custom action endpoints for operations beyond standard CRUD. Actions are custom operations on a single resource, like `POST /orders/{id}/cancel` or `POST /tasks/{id}/complete`.

### Defining Actions

Register actions using `WithAction()` when setting up routes:

```go
// Action handler signature
func cancelOrder(
    ctx context.Context,
    svc *service.Common[Order],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item *Order,      // Pre-fetched item (validates existence/ownership)
    payload []byte,   // Raw request body
) (*Order, error) {
    // Parse action-specific payload
    var req CancelRequest
    if err := json.Unmarshal(payload, &req); err != nil {
        return nil, err
    }

    // Perform action
    item.Status = "cancelled"
    item.CancelReason = req.Reason
    return svc.Update(ctx, id, *item)
}

// Register routes with actions
router.RegisterRoutes[Order](b, "/orders",
    router.AllPublic(),
    router.WithAction("cancel", cancelOrder, router.AuthConfig{
        Scopes: []string{"user"},
    }),
    router.WithAction("refund", refundOrder, router.AuthConfig{
        Scopes: []string{"admin"},
    }),
)
```

### How Actions Work

1. **Framework fetches the item first** - Validates existence, parent chain, and ownership
2. **Raw payload passed to handler** - Decode into action-specific struct as needed
3. **Return updated item or nil** - Returns 200 + JSON or 204 No Content

### Auth Per Action

Each action has its own auth configuration. Actions are **blocked by default** if no auth is provided:

```go
// Different auth per action
router.WithAction("cancel", cancelOrder, router.AuthConfig{
    Scopes: []string{"user"},
    Ownership: &router.OwnershipConfig{
        Fields:       []string{"OwnerID"},
        BypassScopes: []string{"admin"},
    },
}),
router.WithAction("approve", approveOrder, router.AuthConfig{
    Scopes: []string{"manager", "admin"},
}),
```

### Generated Endpoints

```
POST /orders/{id}/cancel   → cancelOrder handler
POST /orders/{id}/refund   → refundOrder handler
POST /orders/{id}/approve  → approveOrder handler
```

### Response Handling

| Handler Returns | HTTP Response |
|----------------|---------------|
| `(*T, nil)` | 200 OK + JSON body |
| `(nil, nil)` | 204 No Content |
| `(_, error)` | Error response (400, 404, 500, etc.) |

## Custom Endpoints (Anything Funcs)

go-restgen supports fully custom endpoints that go beyond CRUD and actions. Unlike actions (which are always POST and return `*T`), custom endpoints support **any HTTP method** and can return **any type** with an explicit status code. There are also SSE (Server-Sent Events) variants for streaming.

### Item-Level Endpoints (`WithEndpoint`)

Item-level endpoints are mounted at `METHOD /resource/{id}/{name}`. The framework pre-fetches the item (validating existence, parent chain, and ownership), then passes it to your handler.

```go
// Handler signature: receives the pre-fetched item, returns any type + status code
func getWorkflowStatus(
    ctx context.Context,
    svc *service.Common[Order],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item *Order,
    payload []byte,
) (any, int, error) {
    return &WorkflowStatus{
        OrderID: id,
        State:   item.Status,
    }, http.StatusOK, nil
}

router.RegisterRoutes[Order](b, "/orders",
    router.AllPublic(),
    router.WithEndpoint("GET", "wf-status", getWorkflowStatus, router.AuthConfig{
        Scopes: []string{router.ScopePublic},
    }),
    router.WithEndpoint("POST", "pay", processPayment, router.AuthConfig{
        Scopes: []string{"user"},
    }),
)
```

Generated endpoints:
```
GET  /orders/{id}/wf-status  → getWorkflowStatus handler
POST /orders/{id}/pay        → processPayment handler
```

### Root-Level Endpoints (`RegisterRootEndpoint`)

Root endpoints have no parent model — they receive the raw `*http.Request` for maximum flexibility. Registered directly on the builder, not inside `RegisterRoutes`.

```go
// Handler signature: raw request access, returns any type + status code
func getSystemInfo(
    ctx context.Context,
    auth *metadata.AuthInfo,
    r *http.Request,
) (any, int, error) {
    return &SystemInfo{Version: "1.0.0"}, http.StatusOK, nil
}

router.RegisterRootEndpoint(b, "GET", "/system/info", getSystemInfo, router.AllPublic())
router.RegisterRootEndpoint(b, "POST", "/webhooks/notify", handleWebhook, router.AllScoped("admin"))
```

### Custom Responses (`handler.Responder`)

Endpoint and root endpoint results are encoded as JSON. To return anything else — a file, CSV, an image, a redirect, a stream — return a value implementing `handler.Responder`. It is given the response writer and sets its own headers, status, and body:

```go
type Responder interface {
    WriteResponse(w http.ResponseWriter) error
}
```

```go
type csvResponse struct {
    filename string
    rows     [][]string
}

func (c csvResponse) WriteResponse(w http.ResponseWriter) error {
    w.Header().Set("Content-Type", "text/csv")
    w.Header().Set("Content-Disposition", `attachment; filename="`+c.filename+`"`)
    w.WriteHeader(http.StatusOK)
    return csv.NewWriter(w).WriteAll(c.rows)
}

func getReceipt(ctx context.Context, svc *service.Common[Order], meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo, id string, item *Order, payload []byte) (any, int, error) {
    return csvResponse{filename: "order-" + id + ".csv", rows: receiptRows(item)}, 0, nil
}

router.RegisterRoutes[Order](b, "/orders",
    router.AllPublic(),
    router.WithEndpoint("GET", "receipt", getReceipt, router.AllPublic()),
)
```

- The item is fetched, scoped, and authorized before the handler runs, exactly as for JSON results.
- An error returned by the handler is the normal JSON error response: nothing has been written yet.
- The status code returned alongside a `Responder` is not used; it sets its own.
- An error from `WriteResponse` is logged. By then the response may be partly written, so do work that can fail (rendering, queries) before returning the `Responder`, or write to a buffer first.
- A nil pointer `Responder` returns `500`.

### Item-Level SSE (`WithSSE`)

SSE endpoints stream events to the client. The framework handles all SSE protocol details (headers, event formatting, flushing, client disconnect). Always registered as GET.

```go
// Handler signature: write SSEEvent structs to the channel, return when done
func streamOrderEvents(
    ctx context.Context,
    svc *service.Common[Order],
    meta *metadata.TypeMetadata,
    auth *metadata.AuthInfo,
    id string,
    item *Order,
    events chan<- handler.SSEEvent,
) error {
    events <- handler.SSEEvent{
        Event: "status",
        Data:  map[string]string{"order_id": id, "state": item.Status},
        ID:    "1",
    }
    return nil
}

router.RegisterRoutes[Order](b, "/orders",
    router.AllPublic(),
    router.WithSSE("events", streamOrderEvents, router.AuthConfig{
        Scopes: []string{router.ScopePublic},
    }),
)
```

Generated endpoint: `GET /orders/{id}/events`

When the client disconnects, the framework cancels `ctx` and keeps draining the `events` channel until your function returns, so a producer that sends without checking `ctx.Done()` finishes its sends and exits instead of blocking forever. A long-lived producer should still watch `ctx.Done()` so it stops doing work once nobody is listening.

### Root-Level SSE (`RegisterRootSSE`)

Root SSE endpoints have no parent model. Always registered as GET.

```go
func streamSystemEvents(
    ctx context.Context,
    auth *metadata.AuthInfo,
    r *http.Request,
    events chan<- handler.SSEEvent,
) error {
    events <- handler.SSEEvent{
        Event: "heartbeat",
        Data:  map[string]string{"status": "ok"},
    }
    return nil
}

router.RegisterRootSSE(b, "/events/system", streamSystemEvents, router.AllPublic())
```

### SSEEvent

The `handler.SSEEvent` struct controls the event format:

| Field | Type | Description |
|-------|------|-------------|
| `Event` | `string` | Event type (omitted if empty) |
| `Data` | `any` | Event data, JSON-encoded by the framework |
| `ID` | `string` | Event ID (omitted if empty) |

### Response Handling

| Handler Returns | HTTP Response |
|----------------|---------------|
| `(result, statusCode, nil)` | Status code + JSON body |
| `(result, 0, nil)` | 200 OK + JSON body (0 defaults to 200) |
| `(nil, _, nil)` | 204 No Content |
| `(_, _, error)` | Error response (400, 404, 500, etc.) |

### Auth Per Endpoint

Each endpoint and SSE stream has its own auth configuration, independent of the parent route's CRUD auth:

```go
router.RegisterRoutes[Order](b, "/orders",
    router.AllPublic(),  // CRUD is public
    router.WithEndpoint("GET", "wf-status", getWorkflowStatus, router.AuthConfig{
        Scopes: []string{router.ScopePublic},
    }),
    router.WithEndpoint("POST", "pay", processPayment, router.AuthConfig{
        Scopes: []string{"user"},
        Ownership: &router.OwnershipConfig{
            Fields:       []string{"CustomerID"},
            BypassScopes: []string{"admin"},
        },
    }),
    router.WithSSE("events", streamOrderEvents, router.AuthConfig{
        Scopes: []string{router.ScopeAuthOnly},
    }),
)
```

See the [anything funcs example](./examples/anything) for a complete working example with all four endpoint types.

## Partial Updates (PATCH)

go-restgen supports `PATCH` for partial updates. Unlike `PUT` which requires the complete resource body, `PATCH` only requires the fields you want to change. Omitted fields are preserved.

### How It Works

1. The framework fetches the existing item from the database
2. Clones it (`patched := *existing`)
3. Overlays your request body onto the clone via `json.Unmarshal`
4. Saves the merged result

```bash
# Only update the title — email, name, etc. are preserved
PATCH /users/1
Content-Type: application/json

{"title": "New Title"}

# Response: 200 OK
{"id": 1, "title": "New Title", "email": "original@example.com", ...}
```

### PATCH is Included in MethodAll

`router.AllPublic()`, `router.AllScoped()`, and `router.MethodAll` all include PATCH automatically. No extra configuration needed.

To configure PATCH auth separately from PUT:

```go
router.RegisterRoutes[Post](b, "/posts",
    router.AuthConfig{
        Methods: []string{router.MethodPut},
        Scopes:  []string{"admin"},  // Only admins can full-replace
    },
    router.AuthConfig{
        Methods: []string{router.MethodPatch},
        Scopes:  []string{"user"},  // Regular users can partial-update
    },
)
```

### Custom Patch Handler

The custom patch handler receives both the existing and patched items, allowing comparison:

```go
router.WithCustomPatch(func(
    ctx context.Context, svc *service.Common[Post],
    meta *metadata.TypeMetadata, auth *metadata.AuthInfo,
    id string, existing *Post, patched Post,
) (*Post, error) {
    // Compare existing vs patched to detect what changed
    if existing.Status != patched.Status {
        // Status changed — apply business logic
    }
    return svc.Patch(ctx, id, patched)
})
```

On a nested single route such as `/posts/{id}/author`, `id` is the parent's ID. The framework does not write it into the child's primary key, so a custom update or patch handler receives the author as sent (patch: as fetched) and should call `svc.UpdateByParentRelation` or `svc.PatchByParentRelation` to resolve the child.

### Validators Distinguish PATCH from PUT

Custom validators receive `metadata.OpPatch` for PATCH requests and `metadata.OpUpdate` for PUT, so you can enforce different rules:

```go
router.WithValidator(func(vc metadata.ValidationContext[Post]) error {
    if vc.Operation == metadata.OpPatch {
        // Relaxed validation for partial updates
    }
    return nil
})
```

### Parent-Only Scope

Both PUT and PATCH only affect the parent resource's own fields. Child relations (e.g., `Posts` on a `Blog`) are managed through their own endpoints. Sending child data in a PUT or PATCH body has no effect — use the child's dedicated CRUD endpoints instead.

## Batch Operations

go-restgen supports batch create, update, patch, and delete operations via `/resource/batch` endpoints. Batch operations run in a transaction for all-or-nothing semantics.

### Enabling Batch Operations

Use `AllScopedWithBatch()` or `AllPublicWithBatch()` to enable batch endpoints:

```go
// All operations including batch require admin scope
router.RegisterRoutes[Post](b, "/posts",
    router.AllScopedWithBatch("admin"),
    router.WithBatchLimit(100),  // Optional: limit batch size
)

// Or: public single ops, admin-only batch
router.RegisterRoutes[Post](b, "/posts",
    router.AllPublic(),
    router.AuthConfig{
        Methods: []string{router.MethodBatchCreate, router.MethodBatchUpdate, router.MethodBatchPatch, router.MethodBatchDelete},
        Scopes:  []string{"admin"},
    },
)
```

**Important**: `MethodAll` does NOT include batch methods (safe default). Use `MethodAllWithBatch` or specific batch methods.

### Generated Endpoints

```
POST   /posts/batch  → Batch create
PUT    /posts/batch  → Batch update
PATCH  /posts/batch  → Batch patch (partial update)
DELETE /posts/batch  → Batch delete
```

### Batch Create

```bash
POST /posts/batch
Content-Type: application/json

[
    {"title": "Post 1", "content": "..."},
    {"title": "Post 2", "content": "..."},
    {"title": "Post 3", "content": "..."}
]

# Response: 201 Created
[
    {"id": 1, "title": "Post 1", ...},
    {"id": 2, "title": "Post 2", ...},
    {"id": 3, "title": "Post 3", ...}
]
```

### Batch Update

```bash
PUT /posts/batch
Content-Type: application/json

[
    {"id": 1, "title": "Updated Post 1", "content": "..."},
    {"id": 2, "title": "Updated Post 2", "content": "..."}
]

# Response: 200 OK
[
    {"id": 1, "title": "Updated Post 1", ...},
    {"id": 2, "title": "Updated Post 2", ...}
]
```

### Batch Patch (Partial Update)

```bash
PATCH /posts/batch
Content-Type: application/json

[
    {"id": 1, "title": "Updated Title Only"},
    {"id": 2, "content": "Updated Content Only"}
]

# Response: 200 OK
# Each item is fetched, the request body is overlaid onto a clone,
# and the merged item is saved. Only the fields you send are changed.
[
    {"id": 1, "title": "Updated Title Only", "content": "original content", ...},
    {"id": 2, "title": "Original Title", "content": "Updated Content Only", ...}
]
```

### Batch Delete

```bash
DELETE /posts/batch
Content-Type: application/json

[{"id": 1}, {"id": 2}, {"id": 3}]

# Response: 204 No Content
```

### Batch Limit

Optionally limit batch size to prevent abuse:

```go
router.RegisterRoutes[Post](b, "/posts",
    router.AllScopedWithBatch("admin"),
    router.WithBatchLimit(100),  // Max 100 items per batch
)
```

Exceeding the limit returns 400 Bad Request.

### Transaction Semantics

- **All-or-nothing**: If any item fails, the entire batch is rolled back
- **Existing rows fetched once, inside the transaction**: Update, patch, and delete load every existing row in a single query within the write transaction, so there is no window between the checks and the writes
- **Ownership validated per-item**: Each item is checked individually
- **Validation runs per-item**: Custom validators are invoked for each item, with both `Old` and `New` populated for update and patch
- **Audit runs per-item**: Audit records are created for each item in the same transaction

Custom batch handlers can fetch existing rows the same way with `svc.GetMany(ctx, ids)`, which applies the same parent, ownership, and tenant scoping as `Get` and returns rows in the order of the IDs.

### Custom Batch Handlers

Override default batch behavior with custom handlers:

```go
router.RegisterRoutes[Post](b, "/posts",
    router.AllScopedWithBatch("admin"),
    router.WithCustomBatchCreate(func(ctx context.Context, svc *service.Common[Post], meta *metadata.TypeMetadata, auth *metadata.AuthInfo, items []Post) ([]*Post, error) {
        // Custom batch create logic
        for i := range items {
            items[i].CreatedBy = auth.UserID
        }
        return svc.BatchCreate(ctx, items)
    }),
)
```

### File Resources

Batch operations have special handling for file resources:
- **Batch DELETE works** - Legitimate use case for bulk cleanup
- **Batch CREATE returns 501** - File uploads require multipart form
- **Batch UPDATE returns 501** - File resources don't support update
- **Batch PATCH returns 501** - File resources don't support patch

### Method Constants

```go
router.MethodBatchCreate    // "BATCH_CREATE"
router.MethodBatchUpdate    // "BATCH_UPDATE"
router.MethodBatchPatch     // "BATCH_PATCH"
router.MethodBatchDelete    // "BATCH_DELETE"
router.MethodAllWithBatch   // Expands to all methods including batch
```

### Helper Functions

```go
// Includes batch methods
router.AllPublicWithBatch()              // All methods public including batch
router.AllScopedWithBatch("admin")       // All methods require scope including batch

// Does NOT include batch (existing helpers unchanged)
router.AllPublic()                       // All standard methods public
router.AllScoped("admin")                // All standard methods require scope
```

## File Resources

go-restgen supports file upload and download with pluggable storage backends. Files are stored in external storage (local filesystem, S3, etc.) while metadata is stored in the database.

### Features

- **Multipart form upload** - Standard form-based file uploads with optional metadata
- **Pluggable storage** - Implement `filestore.FileStorage` for any backend
- **Two download modes**:
  - **Proxy mode**: Files stream through your server (full auth control on downloads)
  - **Signed URL mode**: Clients download directly from storage (scalable, CDN-friendly)
- **Automatic metadata handling** - Filename, content type, and size tracked automatically

### Defining a File Resource

Embed `filestore.FileFields` in your model to make it a file resource:

```go
import "github.com/sjgoldie/go-restgen/filestore"

type Image struct {
    bun.BaseModel `bun:"table:images"`
    ID            int       `bun:"id,pk,autoincrement" json:"id"`
    PostID        int       `bun:"post_id,notnull" json:"post_id"`
    Post          *Post     `bun:"rel:belongs-to,join:post_id=id" json:"-"`
    filestore.FileFields    // Embeds StorageKey, Filename, ContentType, Size
    AltText       string    `bun:"alt_text" json:"alt_text,omitempty"`
    CreatedAt     time.Time `bun:"created_at,notnull" json:"created_at"`
}
```

`FileFields` embeds these fields:
- `StorageKey` - Internal key for locating the file in storage (not exposed in JSON)
- `Filename` - Original filename from upload
- `ContentType` - MIME type of the file
- `Size` - File size in bytes

### Implementing Storage

Implement the `filestore.FileStorage` interface:

```go
type FileStorage interface {
    Store(ctx context.Context, r io.Reader, meta FileMetadata) (key string, err error)
    Retrieve(ctx context.Context, key string) (io.ReadCloser, FileMetadata, error)
    Delete(ctx context.Context, key string) error
    GenerateSignedURL(ctx context.Context, key string) (string, error)
}
```

#### GenerateSignedURL Controls Download Mode

The `GenerateSignedURL` method determines how files are downloaded:

- **Return a URL** → Signed URL mode: Clients download directly from storage
- **Return empty string `""`** → Proxy mode: Files stream through your server via `/download` endpoint

This design gives you full control per-storage-implementation, and even per-file if needed.

**Proxy mode implementation** (downloads through your server):

```go
func (s *LocalStorage) GenerateSignedURL(ctx context.Context, key string) (string, error) {
    return "", nil  // Empty string = proxy mode
}
```

**Signed URL mode implementation** (direct download from storage):

```go
func (s *LocalStorage) GenerateSignedURL(ctx context.Context, key string) (string, error) {
    return s.urlPrefix + "/" + key, nil  // URL = signed URL mode
}
```

#### Complete Example

```go
type LocalStorage struct {
    basePath  string
    urlPrefix string  // Set for signed URL mode, empty for proxy mode
}

func (s *LocalStorage) Store(ctx context.Context, r io.Reader, meta filestore.FileMetadata) (string, error) {
    key := uuid.New().String()
    filePath := filepath.Join(s.basePath, key)
    f, err := os.Create(filePath)
    if err != nil {
        return "", err
    }
    defer f.Close()
    _, err = io.Copy(f, r)
    return key, err
}

func (s *LocalStorage) Retrieve(ctx context.Context, key string) (io.ReadCloser, filestore.FileMetadata, error) {
    f, err := os.Open(filepath.Join(s.basePath, key))
    if err != nil {
        return nil, filestore.FileMetadata{}, err
    }
    stat, _ := f.Stat()
    return f, filestore.FileMetadata{Size: stat.Size()}, nil
}

func (s *LocalStorage) Delete(ctx context.Context, key string) error {
    return os.Remove(filepath.Join(s.basePath, key))
}

func (s *LocalStorage) GenerateSignedURL(ctx context.Context, key string) (string, error) {
    if s.urlPrefix == "" {
        return "", nil  // Proxy mode
    }
    return s.urlPrefix + "/" + key, nil  // Signed URL mode
}
```

### Registering File Routes

Initialize file storage (global singleton like datastore), then use `AsFileResource()` option with `RegisterRoutes`:

```go
// Create your storage implementation (this is YOUR code, not the framework)
storage := &MyS3Storage{bucket: "my-bucket", client: s3Client}

// Initialize file storage globally (like datastore)
if err := filestore.Initialize(storage); err != nil {
    log.Fatal(err)
}

// Register parent with nested file resource
b := router.NewBuilder(r)
router.RegisterRoutes[Post](b, "/posts",
    router.AllPublic(),
    func(b *router.Builder) {
        router.RegisterRoutes[Image](b, "/images",
            router.AsFileResource(),  // Mark as file resource
            router.AllPublic(),
            router.WithFilters("Filename", "ContentType"),
            router.WithSorts("Filename", "CreatedAt"),
        )
    },
)
```

### Generated Endpoints

**Proxy mode** generates:
- `POST /posts/{id}/images` - Upload file (multipart form)
- `GET /posts/{id}/images` - List files
- `GET /posts/{id}/images/{id}` - Get file metadata
- `GET /posts/{id}/images/{id}/download` - Download file (streams through server)
- `DELETE /posts/{id}/images/{id}` - Delete file

**Signed URL mode** generates the same endpoints. The `/download` endpoint redirects (307) to the signed URL instead of streaming.

### Uploading Files

Upload using multipart form with a `file` field and optional `metadata` JSON field:

```bash
curl -X POST http://localhost:8080/posts/1/images \
  -F "file=@photo.jpg" \
  -F 'metadata={"alt_text":"A beautiful photo"}'
```

Response includes file metadata:

```json
{
    "id": 1,
    "post_id": 1,
    "filename": "photo.jpg",
    "content_type": "image/jpeg",
    "size": 12345,
    "alt_text": "A beautiful photo",
    "created_at": "2025-01-01T00:00:00Z"
}
```

To download the file, use the `/download` endpoint (proxy mode) or get a redirect to the signed URL.

### Proxy vs Signed URL Mode

The mode is determined by your `GenerateSignedURL` implementation:

| Feature | Proxy Mode (`return ""`) | Signed URL Mode (`return url`) |
|---------|--------------------------|--------------------------------|
| Download endpoint | `/resource/{id}/download` streams file | `/resource/{id}/download` redirects (307) to signed URL |
| Server load | All downloads through server | Minimal (only metadata + redirect) |
| Auth on download | Full control | URL is the auth (time-limited in production) |
| Best for | Small files, strict auth | Large files, CDN, S3/Minio |

### S3/Minio Integration

For production use with S3 or Minio:

```go
func (s *S3Storage) Store(ctx context.Context, r io.Reader, meta filestore.FileMetadata) (string, error) {
    key := uuid.New().String()
    _, err := s.client.PutObject(ctx, &s3.PutObjectInput{
        Bucket:      &s.bucket,
        Key:         &key,
        Body:        r,
        ContentType: &meta.ContentType,
    })
    return key, err
}

func (s *S3Storage) GenerateSignedURL(ctx context.Context, key string) (string, error) {
    presignClient := s3.NewPresignClient(s.client)
    req, err := presignClient.PresignGetObject(ctx, &s3.GetObjectInput{
        Bucket: &s.bucket,
        Key:    &key,
    }, s3.WithPresignExpires(15*time.Minute))
    return req.URL, err
}
```

See the [files_proxy example](./examples/files_proxy) and [files_signed example](./examples/files_signed) for complete working implementations.

## Architecture

go-restgen follows a clean layered architecture:

```
Handler Layer (HTTP)
    ↓
Service Layer (Business Logic)
    ↓
Datastore Layer (Database Operations)
    ↓
Database (PostgreSQL / SQL Server / SQLite via Bun ORM)
```

### Packages

- **`router`** - Route registration, auth middleware, query config helpers
- **`handler`** - HTTP handlers for CRUD, batch, action, and file operations
- **`service`** - Business logic and CRUD services
- **`datastore`** - Generic database operations with filtering, sorting, pagination
- **`metadata`** - Type metadata, validation context, audit context
- **`errors`** - Domain error types (ErrNotFound, ErrDuplicate, etc.)
- **`filestore`** - File storage interface and FileFields embed
- **`metrics`** - Optional OTEL metrics middleware

## Custom Database Implementation

You can add support for other databases by implementing the `datastore.Store` interface:

```go
type Store interface {
    GetDB() *bun.DB
    GetTimeout() time.Duration
    IlikeOp() string // SQL operator for case-insensitive LIKE ("ILIKE" on PostgreSQL, "LIKE" on SQL Server and SQLite)

    // Maps the driver's unique and foreign-key violations to errors.ErrDuplicate
    // and errors.ErrInvalidReference; returns any other error unchanged.
    TranslateError(err error) error

    // Begins a transaction scoped to the tenant for row-level security.
    // Return datastore.ErrRLSNotSupported if the database has none.
    BeginTenantTx(ctx context.Context, tenantID string) (TenantTx, error)

    Cleanup()
}
```

Example:

```go
type MySQL struct {
    db    *bun.DB
    sqlDB *sql.DB
}

func (s *MySQL) GetDB() *bun.DB {
    return s.db
}

func (s *MySQL) GetTimeout() time.Duration {
    return 5 * time.Second
}

func (s *MySQL) IlikeOp() string {
    return "LIKE" // MySQL LIKE is case-insensitive under the default collations
}

func (s *MySQL) TranslateError(err error) error {
    var myErr *mysql.MySQLError
    if errors.As(err, &myErr) {
        switch myErr.Number {
        case 1062:
            return apperrors.ErrDuplicate
        case 1451, 1452:
            return apperrors.ErrInvalidReference
        }
    }
    return err
}

func (s *MySQL) BeginTenantTx(ctx context.Context, tenantID string) (datastore.TenantTx, error) {
    return datastore.TenantTx{}, datastore.ErrRLSNotSupported
}

func (s *MySQL) Cleanup() {
    s.db.Close()
    s.sqlDB.Close()
}
```

## Advanced Usage

### Observability (Logging, Tracing, Metrics)

go-restgen is designed to work with OpenTelemetry (OTEL) for comprehensive observability.

#### Logging

All logging uses context-aware `slog` methods (`slog.ErrorContext`, `slog.WarnContext`, etc.) which propagate trace IDs when OTEL is configured. Log levels are:

| Level | Purpose | Examples |
|-------|---------|----------|
| Error | Server failures needing attention | DB errors, service failures |
| Warn | Recoverable issues | Auth rejections, validation failures, cleanup errors |
| Debug | Client errors (already returning 4xx) | Bad JSON, missing parameters |

Configure logging in your application:

```go
import (
    "log/slog"
    "os"
)

func main() {
    // Configure log level (Error, Warn, Info, Debug)
    logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
        Level: slog.LevelWarn,
    }))
    slog.SetDefault(logger)

    // For OTEL trace propagation, use a bridge like slog-otel:
    // logger := slogmulti.Fanout(
    //     slog.NewTextHandler(os.Stderr, nil),
    //     otelslog.NewHandler(otelslog.HandlerConfig{}),
    // )
}
```

#### Tracing

go-restgen is OTEL-ready but doesn't include tracing itself. Add tracing via middleware and Bun hooks:

| Component | How to Add | What You Get |
|-----------|------------|--------------|
| HTTP requests | Use `otelchi` middleware | Request spans with method, path, status |
| Database queries | Use `bunotel.NewQueryHook()` | DB spans with query details |
| Trace context in logs | Configure slog with OTEL bridge | trace_id/span_id in log entries |

```go
import (
    "github.com/riandyrn/otelchi"
    "github.com/uptrace/bun/extra/bunotel"
)

func main() {
    r := chi.NewRouter()

    // Add OTEL tracing middleware
    r.Use(otelchi.Middleware("my-service"))

    // Add Bun query tracing
    db.AddQueryHook(bunotel.NewQueryHook())
}
```

#### Metrics

go-restgen includes optional metrics middleware that records request duration and count:

```go
import "github.com/sjgoldie/go-restgen/metrics"

func main() {
    // Initialize with your meter provider (or nil for global)
    if err := metrics.Initialize(meterProvider); err != nil {
        log.Fatal(err)
    }

    r := chi.NewRouter()
    r.Use(metrics.Middleware())
}
```

**Recorded metrics:**

| Metric | Type | Attributes | Description |
|--------|------|------------|-------------|
| `restgen.request.duration` | Histogram | resource, method, status | Request duration in ms |
| `restgen.request.count` | Counter | resource, method, status | Total request count |

The `resource` attribute uses the go-restgen type name (e.g., "Post", "User") when available, falling back to the URL path.

**Use case:** Track slow endpoints and error rates per resource type.

```go
// Custom metric recording for actions or custom handlers
metrics.RecordCustom(ctx, "Order", "cancel", 200, 45.2)
```

If OTEL is not configured, metrics are no-ops with negligible overhead.

**Direct access to metric instruments** (for testing or custom dashboards):

```go
histogram := metrics.GetRequestDuration()  // metric.Float64Histogram
counter := metrics.GetRequestCount()       // metric.Int64Counter
```

### Mix with Custom Handlers

```go
// Register standard CRUD
b := router.NewBuilder(r)
router.RegisterRoutes[User](b, "/users", router.AllPublic())

// Add custom endpoints
r.Post("/users/bulk", bulkCreateHandler)
r.Get("/users/search", searchUsersHandler)
```

### Direct Access to Services

```go
import (
    "github.com/sjgoldie/go-restgen/handler"
    "github.com/sjgoldie/go-restgen/service"
)

func myCustomHandler(w http.ResponseWriter, r *http.Request) {
    svc, err := service.New[User]()
    if err != nil {
        handler.WriteError(w, http.StatusInternalServerError, handler.ErrCodeInternalError, http.StatusText(http.StatusInternalServerError))
        return
    }

    users, _, _, _, err := svc.GetAll(r.Context())
    // ... handle response
}
```

## Examples

See the [`examples/`](./examples) directory for complete working examples:

- **[Simple CRUD](./examples/simple)** - Basic CRUD operations with SQLite
- **[Nested Routes](./examples/nested_routes)** - 3-level nesting (Users → Posts → Comments) with automatic parent validation
- **[UUID Primary Keys](./examples/uuid_pk)** - Using UUID primary keys instead of auto-increment integers
- **[Authentication & Authorization](./examples/auth)** - Comprehensive auth patterns including scopes, ownership, admin bypass, and multi-ownership
- **[Validation](./examples/validator)** - Business rule validation with state machine transitions
- **[Audit](./examples/audit)** - Audit logging with transactional consistency
- **[Query Parameters](./examples/query)** - Comprehensive filtering, sorting, pagination, and sum aggregation
- **[Relations](./examples/relations)** - Loading related resources via `?include=` with auth
- **[File Upload (Proxy)](./examples/files_proxy)** - File upload/download with proxy mode (files stream through server)
- **[File Upload (Signed URL)](./examples/files_signed)** - File upload/download with signed URL mode (direct to storage)
- **[Action Endpoints](./examples/actions)** - Custom actions on resources (cancel, complete)
- **[Custom Endpoints / Anything Funcs](./examples/anything)** - Custom endpoints with any HTTP method and return type, plus SSE streaming
- **[Batch Operations](./examples/batch)** - Bulk create, update, and delete operations
- **[Custom Handlers](./examples/custom)** - Override default CRUD behavior with custom handler functions
- **[Custom Join Columns](./examples/custom_join)** - Non-FK relationships using `WithJoinOn` for shared attribute joins
- **[Multi-Tenant](./examples/tenant)** - Multi-tenant data isolation with organizations, tenant-scoped projects, child task inheritance, and cross-tenant security tests
- **[Scoped Roles and Sharing](./examples/scoped)** - Scopes granted within regions, inherited by child routes, per-relation access, a scoped ownership bypass, and project sharing with viewer and editor levels

All examples include comprehensive Bruno API tests. See [`bruno/README.md`](./bruno/README.md) for details.

## Testing

go-restgen uses SQLite in-memory databases for fast, isolated tests:

```go
import (
    "context"
    "testing"
    "github.com/sjgoldie/go-restgen/datastore"
    "github.com/sjgoldie/go-restgen/service"
)

func TestMyHandler(t *testing.T) {
    // Create in-memory test database
    db, err := datastore.NewSQLite(":memory:")
    if err != nil {
        t.Fatal(err)
    }

    // Initialize datastore
    if err := datastore.Initialize(db); err != nil {
        t.Fatal(err)
    }
    defer datastore.Cleanup()

    // Create test tables
    _, err = db.GetDB().NewCreateTable().Model((*User)(nil)).IfNotExists().Exec(context.Background())
    if err != nil {
        t.Fatal(err)
    }

    // Get service and test
    svc, err := service.New[User]()
    // ... your tests
}
```

Run tests (excluding examples):

```bash
go test ./metadata ./datastore ./router ./service ./handler ./errors ./filestore ./metrics -coverprofile=/tmp/coverage.out
go tool cover -func=/tmp/coverage.out
```

For end-to-end API testing, see the [Bruno tests](./bruno/README.md) with 434 API tests across 17 example applications.

You can override the default port (8080) using the `PORT` environment variable:

```bash
PORT=9090 ./scripts/run-bruno-tests.sh all
```

## Dependencies

go-restgen builds on these excellent projects:

- [chi](https://github.com/go-chi/chi) - Lightweight HTTP router (MIT)
- [bun](https://github.com/uptrace/bun) - SQL-first ORM (BSD-2-Clause)

## Roadmap

- [x] SQLite support
- [x] SQL Server support, including row-level security
- [x] Nested resource support with automatic parent validation
- [x] Multi-registration support (same model at different routes with different configs)
- [x] Query parameter filtering and sorting
- [x] Cursor-based pagination (default) with offset pagination opt-in
- [x] Custom validation for business rules
- [x] Transactional audit logging
- [x] UUID primary key support
- [x] Relation includes via `?include=` with auth enforcement
- [x] Single routes for belongs-to relations (`AsSingleRoute`)
- [x] Current user routes (`AsCurrentUser`, `AsCurrentUserExternal`)
- [x] File upload/download with pluggable storage (proxy and signed URL modes)
- [x] Action endpoints for custom operations (`POST /resource/{id}/action`)
- [x] Batch operations for bulk create/update/patch/delete (`/resource/batch`)
- [x] PATCH endpoint for partial updates (field-level, no deep patch)
- [x] Custom join columns via `WithJoinOn` for non-FK relationships
- [x] Multi-tenant data isolation with `WithTenantScope` and `IsTenantTable`
- [x] Scoped roles with `WithPartition` and `AuthInfo.Grants`
- [x] Row sharing with `ShareConfig`
- [x] Child relation filters (`exists`, `count_*`) and `include_count` for relation counts
- [ ] MySQL support
- [ ] OpenAPI/Swagger generation
- [ ] Standalone examples (separate go.mod per example to avoid polluting main module)

## Contributing

We welcome contributions! See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

### Quick Start for Contributors

```bash
# Clone and setup
git clone https://github.com/sjgoldie/go-restgen.git
cd go-restgen
./scripts/setup-hooks.sh

# Run tests
go test ./metadata ./datastore ./router ./service ./handler ./errors ./filestore ./metrics

# Run linting
golangci-lint run

# Create PR
git checkout -b feature/my-feature
# ... make changes ...
git commit -m "feat: add my feature"
git push origin feature/my-feature
```

See [DEVELOPER.md](DEVELOPER.md) for detailed development guide.

## License

MIT License - see [LICENSE](LICENSE) for details

## Acknowledgments

Special thanks to the Go team for generics support and the maintainers of Chi and Bun for their excellent libraries.

## Author

Scott Goldie ([@sjgoldie](https://github.com/sjgoldie))
