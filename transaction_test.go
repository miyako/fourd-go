package fourd_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	fourd "github.com/miyako/fourd-go"
	"github.com/miyako/fourd-go/internal/replay"
)

// queryer is a *sql.DB, *sql.Conn or *sql.Tx.
type queryer interface {
	fourd.Querier
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func run(q queryer, query string, args ...any) error {
	_, err := q.ExecContext(context.Background(), query, args...)
	return err
}

func must(t *testing.T, q queryer, queries ...string) {
	t.Helper()
	for _, query := range queries {
		if err := run(q, query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
}

func isState(err error, state string) bool {
	var e *fourd.Error
	return errors.As(err, &e) && e.SQLState == state
}

func column(t *testing.T, q queryer, query string) string {
	t.Helper()
	rows, err := q.QueryContext(context.Background(), query)
	var values []any
	for _, row := range all(t, rows, err) {
		values = append(values, row[0])
	}
	return fmt.Sprint(values)
}

func takeConn(t *testing.T, db *sql.DB) *sql.Conn {
	t.Helper()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

const (
	duplicate = "INSERT INTO T_SQL (id) VALUES (1)" // makes 4D end the transaction
	noSyntax  = "SELEC"                             // does not
	sqlIDs    = "SELECT id FROM T_SQL ORDER BY id"
)

func add(id int) string { return fmt.Sprintf("INSERT INTO T_SQL (id) VALUES (%d)", id) }

func sqlTable(t *testing.T, db *sql.DB) {
	t.Helper()
	createTable(t, db, "T_SQL", "id INT32 NOT NULL, n INT32, v INT32, PRIMARY KEY (id)")
	for id, n := range []int{1, 2, 0, 5} {
		mustExec(t, db, "INSERT INTO T_SQL (id, n, v) VALUES (?, ?, 7)", id+1, n)
	}
}

// After an error, a transaction started by SQL is as dead as one of BeginTx.
func TestSQLTransactionError(t *testing.T) {
	db := open(t, testConfig(t))
	sqlTable(t, db)
	conn := takeConn(t, db)
	for _, bad := range []string{duplicate, noSyntax} {
		for _, end := range []string{"ROLLBACK TRANSACTION", "commit transaction"} {
			must(t, conn, "/* by hand */ -- really\n start transaction", add(5))
			if err := run(conn, bad); err == nil || isState(err, "25P02") {
				t.Error(bad, err)
			}
			if err := run(conn, add(6)); !isState(err, "25P02") {
				t.Errorf("%s, then an INSERT: %v", bad, err)
			}
			if err := run(conn, end); isState(err, "25P02") != (end[0] == 'c') {
				t.Errorf("%s, then %s: %v", bad, end, err)
			}
			if got := column(t, conn, sqlIDs); got != "[1 2 3 4]" {
				t.Errorf("%s, then %s: %s", bad, end, got)
			}
			must(t, conn, "DELETE FROM T_SQL WHERE id > 4")
		}
	}

	// Without an error, all is as ever. Ending one too many does no harm.
	must(t, conn, "START TRANSACTION", add(5), "ROLLBACK TRANSACTION", "ROLLBACK TRANSACTION")
	must(t, conn, "START TRANSACTION", add(6), "COMMIT TRANSACTION", "COMMIT TRANSACTION", add(7))
	if got := column(t, conn, sqlIDs); got != "[1 2 3 4 6 7]" {
		t.Error(got)
	}
	must(t, conn, "DROP TABLE T_SQL")
}

func TestNestedTransactions(t *testing.T) {
	db := open(t, testConfig(t))
	sqlTable(t, db)
	conn := takeConn(t, db)
	ids := func(what, want string) {
		t.Helper()
		if got := column(t, conn, sqlIDs); got != want {
			t.Errorf("%s: %s", what, got)
		}
		must(t, conn, "DELETE FROM T_SQL WHERE id > 4")
	}
	begin := func() *sql.Tx {
		t.Helper()
		tx, err := conn.BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { tx.Rollback() }) // or closing conn would wait for it
		return tx
	}

	tx := begin()
	must(t, tx, add(5), "START TRANSACTION", add(6), "ROLLBACK TRANSACTION",
		"START TRANSACTION", add(7), "COMMIT TRANSACTION", add(8))
	if err := tx.Commit(); err != nil {
		t.Error(err)
	}
	ids("no error", "[1 2 3 4 5 7 8]")

	// Commit and Rollback end the inner ones, too.
	for _, commit := range []bool{true, false} {
		tx = begin()
		must(t, tx, add(5), "START TRANSACTION", add(6))
		want := "[1 2 3 4 7]"
		err := error(nil)
		if commit {
			want, err = "[1 2 3 4 5 6 7]", tx.Commit()
		} else {
			err = tx.Rollback()
		}
		if err != nil {
			t.Error(err)
		}
		must(t, conn, add(7))
		ids(fmt.Sprint("both ended, commit ", commit), want)
	}

	// An error in the inner one undoes everything.
	for _, bad := range []string{duplicate, noSyntax} {
		tx = begin()
		must(t, tx, add(5), "START TRANSACTION", add(6))
		if run(tx, bad) == nil {
			t.Error(bad)
		}
		for _, query := range []string{add(7), "START TRANSACTION", "COMMIT TRANSACTION"} {
			if err := run(tx, query); !isState(err, "25P02") {
				t.Errorf("%s, then %s: %v", bad, query, err)
			}
		}
		must(t, tx, "ROLLBACK TRANSACTION")
		if err := run(tx, add(8)); !isState(err, "25P02") {
			t.Errorf("%s, after the inner ROLLBACK: %v", bad, err)
		}
		if err := tx.Commit(); !isState(err, "25P02") {
			t.Error(bad, err)
		}
		must(t, conn, add(9))
		ids(bad+" in the inner one", "[1 2 3 4 9]")
	}

	// All the work so far was done, and committed, in an inner one.
	tx = begin()
	must(t, tx, "START TRANSACTION", add(5), "COMMIT TRANSACTION")
	if run(tx, duplicate) == nil {
		t.Error("no error")
	}
	if err := run(tx, add(6)); !isState(err, "25P02") {
		t.Error(err)
	}
	if err := tx.Commit(); !isState(err, "25P02") {
		t.Error(err)
	}
	ids("error after an inner COMMIT", "[1 2 3 4]")

	// The driver knows of the transaction when it is asked for one.
	must(t, conn, "START TRANSACTION", add(5))
	if tx, err := conn.BeginTx(context.Background(), nil); !isState(err, "25001") {
		t.Error("two outer transactions:", err)
		if err == nil {
			tx.Rollback()
		}
	}
	must(t, conn, "ROLLBACK TRANSACTION")
	ids("BeginTx in a transaction", "[1 2 3 4]")
	must(t, conn, "DROP TABLE T_SQL")
}

// A transaction that somebody forgot must not be the next one's.
func TestTransactionAndPool(t *testing.T) {
	db := open(t, testConfig(t))
	sqlTable(t, db)
	for _, bad := range []string{"", duplicate, noSyntax} {
		conn, err := db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		must(t, conn, "START TRANSACTION", add(5))
		if bad != "" && run(conn, bad) == nil {
			t.Error(bad)
		}
		conn.Close()
		if n := db.Stats().Idle; n != 0 {
			t.Errorf("the connection waits in the pool, with its locks (%q)", bad)
		}
		// Somebody else, who works without a transaction.
		if err := run(db, add(6)); err != nil {
			t.Errorf("%q: %v", bad, err)
		}
		other := takeConn(t, db)
		run(other, "ROLLBACK TRANSACTION")
		if got := column(t, other, sqlIDs); got != "[1 2 3 4 6]" {
			t.Errorf("%q: %s", bad, got)
		}
		must(t, other, "DELETE FROM T_SQL WHERE id > 4")
		other.Close()
	}
	mustExec(t, db, "DROP TABLE T_SQL")
}

// Outside of a transaction, a statement changes all rows or none.
func TestAllOrNothing(t *testing.T) {
	db := open(t, testConfig(t))
	sqlTable(t, db)
	const values = "SELECT v FROM T_SQL ORDER BY id"
	expect := func(what, query, want string) {
		t.Helper()
		if got := column(t, db, query); got != want {
			t.Errorf("%s: %s instead of %s", what, got, want)
		}
	}
	var e *fourd.Error
	if err := run(db, "UPDATE T_SQL SET v = 100 / n"); !errors.As(err, &e) || e.Code != 1113 {
		t.Error(err)
	}
	expect("UPDATE", values, "[7 7 7 7]")

	update, err := db.Prepare("/* x */ update T_SQL SET v = :v / n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := update.Exec(sql.Named("v", 100)); !errors.As(err, &e) || e.Code != 1113 {
		t.Error(err)
	}
	update.Close()
	expect("prepared UPDATE", values, "[7 7 7 7]")
	if rows, err := db.Query("UPDATE T_SQL SET v = 100 / n"); err == nil {
		rows.Close()
		t.Error("no error")
	}
	expect("UPDATE as a query", values, "[7 7 7 7]")
	if err := run(db, "INSERT INTO T_SQL (id) VALUES (5), (1)"); err == nil {
		t.Error("no error")
	}
	expect("INSERT of two rows", sqlIDs, "[1 2 3 4]")

	if n := mustExec(t, db, "UPDATE T_SQL SET v = 8 WHERE id < 3"); n != 2 {
		t.Error(n)
	}
	expect("good UPDATE", values, "[8 8 7 7]")

	createTable(t, db, "T_COPY", "id INT32 NOT NULL, PRIMARY KEY (id)")
	if err := run(db, "INSERT INTO T_COPY (id) SELECT v FROM T_SQL"); err == nil {
		t.Error("no error")
	}
	expect("INSERT SELECT", "SELECT id FROM T_COPY", "[]")
	if n := mustExec(t, db, "INSERT INTO T_COPY (id) SELECT id FROM T_SQL"); n != 4 {
		t.Error(n)
	}
	if n := mustExec(t, db, "DELETE FROM T_COPY WHERE id > 1"); n != 3 {
		t.Error(n)
	}
	expect("good INSERT SELECT and DELETE", "SELECT id FROM T_COPY", "[1]")

	// No transaction is left open, and inside of one there is no other.
	conn := takeConn(t, db)
	must(t, conn, "START TRANSACTION", "UPDATE T_SQL SET v = 9", "ROLLBACK TRANSACTION")
	if got := column(t, conn, values); got != "[8 8 7 7]" {
		t.Error("UPDATE in a transaction:", got)
	}
	conn.Close()
	mustExec(t, db, "DROP TABLE T_COPY")
	mustExec(t, db, "DROP TABLE T_SQL")
}

// A result that is still being read survives the driver's own transaction.
func TestAllOrNothingWhileReading(t *testing.T) {
	config := testConfig(t)
	config.PageSize = 1
	db := open(t, config)
	sqlTable(t, db)
	conn := takeConn(t, db)
	for _, change := range []string{"UPDATE T_SQL SET v = 9", "UPDATE T_SQL SET v = 100 / n"} {
		rows, err := conn.QueryContext(context.Background(), sqlIDs)
		if err != nil || !rows.Next() {
			t.Fatal(err)
		}
		if err := run(conn, change); (err == nil) != (change == "UPDATE T_SQL SET v = 9") {
			t.Error(change, err)
		}
		n := 1
		for rows.Next() {
			n++
		}
		if err := rows.Err(); err != nil || n != 4 {
			t.Errorf("%s: %d rows, %v", change, n, err)
		}
		rows.Close()
	}
	must(t, conn, "DROP TABLE T_SQL")
}

// The context ends while the UPDATE runs, or while the driver commits it.
// 4D rolls back when the connection goes.
func TestCancelAllOrNothing(t *testing.T) {
	const start = `C 002 EXECUTE-STATEMENT\r\nSTATEMENT-BASE64:U1RBUlQgVFJBTlNBQ1RJT04=\r\nOutput-Mode:release\r\nFIRST-PAGE-SIZE:100\r\n\r\n
`
	const update = `C 004 EXECUTE-STATEMENT\r\nSTATEMENT-BASE64:VVBEQVRFIFQgU0VUIGEgPSAx\r\nOutput-Mode:release\r\nFIRST-PAGE-SIZE:100\r\n\r\n
`
	const commit = `C 006 EXECUTE-STATEMENT\r\nSTATEMENT-BASE64:Q09NTUlUIFRSQU5TQUNUSU9O\r\nOutput-Mode:release\r\nFIRST-PAGE-SIZE:100\r\n\r\n
`
	done := func(id int) string {
		return fmt.Sprintf(`S %03d OK\r\nStatement-ID:%d\r\nCommand-Count:1\r\nResult-Type:Update-Count\r\nColumn-Count:1\r\nRow-Count:1\r\nColumn-Types:VK_LONG8\r\nColumn-Aliases-Base64:W1VwZGF0ZSBDb3VudF0g\r\nColumn-Updateability:\r\nRow-Count-Sent:1\r\n\r\n\001\000\000\000\000\000\000\000
C %03d CLOSE-STATEMENT\r\nSTATEMENT-ID:%d\r\n\r\n
S %03d OK\r\n\r\n
`, id, id, id+1, id, id+1)
	}
	for what, conversation := range map[string]string{
		"START":  login + start,
		"UPDATE": login + start + done(2) + update,
		"COMMIT": login + start + done(2) + update + done(4) + commit,
	} {
		config, server := byHand(t, conversation, replay.Options{})
		db := open(t, config)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		if _, err := db.ExecContext(ctx, "UPDATE T SET a = 1"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: %v", what, err)
		}
		cancel()
		if n := db.Stats().OpenConnections; n != 0 {
			t.Errorf("%s: the connection is kept", what)
		}
		db.Close()
		checkNothingLeft(t, server)
	}
}

// Contexts that end at any moment never leave the driver's transaction open.
func TestCancelAllOrNothingLive(t *testing.T) {
	db := open(t, liveConfig(t))
	createTable(t, db, "T_CANCEL", "id INT32, v INT32")
	mustExec(t, db, "INSERT INTO T_CANCEL (id, v) VALUES (1, 0)")
	for i := range 200 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(i%40)*100*time.Microsecond)
		_, err := db.ExecContext(ctx, "UPDATE T_CANCEL SET v = v + 1")
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			t.Error(i, err)
		}
		cancel()
		// Would be undone, were there a transaction.
		mustExec(t, db, "UPDATE T_CANCEL SET id = ?", i)
		mustExec(t, db, "ROLLBACK TRANSACTION")
		var id int
		if err := db.QueryRow("SELECT id FROM T_CANCEL").Scan(&id); err != nil || id != i {
			t.Fatal(i, id, err)
		}
	}
	mustExec(t, db, "DROP TABLE T_CANCEL")
}
