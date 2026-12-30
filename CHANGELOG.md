# Changelog

## 0.2.0

**Update if you start transactions by SQL, or change several rows outside of one.**

- A transaction begun with `START TRANSACTION` in SQL is as safe as one of `BeginTx`.
  4D silently ends it at most errors, and up to 0.1.2 whatever followed was stored
  for good, even with a `ROLLBACK TRANSACTION` at the end.
- Outside a transaction, `UPDATE`, `DELETE`, `INSERT ... SELECT` and `INSERT` of
  several rows change all rows or none. 4D keeps those that it had changed before an
  error. The price is two more short requests for each of these statements.
- A connection that goes back to the pool with an open transaction is closed, and 4D
  rolls back. The next user used to inherit the transaction.

What behaves differently:

- After an error in a transaction begun by SQL, statements are refused with SQLSTATE
  `25P02` until `ROLLBACK TRANSACTION`. `COMMIT TRANSACTION` rolls back and returns an
  error.
- `db.Exec("START TRANSACTION")` on the pool has no lasting effect any more, even with
  `SetMaxOpenConns(1)`: **the statements after it are stored at once.** Use `BeginTx`
  or a `sql.Conn`.
- An error in an inner transaction undoes the outer one as well.
- `Commit` and `Rollback` end the transactions that were started by SQL within.
- `BeginTx` on a `sql.Conn` that is in a transaction is an error (`25001`).
- 4D can refuse a key for good after an insert of several rows was undone because of
  it; see [What to know about 4D's SQL](README.md#what-to-know-about-4ds-sql).

## 0.1.2

- SQLlib_4D 2.0.2. It fixes how the library itself connects: stack corruption with
  1,024 or more open files, and refused connections that Windows reported late.
  This driver opens its connections with code of its own and had neither problem,
  so nothing changes for its users.

## 0.1.1

- The project is now called fourd-go, like its siblings, and the import path is
  `github.com/miyako/fourd-go`. It was `github.com/miyako/go-fourd` in 0.1.0. The
  package is still `fourd`, and so is the name of the driver.
- SQLlib_4D comes from its release tag v2.0.1. The C files are the same as in
  0.1.0.

## 0.1.0

The first version, on top of [SQLlib_4D](https://github.com/miyako/SQLlib_4D)
2.0.1 as merged, before its release (commit b849c72).

- `database/sql` driver `fourd` with contexts, transactions, `?` and named
  parameters, column types and errors with SQLSTATEs.
- `Config`, `ParseDSN`, `FormatDSN` and `NewConnector`.
- `Duration`, `NullDuration`, `QuoteIdentifier`, `Tables` and `Columns`.
- TLS with the build tag `fourd_openssl`.
- The command `fourdq`.
