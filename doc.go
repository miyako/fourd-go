// Package fourd is a [database/sql] driver for the SQL server of 4D.
//
//	import (
//		"database/sql"
//		_ "github.com/miyako/fourd-go"
//	)
//
//	db, err := sql.Open("fourd", "fourd://Designer:password@localhost:19812/")
//
// It needs cgo, that is, a C compiler. The password and all data travel
// unencrypted unless the setting sslmode says otherwise, and only
// sslmode=verify_full proves that the server is the right one. TLS needs OpenSSL
// and the build tag fourd_openssl.
//
// # Parameters
//
// Placeholders are ?, or :name and @name with [sql.Named]. 4D does not convert
// between text and numbers, so pass values of the type of the column. A
// [time.Time] is sent with the date and clock it shows, whatever its zone; what
// comes back is in UTC. A [time.Duration] is sent as 4D's type Time, which scans
// into [Duration], [NullDuration] or text.
//
// # Contexts
//
// When a context ends, the call returns its error at once, and its connection is
// given up. 4D may still carry out the statement.
//
// # Transactions
//
// 4D silently rolls a transaction back when a statement in it fails, and would
// commit whatever follows. After an error the driver therefore refuses further
// statements in the transaction, and Commit rolls back and returns an error. Use
// [sql.DB.BeginTx], or START TRANSACTION on a [sql.Conn], where the same holds.
//
// Outside a transaction, UPDATE, DELETE, INSERT ... SELECT and INSERT of several
// rows change all rows or none: the driver puts a transaction around them.
package fourd
