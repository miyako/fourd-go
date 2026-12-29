# cgo or pure Go?

fourd-go talks to 4D through SQLlib_4D, a C library, and cgo. This page records
what building it that way has shown, for whoever decides whether a backend in Go
should replace it. The API would not change: all of cgo is in `internal/clib`,
behind the interface `wire.Backend`.

[`tabularis-4d`](https://github.com/miyako/tabularis-4d) by the same owner has a
client in Go, `cli/sql4d.go` and `cli/tls.go`, of about 690 lines.

## Speed

Reading 10,000 rows of five columns (INT, VARCHAR, REAL, TIMESTAMP, an empty
CLOB) from 4D 21.2 on the same Mac (Apple M5 Pro, Go 1.27.4), best of eight:

| Rows per page | fourd-go | client of tabularis-4d |
| --- | --- | --- |
| 100 | 132 ms | 47 ms |
| 1,000 | 101 ms | 22 ms |
| 10,000 | 92 ms | 18 ms |

fourd-go's figure includes `database/sql`; the other client was called directly.
That is a part of the difference, but probably a small one. cgo is not
the reason either: a page crosses the border once. SQLlib_4D does not buffer what
it receives. It calls `recv()` for each value, and once more for the byte before
it that says whether it is NULL. The other client reads through a buffer of 64
KiB. A buffer in SQLlib_4D should close most of the gap, for all of its users.

The benchmarks are in `bench_test.go`:

```sh
go test -run '^$' -bench Rows$            # against a stand-in
FOURD_TEST_DSN=… go test -run '^$' -bench Live   # against 4D
```

The stand-in gives 13 to 16 ms for pages of 100 rows, 17 to 19 ms for 1,000 and
50 ms for 10,000, with about 12 allocations per row.

## What each would mean

| | cgo and SQLlib_4D | Go |
| --- | --- | --- |
| Building | C compiler; MinGW-w64 on Windows | Go alone, and cross compilation |
| TLS | OpenSSL and a build tag | `crypto/tls`, always there |
| Cancelling | A second handle to the socket, `shutdown()`, `CancelIoEx()` on Windows | `SetDeadline()` or `Close()` |
| Waiting | Takes an operating system thread per running query | Takes a goroutine |
| Signals | Go's own interrupt `recv()`; the shim has to block them | Not a concern |
| Memory | A page is copied from C; leaks are possible | Garbage collected |
| Tools | Race detector and fuzzing stop at the border; needs sanitizers | See everything |
| Protocol | One implementation, shared with PDO_4D and others, and tested by them | A second one to maintain |

The shim had to do more than expected. It connects by itself, since the library
cannot be interrupted while it does and waits with `select()`, which fails with
more than 1,024 open files. It needs four internals of the library.

## What the client in tabularis-4d lacks

It is part of a program, not a package. Compared with SQLlib_4D 2.0.1:

- no parameters: values are written into the SQL
- it does not know the status byte `0xFF`, with which 4D reports an error in a
  row, so it cannot say what went wrong
- dates and times are returned as text

It has something to copy as well: it limits the size of a value, so that a damaged
length does not ask for gigabytes.

## View

Go would be the better backend for a Go driver. Nearly everything that is awkward
in the present one (C compiler, TLS tag, signals, threads) is due to
cgo rather than to 4D. The protocol is small, and the hard part of it, the tests,
exists: the recordings in `testdata` demand the same bytes from any backend.

It would be a second implementation of a protocol that is not documented,
so a fix in SQLlib_4D would have to be made twice. 0.1 therefore stays with cgo. The
sensible order is: a receive buffer in SQLlib_4D, which helps everybody; then a
backend in Go behind a build tag, run through the same recordings and the
live tests; then a change of the default.
