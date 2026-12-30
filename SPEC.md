# fourd-go: a database/sql driver for 4D

Status: specification for 0.1.0. Live test port: **19835**.

## 1. Why

Go is the language of small services and command line tools, and of Grafana's data source plug-ins. With a `database/sql` driver a 4D database gets HTTP services, exporters and dashboards without touching the 4D application. No Go driver for 4D was found; [`tabularis-4d`](https://github.com/miyako/tabularis-4d) by the same owner has a small Go client inside, but no reusable package.

`go get github.com/miyako/fourd-go`, import, query.

First users: a 4D developer who wants a Prometheus exporter or a small REST service; whoever writes the Grafana plug-in for 4D.

## 2. Scope

In 0.1: the driver with contexts, prepared statements, transactions, column types, named parameters; the command `fourdq`, which runs a query and prints a table, CSV or JSON lines, as example and diagnostic tool. The two newest Go releases.

Not in 0.1: an ORM dialect, a Grafana plug-in (its own project later), generated keys.

## 3. Architecture and the cgo decision

The driver is built on SQLlib_4D through cgo. Go users expect `go get` to work without CMake or submodules, and module downloads do not contain submodules, so:

- The C sources of the pinned SQLlib_4D release are **copied** into `internal/clib/` by `scripts/vendor-sqllib.sh`, unchanged, with a file that records tag, commit and hashes. CI fails if they differ from that tag. (This replaces the submodule of appendix A.1.)
- cgo compiles them with the system's C compiler. Windows needs MinGW-w64.
- **TLS** needs OpenSSL, which `go get` cannot bring along. The default build has none. The build tag `fourd_openssl` links it through pkg-config. Without the tag every `sslmode` except `disabled` is an error that names the tag; `preferred` is also an error, so that nobody gets plain text unawares.
- The shim (`shim.c`) opens the socket and logs in itself, because the library's connect cannot be interrupted, and it depends on the `out_of_step` flag, new in SQLlib_4D 2.0.1.
- All cgo is in one internal package behind a small interface (`dial`, `exec`, `fetch`, `close`, `abort`). A backend in pure Go, with `crypto/tls`, cross compilation and no C compiler, could later replace it without changing the API. What was learnt towards that decision, including a comparison with the client in `tabularis-4d`, is in [docs/BACKEND.md](docs/BACKEND.md).

cgo costs per call, so a page crosses the border once and is decoded in Go. Go memory passed to C follows the pointer rules; tests run with `GODEBUG=cgocheck=1` and the race detector.

## 4. API

```go
import (
    "database/sql"
    _ "github.com/miyako/fourd-go"
)

db, err := sql.Open("fourd", "fourd://reports:secret@db.example.com:19812/?sslmode=verify_full")
rows, err := db.QueryContext(ctx, "SELECT ID, name FROM Customers WHERE city = ?", "Paris")
```

- Driver name `fourd`; DSN is a URL with the keys `connect_timeout, read_timeout, page_size, image_types, sslmode, sslrootcert, sslcert, sslkey, sslhostname`. `fourd.Config`, `ParseDSN`, `FormatDSN`, and `NewConnector(Config)` for `sql.OpenDB`. `Config.String()` hides the password.
- Implements `driver.DriverContext, Connector, QueryerContext, ExecerContext, ConnPrepareContext, ConnBeginTx, Pinger, SessionResetter, Validator, NamedValueChecker`, and the `RowsColumnType…` interfaces: `ScanType, DatabaseTypeName, Nullable, Length`.
- `?` and `sql.Named` with `:name` or `@name`.
- Prepared statements exist on the client only, as 4D has no prepare step without execution. `NumInput` comes from the scanner.
- **Contexts.** A deadline or cancel shuts the socket down; the call returns `ctx.Err()`, and `database/sql` drops the connection through `Validator`. No goroutine is left behind.
- An error 4D reports within a transaction ends it (see A.3). Further statements are refused with SQLSTATE 25P02, and `Commit` rolls back and returns an error. The driver counts the transactions that SQL text starts and ends (4D goes by the first word), so the same holds for them. With inner transactions, all have to be rolled back; `Commit` and `Rollback` end them all. `BeginTx` within a transaction is an error (25001).
- A connection that goes back to the pool with an open transaction is closed.
- Outside a transaction, UPDATE, DELETE, INSERT ... SELECT and INSERT of several rows run in a transaction of the driver's. If the context ends, the connection is closed or the transaction rolled back.
- `BeginTx` accepts the default isolation; others and `ReadOnly` return an error. `Result.LastInsertId` returns an error; `RowsAffected` works.
- A connection lost while idle gives `driver.ErrBadConn`, so that the pool retries, but **only** if nothing of the statement was sent. If anything was sent the error is a `fourd.Error` with SQLSTATE 08S01 instead.
- `fourd.Error{Code int64, SQLState, Message string}` with `errors.As`; `errors.Is(err, fourd.ErrDuplicate)` and a few others. There is none for a missing value, because 4D reports it as a duplicate (1248).
- The `Nullable` of a result's columns is unknown: 4D does not tell. `sql.Conn.Raw` reaches `TLSActive() bool`.
- `localhost` tries IPv4 first.

## 5. Types

| 4D | Go out | Go in |
| --- | --- | --- |
| Boolean | `bool` | `bool` |
| Integer types | `int64` | all integer types; `uint64` over the maximum is an error |
| Real | `float64` | `float32`, `float64` |
| Alpha, Text, UUID | `string` | `string`, `fmt.Stringer` only through `driver.Valuer` |
| Date | `time.Time`, midnight UTC; empty date is NULL | `time.Time`, by its own calendar date and clock, never converted between zones |
| Time | `fourd.Duration` (scans from and to `time.Duration`) | `time.Duration` |
| BLOB, Picture | `[]byte` | `[]byte` |
| Object | `[]byte`; JSON through `CAST` | an error |

`fourd.NullDuration` and use with `sql.Null[T]` are covered by tests.

Helpers: `fourd.QuoteIdentifier` (which drops `]`, since 4D cannot express it in a name), `fourd.Tables(ctx, db)`, `fourd.Columns(ctx, db, table)`.

## 6. fourdq

```
fourdq -dsn "$FOURD_DSN" "SELECT * FROM Customers LIMIT 10"
```

`-format table|csv|jsonl`, `-tables`, `-columns TABLE`; reads SQL from standard input too. The password comes from the DSN in the environment or `FOURD_PASSWORD`; the documentation advises against giving it as an argument. Exit codes 0, 1 (SQL error), 2 (usage), 3 (connection).

## 7. Tests

`go test ./...` with a replay server in Go; `-race`; `go vet`, `staticcheck`, `govulncheck`; a goroutine leak check; a fuzz test of the placeholder scanner and the page decoder; benchmarks of a 10,000-row read, kept in the repository.

## 8. Distribution

A Go module is its tag: `v0.1.0`, documented on pkg.go.dev, which needs runnable examples. Tagging publishes source only and so needs no signing. `fourdq` binaries are attached only when they are signed as in appendix A.5; until then `go install` is the documented way.

## 9. Milestones

1. Vendoring, cgo layer, connect, query, all types.
2. Parameters, transactions, contexts, errors, pool behaviour.
3. Column types, helpers, `fourdq`, fuzzing.
4. TLS tag, Windows, documentation, v0.1.0.

Accepted when: `go get` followed by the README's example builds on a clean macOS, Linux and Windows machine with a C compiler and nothing else; the suite passes with `-race`; 1,000 cancelled queries leave no goroutine, socket or C allocation behind.

---

# Appendix A. Rules shared by all SQLlib_4D siblings

## A.1 Foundation

- Built on [SQLlib_4D](https://github.com/miyako/SQLlib_4D) (`lib4d_sql`, C, multi-licensed, used under BSD), as a git submodule at `third_party/SQLlib_4D`, pinned to a release tag. This project needs 2.0.1 or newer, and `internal/clib` is the tag v2.0.2. (v0.1.0, when the project was still called go-fourd, was tagged shortly before that release, from the same commit, b849c72.) Nothing in the submodule is edited here; defects go upstream.
- `FOURD_OPTIONS` (host, TLS, page size, protocol version) and the public `FOURD_API` functions in `lib4d_sql/fourd.h` are the only interface used, wherever that is enough. Where it is not, isolate the use of internals in one file and list it in the README's developer section.
- The library is linked statically into the binary. Only the entry points the host needs are exported (macOS `-exported_symbol`, Linux version script, Windows `.def`), so that names never clash with other modules in the process.
- A connection is not thread safe. The binding serialises calls on one connection, and never holds a runtime-wide lock (GIL and the like) while waiting for the network.
- New code is written from scratch under the MIT licence, "Copyright (c) 2026 Keisuke Miyako". Code is not copied from other drivers. `THIRD_PARTY_NOTICES.md` covers SQLlib_4D and, in binaries, OpenSSL.
- [PDO_4D](https://github.com/miyako/PDO_4D) (MIT, same owner) is the reference implementation for behaviour, tests, build scripts and release workflow. Read it first; its solutions may be reused.

## A.2 Connection settings, the same in every sibling

| Setting | Default | Meaning |
| --- | --- | --- |
| host, port | `localhost`, `19812` | |
| user, password | | |
| connect timeout | 30 s | Covers TCP, TLS and LOGIN |
| read timeout | 0 = none | Longest wait for one answer |
| page size | 100 | Rows per FETCH-RESULT |
| image types | empty | Formats wanted for pictures; empty = as stored |
| sslmode | `disabled` | `disabled`, `preferred`, `required`, `verify_ca`, `verify_full` |
| ssl ca / cert / key / hostname | | PEM paths; name expected in the certificate |

The documentation states plainly that password and data travel unencrypted unless `sslmode` says otherwise, and that only `verify_full` proves the server's identity. Secrets never appear in error messages, logs, or a connection's printed form.

## A.3 What is known about 4D

From PDO_4D (tested against 4D 21.2) and tabularis-4d. Confirm each point against the live fixture when the project first depends on it, and correct this file where 4D disagrees.

**SQL**

- Identifiers are quoted with brackets: `[order date]`. Double quotes and backticks are errors. Strings use single quotes, doubled inside; a backslash is an ordinary character.
- Column names come back in capitals, unless `*` or an alias is used: `SELECT name AS [name]`.
- `SELECT … LIMIT n OFFSET m` works. Derived tables (`FROM (SELECT …)`) cannot be parsed. Joins, subqueries in predicates, views and `CAST` exist. Probe anything else before relying on it, and record the result in the repository.
- Placeholders are `?`. A scanner that rewrites named ones has to skip strings, `[names]`, `--` and `/* */` comments.
- One statement per request. No generated-key retrieval: there is no equivalent of last insert id.
- `COUNT(*)` can be NULL instead of 0 when nothing matches.
- `SELECT` needs a FROM. `day` is a reserved word. A name cannot contain `]`.
- In the system tables, `UPPER(…)` combined with another condition finds nothing, and comparisons are case-sensitive.
- Transactions: `START TRANSACTION`, `COMMIT TRANSACTION`, `ROLLBACK TRANSACTION`. Isolation levels cannot be chosen. A server has one database; there is no `USE`.
- **An error ends the transaction.** 4D rolls back at most errors in a statement (seen with 1102 and 1248, not with 1301 or an error in a row), says nothing, and commits what follows at once. The number alone does not decide: 1113 does both.
- **Outside a transaction, a failed statement keeps the rows it had already changed:** UPDATE, DELETE, INSERT ... SELECT, and INSERT with several rows (`VALUES (5), (1)` with a duplicate 1 stores 5). 4D's setting "SQL Autocommit" (off by default) is said to prevent it.
- 4D rolls back when the connection is closed.
- An error in a row after the first page crashes the server (4D 21.2, found by fourd-dotnet).
- If the first record a table ever had is read inside the transaction that added it, and then rolled back, 4D cannot read the table (error 1220) until another record is added (21.2, 21.3 LTS, 21 R5). Without the read it is fine.
- A `UNIQUE` column in a table without a primary key rejects every insert with 1248; `PRIMARY KEY` works.
- DDL locks the schema: parallel DDL fails with 1208 or 1167. `CREATE TABLE` reports one affected row.

**Values**

| 4D | Wire type | Notes |
| --- | --- | --- |
| Boolean | `VK_BOOLEAN` | |
| Integer, Long Integer | `VK_BYTE`, `VK_WORD`, `VK_LONG` | |
| Integer 64 bits | `VK_LONG8` | |
| Real | `VK_REAL` | IEEE double; there is no exact decimal |
| Alpha, Text, UUID | `VK_STRING`, `VK_TEXT` | UTF-16LE from the library, with a length in code units |
| Date | `VK_TIME` in the library's naming | Has a time part, normally zero. A zero date (year, month and day 0) is 4D's empty date |
| Time | `VK_DURATION` | Milliseconds; may exceed 24 h |
| BLOB, Picture | `VK_BLOB`, `VK_IMAGE` | Bytes. A picture whose format is not requested arrives as NULL |
| Object | `VK_BLOB_OBJ` | 4D's own binary encoding; `CAST(field AS VARCHAR)` gives JSON |
| (float) | `VK_FLOAT` | Not decoded; report it as unsupported and suggest a CAST |

**Parameters**

- NULL cannot be sent as a parameter (1110 or 1415), so it is written into the statement; `WHERE x = NULL` is not a match, as in all SQL.
- 4D does not convert between text and numbers (1108, 1111, 1124). A typed host language sends native types and leaves it at that. A driver that receives everything as text retries with the other type, as PDO_4D does.
- `IMAGE` and object values cannot be bound. Bytes into a Picture field are accepted. Dates are bound as `VK_TIMESTAMP` and times as `VK_DURATION`, which work everywhere; text fails for a date with a time (1501) and for 24 hours and more (1505).
- A Date field keeps a time part it is given, and then no longer equals the plain date.
- An empty BLOB or Text, and NaN, are stored as NULL; infinities are kept.

**Catalogue**

- `_USER_TABLES(TABLE_NAME, TEMPORARY, …)`, `_USER_VIEWS(VIEW_NAME, …)`
- `_USER_COLUMNS(TABLE_NAME, COLUMN_NAME, DATA_TYPE, DATA_LENGTH, NULLABLE, AUTOINCREMENT, AUTOGENERATE, COLUMN_ID)`; DATA_LENGTH counts bytes, two per character; DATA_TYPE is 1 BOOLEAN, 2 BYTE, 3 SMALLINT, 4 INT, 5 INT64, 6 REAL, 7 FLOAT, 8 DATE, 9 TIME, 10 VARCHAR, 12 PICTURE, 13 UUID, 14 TEXT, 18 BLOB, 21 OBJECT
- `_USER_CONSTRAINTS(CONSTRAINT_ID, CONSTRAINT_NAME, CONSTRAINT_TYPE, TABLE_NAME, RELATED_TABLE_NAME, DELETE_RULE)`; type P primary, R foreign
- `_USER_CONS_COLUMNS(CONSTRAINT_ID, TABLE_NAME, COLUMN_NAME, COLUMN_POSITION, RELATED_COLUMN_NAME)`
- `_USER_INDEXES(INDEX_ID, INDEX_NAME, TABLE_NAME, UNIQUENESS)`, `_USER_IND_COLUMNS(INDEX_ID, TABLE_NAME, COLUMN_NAME, COLUMN_POSITION)`

**Errors.** The server's text is mostly "Failed to execute statement."; the number tells failures apart. Messages say what the number means. The library's own SQLSTATEs are partly PostgreSQL's; use the standard ones below.

| 4D | SQLSTATE | Meaning |
| --- | --- | --- |
| 1101 / 1102 | 42S02 / 42S22 | No such table / column |
| 1105 | 28000 at login; alias clash (42000) in a statement | |
| 1108, 1111, 1124 | HY004, HY105, HY004 | Incompatible types |
| 1110 | 07002 | Wrong number of parameters |
| 1113 | 22012 | Division by zero |
| 1134 | 23000 | Column does not allow NULL; not seen, 4D says 1248 |
| 1136 | 42S01 | Table exists |
| 1203 | HYC00 | Not implemented by 4D |
| 1214 | 22003 | Out of range |
| 1248 | 23000 | Duplicate value, or none where one is required |
| 1301 | 42000 | Syntax error, often a reserved word that needs brackets |
| none (library −1) | 08001 / 08S01 | Cannot connect / connection lost. After 08S01 the connection is unusable |

## A.4 Tests

- **Replay.** The suite runs without 4D: recorded conversations with a real 4D are played back byte for byte, and the client must send exactly what it sent then. `tests/server.php` and `tests/recordings/` in PDO_4D define the format; port the player to the project's own language. Recording is a documented switch.
- **Live.** A 4D fixture (project, headless server) is copied from PDO_4D's `tests/fixture/`, with this project's own port (see the front page). tool4d has no SQL server; the full application is at `/Applications/4D 21.2/`. Live tests run one at a time (`go test -p 1`).
- Every type both ways, NULL, empty and zero values, non-BMP text, 1 MB BLOBs, results over several pages, several open results, errors of each class, a server that hangs up or never answers, TLS in every mode with a good, a wrong and an expired certificate.
- Native code also runs under ASan and UBSan, and a loop of some thousand queries shows stable memory.

## A.5 Repository, CI and release

- Public repository `miyako/fourd-go`, default branch `main`, MIT. Files: `README.md`, `CHANGELOG.md`, `LICENSE`, `THIRD_PARTY_NOTICES.md`, `SPEC.md` (this file, kept true as decisions change), `.github/workflows/`.
- README: what it is in two sentences, a complete example, install, settings, types, what differs in 4D's SQL, errors, limits, developing. Plain words, no claims that a test does not back.
- GitHub Actions pinned by commit SHA, `permissions: contents: read` by default, checkouts without persisted credentials. Pull requests run the replay suite on macOS arm64 and x86_64, Windows x64, Linux x86_64 and arm64.
- macOS arm64 runners are scarce: one job per architecture that builds everything in turn, and older runs of a pull request are cancelled.
- macOS deployment target 13.0; Linux binaries built against glibc 2.28 where the toolchain allows (manylinux_2_28), otherwise the floor is stated.
- **Signing.** Published binaries are signed: macOS with Developer ID, hardened runtime and notarisation; Windows through `miyako/4d-windows-signing`. This needs Apple secrets in the new repository (the same six names as in PDO_4D) and an entry in the signing policy, both of which only the owner can grant. The release workflow is manual, checks for them, and fails before it publishes anything unsigned.
- The version lives in one place. 0.x until the owner calls it 1.0.0.
- Registries (PyPI, NuGet, npm, Maven Central, the DuckDB community repository) need the owner's accounts. The workflow is prepared; publishing there is the owner's step.
