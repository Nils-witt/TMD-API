# Clean Code refactoring plan — `api`

Checked against the [Clean Code summary](https://gist.github.com/wojteklu/73c6914cc446146b8b533c0988cf8d29).
Analysis date: 2026-11-24. I looked at 305 Go files (≈1 550 non-test functions, 297 tests) with an
AST scan (function length, argument count, bool arguments, nesting depth) and targeted greps, then
read the hotspots by hand.

Re-checked on 2026-11-24 against `e9ee18a` (service bus over RabbitMQ, webhook task actions). The new
`servicebus` and `domain/taskaction.go` code already follows the rules: small functions and the
`TaskAction` interface instead of a kind switch. It adds no new points, only updated counts.

## Summary

The codebase is already in good shape. It has a clean architecture (domain / usecase / delivery /
infrastructure), constructor injection that is wired only in `cmd/server/main.go`, strict
golangci-lint and wrapped errors. Only 7 functions are over 60 lines, there is almost no
commented-out code and there are no TODOs. What's left is a small set of recurring patterns:

| # | Theme | Rules violated | Effort | Priority |
|---|-------|----------------|--------|----------|
| 1 | `NewRouter` is ~400 lines | Functions: small, do one thing | M | High |
| 2 | `buildApp` is ~210 lines with 8 args | Functions: small, fewer arguments | M | High |
| 3 | `isAdmin bool` passed through the usecase layer | No flag args; be consistent; Law of Demeter | M | High |
| 4 | Other bool flag arguments | No flag args | S–M | Medium |
| 5 | `WorkflowEngine.eventOf` switch on entity type | Prefer polymorphism; small functions | M | Medium |
| 6 | Entity type names as raw strings | Value objects; searchable names | S | Medium |
| 7 | Defaults applied inside `NewRouter` | Keep configurable data high; boundary conditions | S | Medium |
| 8 | Repeated `nil → []T{}` normalisation | Needless repetition; boundary conditions | S | Medium |
| 9 | Repeated HTTP-2xx checks in clients | Needless repetition; boundary conditions | S | Low |
| 10 | Magic numbers | Named constants | S | Low |
| 11 | Long functions with deep nesting | Small; don't break indentation | M | Medium |
| 12 | Constructors with 6–9 positional args | Fewer arguments | S | Low |
| 13 | Tests: huge multi-assert tests, `time.Sleep` | One concept per test; fast; repeatable | M | Medium |
| 14 | Repo hygiene | Boy-scout rule | XS | Low |

Each point below says **where**, **what is wrong** and **what to change**. Work in small PRs, one
theme each, and run `make lint test` after each step. Behaviour must not change: these are pure
refactorings.

---

## 1. Split `NewRouter` (`internal/delivery/http/router.go:183`, ~397 lines)

**Problem.** One function sets up the engine, middleware, defaults, MCP, the event stream and every
route group. It does many things and is hard to scan.

**Changes.**
1. Keep `NewRouter` as a short orchestrator that calls one function per concern:
   - `newEngine(d) (*gin.Engine, error)`: trusted proxies, raw path, global middleware, metrics, CORS.
   - `registerPublic(api, d)`: `/health`, `/version`, `/ready`.
   - `registerEvents(api, d, proxyAuth)` and `registerMCP(api, d, authn, proxyAuth)`.
   - One `registerXxx(v1, routeMW)` per resource group (missions, logbook, tasks, patients, UHS,
     catalogs, messages, reports, admin/access, …), placed directly under `NewRouter` in calling order.
2. Bundle the shared per-route middleware (`expensive`, `transfer`, `export`, `ifMatch`) into a small
   `routeMiddleware` struct so the register functions take 2 arguments, not 6.
3. Keep the `/api`, `/auth` and `/docs` groups in `router.go` (CLAUDE.md rule). Moving the register
   functions into sibling files `routes_*.go` in the same package is fine.
4. Run `router_test.go` unchanged as the safety net.

## 2. Split `buildApp` (`cmd/server/main.go:295`, ~213 lines, 8 parameters)

**Problem.** The composition root is one long function, and its argument list mixes config with
ready-made infrastructure.

**Changes.**
1. Add an `infra` struct (`pool`, `redisClient`, `blobs`, `verifier`, `log`, `build`, `start`) and
   pass `buildApp(cfg, infra)`.
2. Split it into steps that each return a typed struct:
   `newCluster` (leases, registry, heartbeat) → `newRepositories` (exists) →
   `newBackgroundJobs` (user sync, workflow engine, change listener) → `newServices` →
   `newRouterDeps`.
3. Apply the same struct-argument treatment to `newIntegrations` (5 args), `newLogouts` (6) and
   `newMetrics` (6).

## 3. Replace `isAdmin bool` with caller identity from context (27 uses)

**Problem.** The handler computes `h.isAdmin(c)` and passes it as a flag argument into
`MessageTagService.{List,Create,Update,Delete}` (`internal/usecase/messages.go:494-590`),
`ReportService`, `GroupService` and `IdentityService`. `LayoutService` does the same thing a different
way (`LayoutActor{IsAdmin}`, `internal/usecase/layouts.go:27`). Permissions, though, are read from the
context (`requirePermission(ctx, …)`). That makes three ways to express "who is calling", which is
inconsistent and a hidden flag.

**Changes.**
1. Have the `Permissions` middleware put "is admin" into the session or permission set in the
   context, next to the permissions it already stores.
2. Add `requireAdmin(ctx) error` and `isAdmin(ctx) bool` helpers in `usecase` (next to
   `requirePermission`).
3. Remove the `isAdmin` parameter from usecase methods and from the `handler/services.go` interfaces.
   Remove `LayoutActor.IsAdmin`, or the whole `LayoutActor` if only the username is left and it can
   come from the context.
4. Update the handler tests' fakes. Behaviour tests in `internal/delivery/http/*_test.go` must still pass.

## 4. Remove the remaining bool flag arguments

Split each one into two intention-revealing functions, or a small option type where callers vary:

| Location | Today | Proposal |
|---|---|---|
| `usecase/uhs.go:38` | `List(ctx, all, activeOnly bool)` | `ListOwnScope(ctx, f)` / `ListAll(ctx, f)` with `UHSFilter{ActiveOnly}` |
| `usecase/messages.go:494` | `List(ctx, isAdmin, includeDeleted bool)` | after #3: `List(ctx)` / `ListIncludingDeleted(ctx)` |
| `usecase/layouts.go:68` | `List(ctx, a, all bool, p)` | `ListOwn` / `ListAll` |
| `usecase/tasks.go:191,207` | `SetDone(…, done bool)`, `SetArchived(…, archived bool)` | `MarkDone`/`MarkUndone`, `Archive`/`Unarchive`. HTTP handlers map the request body to the right call |
| `usecase/tasks.go:339` | `toggle(at, by, on, actor)` | `stamp(actor)` / `clear()` helpers |
| `usecase/logbook.go:202` | `PinFile(ctx, id, pinned bool)` | `PinFile` / `UnpinFile` |
| `postgres/users.go:127` | `SetDisabled(ctx, id, disabled bool)` | `Disable` / `Enable` |
| `handler/reports.go:239` | `servePDF(c, signed bool)` | pass the loader function: `servePDF(c, h.reports.OpenPDF)` vs `…OpenSignedPDF` |
| `handler/reports.go:264` | `toReportResponse(r, withData bool)` | `toReportSummary(r)` + `toReportDetail(r)` |
| `usecase/missionexport.go:101,134`, `reports.go:72,385` | bool `preview`/`signed` style flags | split the same way |
| `cmd/server/discovery.go:107` | `newUnitsWatcher(…, bool)` | named option struct |

Bool *setters* that mirror a JSON field one-to-one (repository `List(…, includeDeleted)`) can stay
if they turn into a filter struct field instead of a positional bool.

## 5. Replace the entity-type switch in `WorkflowEngine.eventOf` (`usecase/workflowengine.go:337`, 85 lines, depth 4)

**Problem.** A `switch entry.EntityType` with inline logic per type. Adding a trigger source means
editing this function, which makes the code rigid.

**Changes.**
1. Define `type eventSource interface { eventOf(ctx, domain.AuditEntry) (domain.WorkflowEvent, bool, error) }`.
2. Write one small type per entity (`missionEvents`, `taskEvents`, `missionUnitEvents`,
   `patientLinkEvents`, which already exists as `patientEventOf`), each holding only the repositories
   it needs (Law of Demeter).
3. `WorkflowEngine` keeps a `map[domain.EntityType]eventSource` that the constructor builds.
   `eventOf` becomes a lookup.
4. Move the "which change is a trigger" decision (for example `done_at` nil→set = `TriggerTaskDone`)
   into pure functions in `domain` and unit-test them separately.
5. Apply the same approach to `usecase/units.go:233` (`switch ev.Type`) if it grows further.

## 6. Make entity types a value object

**Problem.** Table and entity names (`"missions"`, `"tasks"`, `"mission_units"`, `"patient_missions"`,
`"logbook_types"`, `"file_types"`, …) appear as raw strings in `workflowengine.go`, `workfloweffects.go`,
`changes.go`, `postgres/*` and `integrity.go`. A typo compiles fine.

**Changes.**
1. Add `type EntityType string` with constants in `domain` (`EntityMissions`, `EntityTasks`, …).
2. Use it in `AuditEntry.EntityType`, `ChangeFeed.changed`, `softDelete`/`requireActive` and the
   integrity table list.
3. Leave JSON tag names and `writeList` keys alone, because they are wire format, not entity types.

## 7. Move defaults out of `NewRouter`

**Problem.** `NewRouter` silently fills in `d.Ready`, `d.Changes` and `d.Shutdown` when they are nil
(`router.go:225-235`). Nil-handling for configuration is buried in a low-level function, and a
missing dependency in production goes unnoticed.

**Changes.**
1. Have `main.go` always set these fields.
2. Add a `Deps.withDefaults()` used only by tests (or a test helper `testDeps()`), so production
   wiring is explicit.
3. Optionally add `Deps.validate()`, which returns an error for required-but-nil services (the struct
   comments already mark several as "required").

## 8. Put empty-list normalisation in one place (49 copies)

**Problem.** The pattern `if list == nil { list = []T{} }` is repeated in usecases and repositories.

**Changes.**
1. Do it once at the boundary where it matters. Either `collect(...)` in `postgres` always returns a
   non-nil slice, or the JSON response writers (`writeList`) normalise it.
2. Delete the 49 copies. A grep test or review checklist keeps them from coming back.

## 9. Share the HTTP status checks in the outbound clients

**Problem.** `resp.StatusCode/100 != 2` and `>= 200 && < 300` appear 7 times across `webhook`,
`backupstatus`, `gotenberg` and `unitserver`, each with its own body-drain and error formatting.

**Changes.**
1. Add a small internal package (for example `internal/infrastructure/httpx`) with
   `IsSuccess(code int) bool` and `ErrorFromResponse(resp, limit) error`, which reads a bounded body
   snippet and returns a typed error.
2. Switch the four clients over to it.

## 10. Replace magic numbers with named constants

| Location | Literal | Name |
|---|---|---|
| `cmd/server/main.go:304,318,368` | `leaseTTL/3` | `leaseRenewInterval(ttl)` or `const leaseRenewDivisor = 3` |
| `handler/mcptokens.go:148` | `256` | `maxUsernameLength` (check whether `domain` already has one) |
| `handler/reports.go:260` | `max-age=31536000` | `const immutableCacheControl` |
| `webhook/client.go:73,170` | `10`, `64<<10` | `maxIdleConns`, `maxDrainBytes` |
| `rediscluster/client.go:37` | `100` | `scanBatchSize` |
| `middleware/requestid.go:42`, `servicebus/message.go:141,273`, `blobfs/store.go:127` | `16`, `32`, `12` | `requestIDBytes`, `nonceBytes`, `keyBytes`, … |
| `usecase/missions.go:346` | `±90`, `±180` | `domain.Coordinates.Valid()` (value object) |

## 11. Flatten long, deeply nested functions

Hotspots with nesting depth 4 or more than 50 lines:

| Function | Lines / depth | Change |
|---|---|---|
| `usecase/workflowengine.go:133` `Run` | 56 / 4 | extract the loop body into `processBatch` |
| `delivery/http/handler/events.go:260` `eventStream.run` | 56 / 4 | split the read loop, write loop and ping/keep-alive into methods; keep the goroutine handling in one place (*separate multi-threading code*) |
| `handler/events.go:149` `Serve` | 56 / 2 | extract `authenticate` and `upgrade` |
| `usecase/missionunits.go:43` `List` | 52 / 4 | extract `authorizeListFilter(ctx, f)` and `filterReadable(ctx, list)` |
| `postgres/logbook.go:92` `CreateEntry` | 49 / 4 | extract `insertEntry`, `insertFiles` and `loadEntryWithFiles` |
| `usecase/messages.go:179` `Create` | 77 / 2 | split into validate → resolve recipients → persist → notify |
| `usecase/connections.go:139` `checkAll` | 63 / 3 | one `check(target)` per connection kind |
| `config/config.go:266` `Load` | 61 / 2 | `load()` then `validate()` per section |
| `postgres/transports.go:64` `Request` | 58 / 2, 5 args | request struct, then extract the SQL steps |
| `postgres/integrity.go:192,285` `verifyTables` / `verifyTriggers` | 54 each | share one `verify(kind, expected, actual)` diff routine |
| `usecase/backup.go:69` `Status` | 40 / 4 | extract the per-instance fetch |
| `domain/permission.go:334` `withRequirements` | 19 / 4 | early-return helper |

Also: `domain/workflow.go:137-144` ignores `wc.Set` errors with `_ =`, and the reason is only in a
comment. Either have `Set` return no error for validated paths (`mustSet`), or handle the error. The
caller should not need to know that "the paths are valid".

## 12. Use parameter structs in long constructors

`NewWorkflowEngine` (9 args, `usecase/workflowengine.go:102`), `NewEventsHandler` (7),
`NewMissionExportService` (6), `NewMessageService` (6), `RunExclusive` / `RunHeartbeat` (6),
`PatientRepository.Create` (6) and the `uhs.go` statistics helpers (6).

**Change.** Use a `…Deps`/`…Params` struct, as `ExportSources` and `MCPDeps` already do. That makes
the existing style the one rule everywhere (*be consistent*). For the statistics helpers, bundle
`(ctx, q, scope, from, to, …)` into a `statsQuery` value.

## 13. Tests

**Problems.**
- Very large scenario tests: `TestMessageEndpoints` has 41 assertions, `TestUserRepository` 36,
  `TestUHS` 26 and `TestUserFunctionsAndGrants` 25. One failure hides the rest and the test names say
  little.
- `time.Sleep` in 14 test files (18 uses), for example `events_test.go`, `ifmatch_test.go`,
  `bus_test.go` and `logout_test.go`. These are slow and can be flaky, which breaks *fast* and
  *repeatable*.

**Changes.**
1. Split the big tests into `t.Run` subtests named after the behaviour ("creates a global tag only
   as admin"), with one concept per subtest. Shared setup goes into a fixture helper.
2. Replace sleeps with injected clocks (`now func() time.Time` already exists in places), channels or
   a polling `eventually(t, cond, timeout)` helper (11 such call sites already exist, so reuse them).
3. For `ifmatch_test.go`, where the sleep is likely there to get distinct timestamps, inject the
   timestamp instead.

## 14. Repo hygiene (boy-scout rule)

- `bin/server` and `coverage.out` are ignored, so that's fine. Confirm that `.idea/workspace.xml`
  and `universalGoApi.iml` stay untracked.
- `testLDAPConnection/` (Node scratch tool with `node_modules`) is ignored. Remove it, or move it to
  `tools/` with a README if it is still useful.
- `entities.md` (419 lines): check whether it duplicates `openapi.yaml.tmpl`. If it does, keep only
  one source of truth.

---

## Suggested order

1. #14, #10, #6, #8, #9: small and mechanical, and they reduce noise for the later diffs.
2. #3, then #4: change the signatures early, before the larger splits touch the same files.
3. #7, #1, #2: router and composition root.
4. #5, #11, #12: usecase and infrastructure internals.
5. #13: tests, partly done alongside each step above.

## Done when

- `make lint test` and `make cover-check` pass after every PR.
- There are no `isAdmin bool` parameters left in `usecase`.
- No non-test function is over 60 lines and none nests deeper than 3.
- No raw entity-type strings remain outside `domain` constants and SQL.
- No `time.Sleep` remains in tests, except where a test documents real wall-clock behaviour.

---

## Status (2026-11-24, branch `refactor/clean-code`)

All 14 points are implemented. `make lint test` passes and so does `make cover-check` (85.7 %). No
non-test function is over 60 lines or nests deeper than 3, there are no `isAdmin` parameters left in
`usecase`, and the API is unchanged (same routes, requests and responses).

Where the implementation deviates from the plan above:

- **#3** The caller's groups and admin flag are now in the request context (`domain.Caller`, set by
  the `Permissions` middleware). `LayoutActor.IsAdmin` really meant "holds `layouts.manage`", so the
  layout use case now checks that permission directly. The groups, layouts, message-tags and
  reports handlers no longer depend on the identity service.
- **#4** Two flags stay: the private `MissionExportService.export(…, intermediate)` (its public
  callers are already split, and `Preview` mirrors one request field) and
  `newUnitsWatcher(…, allowHTTP)` (a setting fixed at construction, not a branch chosen per call).
- **#6** `domain.EntityType` is used where the application acts on entity types: the audit log, the
  workflow engine and the workflow effects. Table names passed to SQL helpers such as `softDelete`
  and `requireActive` stay strings, because they are SQL.
- **#9** `internal/infrastructure/httpx` shares the status check, the bounded error message and the
  body drain. Each client keeps its own error type, because callers rely on those types.
- **#11** `domain.runAction` no longer discards `WorkflowContext.Set` errors. If a node's output
  cannot be stored, the step now fails. Validation should make this impossible, but it was
  previously silent.
- **#7** `NewRouter` now returns an error for missing required dependencies (`Deps.validate`)
  instead of filling in defaults.
- **#12** Four functions keep 6 parameters: `serveDownload`, `runAction`,
  `PatientRepository.RemoveMission` and `userFunctionRepository.replace`.
- **#13** Polling now goes through `testutil.Eventually`. Five sleeps stay because they wait on real
  wall-clock behaviour: Postgres millisecond timestamps (`ifmatch_test`), a slow client
  (`deadline_test`), Redis TTL expiry (`rediscluster_test`), a "nothing else happens" check
  (`discovery_test`) and the feed's backoff (`units_changes_test`).
- **#14** No change needed (see the point itself).

Not verified: the composition root (`cmd/server/wiring.go`) has no tests, and the server was not
started against real services after the `buildApp` split.
