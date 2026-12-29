package fourd

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"strconv"

	"github.com/miyako/fourd-go/internal/wire"
)

// Error is a failure reported by 4D or by the driver. Get it with [errors.As],
// or compare with ErrDuplicate and its like with [errors.Is].
type Error struct {
	Code     int64  // 4D's error number; -1 if the network failed, 0 if the driver refused
	SQLState string // five characters, as in the SQL standard and ODBC
	Message  string

	unsent bool // the connection was lost before the statement was sent
}

func (e *Error) Error() string {
	if e.Code > 0 {
		return fmt.Sprintf("fourd: %s [4D error %d, SQLSTATE %s]", e.Message, e.Code, e.SQLState)
	}
	return fmt.Sprintf("fourd: %s [SQLSTATE %s]", e.Message, e.SQLState)
}

// Errors to compare with, for instance errors.Is(err, fourd.ErrDuplicate).
var (
	ErrLogin       = errors.New("fourd: wrong user name or password")
	ErrConnection  = errors.New("fourd: cannot connect, or connection lost") // SQLSTATE 08…
	ErrSyntax      = errors.New("fourd: syntax error")
	ErrNoTable     = errors.New("fourd: no such table")
	ErrTableExists = errors.New("fourd: table already exists")
	ErrNoColumn    = errors.New("fourd: no such column")
	ErrType        = errors.New("fourd: incompatible types")
	ErrDuplicate   = errors.New("fourd: duplicate value") // or NULL where it is not allowed: 4D does not tell them apart
	ErrUnsupported = errors.New("fourd: not supported")
)

// Is reports whether the error is of the kind of target. It is
// [driver.ErrBadConn] if the connection was lost while it was idle, so that
// nothing was sent and the statement can safely be repeated.
func (e *Error) Is(target error) bool {
	switch target {
	case driver.ErrBadConn:
		return e.unsent
	case ErrLogin:
		return e.SQLState == "28000"
	case ErrConnection:
		return e.SQLState[:2] == "08"
	case ErrSyntax:
		return e.Code == 1301
	case ErrNoTable:
		return e.SQLState == "42S02"
	case ErrTableExists:
		return e.SQLState == "42S01"
	case ErrNoColumn:
		return e.SQLState == "42S22"
	case ErrType:
		return e.Code == 1108 || e.Code == 1111 || e.Code == 1124
	case ErrDuplicate:
		return e.Code == 1248
	case ErrUnsupported:
		return e.SQLState == "HYC00"
	}
	return false
}

// 4D says "Failed to execute statement." most of the time; the number is what
// tells failures apart.
var known = map[int64]struct{ state, detail string }{
	1101: {"42S02", "table does not exist"},
	1102: {"42S22", "column does not exist"},
	1103: {"42S02", "table is not in the FROM clause"},
	1104: {"42000", "ambiguous column name"},
	1105: {"42000", "table alias is the same as a table name"},
	1106: {"42000", "duplicate table alias"},
	1107: {"42000", "duplicate table in the FROM clause"},
	1108: {"HY004", "incompatible types"},
	1109: {"42000", "invalid index in ORDER BY"},
	1110: {"07002", "wrong number of parameters"},
	1111: {"HY105", "incompatible parameter type"},
	1112: {"42000", "unknown function"},
	1113: {"22012", "division by zero"},
	1119: {"42000", "invalid index in GROUP BY"},
	1123: {"42000", "not a column of the GROUP BY clause"},
	1124: {"HY004", "values of different types in one predicate"},
	1129: {"42000", "expression is not in the GROUP BY clause"},
	1130: {"42000", "subquery has more than one column"},
	1131: {"21000", "subquery returned more than one row"},
	1132: {"21S01", "number of values does not match number of columns"},
	1134: {"23000", "column does not allow NULL"},
	1136: {"42S01", "table already exists"},
	1203: {"HYC00", "not implemented by 4D"},
	1214: {"22003", "value out of range"},
	1220: {"HY000", "failed to load a record"},
	1221: {"HY000", "record is locked"},
	1248: {"23000", "duplicate value in a unique column, or no value where one is required"},
	1301: {"42000", "syntax error, or a reserved word that needs [brackets]"},
}

var errConnectionLost = &Error{Code: -1, SQLState: "08S01", Message: "the connection was lost while it was idle", unsent: true}

func errTransaction(cause error) error {
	return &Error{SQLState: "25P02", Message: "the transaction was rolled back because of an earlier error: " + cause.Error()}
}

func unsupported(message string) error {
	return &Error{SQLState: "HYC00", Message: message}
}

func newError(e *wire.Error) error {
	message := e.Message
	state := "HY000"
	if k, ok := known[e.Code]; ok {
		state = k.state
		message += " (" + k.detail + ")"
	} else if e.Code >= 1501 && e.Code <= 1551 {
		state = "22007"
		message += " (invalid date or time)"
	} else if e.Code == -1 && e.Lost {
		state = "08S01"
	}
	return &Error{Code: e.Code, SQLState: state, Message: message}
}

func connectError(err error, host string, port int) error {
	var e *wire.Error
	if !errors.As(err, &e) {
		return err // the context's
	}
	server := net.JoinHostPort(host, strconv.Itoa(port))
	if e.Code == 1105 {
		return &Error{Code: e.Code, SQLState: "28000", Message: "wrong user name or password for " + server}
	}
	return &Error{Code: e.Code, SQLState: "08001", Message: "cannot connect to " + server + ": " + e.Message}
}
