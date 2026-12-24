# ekoDB Go Client 🔷

[![Go Reference](https://pkg.go.dev/badge/github.com/ekoDB/ekodb-client-go.svg)](https://pkg.go.dev/github.com/ekoDB/ekodb-client-go)
[![Go Report Card](https://goreportcard.com/badge/github.com/ekoDB/ekodb-client-go)](https://goreportcard.com/report/github.com/ekoDB/ekodb-client-go)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

**ekoDB — The Agentic Development Platform.** One engine for documents,
key-value, vectors, full-text search, real-time WebSockets, database and API
functions, and a native MCP endpoint. This is the official Go client for it.

## 🚀 Quick Start

Install the ekoDB CLI and set up a live instance:

```bash
curl -fsSL https://ekodb.io/install.sh | sh && eko setup
```

Then add the client to your module:

```bash
go get github.com/ekoDB/ekodb-client-go
```

```go
package main

import (
    "fmt"
    "log"

    "github.com/ekoDB/ekodb-client-go"
)

func main() {
    client, err := ekodb.NewClient("http://localhost:8080", "your-api-key")
    if err != nil {
        log.Fatal(err)
    }

    // Insert a record into a collection.
    inserted, err := client.Insert("users", ekodb.Record{
        "name":  "John Doe",
        "email": "john@example.com",
    })
    if err != nil {
        log.Fatal(err)
    }
    fmt.Printf("Inserted: %+v\n", inserted)

    // Query it back.
    limit := 10
    users, err := client.Find("users", ekodb.Query{Limit: &limit})
    if err != nil {
        log.Fatal(err)
    }
    fmt.Printf("Found %d users\n", len(users))

    // Call a stored function by name. Replace "my_function" with one you created.
    result, err := client.CallFunction("my_function", map[string]interface{}{"name": "John Doe"})
    if err != nil {
        log.Printf("CallFunction: %v", err)
    } else {
        fmt.Printf("Function result: %+v\n", result)
    }
}
```

## 🧭 What are you building?

Each link below is a runnable Go program in the
[ekoDB examples](https://github.com/ekoDB/ekodb-client/tree/main/examples/go)
directory.

- **CRUD and collections** —
  [client_simple_crud.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_simple_crud.go)
- **Stored API functions** —
  [client_functions.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_functions.go)
- **Full-text and vector search** —
  [client_search.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_search.go)
- **RAG over conversation history** —
  [rag_conversation_system.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/rag_conversation_system.go)
- **AI chat** —
  [client_chat_basic.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_chat_basic.go)
- **Agents, goals and schedules** —
  [client_goals_tasks_agents.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_goals_tasks_agents.go),
  [client_schedules.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_schedules.go)
- **Transactions** —
  [client_transactions.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_transactions.go)
- **WebSockets** —
  [client_simple_websocket.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_simple_websocket.go),
  [client_websocket_subscribe.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_websocket_subscribe.go)

## Requirements

Go **1.27.3 or newer** is required. Use a supported Go release with current
security patches. The HTTP and WebSocket clients use Go's TLS stack; rebuild
applications with a patched compiler to pick up the certificate-verification fix
in [GO-2026-6809](https://pkg.go.dev/vuln/GO-2026-6809).

### Post-quantum TLS

The client sets no TLS key exchange preferences, so every connection takes the
Go toolchain's defaults. On the Go versions this module supports, those offer
the hybrid post-quantum group `X25519MLKEM768` first (a default since Go 1.24)
and still offer `X25519`, so a server without a hybrid group negotiates a
classical one. Running with `GODEBUG=tlsmlkem=0,tlssecpmlkem=0` removes the
hybrid groups. Request calls go through `http.DefaultTransport` and WebSocket
upgrades through `websocket.DefaultDialer`: an application that sets
`CurvePreferences` on either changes what those connections offer. Streams use a
transport of their own.

## ⚙️ Configuration

For key creation, listing, revocation and permission management, use the
separate [`AdminClient`](docs/admin.md) in this same module. To register the
first key with only the bootstrap key, use `RegisterBootstrapAPIKey`; see
[Bootstrap registration](docs/admin.md#bootstrap-registration).

### Advanced Configuration

```go
package main

import (
    "errors"
    "fmt"
    "log"
    "time"

    "github.com/ekoDB/ekodb-client-go"
)

func main() {
    // Create client with custom configuration
    client, err := ekodb.NewClientWithConfig(ekodb.ClientConfig{
        BaseURL:    "http://localhost:8080",
        APIKey:     "your-api-key",
        ShouldRetry: true,              // Enable automatic retries (default: true)
        MaxRetries: 3,                  // Maximum retry attempts (default: 3)
        Timeout:    30 * time.Second,   // Request timeout (default: 30s)
    })
    if err != nil {
        log.Fatal(err)
    }

    // Insert with error handling
    record := ekodb.Record{
        "name":  "John Doe",
        "email": "john@example.com",
    }

    inserted, err := client.Insert("users", record)
    if err != nil {
        // Check if it's a rate limit error
        var rateLimitErr *ekodb.RateLimitError
        if errors.As(err, &rateLimitErr) {
            fmt.Printf("Rate limited! Retry after %d seconds\n", rateLimitErr.RetryAfterSecs)
            // Handle rate limiting manually if needed
            return
        }
        log.Fatal(err)
    }
    fmt.Printf("Inserted: %+v\n", inserted)

    // Check rate limit status
    if rateLimitInfo := client.GetRateLimitInfo(); rateLimitInfo != nil {
        fmt.Printf("Rate limit: %d/%d remaining (%.1f%%)\n",
            rateLimitInfo.Remaining, rateLimitInfo.Limit, rateLimitInfo.RemainingPercentage())
    }

    // Check if approaching rate limit
    if client.IsNearRateLimit() {
        fmt.Println("Warning: Approaching rate limit!")
    }
}
```

### Redirects

The client follows no redirect. This covers the token exchange, data requests,
the streams, `AdminClient` requests and the WebSocket upgrade: a 301, 302, 303,
307 or 308 answer is refused, nothing is sent to its target, and the call does
not send the refused request again. No other 3xx answer is a success or is sent
again by that call either. Set the base URL to an address the server answers
without a redirect.

**A refused write may already have been applied**: when the write itself was
answered with the redirect, the server received it, so do not assume that it was
not applied.

A refusal is an `*HTTPError` with the redirect status, or an error wrapping one.
Its message names the target without user information, query or fragment, or
says that no address could be read; an `AdminClient` refusal, its token exchange
included, names the target's origin only, because an admin path can hold a key.

A call whose token exchange is redirected, a refresh made ahead of expiry
included, fails with the refusal, and the request waiting for that token is not
sent. Any other failure of a refresh made ahead of expiry is logged, and the
request goes on with the cached token. A subscription whose WebSocket reconnect
is answered with a 3xx, or whose token refresh ahead of that reconnect is
redirected, closes its channel and returns no error.

```go
var refused *ekodb.HTTPError
if errors.As(err, &refused) && refused.StatusCode == http.StatusPermanentRedirect {
    log.Printf("fix the base URL: %s", refused.Message)
}
```

### Cached token

`CachedToken` returns the token the client holds, and `false` when it holds
none. The token may be near or past its expiry, or already refused by the
server. It never contacts the server and does not wait for a token exchange in
flight.

```go
if token, ok := client.CachedToken(); ok {
    // req is a request of your own to the same server.
    req.Header.Set("Authorization", "Bearer "+token)
}
```

A refresh that fails leaves the cache as it was, so the earlier token is still
returned afterwards, and none is returned when `ClearTokenCache` had emptied the
cache. `RefreshToken` fetches a new one.

### Token source

A client can take its tokens from your own code instead of an API key. Set
`TokenSource` in place of `APIKey`: the client then never requests
`/api/auth/token` and holds no API key. This suits an application that is handed
short-lived tokens by a service that keeps the key.

```go
client, err := ekodb.NewClientWithConfig(ekodb.ClientConfig{
    BaseURL: "http://localhost:8080",
    // fetchToken is your code: it returns a token the server accepts.
    TokenSource: func() (string, error) { return fetchToken() },
})
```

- Exactly one of `APIKey` and `TokenSource` must be set. Both, or neither, is an
  error from `NewClientWithConfig`, and so is `NewClient` with an empty key.
- The source is called once when the client is created, again when the cached
  token expires within 60 seconds (a token with no readable `exp` claim is kept
  for an hour), and once when the server answers a request, a stream open or a
  WebSocket upgrade with a 401. That request is then sent once more, and a
  second 401 is returned. Requests refused together share one new token; a
  source that returns the refused token again is asked once by each of them.
- An error from the source, or an empty token, fails the call that needed the
  token. Nothing is sent and there is no fallback to an earlier token. The
  source's error is wrapped, so `errors.Is` finds it.
- The source must not call the client it was given to.
- `AdminClient` takes an API key only.

## ✨ Features

- ✅ CRUD operations
- ✅ Batch operations
- ✅ Key-value operations
- ✅ Collection management
- ✅ WebSocket support
- ✅ TTL support
- ✅ Automatic token management
- ✅ **Query Builder** - Fluent API for complex queries with operators, sorting,
  and pagination
- ✅ **Search** - Full-text search, fuzzy search, and field-specific search with
  scoring
- ✅ **Schema Management** - Define and enforce data schemas with validation
- ✅ **Join Operations** - Single and multi-collection joins with queries
- ✅ **Transactions** - buffered transactions with savepoints:
  `BeginTransaction` / `CommitTransaction` / `RollbackTransaction`,
  `CreateSavepoint` / `RollbackToSavepoint` / `ReleaseSavepoint`, and
  read-your-writes via the `TransactionId` option on `Find` / `FindByID`
- ✅ **KV document linking** - `KVLink` / `KVGetLinks` / `KVUnlink`
- ✅ **Schedule management** -
  create/list/get/update/delete/pause/resume/trigger scheduled functions, and
  schedule stats
- ✅ **Rate limiting with automatic retry** (429, 503, network errors); calls on
  an existing transaction (commit, rollback, the savepoint calls) are never
  retried, see [Transaction Methods](#transaction-methods)
- ✅ **Rate limit tracking** (`X-RateLimit-*` headers)
- ✅ **Configurable retry behavior**
- ✅ **Retry-After header support**

`Upsert(collection, id, record)` checks for the ID before writing. On a miss, it
inserts the caller-supplied ID, which wins over a conflicting `record["id"]`.
The caller's map is not changed. Upsert is a read followed by a write, not an
atomic server operation.

For HNSW vector search, set the query beam width with
`NewSearchQueryBuilder("").Vector(vector).EfSearch(128)`. For a schema's vector
index, pass the optional fifth argument to
`NewFieldTypeSchemaBuilder("Vector").VectorIndex(algorithm, metric, m, efConstruction, efSearch)`.
Both send `ef_search` only when set.

To fix the vector length a field's index enforces from the first write, chain
`.Dimension(384)` after `VectorIndex(...)`; the server rejects a write of any
other length. `dimension` is sent only when set.

For vector searches, `SearchResponse.ExecutionPath` reports the server's
optional `execution_path` (for example, `index_filtered`). It is `nil` when the
server omits the field, and future path names remain available as strings.

## 📖 Usage Examples

### Query Builder

```go
// Simple query with operators
query := ekodb.NewQueryBuilder().
    Eq("status", "active").
    Gte("age", 18).
    Lt("age", 65).
    Limit(10).
    Build()

results, err := client.Find("users", query)

// Complex query with sorting and pagination
query := ekodb.NewQueryBuilder().
    In("status", []interface{}{"active", "pending"}).
    Contains("email", "@example.com").
    SortDescending("created_at").
    Skip(20).
    Limit(10).
    Build()

results, err := client.Find("users", query)
```

### Search Operations

```go
// Basic text search
searchQuery := ekodb.SearchQuery{
    Query:    "programming",
    MinScore: 0.1,
    Limit:    10,
}

results, err := client.Search("articles", searchQuery)
for _, result := range results.Results {
    fmt.Printf("Score: %.4f - %v\n", result.Score, result.Record["title"])
}

// Search with field weights
searchQuery := ekodb.SearchQuery{
    Query:   "rust database",
    Fields:  []string{"title", "description"},
    Weights: map[string]float64{"title": 2.0},
    Limit:   5,
}

results, err := client.Search("articles", searchQuery)
```

### Schema Management

```go
// Create a collection with schema
schema := ekodb.NewSchemaBuilder().
    AddField("name", ekodb.NewFieldTypeSchemaBuilder("String").
        Required().
        Pattern("^[a-zA-Z ]+$").
        Build()).
    AddField("email", ekodb.NewFieldTypeSchemaBuilder("String").
        Required().
        Unique().
        Build()).
    AddField("age", ekodb.NewFieldTypeSchemaBuilder("Integer").
        Range(0, 150).
        Build()).
    Build()

err := client.CreateCollection("users", schema)

// Get collection schema
schema, err := client.GetSchema("users")
```

The server accepts 16 field types (`ekodb.ValidFieldTypes`): `String`,
`Integer`, `Float`, `Boolean`, `DateTime`, `UUID`, `Array`, `Object`, `Decimal`,
`Bytes`, `Null`, `Number`, `Set`, `Vector`, `Binary` and `Duration`. It compares
them in exact case, so the builder takes any casing (`"string"`, `"STRING"`) and
sends the exact spelling. `NewFieldTypeSchemaBuilderChecked` returns an error
for an unknown name at construction; `CreateCollection` also refuses an unknown
field type before sending a request.

```go
fb, err := ekodb.NewFieldTypeSchemaBuilderChecked("text") // error: invalid field type "text"
```

### Join Operations

```go
// Single collection join
join := ekodb.NewSingleJoin("departments", "department_id", "id", "department")

query := ekodb.NewQueryBuilder().
    Join(join.ToMap()).
    Limit(10).
    Build()

results, err := client.Find("users", query)

// Multi-collection join
join := ekodb.NewJoinConfig(
    []string{"departments", "profiles"},
    "department_id",
    "id",
    "related_data",
)

query := ekodb.NewQueryBuilder().
    Join(join.ToMap()).
    Build()

results, err := client.Find("users", query)
```

## 📚 API Reference

### Client Creation

- `NewClient(baseURL, apiKey string) (*Client, error)` - Create client with
  default configuration
- `NewClientWithConfig(config ClientConfig) (*Client, error)` - Create client
  with custom configuration. `ClientConfig` takes an `APIKey` or a
  `TokenSource`, never both

### Rate Limit Methods

- `GetRateLimitInfo() *RateLimitInfo` - Get current rate limit information
- `IsNearRateLimit() bool` - Check if approaching rate limit (<10% remaining)

### CRUD Methods

- `Insert(collection string, record Record, opts ...InsertOptions) (Record, error)`
- `Find(collection string, query interface{}, opts ...FindOptions) ([]Record, error)`
- `FindByID(collection, id string) (Record, error)`
- `Update(collection, id string, record Record, opts ...UpdateOptions) (Record, error)`
- `Delete(collection, id string, opts ...DeleteOptions) error`
- `BatchInsert(collection string, records []Record, opts ...BatchInsertOptions) (BatchOperationResult, error)`
- `BatchUpdate(collection string, updates map[string]Record, opts ...BatchUpdateOptions) (BatchOperationResult, error)`
- `BatchDelete(collection string, ids []string, opts ...BatchDeleteOptions) (BatchOperationResult, error)`

A batch write can partly succeed. `BatchOperationResult.Successful` lists the
IDs the server wrote, and `BatchOperationResult.Failed` lists each refused row
with the server's `Error` reason and its `ID` when the server could name it. A
refused row is not an error return: check `Failed` after every batch.

```go
result, err := client.BatchInsert("users", records)
if err != nil {
    return err
}
for _, refused := range result.Failed {
    log.Printf("row %q refused: %s", refused.ID, refused.Error)
}
```

### Query Builder Methods

- `NewQueryBuilder() *QueryBuilder` - Create a new query builder
- `Eq(field, value)` - Equal to
- `Ne(field, value)` - Not equal to
- `Gt(field, value)` - Greater than
- `Gte(field, value)` - Greater than or equal
- `Lt(field, value)` - Less than
- `Lte(field, value)` - Less than or equal
- `In(field, values)` - In array
- `Nin(field, values)` - Not in array
- `Contains(field, value)` - String contains
- `StartsWith(field, value)` - String starts with
- `EndsWith(field, value)` - String ends with
- `SortAscending(field)` / `SortDescending(field)` - Sorting
- `Limit(n)` / `Skip(n)` - Pagination
- `Build()` - Build the query

### Search Methods

- `Search(collection string, query SearchQuery) (*SearchResults, error)` -
  Full-text search

### Schema Methods

- `CreateCollection(collection string, schema Schema) error` - Create collection
  with schema
- `GetSchema(collection string) (*Schema, error)` - Get collection schema
- `GetCollection(collection string) (*CollectionMetadata, error)` - Get
  collection metadata

### Join Methods

- `NewSingleJoin(collection, localField, foreignField, asField string) JoinConfig` -
  Single collection join
- `NewJoinConfig(collections []string, localField, foreignField, asField string) JoinConfig` -
  Multi-collection join

### Transaction Methods

- `BeginTransaction(isolationLevel ...string) (string, error)` - Begin a
  transaction using the server default, or optionally select READ_UNCOMMITTED /
  READ_COMMITTED / REPEATABLE_READ / SERIALIZABLE; returns the transaction ID
- `GetTransactionStatus(transactionID string) (map[string]interface{}, error)`
- `CommitTransaction(transactionID string) error` - Apply staged writes
  atomically (may return HTTP 409 on conflict — retry)
- `RollbackTransaction(transactionID string) error`
- `CreateSavepoint(transactionID, name string) error`
- `RollbackToSavepoint(transactionID, name string) error`
- `ReleaseSavepoint(transactionID, name string) error`

The calls that act on an existing transaction (`CommitTransaction`,
`RollbackTransaction`, `CreateSavepoint`, `RollbackToSavepoint` and
`ReleaseSavepoint`) return an `*HTTPError` on failure: `StatusCode`, the
server's error text as `Message` (the raw body when it is not the JSON error;
for a redirect, [the refusal](#redirects)) and the server's retryable flag as
`Retryable` (`false` when absent or not a boolean). `Retryable == true` means
begin a new transaction and run the work again. The client never re-sends these
calls, whatever the status or flag: a failed commit has already discarded its
transaction when the server answers, so a re-sent commit could only come back
404 and hide the real cause. Only a 401 is sent again, once, after refreshing
the token. A network error on these calls is not retried either.

`BeginTransaction` and `GetTransactionStatus` keep the normal retry policy and
error types: a begin refused with 429 or 503 started no transaction, and a
status read changes nothing, so both are retried like any other call, and a 429
that outlasts the retries returns `*RateLimitError`.

```go
var httpErr *ekodb.HTTPError
if err := client.CommitTransaction(txID); errors.As(err, &httpErr) && httpErr.Retryable {
	// Begin a new transaction and run the work again.
} else if err != nil {
	return err
}
```

Pass a transaction ID via the `TransactionId` option field on `Insert` /
`Update` / `Delete` / `Find` / `FindByID` to stage writes / read-your-writes
within the transaction.

### Key-Value Methods

- `KVSet(key string, value interface{}, opts ...KVSetOptions) error` - pass
  `KVSetOptions{TTL: "1h"}` to expire the entry
- `KVGet(key string) (interface{}, error)`
- `KVDelete(key string) error`
- `KVClear() error` - Clear all keys in the KV namespace

### Collection Methods

- `ListCollections() ([]string, error)`
- `DeleteCollection(collection string) error`
- `CollectionExists(collection string) (bool, error)` - Check if collection
  exists
- `CountDocuments(collection string) (int, error)` - Count every document in a
  collection exactly (`POST /api/count`; requires ekoDB server 0.84.0 or later)
- `CountDocumentsWhere(collection string, filter interface{}) (int, error)` -
  Count the documents matching a filter exactly (requires ekoDB server 0.84.0 or
  later)

### Chat Models

- `GetChatModels() (*ChatModels, error)` - Get all available chat models by
  provider (`OpenAI`, `Anthropic`, `Perplexity`, `Gemini`), plus `Providers`: a
  per-provider `ChatProviderStatus` (`ok`, `not_configured`, `auth_failed`,
  `permission_denied`, `billing`, `rate_limited`, `unavailable`, `unreachable`,
  `request_error`) so a rejected key is distinguishable from a missing one
- `GetChatModel(provider string) ([]string, error)` - Get models for a specific
  provider

### User Functions

- `SaveUserFunction(userFunction UserFunction) (string, error)` - Create a new
  user function
- `GetUserFunction(label string) (*UserFunction, error)` - Get user function by
  label
- `ListUserFunctions(tags []string) ([]UserFunction, error)` - List all user
  functions (optionally filter by tags)
- `UpdateUserFunction(label string, userFunction UserFunction) error` - Update
  existing user function
- `DeleteUserFunction(label string) error` - Delete user function
- `StageIncrement(collection, recordID, field string, by interface{}, bypassRipple bool) FunctionStageConfig` -
  atomic increment of a numeric field; a nil `by` adds 1, a negative value
  decrements, and a string such as `"{{qty}}"` is resolved when the function
  runs

Attach `TransactionConfig` when supported write stages must commit atomically.
Omit `IsolationLevel` to use the server default; get/update round trips preserve
the configuration and condition payloads.

```go
fn := ekodb.UserFunction{
    Label:      "place_order",
    Name:       "Place order",
    Parameters: map[string]ekodb.ParameterDefinition{},
    Functions:  []ekodb.FunctionStageConfig{/* write stages */},
    TransactionConfig: &ekodb.TransactionConfig{
        Enabled:      true,
        AutoRollback: true,
    },
}
```

### WebSocket Methods

**Connection:**

- `ConnectWS() (*WebSocketClient, error)` — derives WS URL from base URL
- `WebSocket(wsURL string) (*WebSocketClient, error)` — manual URL
- `Close() error`

The upgrade request carries the token in its `Authorization` header only. The
client adds nothing to the URL query.

**Full CRUD (15 methods):**

- `FindAll(collection) ([]Record, error)`
- `Insert(collection, record, bypassRipple?) (json.RawMessage, error)`
- `Query(collection, opts?) (json.RawMessage, error)`
- `FindByID(collection, id) (json.RawMessage, error)`
- `Update(collection, id, record, bypassRipple?) (json.RawMessage, error)`
- `Delete(collection, id, bypassRipple?) error`
- `BatchInsert(collection, records, bypassRipple?) (json.RawMessage, error)`
- `BatchUpdate(collection, updates, bypassRipple?) (json.RawMessage, error)`
- `BatchDelete(collection, ids, bypassRipple?) error`
- `TextSearch(collection, query, fields, limit) (json.RawMessage, error)`
- `DistinctValues(collection, field, filter?) (json.RawMessage, error)`
- `UpdateWithAction(collection, id, action, field, value?) (json.RawMessage, error)`
- `CreateCollection(name, schema?) error`
- `ListCollections() ([]string, error)`
- `DeleteCollection(name) error`

**Real-time subscriptions:**

- `Subscribe(collection, opts?) (<-chan MutationNotification, error)` — stream
  mutations for a collection
- `Unsubscribe(collection string)` — stop delivery; sends a server-side
  Unsubscribe frame and tears down the local channel

**SSE subscriptions:**

`Client.SubscribeSSE(ctx, collection, opts)` returns `Events` and `Err`
channels. Cancel the context when the consumer is finished, including when it
stops receiving events. Cancellation releases the response and closes both
channels even when the 256-event buffer is full; buffered events remain
readable. The `Err` channel reports at most one error, including context
cancellation, and closes without an error on clean EOF.

```go
ctx, cancel := context.WithCancel(context.Background())
defer cancel()
sub, err := client.SubscribeSSE(ctx, "orders", nil)
if err != nil {
    return err
}
for event := range sub.Events {
    fmt.Println(event.Event)
    cancel() // Stop after the first event; no need to drain Events.
    break
}
for streamErr := range sub.Err {
    if !errors.Is(streamErr, context.Canceled) {
        return streamErr
    }
}
```

See `ExampleClient_SubscribeSSE_cancellation` in `sse_example_test.go` for a
runnable example using a local HTTP fixture.

**Schema Cache:**

- `EnableSchemaCache(ttl, maxEntries)` — opt-in LRU cache
- `ExtractRecordID(collection, record) string` — alias-aware ID extraction

```go
client.EnableSchemaCache(5*time.Minute, 100)
ws, _ := client.ConnectWS()
raw, _ := ws.Insert("users", map[string]interface{}{
    "name": "Alice", "email": "a@b.com",
})
var inserted map[string]interface{}
_ = json.Unmarshal(raw, &inserted)
id := client.ExtractRecordID("users", inserted)
```

### Goals, Tasks & Agents

```go
// Create a goal
goal, _ := client.GoalCreate(map[string]interface{}{
    "title": "Migrate user data",
    "description": "Move users from legacy to new schema",
    "status": "pending",
})

// List goals
goals, _ := client.GoalList()

// Complete a goal (moves to pending_review)
client.GoalComplete("goal-id", map[string]interface{}{"summary": "All records migrated"})

// Approve or reject
client.GoalApprove("goal-id")
client.GoalReject("goal-id", map[string]interface{}{"reason": "Missing validation"})

// Goal step lifecycle
client.GoalStepStart("goal-id", 0)
client.GoalStepComplete("goal-id", 0, map[string]interface{}{"result": "done"})

// Tasks
task, _ := client.TaskCreate(map[string]interface{}{"title": "Backup DB", "schedule": "0 0 * * *"})
client.TaskStart("task-id")
client.TaskSucceed("task-id", map[string]interface{}{"records": 1500})
client.TaskPause("task-id")
client.TaskResume("task-id", nil)

// Agents
agent, _ := client.AgentCreate(map[string]interface{}{"name": "data-processor", "llm_model": "gpt-4.1"})
agents, _ := client.AgentList()
client.AgentGetByName("data-processor")
client.AgentsByDeployment("deploy-id")
```

### Schedule Management

```go
// Create a schedule
sched, _ := client.CreateSchedule(map[string]interface{}{
    "name": "nightly-backup",
    "cron_expression": "0 0 2 * * *",
    "function_label": "nightly_backup",
})

// List, get, update
schedules, _ := client.ListSchedules()
client.GetSchedule("sched-id")
client.UpdateSchedule("sched-id", map[string]interface{}{"cron_expression": "0 0 3 * * *"})

// Pause and resume
client.PauseSchedule("sched-id")
client.ResumeSchedule("sched-id")

// Run immediately
client.TriggerSchedule("sched-id")

// Delete
client.DeleteSchedule("sched-id")

// How many schedules the server is running (admin key)
stats, _ := client.GetScheduleStats()
fmt.Println(stats.ActiveSchedules)
```

### Schema Constraints

`UpdateSchemaConstraints` changes constraints on fields of an existing
collection. Current servers replace a named field's constraints rather than
merging them: each update must carry `Unique`, `Required` and `Enums`, and
`Max`, `Min` and `Regex` are cleared when left unset. `Enums` keeps three states
apart on the wire: `nil` omits the key (which current servers refuse),
`EnumValues()` sends `"enums":[]` and clears the field's enums, and
`EnumValues("draft", "published")` sets them.

```go
yes, no := true, false
err := client.UpdateSchemaConstraints("posts", map[string]ekodb.SchemaConstraintUpdate{
    "status": {Unique: &no, Required: &yes, Enums: ekodb.EnumValues("draft", "published")},
    "tag":    {Unique: &no, Required: &no, Enums: ekodb.EnumValues()}, // clear tag's enums
})
```

### Restoring a Collection from Trash

`RestoreCollection` returns the number of tombstones cleared.
`RestoreCollectionCounts` also returns the number of records whose data was
recovered, which can be lower; it is `nil` on servers before 0.72.7.

```go
result, _ := client.RestoreCollectionCounts("users")
fmt.Println(result.ClearedCount)
if result.RecordsRestored != nil {
    fmt.Println(*result.RecordsRestored)
}
```

### WebSocket Chat Streaming

```go
ws, _ := client.WebSocket("ws://localhost:8080")
defer ws.Close()

eventCh, _ := ws.ChatSend(chatID, "What is the capital of France?")
for event := range eventCh {
    switch event.Type {
    case "chunk":
        fmt.Print(event.Content)
    case "end":
        fmt.Printf("\nDone in %dms (context window: %d tokens)\n", event.ExecutionTimeMs, event.ContextWindow)
    case "toolCall":
        ws.SendToolResult(chatID, event.CallID, true, result, "")
    case "error":
        fmt.Printf("Error: %s\n", event.Error)
    }
}
```

## 💡 Examples

<!-- Example counts sourced from: https://github.com/ekoDB/ekodb-client/blob/main/examples_list.txt -->
<!-- Run 'make examples-ls' in ekodb-client repo to regenerate counts -->

For complete, runnable examples, visit the
[ekoDB Examples Repository](https://github.com/ekoDB/ekodb-client/tree/main/examples/go).

The repository contains **59 working Go examples** (45 client library + 13
direct API + 1 RAG):

### Basic Operations

- **[client_simple_crud.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_simple_crud.go)** -
  Basic CRUD operations
- **[client_collection_management.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_collection_management.go)** -
  Collection management
- **[client_kv_operations.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_kv_operations.go)** -
  Key-value operations

### Advanced Queries

- **[client_query_builder.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_query_builder.go)** -
  Complex queries with QueryBuilder
- **[client_search.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_search.go)** -
  Full-text search operations
- **[client_joins.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_joins.go)** -
  Join operations

### Schema & Batch

- **[client_schema.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_schema.go)** -
  Schema management
- **[client_batch_operations.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_batch_operations.go)** -
  Batch operations

### Real-time & TTL

- **[client_simple_websocket.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_simple_websocket.go)** -
  WebSocket queries
- **[client_websocket_ttl.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_websocket_ttl.go)** -
  WebSocket with TTL
- **[client_document_ttl.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_document_ttl.go)** -
  Document TTL

### Chat Examples

- **[client_chat_basic.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_chat_basic.go)** -
  Basic chat application
- **[client_chat_sessions.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_chat_sessions.go)** -
  Chat with sessions
- **[client_chat_advanced.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_chat_advanced.go)** -
  Advanced chat features

### Additional APIs

- **[client_chat_models.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_chat_models.go)** -
  Chat models API
- **[client_user_functions.go](https://github.com/ekoDB/ekodb-client/blob/main/examples/go/client_user_functions.go)** -
  User functions API

### Running Examples

```bash
# Clone the examples repository
git clone https://github.com/ekoDB/ekodb-client.git
cd ekodb-client/examples/go

# Set up environment
cp ../.env.example ../.env
# Edit ../.env with your API URL and key

# Run an example
go run client_simple_crud.go
```

## 📚 Documentation

- **[Official Documentation](https://docs.ekodb.io)** - Complete guides and
  tutorials
- **[API Reference](https://pkg.go.dev/github.com/ekoDB/ekodb-client-go)** - Go
  package documentation
- **[Examples Repository](https://github.com/ekoDB/ekodb-client/tree/main/examples)** -
  runnable client-library and direct-API examples across every supported
  language (Rust, Python, Go, TypeScript, JavaScript, Kotlin)

## 🗺️ Roadmap

This client mirrors the multi-language transport-parity plan tracked in the
parent monorepo at
[ekodb-client/PARITY_MATRIX.md](https://github.com/ekoDB/ekodb-client/blob/main/PARITY_MATRIX.md)
and
[ekodb-client/TODO.md](https://github.com/ekoDB/ekodb-client/blob/main/TODO.md).
Open Go-specific work is tracked as discrete issues in this repo
([open issues](https://github.com/ekoDB/ekodb-client-go/issues)); the
cross-language umbrella for Go WS batch parity lives at
[ekodb-client#115](https://github.com/ekoDB/ekodb-client/issues/115).

## 🤝 Contributing

Contributions are welcome! Please feel free to submit a Pull Request.

## 📄 License

MIT License - see the [LICENSE](LICENSE) file for details.

## 💬 Support

- 📧 Email: [support@ekodb.io](mailto:support@ekodb.io)
- 🐛 Issues: [GitHub Issues](https://github.com/ekoDB/ekodb-client-go/issues)
- 📖 Documentation: [docs.ekodb.io](https://docs.ekodb.io)
