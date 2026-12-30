# fourd-go

A [`database/sql`](https://pkg.go.dev/database/sql) driver for the SQL server of
[4D](https://www.4d.com), with contexts, transactions, real parameters and native
types. It comes with `fourdq`, a command that runs a query and prints a table, CSV
or JSON lines.

```go
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"time"

	_ "github.com/miyako/fourd-go"
)

func main() {
	// Such as fourd://Designer:password@localhost:19812/
	db, err := sql.Open("fourd", os.Getenv("FOURD_DSN"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, "SELECT TABLE_NAME, TEMPORARY FROM _USER_TABLES WHERE TABLE_NAME <> ?", "Log")
	if err != nil {
		log.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var temporary bool
		if err := rows.Scan(&name, &temporary); err != nil {
			log.Fatal(err)
		}
		fmt.Println(name, temporary)
	}
	if err := rows.Err(); err != nil {
		log.Fatal(err)
	}
}
```

Reference: [pkg.go.dev/github.com/miyako/fourd-go](https://pkg.go.dev/github.com/miyako/fourd-go).

## Install

```sh
go get github.com/miyako/fourd-go
```

Go 1.26 or newer and a C compiler are needed, as the driver contains the C library
[SQLlib_4D](https://github.com/miyako/SQLlib_4D): Xcode's command line tools on
macOS, GCC or Clang on Linux, [MinGW-w64](https://www.mingw-w64.org) on Windows.
CI tests macOS and Linux on x86-64 and arm64, and Windows on x86-64. The live
tests run against 4D 21.2.

**TLS** also needs OpenSSL 3 with its headers, pkg-config, and a build tag:

```sh
go build -tags fourd_openssl
```

Without the tag, every `sslmode` other than `disabled` is an error.

## Settings

`fourd://user:password@host:port/?key=value&key=value`. Special characters in the
password must be percent-encoded; `fourd.Config` with `fourd.NewConnector` and
`sql.OpenDB` spares you that.

| DSN | `Config` | Default | |
| --- | --- | --- | --- |
| host, port | `Host`, `Port` | `localhost`, `19812` | |
| user, password | `User`, `Password` | | |
| `connect_timeout` | `ConnectTimeout` | 30 s | For connecting and logging in. Seconds, or `1m30s` |
| `read_timeout` | `ReadTimeout` | none | The longest wait for an answer |
| `page_size` | `PageSize` | 100 | Rows fetched at a time. 1,000 is faster for large results |
| `image_types` | `ImageTypes` | | Formats wanted for pictures, such as `png jpg`. 4D returns NULL for a picture stored in none of them. By default pictures come as they are stored |
| `sslmode` | `SSLMode` | `disabled` | `disabled`, `preferred`, `required`, `verify_ca` or `verify_full` |
| `sslrootcert` | `SSLRootCert` | the system's | PEM file with the accepted CAs |
| `sslcert`, `sslkey` | `SSLCert`, `SSLKey` | | PEM files with a client certificate |
| `sslhostname` | `SSLHostname` | host | The name to expect in the certificate |

**The password and all data travel unencrypted unless `sslmode` says otherwise.**
Only `verify_full` proves that the server is yours. `verify_ca` accepts a
certificate for another host, `required` accepts any, and `preferred` falls back to
plain text.

Printing a `Config` does not show the password. `FormatDSN` does.

## Types

| 4D | From a query | As a parameter |
| --- | --- | --- |
| Boolean | `bool` | `bool` |
| Integer, Long Integer, Integer 64 bits | `int64` | all integers up to `math.MaxInt64` |
| Real | `float64` | `float32`, `float64` |
| Alpha, Text, UUID | `string` | `string`, valid UTF-8 |
| Date | `time.Time` in UTC | `time.Time` |
| Time | `fourd.Duration` | `time.Duration` |
| BLOB, Picture | `[]byte` | `[]byte` |
| Object | `[]byte` in 4D's own format; `CAST(field AS VARCHAR)` gives JSON | none |

- A `time.Time` is sent with the date and clock that it shows. It is not converted
  from one zone to another.
- A Date field keeps the time of day that you give it, and then no longer equals
  the plain date. Pass midnight.
- A Time scans into `time.Duration` through `fourd.Duration` or
  `fourd.NullDuration`: `rows.Scan((*fourd.Duration)(&d))`.
- `sql.Null[T]` and pointers work for NULL. 4D stores an empty BLOB or Text and NaN
  as NULL.
- Columns of 4D's Float type are an error that suggests a `CAST`.

Placeholders are `?`, or `:name` and `@name` with `sql.Named`. 4D does not convert
between text and numbers: `WHERE id = ?` with `"1"` is an error.

## Contexts and connections

When a context ends, the call returns its error and the connection is closed. 4D
may still carry out the statement. A connection that was lost while idle is
replaced unnoticed. If it is lost after a statement was sent, you get an error with
SQLSTATE `08S01`, as nobody knows whether 4D has carried it out.

## Transactions

`db.BeginTx` with default options; 4D has no choice of isolation levels.

**4D rolls a transaction back when a statement in it fails, without saying so, and
commits whatever follows.** So after an error, the driver refuses further
statements in that transaction (SQLSTATE `25P02`), and `Commit` rolls back and
returns an error.

This holds for a transaction that you start by SQL, too. Do that on a `sql.Conn`, as
`db.Exec("START TRANSACTION")` gives the connection back to the pool at once: a
connection that comes back with an open transaction is closed, and 4D rolls back.
After an error, `COMMIT TRANSACTION` rolls back and returns an error, like `Commit`.

Within a transaction, whichever way it began, you can start others by SQL. An error
in an inner one undoes the outer one as well, and until all are rolled back, nothing
else is accepted. `Commit` and `Rollback` of a `sql.Tx` end the inner ones, too.

### Outside a transaction

4D keeps the rows that an `UPDATE`, a `DELETE`, an `INSERT ... SELECT` or an `INSERT`
of several rows had changed before it failed. The driver puts a transaction around
these statements, so that they change all rows or none. That takes two more short
requests. Within a transaction of yours, and for other statements, there are none.

## Errors

`errors.As` gives a `*fourd.Error` with 4D's number, an SQLSTATE and a message.

| `errors.Is` | SQLSTATE | 4D | |
| --- | --- | --- | --- |
| `ErrLogin` | `28000` | 1105 | Wrong user name or password |
| `ErrConnection` | `08001`, `08S01` | | Could not connect; connection lost |
| `ErrSyntax` | `42000` | 1301 | Often a reserved word that needs brackets |
| `ErrNoTable`, `ErrNoColumn` | `42S02`, `42S22` | 1101, 1102 | |
| `ErrTableExists` | `42S01` | 1136 | |
| `ErrType` | `HY004`, `HY105` | 1108, 1111, 1124 | Incompatible types |
| `ErrDuplicate` | `23000` | 1248 | Duplicate value; also NULL where it is not allowed, as 4D uses the same number |
| `ErrUnsupported` | `HYC00` | 1203 | |

## What to know about 4D's SQL

- Column names come back in capitals unless you write `*` or give an alias:
  `SELECT name AS [name]`.
- Names are quoted with brackets, `[order date]`; see `fourd.QuoteIdentifier`.
  Double quotes are an error.
- `SELECT` needs a `FROM`.
- `COUNT(*)` can be NULL instead of 0 when nothing matches.
- If the first record a table ever had is read inside the transaction that added
  it, and then rolled back, 4D 21 cannot read the table (error 1220) until another
  record is added. This is an error of 4D, not of the driver.
- After an insert was undone in a transaction because of a duplicate key, 4D can
  refuse that key even once the row that had it is deleted (seen in 4D 21.2). The
  driver's own transactions around an `INSERT` of several rows count, too.
- An error in a row after the first page, such as a division by zero, crashes the
  4D 21.2 server.

`fourd.Tables` and `fourd.Columns` read the catalogue.

## Limits

- One statement at a time. Prepared statements exist in the driver only.
- `LastInsertId` returns an error, as 4D has no equivalent.
- An array of bytes or a text is read into memory as a whole.

## fourdq

```sh
go install github.com/miyako/fourd-go/cmd/fourdq@latest
export FOURD_DSN='fourd://Designer:password@localhost:19812/'
fourdq "SELECT * FROM Customers LIMIT 10"
fourdq -format csv <query.sql >result.csv
fourdq -tables
fourdq -columns Customers
```

Formats are `table`, `csv` and `jsonl`. Binary data is base64 in the latter two;
CSV has an empty field for NULL. Do not give the password as an argument with
`-dsn`, where other users of the machine can see it. Put it into `FOURD_DSN` or
`FOURD_PASSWORD`. Exit codes: 0 success, 1 SQL error, 2 wrong usage, 3 connection or
login failed. There are no binaries to download.

## Developing

`go test ./...` replays recorded conversations with a real 4D, so it needs no
server. To run against 4D itself, start the test database and point the tests at it,
one package at a time:

```sh
testdata/fixture/serve.sh "/Applications/4D 21.2/4D.app/Contents/MacOS/4D"
FOURD_TEST_DSN='fourd://Designer@127.0.0.1:19835/' go test -p 1 ./...
```

`FOURD_TEST_RECORD=1` in addition replaces the recordings.

`internal/clib` holds the C sources of SQLlib_4D, copied unchanged by
`scripts/vendor-sqllib.sh`, and our own `shim.c`. The shim is the only file that
uses internals of the library; its first lines say which and why.
[docs/BACKEND.md](docs/BACKEND.md) compares cgo with a backend in Go. The
specification is [SPEC.md](SPEC.md).

The version is `Version` in `driver.go`. A release is a tag of the same name.

## License

[MIT](LICENSE). The C library is under the BSD License, see
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
