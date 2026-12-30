# Changelog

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
