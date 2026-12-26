# Changelog

All notable changes to ekodb-client-go will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.43.1] - 2026-12-26

### Changed

- Version alignment: bump `version.json` to `0.43.1` to match
  `ekoDB/ekodb-client` v0.43.1 (maintenance dependency wave across Rust,
  TypeScript, Python, and Kotlin clients; no Go API or behavior changes).

## [0.43.0] - 2026-12-24

### Fixed

- Schema field types are sent in the exact case the server accepts. The server
  refuses `"string"` and accepts `"String"`, and the builder used to pass any
  name through. `NewFieldTypeSchemaBuilder` now stores a known name in its exact
  case (any casing of the 16 names), the new `NewFieldTypeSchemaBuilderChecked`
  returns an error for an unknown name, and `NormalizeFieldType` and
  `ValidFieldTypes` are exported. `CreateCollection` and
  `UpdateSchemaConstraints` normalise every `field_type` and return an error for
  an unknown name before any request, without changing the caller's values
  (ekoDB/ekodb-client-go#163).

## [0.42.0] - 2026-12-20

### Added

- `RegisterBootstrapAPIKey` registers the first API key with only the bootstrap
  admin key. It takes the same `CreateAPIKeyRequest` and `AdminClientConfig` as
  the admin client, sends one unauthenticated `POST /api/auth/register` with no
  token exchange and no retry, and returns redacted errors that never contain
  the key or a response body (ekoDB/ekodb-client#522).

## [0.41.0] - 2026-12-16

### Fixed

- `SubscribeSSE` cancellation unblocks a full event channel during normal
  dispatch and the final pending-event flush. The parser releases the response
  and closes both output channels without requiring the consumer to drain
  events. Cancellation tests cover both send sites, idle and partial HTTP reads;
  a runnable example demonstrates stopping a subscription
  (ekoDB/ekodb-client-go#153).

## [0.40.0] - 2026-12-14

### Added

- `KVSet` takes an optional `KVSetOptions{TTL}`. The TTL is sent in the request
  body beside the value and is omitted when empty, so `KVSet(key, value)` sends
  the same body as before (ekoDB/ekodb-client-go#148).
- `StageIncrement` builds the typed Increment stage: collection, record ID,
  field, an optional amount (a nil amount leaves the server's default, and a
  string placeholder is passed through) and bypass ripple
  (ekoDB/ekodb-client-go#148).
- `AdminClient.CreateQueryIndex`, `ListQueryIndexes` and `DeleteQueryIndex`,
  with `QueryIndexRequest`, `QueryIndex` and the `QueryIndexHash` and
  `QueryIndexBTree` types. They support composite and unique indexes. A unique
  index refused over existing duplicates is an `*HTTPError` with status 409.
  Names with leading or trailing whitespace, and `.` or `..`, are refused before
  any request rather than trimmed or sent (ekoDB/ekodb-client-go#151).

### Changed

- **Breaking:** `BatchInsert`, `BatchUpdate` and `BatchDelete` return a
  `BatchOperationResult`: `Successful` lists the written IDs, and `Failed` lists
  each refused row with the server's reason and its ID when the server names
  one. Before, a refused row was dropped. `BatchInsert` and `BatchUpdate` used
  to return `[]Record` of `{"id"}`, and `BatchDelete` returned an `int` count.
  Replace `len(result)` with `len(result.Successful)`, and check `result.Failed`
  after every batch (ekoDB/ekodb-client-go#150).
- README leads with the platform positioning, a quickstart (CLI setup, `go get`,
  a working snippet) and a solution-first index of runnable examples.
  Requirements and post-quantum TLS notes move below it, unchanged
  (ekoDB/ekodb-client-go#145).

### Fixed

- `WebSocketClient.ListCollections` sends `GetCollections` as a unit frame with
  no `payload` key. The empty object it sent was rejected by the server, so the
  call failed on every WebSocket connection (ekoDB/ekodb-client-go#149).

## [0.39.0] - 2026-12-08

### Changed

- `UserFunction.Functions` is decoded nil when the server omits it (a read-only
  discovery view), and an explicit `[]` decodes to a non-nil empty slice, so the
  two stay distinct. A save or update with a nil `Functions` is refused before
  any request is sent, because the service requires the stage list; a non-nil
  empty slice is sent as `[]`.

## [0.38.0] - 2026-12-05

### Added

- A test that REST, stream and WebSocket connections offer the hybrid
  post-quantum group `X25519MLKEM768` first, still offer `X25519`, and refuse an
  untrusted certificate. The README states where the default comes from and what
  changes it. Client behaviour is unchanged (ekoDB/ekodb-client-go#142).

## [0.37.0] - 2026-12-04

### Added

- `ClientConfig.TokenSource`: a function that returns the bearer tokens the
  client sends, in place of an `APIKey`. Such a client never requests
  `/api/auth/token` and holds no API key. It asks the source at construction,
  when the cached token expires within 60 seconds, and once after a 401 to a
  request, a stream open or a WebSocket upgrade, which is then sent once more.
  An error or an empty token from the source fails the call, with no fallback. A
  client with an API key behaves as before (ekoDB/ekodb-client-go#140).

### Changed

- `NewClientWithConfig` requires exactly one of `APIKey` and `TokenSource`, and
  returns an error before any request otherwise. An empty `APIKey`, also through
  `NewClient`, used to be sent to the token exchange
  (ekoDB/ekodb-client-go#140).

## [0.36.0] - 2026-11-29

### Security

- The WebSocket upgrade carries the token in its `Authorization` header only. It
  was also set as a `token` URL query parameter, and URLs are written to proxy
  and server logs. A query in the URL passed to `WebSocket` is now sent as
  written, where before it was re-encoded to add the parameter
  (ekoDB/ekodb-client-go#135).

### Added

- `Client.CachedToken` returns the token the client holds, and `false` when it
  holds none, without contacting the server or waiting for a token exchange in
  flight. The token may be near or past its expiry (ekoDB/ekodb-client#438).

### Changed

- **Breaking:** the client follows no redirect. A 301, 302, 303, 307 or 308
  answer to a data request or a stream, which 0.35.0 followed on the same origin
  by default, is now refused, as the token exchange, `AdminClient` and the
  WebSocket upgrade already refused theirs. A refusal is an `*HTTPError` with
  the redirect status, or an error wrapping one, giving the reason
  `redirects are not followed; use an address the server answers without a redirect`;
  nothing is sent to the target and the call does not send the request again.
  The server has received a request refused for its own redirect and may have
  acted on it, so a refused write must not be assumed unapplied. Where a server
  or proxy redirects a route the client uses, set the base URL to an address
  that answers without a redirect, or remove the redirect
  (ekoDB/ekodb-client#438).
- A redirect answer with no `Location`, or one that cannot be read, is refused
  the same way, with its status. Before, an HTTP request answered with no
  `Location` got an ordinary failed status, one answered with an unreadable
  `Location` got a refusal without a status, and a WebSocket upgrade answered
  with either was not reported as a redirect, so a reconnect dialed again
  (ekoDB/ekodb-client#438).
- A redirected token refresh made ahead of expiry fails the call that needed the
  token with the refusal, and the waiting request is not sent. Before, the
  refusal was logged and the request went out with the cached token, which any
  other failure of that refresh still does. A subscription whose reconnect meets
  the refusal closes its channel (ekoDB/ekodb-client#438).
- Any other 3xx answer to the WebSocket upgrade is an `*HTTPError` with its
  status, and ends a subscription's reconnect instead of being dialed again
  (ekoDB/ekodb-client#438).

### Removed

- **Breaking:** `ClientConfig.RedirectPolicy`, the `RedirectPolicy` type and its
  values `RedirectSameOrigin` and `RedirectNever`, added in 0.35.0. Delete the
  field from a `ClientConfig` that sets it (ekoDB/ekodb-client#438).

### Fixed

- `make index-release` creates its temporary file under `TMPDIR`
  (ekoDB/ekodb-client-go#135).

## [0.35.0] - 2026-11-29

### Security

- The token exchange never follows a redirect. It sends the API key in its body,
  and a 307 or 308 answer re-sent that body to the redirect target; a 301, 302
  or 303 was followed and the answer's token accepted. **A server or proxy that
  redirects the token route (for example `http` to `https`) now yields an error,
  and `BaseURL` must be corrected** (ekoDB/ekodb-client-go#133).
- A redirect no longer carries the bearer token to another origin. Data requests
  and the SSE streams kept the `Authorization` header when a redirect changed
  the port or the scheme on the same host name, `https` to `http` included
  (ekoDB/ekodb-client-go#133).

### Added

- `ClientConfig.RedirectPolicy`: `RedirectSameOrigin` (the default) or
  `RedirectNever` (ekoDB/ekodb-client-go#133).

### Changed

- A redirect that leaves the origin of the request (scheme, host and port) is
  now refused; before, it was followed. A refused redirect is an `*HTTPError`
  with the redirect status, naming the target without user information, query or
  fragment, and is not retried. The WebSocket upgrade, which already followed no
  redirect, reports it the same way instead of `websocket: bad handshake`, and
  the reconnect of a subscription stops and closes its channel instead of
  dialing again. `AdminClient` errors name the refused target's origin only
  (ekoDB/ekodb-client-go#133).

## [0.34.0] - 2026-11-24

### Added

- `GetScheduleStats` reads `GET /api/schedules/stats` and returns
  `ScheduleStats{ActiveSchedules}`, the number of schedules the server is
  running. It needs an admin key, like the other schedule calls
  (ekoDB/ekodb-client#391).
- `RestoreCollectionCounts` returns both counts a whole-collection restore
  reports: `ClearedCount` (tombstones removed) and `RecordsRestored` (records
  whose data was recovered, which can be fewer; `nil` on servers before 0.72.7,
  which do not send it). `RestoreCollection` keeps returning the cleared count,
  and its doc now says so (ekoDB/ekodb-client#394).
- `EnumValues(values...)` builds a `SchemaConstraintUpdate.Enums` value.

### Fixed

- `DeleteCollection` sends the collection name as one escaped path segment, so a
  name containing `/` or a space cannot reach another route; it was joined into
  the path unescaped. An empty name, `.` and `..` are refused with an error
  before any request, because the escape leaves dots alone and a dot segment
  would address another route (ekoDB/ekodb-client-go#121).

- A MessagePack error body is read as the server's message: a failed response
  whose `Content-Type` names MessagePack (in any letter case) and that decodes
  as a map is rendered as JSON before the error is built, where before the
  caller got undecodable bytes (ekoDB/ekodb-client-go#122).

- A WebSocket `TextSearch` sends its field list as `search_fields`, the name the
  server reads; it sent `fields`. It also sends `"language": "english"`, the
  server's default, with its options: the server's options require `language`,
  so a search with fields or a limit was refused. A WebSocket `CreateCollection`
  with no schema sends `{"fields": {}}`; it sent `{}`, which the server refuses
  because a schema needs `fields` (ekoDB/ekodb-client-go#125).

- **Document counts are exact past one page (ekoDB/ekodb-client#405).**
  `CountDocuments` now sends `POST /api/count/{collection}`, new in ekoDB server
  0.84.0, and returns the server's `count`, instead of the length of a
  `Limit(100000)` find, which stopped at 100,000 and which a host with a lower
  maximum limit refused with 400. The new
  `CountDocumentsWhere(collection, filter)` counts the matches of a query
  expression. A server without the route answers 404, which is returned as
  `*HTTPError` with `StatusCode` 404 and the `Message`
  `count requires ekoDB server 0.84.0 or later (POST /api/count is not available on this server)`;
  the client never falls back to counting a page of records.
- **Calls on an existing transaction surface the server's error and are never
  re-sent (ekoDB/ekodb-client#406).** A failed `CommitTransaction`,
  `RollbackTransaction`, `CreateSavepoint`, `RollbackToSavepoint` or
  `ReleaseSavepoint` returns `*HTTPError` whose `Message` is the server's
  `error` text instead of the raw response body (the raw body when the body is
  not that JSON; `"admin request failed"` on the redacting client behind an
  `AdminClient`) and whose new `Retryable` field is the server's `retryable`
  flag (`false` when absent or not a boolean). `Retryable == true` means begin a
  new transaction and run the work again. The client no longer re-sends those
  five calls on any status but `401`, whatever the flag, or on a network error
  (an empty id or savepoint name is still one of those calls, sent once).
  Before, it re-sent every 503 and 429 and every network error; a failed commit
  has already discarded its transaction when the server answers, so the re-send
  came back as a 404 that hid the original cause. A `401` still refreshes the
  token and is sent again once; a `401` that persists after the refresh returns
  the plain `authentication failed after token refresh` error every other call
  returns, not an `*HTTPError`, so it carries no `Retryable` flag. A `500` whose
  body mentions an invalid token is no longer taken as a reason to refresh and
  re-send one of those calls. `BeginTransaction` and `GetTransactionStatus` are
  unchanged: a refused begin started no transaction and a status read changes
  nothing, so both keep the normal retry policy and error types (a begin still
  throttled after its retries returns `*RateLimitError`).

- Docs: `UpdateSchemaConstraints`, the `SchemaConstraintUpdate` comment and the
  README now say what current servers do with an update. They replace a named
  field's constraints rather than merging them: every update must carry
  `Unique`, `Required` and `Enums` (an update without one is refused), `Max`,
  `Min` and `Regex` are cleared when left unset, and `Default` and `FieldType`
  change only when set. The 0.26.4 entry's "partial-update semantics" describes
  what the client serializes, not how current servers apply it; the client's
  behaviour is unchanged.

### Changed

- **BREAKING:** `SchemaConstraintUpdate.Enums` is `*[]interface{}`, not
  `[]interface{}`. With `omitempty` on a plain slice an empty list was dropped,
  so a caller could not send `"enums":[]` to clear a field's enums. Now `nil`
  omits the key, `EnumValues()` (or `&[]interface{}{}`) sends `[]`, and
  `EnumValues("a", "b")` sends the values. Replace `Enums: []interface{}{...}`
  with `Enums: ekodb.EnumValues(...)` (#117).

## [0.33.1] - 2026-11-08

### Fixed

- A function-grant reply whose registration map gives a pattern `null` rights
  (`{"report_*": null}`) is refused as a malformed response, as the Rust,
  Python, TypeScript and Kotlin clients refuse it. Previously the pattern was
  silently dropped. An explicit empty rights list still grants nothing.
- The vendored `test-fixtures/admin-function-permissions-contract.json` is
  byte-identical to the shared contract again, including its accepted and
  refused reply shapes. A new test reads every shape on the key listing and on
  the modern and legacy aggregate permission reads.
- Function grants read sorted by pattern in Unicode code-point order whichever
  shape the reply uses. A list reply used to keep the server's order while the
  registration map was sorted. The vendored fixture gains the shared contract's
  out-of-order list and a pattern pair whose code-point order differs from its
  UTF-16 order, in both shapes.

## [0.33.0] - 2026-11-07

### Added

- Stored-function call grants: `CreateAPIKeyRequest.FunctionPermissions`,
  `FunctionPermissions` on key records and the aggregate permission read, and
  `List`/`Get`/`Put`/`DeleteAPIKeyFunctionPermissions` addressed by key id.
  Patterns are validated before HTTP (non-empty, at most 256 bytes, no control
  or invisible character, `*` only last), and a server that predates the grants
  reads as none.
- Bare `.` and `..` patterns are rejected before sending: a bare dot segment
  cannot be addressed in a URL path, and the server refuses them as grant
  patterns too (since ekoDB 0.81.1).
- `UserFunction.RunAs` (`caller` or `author`) and the read-only, server-recorded
  `UserFunction.CreatedBy`. Any other `run_as` value is refused both when a
  definition is decoded and before one is sent: `SaveFunction`,
  `UpdateFunction`, `SaveUserFunction` and `UpdateUserFunction` return an error
  without making a request, whichever body encoding the client uses.
- Shared `admin-function-permissions-contract.json` fixture, vendored unchanged
  from the public client contract. Its rejected patterns include bare `.` and
  `..`, so the function-grant methods are tested against them directly.

## [0.32.0] - 2026-11-02

### Added

- Server-generated API-key IDs and key-addressed collection/KV permission reads,
  PUT, PATCH and DELETE. Typed before/after changes preserve field restrictions,
  unknown metadata and optional KV prefixes on facet responses.

### Changed

- Permission updates now take `KeyID` and return `CollectionPermissionChange`.
  Use the explicitly named legacy request and method for secret-valued 0.79.2
  updates. A cached authenticated route probe selects the generation, including
  prerelease servers whose version string still reports the older release.

### Fixed

- Generate UTC changelog headings and the suggested release-cap subject from
  `make bump-version`, with isolated regression checks for metadata generation,
  idempotence, invalid input, interactive input and EOF.
- Match the explicit permission-facet Unicode contract using the shared name
  fixture, including accepted format characters and supplementary-plane names.
- Reject malformed UTF-8 collection names and KV permission prefixes before
  capability probes or permission requests, while preserving valid Unicode
  replacement characters.
- Retry failed legacy health reads without losing sanitized error details; cache
  only successfully read stable versions.
- Restrict legacy capability fallback to direct permission-request 404/405
  responses, allowing failed token refreshes to propagate and recover.

## [0.31.1] - 2026-10-23

### Security

- **Require patched Go 1.27.3.** Raise the module's minimum toolchain version so
  local builds and the existing CI version-file selectors use the crypto/x509
  security patch for GO-2026-6809. Document rebuilding applications with the
  patched compiler. No public API or module dependency changes. (#107)

## [0.31.0] - 2026-10-20

### Added

- Three-state field-restriction edits for admin permission updates: omitted
  pointers preserve, pointers to nil slices clear, and slices replace exactly.
  Gate updates on authenticated server 0.79.2 or later, retain unknown metadata
  including nested KV grants, and test the shared recorded contract plus
  concurrent version caching. Extend disposable live coverage and require the
  canonical five-SDK parity audit for Codex, Claude and Copilot. (#104)

- Separate `AdminClient` for API-key creation, listing, revocation,
  current-token permissions and single-collection grant updates. Defaults to
  non-admin creation, preserves field restrictions on reads, redacts
  credential-bearing failures and avoids ambiguous create retries. Includes
  offline boundary tests and an opt-in disposable lifecycle test.
  Field-restriction writes require server support. (#102)

## [0.30.1] - 2026-10-17

### Changed

- Align the Go module release version with the ekoDB client v0.30.1 release.
  There are no Go API or behavior changes.

## [0.30.0] - 2026-10-10

### Added

- **Search execution path.** `SearchResponse.ExecutionPath` preserves the
  server's optional vector-search `execution_path`, including future values.
  (#94)

### Fixed

- **Go 1.27 lint compatibility.** Pin golangci-lint v2.14.0 so local and CI lint
  can read Go 1.27.2 export data; v2.13.0 failed during typechecking.
- **Version bump regression coverage.** An isolated fixture now checks valid,
  repeated, invalid, interactive, and EOF inputs without changing the repo's
  version file. (#87)

## [0.29.0] - 2026-10-08

### Added

- `IndexConfig.Dimension` and `FieldTypeSchemaBuilder.Dimension` set the
  optional vector length a vector index enforces from the first write. Unset
  values are omitted from JSON. (#92)

## [0.28.0] - 2026-10-08

### Added

- `SearchQuery.EfSearch`, `SearchQueryBuilder.EfSearch`, and optional
  vector-index `efSearch` expose HNSW query beam width in the search request and
  schema. Unset values are omitted from JSON. (#90)

### Fixed

- CI does no work on a draft PR and runs when the PR is marked ready. The
  `pull_request` trigger in `unit-tests.yml` now lists
  `types: [opened, synchronize, reopened, ready_for_review]`, and the `lint` and
  `go-tests` jobs carry `!github.event.pull_request.draft` in their `if:`. The
  guard is a no-op on `push` runs. (#88)
- `Upsert` now inserts with the requested ID on a miss and leaves the caller's
  map unchanged. The ID argument wins over a conflicting `record["id"]`; the
  operation remains a non-atomic read and write. (#90)

## [0.27.0] - 2026-09-16

### Added

- Function definitions now retain `transaction_config`, and modeled conditions
  preserve unknown fields while still providing typed access to known fields.
  (#65, #67, #76)
- `TriggerSchedule` runs a schedule immediately through the schedule trigger
  endpoint. (#78)

### Changed

- `StageEmbed` now accepts the input and output field names required by the
  function API, `StageBatchDelete` sends `record_ids`, and
  `StageHttpRequestWithOptions` exposes the server's optional timeout and
  output-field controls without changing existing `StageHttpRequest` calls.
  (#79, #80)
- `BeginTransaction()` can omit its isolation level to use the server default;
  existing calls that pass one isolation level remain source-compatible. (#81)
- Schedule pause and resume operations now update the schedule's `enabled` state
  through the supported update endpoint. (#78)
- KV document-link helpers now use the document-link routes, `KVGetLinks`
  returns the server's array response, and the link/unlink methods retain their
  existing two-result signatures. (#77)

### Removed

- `ChatMessageRequest.ForceSummarize`, which is silently ignored by the chat API
  and no longer has any effect. (#82, #84)

### Fixed

- Atomic update bodies now use lowercase field names in MessagePack mode, action
  sequences use their required JSON wire format, and collection restore reads
  the current `cleared_count` response field. `RestoreRecordStatus` exposes the
  server's `restored` boolean without breaking `RestoreRecord`.
- README examples now use the current schedule-trigger, transaction-config,
  goal-status, and agent-model contracts.
- `make test` now exits nonzero when the Go test command fails, and linked
  worktrees install hooks through Git's resolved hooks path while invalid hook
  state fails loudly. Hook fixtures also isolate nested Git commands from the
  repository running the hook. (#66)

## [0.26.4] - 2026-09-12

### Added

- **`UpdateSchemaConstraints` added.** The schema-update endpoint had no client
  method at all — only `CreateCollection`/`GetSchema` existed. Sends
  `PUT /api/schemas/{collection}` with a `{"constraints": {...}}` body, where
  each field's update object (`field_type`, `default`, `unique`, `required`,
  `enums`, `max`, `min`, `regex`) uses `omitempty` so only set attributes are
  serialized (partial-update semantics). (#75)

### Changed

- **Tags and Releases are cut by CI on a version cap.** A `chore(*): vX.Y.Z`
  merge to `main` tags itself, publishes the Release from this file's block, and
  runs the pkg.go.dev index step. `version.json` is the module's version
  manifest, edited in the cap commit like the other Go repositories'; the
  workflow cross-checks the cap subject against it. `publish.sh` and
  `make bump-version`, which cut tags by hand, are gone. (#72)

### Fixed

- **Releases are now made visible on pkg.go.dev instead of waiting for it.**
  Neither the module proxy nor pkg.go.dev watches GitHub, and the release flow
  only told the releaser to "wait a few minutes": `v0.26.1` through `v0.26.3`
  sat on GitHub and on `proxy.golang.org` while
  `pkg.go.dev/github.com/ekoDB/ekodb-client-go` still listed `v0.26.0` as the
  latest, for three days in the first case. `scripts/index-release.sh` requests
  the version from the proxy, asks pkg.go.dev to fetch it, and polls the version
  page until it renders, failing with the URL and status otherwise; every
  request carries a timeout, the proxy step retries within the same budget
  because its first fetch from origin is not instant after a push, and invalid
  poll settings are rejected before any request. The release workflow runs it
  after the Release is published, `make index-release VERSION=vX.Y.Z` runs it
  alone, and `PUBLISHING.md` now describes the current single-repository release
  rather than a planned move out of a monorepo. Covered by
  `scripts/index_release_test.go`, which drives the script against local
  stand-ins for both services. (#70)

## [0.26.3] - 2026-09-10

### Changed

- **Coordinated client patch release.** Version aligned with `ekodb-client`
  0.26.3, which carries the Kotlin schema-type, `Vector` record serialization
  and HTTP error fixes plus a compatible dependency refresh. No Go client
  changes; `gorilla/websocket` 1.5.3 and `msgpack/v5` 5.4.1 were checked and are
  already the latest releases.

## [0.26.2] - 2026-09-08

### Fixed

- **Search responses now expose `execution_time_ms`.** The Go client previously
  only modeled the obsolete `took_ms` key, so the server's execution timing was
  silently discarded. `TookMs` remains for compatibility with older response
  shapes; Go callers should use `ExecutionTimeMs` for the ekoDB contract.

## [0.26.1] - 2026-09-07

### Fixed

- **`UserFunction` round trips silently destroyed stored pipelines (#63).**
  `FunctionStageConfig` defined `MarshalJSON` but no `UnmarshalJSON`, so every
  pipeline stage of a function read back from the server decoded to an empty
  `Stage` and a nil `Data`. A `GetFunction` → modify → `UpdateFunction` — the
  most ordinary edit there is — overwrote the stored function with a pipeline of
  `{"type": ""}` stages. The update succeeded and returned no error, and the
  stage _count_ survived, so calling code saw a plausible-looking function.

  Two faults compounded. `json:",inline"` is not a real tag — `encoding/json`
  has no inline support, so the option was ignored and `Data` was looked up as a
  key literally named `"Data"`, which the server never sends. And `Stage` was
  tagged `json:"stage"` while `MarshalJSON` has always written `"type"`, so the
  read and write paths disagreed about the field's name.

  `MarshalJSON` being correct is what hid this: a function _created_ in Go
  round-trips fine, so the defect was only reachable on data that came back from
  the server.

  `FunctionCondition` had the identical asymmetry — a `MarshalJSON` with no
  counterpart, and no struct tags at all. To be precise about the blast radius,
  because this was first written too broadly: an `If` stage's condition was
  **not** lost through that method. Nested conditions ride inside the stage's
  `Data` as generic maps and never reach it, so they were lost by the missing
  STAGE decoder. What the new `FunctionCondition.UnmarshalJSON` fixes is an
  API-surface asymmetry — any caller decoding a condition on its own got an
  empty value. Both structs' tags now say `"-"`, stating that the codec owns the
  translation rather than naming wire keys that do not exist.

- **Integers past 2^53 were silently corrupted on every round trip.** A stage's
  payload decoded through `interface{}`, so JSON numbers became `float64`:
  `1234567890123456789` came back as `1234567890123456800`, and
  `-9007199254740993` as `-9007199254740992`. Reachable through `Insert.record`,
  `Update.updates`, `Return.fields` and `JwtSign.claims` — and epoch-NANOSECOND
  timestamps (~1.7e18) sit squarely in the broken range.

  This is the same silent-corruption-on-round-trip failure as the missing
  decoder, one layer down, and it is fixed in the same release deliberately:
  `Data` was never populated before, so no caller can yet be asserting
  `.(float64)` on its contents. This is the only release in which decoding to
  `json.Number` is not a breaking change.

  The original round-trip test could not see this — it compared two generically
  decoded maps, so the corrupted value appeared identically on both sides. The
  new test compares the re-marshalled bytes.

- **`FieldGreaterThan`, `FieldLessThan`, `FieldGreaterThanOrEqual` and
  `FieldLessThanOrEqual` conditions dropped their payload.** All four exist on
  the server and are used by shipped app templates, but `MarshalJSON` had no arm
  for them, so they fell through to the default and emitted only
  `{"type": ...}`. An earlier draft of this entry called that "a client that
  reported success"; that was wrong, and a reviewer corrected it. Both `POST`
  and `PUT /api/functions` deserialize into the typed `UserFunction`, so a
  payload-less condition fails at the request boundary and returns a 4xx. The
  bug is real — the client emitted an invalid condition — but the failure was
  loud, not silent. Builders for all four are now exported.

- **A `"type"` key inside a stage's `Data` could displace the stage
  discriminator**, because `MarshalJSON` wrote the discriminator before copying
  `Data` over it. The discriminator is now written last.

- **A stage with no `"type"` is now an error** rather than an empty stage.
  Decoding a malformed stage into a valid-looking empty one is how the original
  defect stayed silent.

- **An unknown condition type is now preserved verbatim instead of being
  stripped.** An earlier version of this change kept the type and DROPPED the
  payload, defending it as tolerance for a client one version behind the server.
  That defence does not survive scrutiny: it is silent data loss, and the same
  failure this release exists to fix. A caller could read a function, write it
  back, and destroy a condition the client had simply never heard of, with no
  error at any step.

  Erroring instead would have been loud but would have broken the very case the
  drop was meant to protect. The payload is now carried through unchanged, so
  the round trip is lossless for condition types this client does not model,
  with no version coupling.

  **What this does and does not cover, stated precisely**, because the first
  draft of this entry claimed more than the code delivers. Unknown data is
  preserved at _condition-type_ granularity: a condition type this client has
  never heard of survives intact. It is NOT yet preserved at _field_ granularity
  — an unrecognised field inside a condition this client DOES model, such as a
  future `case_sensitive` on `FieldEquals`, is still dropped silently. That is
  the same defect, smaller, and it needs a larger change than this release
  makes.

  The principle being worked toward is that unmodelled data must either fail
  loudly or be preserved, never silently dropped. This release moves the common
  case onto the right side of that line; it does not finish the job, and saying
  otherwise would repeat the overstatement corrected elsewhere in this entry.

- **The condition decoder had the same integer-precision defect as the stage
  decoder.** A comparison operand is caller data and may be an integer past
  2^53; `1700000000000000001` was re-emitted as `1.7e+18`. It now decodes with
  `UseNumber` like the stage payload.

## [0.26.0] - 2026-09-04

### Added

- **`ChatModels` carries `Gemini` and a per-provider `Providers` status map
  (#61).** `GET /api/chat_models` now says _why_ each provider's list looks the
  way it does, so a rejected key is distinguishable from a missing one — both
  were an empty list before. `ChatModels.Gemini []string` and
  `ChatModels.Providers map[string]ChatProviderStatus`, where
  `ChatProviderStatus { Status ChatProviderState; Verified bool; HTTPStatus, Message, ModelCount (pointers, present when the provider answered) }`
  and `IsUsable()` reports `Status == ChatProviderOK`. `ChatProviderState` is a
  string type with constants for the nine documented states; an unknown state
  decodes as its raw string, so a newer server cannot break the client. Both
  fields are `omitempty` and nil from a server that predates them. Pairs with
  the server-side change, tracked internally.
- **`ChatStreamEvent` carries the provider-failure classification.** When a chat
  stream fails because of the LLM provider, the server classifies the failure;
  the `error` event now carries `ErrorKind` (`provider_auth_failed`,
  `provider_permission_denied`, `provider_billing`, `provider_rate_limited`,
  `provider_unavailable`, `provider_unreachable`, `provider_not_configured`,
  `provider_request_error`) and `Provider` — strings, empty when not sent, like
  the event's other optional strings — plus the provider's own `ProviderStatus`
  and `RetryAfterSecs` (pointers, since 0 is a value there), on both SSE and
  WebSocket streams, and `IsProviderFailure()` reports whether they are there. A
  transport failure or a plain server error stays a bare `Error`. The SSE loop
  recognises an error frame by its `event: error` name as well as by an `error`
  key, and on both routes a payload that says `message` instead of `error` is
  still the error rather than a frame to skip. `ChatMessageStream` reads SSE
  lines up to 1 MiB (the scanner's default 64 KiB limit truncated a large token
  or tool payload silently, as `SubscribeSSE` already avoided) and reports a
  stream the scanner could not read to its end as an `error` event
  (`stream read failed: …`) instead of a clean close. The classification travels
  as one unit: without an `error_kind` an event carries no `Provider` /
  `ProviderStatus` / `RetryAfterSecs`, on either route.

## [0.25.0] - 2026-07-14

### Added

- **`Client.HealthStatus() (*HealthStatus, error)`: structured,
  degraded-tolerant health.** Returns a snapshot
  `{Reachable, Status, IntegrityOK, Detail}` parsed from `/api/health`, where
  `Status` is a typed `HealthState` (`HealthOK` / `HealthDegraded`). Its JSON
  form is a safe summary (`reachable` / `status` / `integrity_ok`); `Detail`
  (the full admin body, including internal metrics and collection names) is
  excluded from JSON (`json:"-"`) so surfacing the snapshot cannot leak
  internals, and is read in-process when the raw body is needed. An error is
  returned **only** when the server is unreachable (connection refused, timeout,
  non-2xx, unparseable body); a `degraded` HTTP-200 response is a successful
  result with `Status == HealthDegraded`, not an error. This is the canonical
  way for consumers to distinguish _reachable_ (liveness) from _ok vs degraded_
  (readiness). A missing/odd `status` field fails safe to `HealthDegraded` so
  readiness is never falsely reported as ok. When unreachable it returns a
  **non-nil** snapshot with `Reachable == false` and `Status == HealthUnknown`
  alongside the error, so the value is always safe to read and serializes
  coherently (no empty status). `IntegrityOK` is read from either the public
  `integrity_ok` field or the admin `integrity.healthy` field, so it is correct
  for both response shapes.

- **`HealthState` typed enum with `HealthOK` / `HealthDegraded` /
  `HealthUnknown` constants** for comparing `HealthStatus.Status` type-safely
  instead of against bare literals. `HealthUnknown` is the status of an
  unreachable/unparseable snapshot.

- **`ParseHealthStatus(body []byte) (*HealthStatus, error)`**: the exported,
  standalone interpreter of an `/api/health` body, reused by `HealthStatus()`
  and by non-client probes (e.g. a service that GETs `/api/health` with its own
  HTTP client for circuit-breaking) so every consumer reads health through the
  exact same contract. A parseable body yields a `Reachable` snapshot; an
  unparseable body yields a non-nil snapshot with `Reachable == false` plus an
  error.

### Changed

- **`Client.Health()` is now reachable-only (behavior change).** It previously
  returned an error whenever the server's `/api/health` body was not
  `status == "ok"`, which conflated liveness with readiness and caused callers
  to treat a _degraded-but-serving_ ekoDB as down (blocking startup). `Health()`
  now returns nil whenever the server responds (including when it reports
  `degraded`) and errors only when unreachable. Use `HealthStatus()` for the
  `ok` vs `degraded` distinction. The ekoDB server intentionally returns HTTP
  200 while degraded so liveness probes don't restart a recoverable instance.

## [0.24.0] - 2026-07-07

### Infrastructure

- **golangci-lint bootstrap hardened.** The install directory is now derived
  honoring `GOBIN`, falling back to the first `GOPATH` entry, so a multi-entry
  `GOPATH` no longer expands to an invalid `/a:/b/bin` path. `install.sh` is
  fetched from the pinned `$(GOLANGCI_VERSION)` tag instead of `master` for a
  reproducible bootstrap, and a post-install check fails the target if
  `curl | sh` silently produced no binary.

- **CI now lints, and local/CI lint run identical commands.** CI
  (`unit-tests.yml`) previously ran only `go test` with no lint job, and local
  `make lint` used an unpinned golangci-lint (`@latest`) that silently no-op'd
  if it wasn't installed. Added a gating `lint` job that runs `make lint`,
  pinned golangci-lint to `v2.11.4` in the Makefile (installed on demand), and
  made `make lint` gate with the same flags as the other Go repos. This surfaced
  (and fixed) 5 previously uncaught `errcheck` findings in production code
  (`chat.go`, `client.go`: unchecked `resp.Body.Close()`). The test job now runs
  with `-race` to match the local `make test` target.

- **Test and example counts are no longer hardcoded.** The CI "Test summary"
  step hardcoded `72 tests` (the suite had grown to 417); it now counts
  `func Test` from source at run time. The README's "Examples Repository" line
  hardcoded
  `308 examples across all 6 languages (257 client library + 51 direct API)` — a
  mirror of the ekodb-client example inventory that this standalone repo cannot
  see and so drifts silently. That line now describes the examples by language
  and relies on the link to carry the reader to the live source, with no copied
  numbers.

## [0.23.1] - 2026-07-05

### Infrastructure

- **Added a pull request template** (`.github/PULL_REQUEST_TEMPLATE.md`) so
  contributions capture a consistent summary, testing notes, and checklist.

## [0.23.0] - 2026-06-27

### Added

- **Batch insert/update/delete now forward `transaction_id` to support
  transactional batch writes.** `BatchInsertOptions` / `BatchUpdateOptions` /
  `BatchDeleteOptions` already declared a `TransactionId` field, but the three
  batch methods never sent it — so batch writes staged into an MVCC transaction
  silently executed outside it. The field is now appended as the
  `transaction_id` query parameter to `/api/batch/{insert,update,delete}/…` (the
  server batch handlers already honor it), mirroring the single-record ops.
  Additive/opt-in — callers that don't set `TransactionId` are unaffected.
  Covered by `TestBatchOpsWithTransactionIDQueryParam`. Brings batch-transaction
  parity with the Rust/Python/TypeScript/Kotlin clients.

### Security

- **`ListFunctions` / `ListUserFunctions` now percent-encode the `tags` query
  value.** The tag list was concatenated raw into `?tags=…`, so a tag containing
  query-reserved characters (`&`, `=`) could split into extra query parameters
  (e.g. `a&injected=1` smuggling an `injected=1` param) and produce a malformed
  URL. Both methods now wrap the joined value in `url.QueryEscape`. Defense in
  depth and cross-client consistency with the matching `tags` fix in the other
  `ekodb-client` SDKs. Covered by
  `TestListUserFunctionsEncodesReservedCharsInTags` and
  `TestListFunctionsEncodesReservedCharsInTags`, which assert the value
  round-trips intact and no smuggled param leaks.

## [0.22.0] - 2026-06-23

### Added

- **`SubmitChatToolKeepalive` for in-flight client tools (resets the server-side
  per-tool wait deadline; pairs with ekoDB#530).**
- **Metadata pre-filter for text, vector, and hybrid search (#475).**
  `SearchQuery` gained a `Filters` field and `SearchQueryBuilder` a
  `Filters(filter interface{})` method carrying a canonical `QueryExpression`
  (the same shape produced under `QueryBuilder.Build()`'s `"filter"` key). Only
  records matching the filter are considered as candidates before ranking;
  serialized as `filters` and omitted when unset. The `examples/` search example
  now demonstrates a filtered search. Tests: `TestSearchQueryBuilderFilters`,
  `TestSearchQueryBuilderFiltersOmittedWhenUnset`.

### Tests

- **Regression test for cancelable WebSocket dial (#42, acceptance a).** Added
  `TestWebSocketCloseAbortsStuckDial`, asserting that a dial blocked in the TCP
  connect phase (a non-routable RFC 5737 address) is aborted promptly by
  `Close()` via context cancellation, rather than blocking for the OS connect
  timeout. The test documents the scope boundary: a dial hung in the WebSocket
  upgrade handshake remains bounded by `DefaultDialer.HandshakeTimeout` (45s),
  which gorilla applies as a static read deadline (no `ctx.Done()` watcher in
  that phase) — unchanged before and after the dial fix.

## [0.21.0] - 2026-06-09

### Added

- **Buffered-transaction read-your-writes + savepoints.** ekoDB transactions are
  now enforced and buffered server-side: writes carrying a `transaction_id` are
  staged and applied atomically at commit. `Find`/`FindByID` now accept a
  transaction id so reads see the transaction's own staged writes
  (read-your-writes):
  `FindByID(collection, id, FindByIDOptions{ TransactionId, SelectFields, ExcludeFields })`
  and `Find(collection, query, FindOptions{ TransactionId })`. Added savepoint
  methods `CreateSavepoint`, `RollbackToSavepoint`, and `ReleaseSavepoint`.
  `CommitTransaction` may return an HTTP 409 conflict (retry the transaction)
  when a record it read or wrote was changed by another committed transaction;
  documented on the method.

- **`Client.KVClear()`** — clears the entire KV store via
  `DELETE /api/kv/clear`, filling a client-parity gap (the endpoint was
  previously unreachable from the Go client).

- **`Client.ListUserCollections()`** — lists only user-created collections
  (passing the server's `exclude_internal=true` filter), excluding internal
  chat/system collections. Closes a parity gap: the other clients
  (Rust/TypeScript/Python/Kotlin) already exposed `list_user_collections`.

- **`Client.RefreshToken()`** — eagerly fetches a fresh auth token (bypassing
  the cached one) and returns it. Closes a parity gap: the other clients expose
  a public `refresh_token`, while Go previously only had `ClearTokenCache()`
  (which defers the fetch to the next request).

- **WebSocket msgpack negotiation (transparent binary transport).** On every WS
  (re)connect the client now performs an additive `Hello`/`Welcome` handshake:
  it offers msgpack and, if the server welcomes it, transparently switches that
  connection to binary msgpack frames for both requests and responses; otherwise
  it stays on JSON text. The negotiation is internal, so there are no public API
  changes. Fully back-compatible — a server that does not welcome msgpack (or an
  older server that never answers) leaves the connection on JSON. Incoming
  binary frames are decoded value-identically to JSON (including binary fields,
  which stay number arrays, not base64), so the decoded data is the same
  regardless of negotiated transport.

### Fixed

- **Percent-encode all URL path segments.** `client.go` already escaped its
  CRUD/KV paths, but the chat, functions, goals/tasks/agents, schedules, schema,
  and search endpoints interpolated caller-supplied segments (ids, function
  labels, chat model names like `anthropic/claude-3`, agent names, …) into the
  path without escaping — so a reserved character (`/`, space, `#`, `?`)
  produced a malformed URL the server 404'd. All 60 caller-segment sites now use
  `url.PathEscape`. Behavior is unchanged for segments without reserved
  characters. Covered by new encoding tests (`path_escape_test.go`). Part of the
  cross-client parity fix (ekodb-client #153).

- **`connect()` initializes `ctx`/`cancel` whenever EITHER is nil.** A manually
  constructed `WebSocketClient` that set only one of the pair would panic:
  `cancel` nil → `Close()`/`reconnect()` (which call `ws.cancel()`
  unconditionally); `ctx` nil → `sendRequest()`/subscribe loops (which deref
  `ws.ctx` via `context.WithTimeout` / `ws.ctx.Done()`). `connect()` now derives
  a cancelable context whenever either field is unset, covering all manual-
  construction combinations. Regression tests
  `TestWebSocketConnectInitsCancelWhenCtxSetWithoutCancel` and
  `TestWebSocketConnectInitsCtxWhenCancelSetWithoutCtx`.

- **WebSocket response routing no longer risks misrouting an unmatched ack.**
  The single-pending-request fallback in `routeRequestResponse` keyed off "no
  top-level message-id field" — but a messageId extracted from the payload did
  not set that flag, so a present-but-unmatched id (e.g. a best-effort
  `Unsubscribe` ack, or a late response for an already-settled request) could be
  delivered to whatever single request was still pending. It now suppresses the
  fallback whenever a message-id field is present anywhere (top level or
  payload) with a usable value — including a present-but-unparseable id —
  matching the TypeScript client's truthiness check. Only a response with no
  usable id at all falls through to the sequential-request heuristic.
- **WebSocket dial is now cancelable.** `connect()` uses
  `DialContext(ws.ctx, …)` instead of `DefaultDialer.Dial`, so `Close()`/context
  cancellation can abort an in-flight dial (a reconnect-loop dial no longer
  blocks a clean shutdown until the handshake timeout).
- **Reconnect no longer revives a zombie connection.** If every subscription is
  removed while the reconnect loop is backing off (e.g. an in-flight `Subscribe`
  failed and deleted its subscription after the drop spawned the loop),
  `reconnect()` now exits before dialing instead of reconnecting with nothing to
  replay.
- **`Unsubscribe` now tells the server to stop streaming.** It sends a
  best-effort WebSocket `Unsubscribe` frame (the server already handles it) in
  addition to the local teardown, so the server stops pushing mutations for the
  collection instead of streaming until the connection drops.

### Documentation

- Clarified the `QueryBuilder.Page` doc comment: values below 1 clamp to page 1,
  unlike `Client.Paginate`, which returns an error for `page < 1` (only the
  offset calculation matches).

## [0.20.0] - 2026-06-04

### Removed

- **Removed the query-builder `regex()` filter** from all clients — the server
  has no regex filter operator, so it 400'd (or, in Rust, silently fell back to
  substring `Contains`). Removed until server-side regex filtering is available
  (tracked internally). Breaking: callers using `regex()` should switch to
  `contains` / `startsWith` / `endsWith`.

### Changed

- **BREAKING: `QueryBuilder.Page` is now 1-indexed** (#38). `Page(1, n)` is the
  first page (skip 0), matching `Client.Paginate`; previously `Page` was
  0-indexed (`page * pageSize`), so the two pagination APIs disagreed. Page
  numbers below 1 clamp to the first page. Callers using the old 0-indexed
  `Page` must add 1 to their page numbers.
- **BREAKING: `ChatMessageStream` now takes a `context.Context`** (#34). The
  signature is now `ChatMessageStream(ctx, sessionID, request)`, matching the
  ctx-first convention already used by `SubscribeSSE`. The streaming goroutine
  select-sends on `ctx.Done()`, so cancelling the context releases the goroutine
  and the underlying connection even when the consumer stops draining the
  channel — previously it could block forever on a full buffer and leak.
  Regression test `TestChatMessageStreamCancellation`. Callers must pass a
  context (e.g. `context.Background()`).

### Fixed

- **WebSocket `connect()` no longer leaks a socket on a close/dial race** (#41).
  `Dial` takes no context, so a `Close()` that ran while a dial was in flight
  could tear down the previous connection and then have the completed dial
  overwrite `ws.conn` with a freshly-opened socket that was never closed.
  `connect()` now re-checks `closing` (atomically against `Close()`, which sets
  it under `ws.mu` before nil'ing `ws.conn`) after dialing: if the client is
  closing it closes the new connection and returns an error instead of storing
  it. Regression test added.
- **WebSocket subscriptions now auto-reconnect** (#37). On an unexpected
  disconnect the client no longer closes every subscription channel and gives
  up. It now reconnects with capped exponential backoff + jitter (200ms → ~5s),
  re-sends the `Subscribe` request for every tracked subscription, and resumes
  delivery on the SAME caller-held channels. Each (re)connect reads a FRESH
  token from the parent client, so a since-expired JWT is refreshed
  transparently instead of permanently locking the connection out. In-flight
  request and chat-stream callers are failed with an error on the drop (instead
  of hanging), and an intentional `Close()` cleanly stops the reconnect loop.
  Previously a transient drop permanently closed all subscriptions and a stale
  token could never recover. Covered by
  `TestWebSocketReconnectResumesSubscription`,
  `TestWebSocketReconnectDialsWithToken`, and
  `TestWebSocketCloseStopsReconnection`.
- **Network-error retries use exponential backoff with full jitter** (#36).
  Replaced the fixed 3s delay with a capped exponential schedule (200ms → 5s)
  plus full jitter, so concurrent clients don't retry in lockstep. Covered by
  `TestRetryBackoffBase` / `TestRetryBackoffJitterBounds`. (Making the retry
  sleep itself context-cancellable requires threading a `context.Context`
  through the request path and is tracked as follow-up work.)
- **Data race on `rateLimitInfo`** (#33). `extractRateLimitInfo` wrote the field
  on every response while `GetRateLimitInfo` / `IsNearRateLimit` read it without
  synchronization. Added a dedicated `sync.RWMutex` guarding all access; the
  write now publishes a fully-built value under the lock. Regression test
  `TestExtractRateLimitInfoNoDataRace` runs clean under `-race`.
- **`GetValue` no longer corrupts user objects** (#35). It previously unwrapped
  any object containing a `value` key, so a legitimate object like
  `{"value": 1, "currency": "USD"}` lost its sibling fields on read. It now only
  unwraps a genuine typed wrapper (both `type` and `value` present) and passes
  every other object through untouched. Covered by
  `TestGetValuePassesThroughUserObjectWithValueKey`.
- **Corrected the serialization-default docstring** (#38). The
  `NewClientWithConfig` comment claimed "Default is JSON" although the zero
  value selects MessagePack.

## [0.19.0] - 2026-06-02

### Added

- **`CompactChat(chatID string, keepRecent *int)` for on-demand chat history
  compaction** (ekodb #43). Calls the new `POST /api/chat/{id}/compact`
  endpoint, which folds older messages into a summary and marks the originals
  forgotten to reclaim context-window budget. Returns a `CompactChatResponse`
  (`Folded`, `KeptRecent`, `SummaryChars`, `SummaryMessageID *string`,
  `AlreadyCompact`). `keepRecent` is a pointer so it's omitted when nil (server
  defaults to the session's `max_context_messages`). Mirrors the existing chat
  methods; covered by `TestCompactChat` / `TestCompactChatAlreadyCompact`.

### Changed

- **Bumped Go toolchain pin from 1.24.0 to 1.25.0** in `go.mod` and dropped the
  separate `toolchain go1.24.2` directive. Aligns with the Go 1.25 requirement
  used across the rest of the platform. No code changes — 355 unit tests still
  pass.

## [0.18.1] - 2026-04-29

### Added — Server-side chat cancel (WebSocket)

- **`WebSocketClient.CancelChat(chatID string) error`** — new method that sends
  a `CancelChat` WS message with
  `{ "type": "CancelChat", "payload": { "chat_id": "<id>" } }`. The ekoDB server
  fires the matching `CancellationToken`, drops the in-flight LLM HTTP call, and
  skips persisting the assistant message. Brings the Go client to parity with
  the Rust client's `WebSocketClient::cancel_chat` (ekodb_client 0.18.1).
- **No-op semantics**: cancelling a `chat_id` with no in-flight stream is safe
  server-side and does not error — callers can fire it speculatively.
- **Wire-format test** — `TestWebSocketCancelChat` pins the `type: "CancelChat"`
  tag and `payload.chat_id` field name (both load-bearing on the server) and
  asserts the payload carries exactly `chat_id` and no extra fields. Catches
  accidental rename / shape drift across version boundaries.

## [0.18.0] - 2026-04-18

### Added (2026-04-26 — crypto + concurrency stage builders)

- **11 new crypto stage builders** matching ekoDB 0.42.0's new stored-function
  stages:
  - `StageHmacSign(input, secret, outputField, algorithm, encoding)` and
    `StageHmacVerify(...)` (HMAC-SHA256/384/512). Pass `""` for `algorithm` /
    `encoding` to use the server defaults.
  - `StageAesEncrypt(plaintext, key, outputField, keyEncoding)` and
    `StageAesDecrypt(...)` (AES-256-GCM, fail-closed decrypt).
  - `StageUuidGenerate(outputField)` (RFC 4122 v4).
  - `StageTotpGenerate(secret, outputField, *opts)` and
    `StageTotpVerify(code, secret, outputField, *opts)` (RFC 6238). New
    `TotpOptions` struct carries the optional digits / period / algorithm / skew
    fields.
  - `StageBase64Encode(input, outputField, *urlSafe)` and
    `StageBase64Decode(...)`.
  - `StageHexEncode(input, outputField)` and `StageHexDecode(...)`.
  - `StageSlugify(input, outputField)`.
- **4 new concurrency stage builders** wrapping ekoDB's atomic KV primitives:
  - `StageIdempotencyClaim(key, ttlSecs, outputField)`.
  - `StageRateLimit(key, limit, windowSecs, outputField, onExceed)` — pass `""`
    for `onExceed` to use the default `"fail"` mode.
  - `StageLockAcquire(key, ttlSecs, outputField)` and
    `StageLockRelease(key, token, outputField)`.
- **Tests** — 7 new test functions covering shape + optional-field omission for
  HMAC, AES+UUID, TOTP, Base64+Hex+Slugify, the four concurrency stages, and
  JSON round-trip for all 11 new types.

**Requires ekoDB >= 0.42.0** for these stages to execute on the server.

### Added (2026-04-26 — JWT + EmailSend + path-routed function fields)

- **`StageJwtSign(claims, secret, outputField, *expiresInSecs, algorithm)` and
  `StageJwtVerify(tokenField, secret, outputField, algorithm)`** — Go bindings
  for ekoDB's HMAC JWT stages (HS256 / HS384 / HS512). Claims marshal to JSON;
  pass `""` for `algorithm` to default to HS256.
- **`StageEmailSend(to, subject, body, from, apiKey, *opts)` +
  `EmailSendOptions` struct** — Go binding for the SendGrid v3 `mail/send`
  integration stage. Optional `ReplyTo`, `Provider`, `HTML`, and `OutputField`
  fields on `EmailSendOptions` for the full surface.
- **`HTTPMethod` + `HTTPPath` on `UserFunction`** (both `*string`, `omitempty`).
  Lets a stored function answer to `GET /api/route/users/:id` via the ekoDB
  server's path-routed dispatcher.
- **Tests** — 4 JWT builder-shape / JSON round-trip cases and 3 EmailSend shape
  cases. Server-side reject paths (wrong secret, expired token, unsupported
  algorithm) are covered by server-side integration tests. Two new
  `TestUserFunction_jsonIncludesHTTPFieldsWhenSet` /
  `_jsonOmitsHTTPFieldsWhenNil` tests guard the `http_method` / `http_path` JSON
  tags + omitempty behavior for the path-routed dispatcher.

## [0.17.0] - 2026-04-12

### Added

- **Five new function stage builders: `StageTryCatch`, `StageParallel`,
  `StageSleep`, `StageReturn`, `StageValidate`** — Feature-parity bindings for
  ekoDB's error-handling, control-flow, response-formatting, and validation
  stages. Previously only the server supported these; any stored function using
  them would fail to round-trip through the Go client.
  - `StageTryCatch(tryFunctions, catchFunctions, outputErrorField)` — try/catch
    for graceful failure recovery.
  - `StageParallel(functions, waitForAll)` — concurrent execution of multiple
    stages.
  - `StageSleep(durationMs)` — delay execution (accepts int or placeholder
    string).
  - `StageReturn(fields, statusCode)` — shape the final response object.
  - `StageValidate(schema, dataField, onError)` — JSON schema validation before
    processing.

- **Three new crypto-primitive stage builders: `StageBcryptHash`,
  `StageBcryptVerify`, and `StageRandomToken`** — Feature-parity bindings for
  ekoDB 0.41.0's new stored-function crypto stages. Lets Go apps build a pure
  stored-function auth flow (`users_register = Validate + BcryptHash + Insert`,
  `users_login = FindOne + BcryptVerify + If`) without hosting a bcrypt or
  CSPRNG dependency at the app layer.
  - `StageBcryptHash(plain, outputField string, cost *int)` — hashes a plaintext
    (typically `"{{password}}"`) with bcrypt; `cost` defaults to 12 when nil.
  - `StageBcryptVerify(plain, hashField, outputField string)` — reads the stored
    hash from `working_data[0][hashField]`, verifies, and writes a boolean into
    `outputField`. Pair with `StageIf` for login.
  - `StageRandomToken(bytes int, encoding, outputField string)` — draws `bytes`
    bytes (1..=1024) from the OS CSPRNG and encodes as `"hex"` (default),
    `"base64"`, or `"base64url"`. Pass `""` for the server default.

  Sensitive call-time inputs (the password the user just typed) flow through the
  normal text-level `"{{password}}"` placeholder. Operator secrets (peppers,
  data keys) continue to use `"{{env.NAME}}"` sourced from the ekoDB config's
  `environment_vars` whitelist.

  Requires ekoDB >= 0.41.0. 6 new tests in `functions_test.go`
  (`TestStageBcryptHash_withExplicitCost`,
  `TestStageBcryptHash_omitsCostWhenNil`,
  `TestStageBcryptVerify_wiresAllFields`,
  `TestStageRandomToken_withExplicitEncoding`,
  `TestStageRandomToken_omitsEncodingWhenEmpty`,
  `TestCryptoStages_jsonRoundTrip`) — full Go suite: 327/327 passing.

- **`Parameter(name)` helper for structural placeholder construction** — New
  top-level function in `functions.go` that returns the
  `map[string]interface{}{"type": "Parameter", "name": name}` shape ekoDB's
  `resolve_json_parameters` recognizes inside `StageInsert`'s `record`,
  `StageUpdate` / `StageUpdateById` / `StageFindOneAndUpdate` `updates`,
  `StageBatchInsert`'s per-record entries, and any `QueryExpression` filter
  value. This is the structural alternative to text-level `"{{name}}"`
  placeholders — use it when the parameter is a whole-object record or a value
  whose type would otherwise be lost on a raw-JSON round-trip (Binary, DateTime,
  UUID, Decimal, Duration, Number, Set, Vector). Requires ekoDB >= 0.41.0 for
  the mutation-stage parameter-resolution consistency fix. New tests in
  `functions_test.go` cover Insert, UpdateById, Update (filter-based), and
  BatchInsert including JSON round-trip verification.

## [0.16.0] - 2026-04-01

### Added

- **`agent_id` field on chat sessions** — `CreateChatSessionRequest` and
  `ChatSession` structs now include an optional `AgentID` field to associate a
  session with a named agent.

- **Client tool fields on `ChatMessageRequest`** — Added `ClientTools`,
  `ConfirmTools`, and `ExcludeTools` optional fields plus `ClientToolDef` struct
  for HTTP/SSE chat message requests. Mirrors the WebSocket `ChatSendOptions`
  fields.

- **`SubmitChatToolResult()`** — New HTTP method to submit a client tool result
  for an in-flight SSE chat stream, unblocking ekoDB's tool loop.

- **`SubscribeSSE()`** — Subscribe to collection mutations via SSE (Server-Sent
  Events). Accepts a `context.Context` for cancellation and returns an
  `*SSESubscription` with `Events` and `Err` channels. Use when WebSocket
  connections aren't available. Supports `FilterField`/`FilterValue` options.

## [0.15.2] - 2026-03-28

### Fixed

- **Search score injection** — `HybridSearch()` and `TextSearch()` now inject
  `_score` into returned records. Previously scores were stripped when mapping
  search results to records, causing all scores to read as 0.

## [0.15.1] - 2026-03-25

### Added

- **Full WebSocket CRUD parity** — 14 new methods on `WebSocketClient`:
  `Insert`, `Query`, `FindByID`, `Update`, `Delete`, `BatchInsert`,
  `BatchUpdate`, `BatchDelete`, `TextSearch`, `DistinctValues`,
  `UpdateWithAction`, `CreateCollection`, `ListCollections`, `DeleteCollection`.
  All use `messageId` for concurrent request correlation via `sendCRUD` helper.

- **Schema cache** (`schema_cache.go`) — `SchemaCache` struct with LRU eviction,
  TTL expiry, and realtime invalidation via WS `SchemaChanged` events. Enable
  with `client.EnableSchemaCache(5*time.Minute, 100)`.

- **`SchemaChanged` event handling** — WS dispatcher routes `SchemaChanged`
  events to the schema cache for automatic invalidation when schema/primary_key
  changes.

- **`ConnectWS()`** — Convenience method on `Client` that derives the WS URL
  from the base URL (http→ws, https→wss) and attaches the schema cache
  automatically.

- **`ExtractRecordID(collection, record)`** — On both `Client` and
  `SchemaCache`. Uses cached `primary_key_alias` first, then falls back to
  `"id"` / `"_id"`. Handles typed wrapper format.

- **`QueryOptions`** — Struct for WS `Query` method with `Filter`, `Sort`,
  `Limit`, `Skip` fields.

## [0.15.0] - 2026-03-25

### Added

- **Server-side `ExecuteTool`** — `Client.ExecuteTool(toolName, params, chatID)`
  delegates to ekoDB's `POST /api/chat/tools/execute` endpoint. All collection
  filtering, permission enforcement, and internal collection blocking happen
  server-side. Accepts optional `chatID` for memory-tool context. Returns
  `nil, nil` on 404/405 so callers can fall back to chat/LLM routing. New
  `ExecuteToolRequest`/`ExecuteToolResult` types.

### Fixed

- **`ExecuteTool` 404/405 fallback used fragile string matching** — Was using
  `strings.Contains(err.Error(), "404")` which could false-positive on unrelated
  error bodies. Now uses `errors.As` to type-assert `*HTTPError` and checks
  `StatusCode` directly.

## [0.14.0] - 2026-03-23

### Added

- **JWT expiry-based token caching** — The client now extracts the `exp` claim
  from JWT tokens and proactively refreshes 60 seconds before expiry, matching
  the Rust client's `AuthManager` behavior. Previously tokens were cached
  indefinitely until a 401 triggered a reactive refresh. New
  `extractJWTExpiry()` function decodes the JWT payload (URL-safe base64 no-pad)
  without signature verification. Falls back to a 1-hour TTL if JWT decoding
  fails.

- **`ClearTokenCache()` exported method** — Clears the cached token and expiry,
  forcing a fresh token fetch on the next request.

- **Goal template CRUD methods** — New client methods for managing goal
  templates: `GoalTemplateCreate`, `GoalTemplateList`, `GoalTemplateGet`,
  `GoalTemplateUpdate`, `GoalTemplateDelete`. Calls `/api/chat/goal-templates`
  endpoints on the ekoDB server.

- **`ContextWindow` field on `ChatStreamEvent`** — The `end` event now includes
  `ContextWindow uint32` with the model's context window size in tokens. Allows
  clients to display context usage and warn when approaching limits.

- **SSE chat message streaming** — New `ChatMessageStream()` method on `Client`
  streams chat responses via Server-Sent Events over plain HTTP. Returns a
  `chan ChatStreamEvent` (same type as WebSocket `ChatSend`). Calls
  `POST /api/chat/{id}/messages/stream`. Simpler alternative to WebSocket
  streaming that works behind reverse proxies without upgrade support.

### Removed

- **Query index management methods** — Removed `CreateQueryIndex`,
  `ListQueryIndexes`, `DeleteQueryIndex`, `ExplainQuery` (deleted `indexes.go`).
  These endpoints require admin auth (`admin_filter`) and do not belong in the
  client library.

- **Search index management methods** — Removed `CreateSearchIndex`,
  `ExplainTextSearch`, `ExplainVectorSearch`, `ExplainHybridSearch` (deleted
  `search_indexes.go`). These endpoints require admin auth (`admin_filter`) and
  do not belong in the client library.

### Fixed

- **HTTP client timeout no longer kills SSE streams** — Replaced
  `http.Client.Timeout` (which aborts entire requests including streaming
  response bodies) with a `net.Dialer.Timeout` on a custom `http.Transport`. The
  dial timeout still protects against unresponsive servers during connection
  setup, but SSE streams like `RawCompletionStream` can now run indefinitely
  without being killed.

### Added

- **Search index management methods** — `CreateSearchIndex`,
  `ExplainTextSearch`, `ExplainVectorSearch`, `ExplainHybridSearch` for creating
  search indexes and explaining search query execution plans.

- **KV document linking methods** — `KVGetLinks`, `KVLink`, `KVUnlink` for
  linking and unlinking documents to KV keys.

- **Schedule management methods** — `CreateSchedule`, `ListSchedules`,
  `GetSchedule`, `UpdateSchedule`, `DeleteSchedule`, `PauseSchedule`,
  `ResumeSchedule` for full CRUD and lifecycle management of scheduled tasks.

- **`RawCompletionStreamWithProgress` streaming callback** — New method that
  works like `RawCompletionStream` but accepts an `onToken func(string)`
  callback invoked for each token as it arrives. Allows callers to display
  real-time incremental output during long-running LLM calls.

- **Goal CRUD & lifecycle methods** — `GoalCreate`, `GoalList`, `GoalGet`,
  `GoalUpdate`, `GoalDelete`, `GoalSearch`, `GoalComplete`, `GoalApprove`,
  `GoalReject`, `GoalStepStart`, `GoalStepComplete`, `GoalStepFail`. Full
  coverage of the `/api/chat/goals` endpoints including step-level lifecycle
  transitions.

- **Task CRUD & lifecycle methods** — `TaskCreate`, `TaskList`, `TaskGet`,
  `TaskUpdate`, `TaskDelete`, `TaskDue`, `TaskStart`, `TaskSucceed`, `TaskFail`,
  `TaskPause`, `TaskResume`. Full coverage of the `/api/chat/tasks` endpoints
  including due-task polling and lifecycle transitions.

- **Agent CRUD methods** — `AgentCreate`, `AgentList`, `AgentGet`,
  `AgentGetByName`, `AgentUpdate`, `AgentDelete`, `AgentsByDeployment`. Full
  coverage of the `/api/chat/agents` endpoints including lookup by name and by
  deployment ID.

## [0.13.0] - 2026-03-18

### Added

- **SSE streaming raw completion** — New `RawCompletionStream()` method. Calls
  `POST /api/chat/complete/stream` and parses SSE events. Keeps the connection
  alive with heartbeat events, preventing reverse proxy timeouts on deployed
  instances.

### Fixed

- **Auth in RawCompletionStream** — Uses proper JWT token exchange via
  `getToken()`/`refreshToken()` instead of the raw API key.

- **`GetIntValue` now accepts `json.Number`, numeric strings, and all integer
  types** — Previously only handled `int`, `int64`, and `float64`. Now accepts
  `int8-64`, `uint8-64`, `float32`, `json.Number`, and numeric strings (e.g.,
  `"42"`). This fixes silent zero-value returns when ekoDB records contained
  values in these types.
- **`GetFloatValue` now accepts `json.Number`, numeric strings, and all numeric
  types** — Previously only handled `float64`, `int`, and `int64`. Now accepts
  `float32`, `int8-64`, `uint8-64`, `json.Number`, and numeric strings.
- **`GetBoolValue` now accepts string and numeric representations** — Previously
  only handled `bool`. Now accepts `"true"/"false"`, `"1"/"0"`,
  `"yes"/"no"/"y"/"n"/"on"/"off"`, and numeric values (non-zero = true). This
  fixes silent false returns for boolean fields stored as strings.

### Added

- **Atomic field actions** — New `UpdateWithAction()` and
  `UpdateWithActionSequence()` methods for safe concurrent field modifications:
  increment/decrement counters, push/pop/shift/unshift arrays,
  multiply/divide/modulo arithmetic, append strings, remove array items, and
  clear fields. Sequence variant applies multiple actions atomically in a single
  request. 5 new unit tests.

- **Full WebSocket dispatcher** — Rewrote `WebSocketClient` with a
  goroutine-based read loop that routes incoming messages by type. New methods:
  `Subscribe()` (returns `<-chan MutationNotification` for real-time collection
  change notifications with optional filter), `ChatSend()` (returns
  `<-chan ChatStreamEvent` with chunk/end/toolCall/error events for streaming
  chat responses), `RegisterClientTools()` (registers client-side tool
  definitions), and `SendToolResult()` (returns tool execution results to the
  server). New types: `MutationNotification`, `ChatStreamEvent`,
  `ClientToolDefinition`, `ChatSendOptions`, `SubscribeOptions`. Channel-based
  concurrency with `sync.Mutex` protection. 11 new unit tests with httptest
  WebSocket server.

- **`GetChatTools()` method** — Returns all built-in server-side ekoDB chat tool
  definitions via `GET /api/chat/tools`. Returns `[]map[string]interface{}` with
  `name`, `description`, and `parameters` per tool. Used by planning agents to
  dynamically discover available tools.

- **`RawCompletion()` method** — Stateless raw LLM completion via
  `POST /api/chat/complete`. Accepts a `RawCompletionRequest` with
  `SystemPrompt`, `Message`, and optional `Provider`, `Model`, `MaxTokens`
  fields. Returns a `*RawCompletionResponse` with a `Content` string. Use this
  for structured-output tasks that must be parsed programmatically without
  session or history overhead.

- **`RawCompletionRequest` and `RawCompletionResponse` types** — New types in
  `chat.go` for the raw completion API.

- **`DistinctValues()` method** — New method for retrieving all unique values
  for a specific field across records in a collection. Accepts a
  `DistinctValuesQuery` with optional filter, `BypassRipple`, and `BypassCache`
  flags. Returns a `*DistinctValuesResponse` with `Collection`, `Field`,
  `Values` (sorted), and `Count`.

- **`DistinctValuesQuery` and `DistinctValuesResponse` types** — New types for
  the distinct values API in `search.go`.

## [0.12.0] - 2026-03-11

### Added

- **`POST /api/embed` direct endpoint support** — `Embed()` now calls the
  server's `/api/embed` endpoint directly instead of creating temporary
  collections and scripts. Much faster and cleaner.

- **`EmbedBatch()` method** — Generate embeddings for multiple texts in a single
  request.

- **`EmbedRequest` and `EmbedResponse` types** — New types for the embed API.

- **`ToolConfig` and `ToolChoice` types** — New types for configuring tool
  calling in chat sessions. `ToolConfig` controls enabled tools, allowed
  collections, max iterations, write permissions, and tool choice strategy.

- **`MaxTokens`, `Temperature`, `ToolConfig` on `CreateChatSessionRequest`** —
  Control LLM generation parameters and tool calling per session.

- **`MaxIterations`, `ToolConfig` on `ChatMessageRequest`** — Override tool
  config and max iterations on a per-message basis.

- **`MaxContextMessages`, `BypassRipple`, `Memory` on `UpdateSessionRequest`** —
  Allow updating context window size, ripple sync, and memory on existing
  sessions.

- **`MergeStrategyInterleaved`** — Added `Interleaved` merge strategy for
  round-robin message merging from source sessions.

- **`BypassRipple` on `MergeSessionsRequest`** — Control ripple replication
  during session merge operations.

- **`BoolPtr`, `Float32Ptr`, `Int32Ptr` helpers** — Convenience functions for
  creating pointers to bool, float32, and int32 values.

### Fixed

- **`EmbedBatch()` missing input validation** — Added early return with error
  when `texts` slice is empty, preventing unnecessary HTTP requests. Added
  response length validation to catch server-side mismatches.

### Testing

- **`Embed()` / `EmbedBatch()` unit tests** — Added tests for successful embed,
  batch embed, empty input validation, and response count mismatch.

## [0.11.1] - 2026-02-14

### Fixed

- **Thread-safe token management** — Added `sync.RWMutex` to protect the `token`
  field on `Client`, eliminating a data race where concurrent goroutines could
  read stale tokens indefinitely after a server restart
- **Double-check token refresh** — `refreshTokenIfStale()` skips redundant HTTP
  refresh calls when another goroutine has already refreshed the token,
  preventing thundering herd 401 errors on the server after instance restarts
- **WebSocket token read** — `WebSocket()` now reads the token via the
  thread-safe `getToken()` accessor instead of directly accessing the field

## [0.11.0] - 2026-02-08

### Added

- **Chat Models API** — Query available AI models across providers:
  - `GetChatModels()` — Retrieve all available chat models from all providers
    (OpenAI, Anthropic, Perplexity)
  - `GetChatModel(providerName string)` — Retrieve available models for a
    specific provider
  - `GetChatMessage(sessionID, messageID string)` — Get a specific chat message
    by ID
  - `ChatModels` struct — Contains lists of available models by provider
- **User Functions API** — Reusable function sequences with lifecycle
  management:
  - `SaveUserFunction(userFunction UserFunction)` — Create a new reusable user
    function
  - `GetUserFunction(label string)` — Retrieve a user function by label
  - `ListUserFunctions(tags []string)` — List all user functions, optionally
    filtered by tags
  - `UpdateUserFunction(label string, userFunction UserFunction)` — Update an
    existing user function
  - `DeleteUserFunction(label string)` — Delete a user function
  - `UserFunction` struct — Label, Name, Description, Version, Parameters,
    Functions, Tags, ID, CreatedAt, UpdatedAt
- **Collection utilities**:
  - `CollectionExists(collection string)` — Check if a collection exists
    (returns bool)
  - `CountDocuments(collection string)` — Count all documents in a collection

### Changed

- Updated README with `CountDocuments` return type and `GetChatModels` signature

## [0.10.0] - 2026-01-27

### Changed

- **Breaking**: `StageKvGet` signature simplified — removed `outputField`
  parameter
  - Old: `StageKvGet(key string, outputField *string)`
  - New: `StageKvGet(key string)`
  - Returns `{value: <data>}` on hit, `{value: null}` on miss

### Fixed

- **KVBatchSet value handling** — Fixed value wrapping: now directly uses the
  entry value map instead of double-wrapping in `{"value": ...}`. Added
  validation that value is a `map[string]interface{}` and not nil

## [0.9.0] - 2026-01-27

### Added

- **Field Projection** — Control which fields are returned in query results:
  - `FindByIDWithProjection(collection, id string, selectFields, excludeFields []string)`
    — Find by ID with field whitelist/blacklist
  - `SelectFields()` / `ExcludeFields()` on `QueryBuilder` — Projection methods
    for query builder
- **KV Batch Operations** — Efficient multi-key access in single requests:
  - `KVBatchGet(keys []string)` — Retrieve multiple keys
  - `KVBatchSet(entries []map[string]interface{})` — Set multiple key-value
    pairs with optional TTL
  - `KVBatchDelete(keys []string)` — Delete multiple keys
- **StageSWR** — Stale-While-Revalidate function stage for external API caching:
  - Automatic workflow: KV cache check → HTTP request → KV cache set → optional
    audit storage
  - Supports parameter substitution (e.g., `"user:{{user_id}}"`)
  - TTL accepts duration strings (`"15m"`, `"1h"`), integers (seconds), or ISO
    timestamps
- **ScriptCondition types** — Recursive condition system for function If/control
  flow:
  - `ConditionHasRecords()`, `ConditionFieldExists(field)`,
    `ConditionFieldEquals(field, value)`
  - `ConditionCountEquals(count)`, `ConditionCountGreaterThan(count)`,
    `ConditionCountLessThan(count)`
  - `ConditionAnd(conditions)`, `ConditionOr(conditions)`,
    `ConditionNot(condition)`
  - Custom `MarshalJSON()` for adjacently-tagged serialization matching Rust
    server's serde format

### Changed

- **Breaking**: `ScriptCondition` JSON serialization now uses adjacently-tagged
  format
  - Old: `{"type": "FieldEquals", "field": "x", "value": "y"}`
  - New: `{"type": "FieldEquals", "value": {"field": "x", "value": "y"}}`
  - `HasRecords` remains simple: `{"type": "HasRecords"}`

### Testing

- Added `projection_test.go` — QueryBuilder projection and
  FindByIDWithProjection tests (294 lines)
- Added `client_kv_batch_test.go` — KV batch operation tests (205 lines)
- Added `condition_test.go` — ScriptCondition serialization tests (330 lines)
- Added `swr_test.go` — StageSWR serialization and format tests (243 lines)

## [0.8.0] - 2026-01-06

### Added

- **Options structs** — Variadic options pattern for cleaner, extensible method
  signatures:
  - `InsertOptions` — TTL, BypassRipple, TransactionId, BypassCache
  - `UpdateOptions` — BypassRipple, TransactionId, BypassCache, SelectFields,
    ExcludeFields
  - `DeleteOptions` — BypassRipple, TransactionId
  - `FindOptions` — Filter, Sort, Limit, Skip, Join, BypassCache, BypassRipple,
    SelectFields, ExcludeFields
  - `UpsertOptions` — TTL, BypassRipple, TransactionId, BypassCache
  - `BatchInsertOptions`, `BatchUpdateOptions`, `BatchDeleteOptions`
- **Convenience methods** for ergonomic API usage:
  - `Upsert(collection, id string, record Record, opts ...UpsertOptions)` —
    Atomic insert-or-update (tries update first, falls back to insert on 404)
  - `FindOne(collection, field string, value interface{})` — Find single record
    by field value
  - `Exists(collection, id string)` — Check if record exists by ID (returns
    bool)
  - `Paginate(collection string, page, pageSize int)` — Paginated retrieval
    (1-indexed pages)
  - `RestoreRecord(collection, id string)` — Restore a deleted record from trash
  - `RestoreCollection(collection string)` — Restore all deleted records in a
    collection
- **Search projection** — Added `SelectFields` and `ExcludeFields` to
  `SearchQuery` and `SearchQueryBuilder`

### Changed

- **Breaking**: All CRUD method signatures now accept variadic options structs
  instead of positional parameters:
  - `Insert(collection, record, opts ...InsertOptions)` (was `...string` for
    TTL)
  - `Update(collection, id, record, opts ...UpdateOptions)`
  - `Delete(collection, id, opts ...DeleteOptions)`
  - `Find(collection, query, opts ...FindOptions)`
  - `BatchInsert(collection, records, opts ...BatchInsertOptions)`
  - `BatchUpdate(collection, updates, opts ...BatchUpdateOptions)`
  - `BatchDelete(collection, ids, opts ...BatchDeleteOptions)`

### Testing

- Added `convenience_test.go` — Tests for Upsert, FindOne, Exists, Paginate (184
  lines)
- Comprehensive client tests for all new option structs and convenience methods
  (800+ lines added to `client_test.go`)

## [0.7.1] - 2026-01-03

### Added

- Comprehensive unit tests across all client methods
- Test coverage for CRUD operations, batch operations, collections, KV store,
  transactions, search, functions, and chat operations
- Unit test suite in `client_test.go` and `query_builder_test.go`

### Fixed

- Standardized isolation level constants and validation
- Error handling improvements across all operations
- Transaction isolation level type consistency

## [0.7.0] - 2026-01-03

### Added

- Transaction support with full CRUD operations
- Transaction isolation levels (ReadUncommitted, ReadCommitted, RepeatableRead,
  Serializable)
- Savepoint support for nested transactions
- KV store utilities:
  - `KVExists()` - Check if key exists
  - `KVIncrement()` - Atomic counter increment
  - `KVDecrement()` - Atomic counter decrement
  - `KVAppend()` - Append to list values
- Dependabot configuration for automated dependency updates

### Changed

- Enhanced transaction API with better error handling
- Improved documentation for transaction methods

## [0.6.1] - 2026-01-02

### Added

- Type-specific getValue helpers for extracting values from ekoDB responses
- `getStringValue()`, `getIntValue()`, `getBoolValue()`, `getFloat64Value()`,
  `getMapValue()`, `getSliceValue()` utility functions
- Simplified value extraction from nested field structures

### Changed

- Updated examples to use new type utility functions
- Improved type safety in example code

## [0.6.0] - 2025-12-31

### Added

- **Functions and Scripts** support
  - `CreateFunction()` - Register server-side functions
  - `ExecuteFunction()` - Execute registered functions
  - `ListFunctions()` - List all available functions
  - `GetFunction()` - Get function details
  - `UpdateFunction()` - Update existing functions
  - `DeleteFunction()` - Remove functions
- Function versioning support (optional tags)
- Dynamic function examples with runtime variables
- Standardized inter-stage function composition

### Changed

- Enhanced function execution with better variable handling
- Improved function stage configuration

## [0.5.0] - 2025-12-21

### Added

- Self-improving RAG (Retrieval-Augmented Generation) helper functions
- RAG utilities in `rag_helpers.go`:
  - `CreateRAGPipeline()` - Set up RAG workflows
  - `QueryRAG()` - Execute RAG queries
  - `OptimizeRAGEmbeddings()` - Improve embeddings over time
- Enhanced documentation for RAG patterns

### Changed

- Removed example files (consolidated in main ekodb-client repository)
- Updated dependencies
- Improved README formatting

## [0.4.0] - 2025-12-20

### Added

- **Functions and Scripts** - Initial implementation
- Server-side function execution support
- Script management operations
- Function examples and documentation
- Example count tracking in README

## [0.2.0] - 2025-11-05

### Added

- **MessagePack serialization** support for binary data transfer
- **Gzip compression** for reduced bandwidth usage
- Configurable serialization format (JSON or MessagePack)
- Compression toggle for all requests
- Performance improvements with binary protocol

### Changed

- Updated client to support MessagePack + Gzip
- Enhanced test suite with compression benchmarks
- Updated dependencies:
  - Added `github.com/vmihailenco/msgpack/v5`

### Fixed

- Code formatting and linting improvements

## [0.1.4] - 2025-10-14

### Changed

- Updated Makefile with improved commands
- Enhanced README with better formatting and examples
- Documentation improvements

## [0.1.3] - 2025-10-14

### Fixed

- Removed incorrect repository references
- Corrected package documentation

## [0.1.2] - 2025-10-14

### Added

- `Regex()` query method for pattern matching
- Enhanced README with more examples

### Changed

- Improved query builder documentation

## [0.1.1] - 2025-10-14

### Fixed

- Updated `publish.sh` script for standalone repository
- Corrected publishing workflow

## [0.1.0] - 2025-10-14

### Added

- Initial Go client library release
- Core CRUD operations:
  - `Insert()`, `Find()`, `FindByID()`, `Update()`, `Delete()`
- Batch operations:
  - `BatchInsert()`, `BatchUpdate()`, `BatchDelete()`
- Collection management:
  - `CreateCollection()`, `ListCollections()`, `DeleteCollection()`
- Query builder with fluent API:
  - Filters: `Eq()`, `Ne()`, `Gt()`, `Gte()`, `Lt()`, `Lte()`, `In()`,
    `Contains()`, `StartsWith()`, `EndsWith()`
  - Sorting: `SortBy()`, `SortDesc()`
  - Pagination: `Skip()`, `Limit()`
  - Projection: `Fields()`
  - Logical operators: `And()`, `Or()`, `Not()`
- Search operations with BM25 scoring
- Schema management and validation
- WebSocket support for real-time queries
- KV store operations:
  - `KVGet()`, `KVSet()`, `KVDelete()`, `KVList()`
- TTL support for automatic document expiration
- Comprehensive error handling
- Rate limit tracking
- Retry logic with exponential backoff
- API key authentication
- Full documentation and examples

### Dependencies

- `github.com/gorilla/websocket` v1.5.3
- Go 1.24.0+
