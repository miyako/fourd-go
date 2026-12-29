package fourd_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	fourd "github.com/miyako/go-fourd"
	"github.com/miyako/go-fourd/internal/replay"
)

func TestPlaceholders(t *testing.T) {
	db := open(t, testConfig(t))
	createTable(t, db, "T_NAMES", "id INT32, [a?b:c] VARCHAR(20)")
	mustExec(t, db, "INSERT INTO T_NAMES (id, [a?b:c]) VALUES (?, ?) -- really?", 1, "one")
	mustExec(t, db, "INSERT INTO T_NAMES (id, [a?b:c]) VALUES (:id, @name)", sql.Named("name", "two"), sql.Named("id", 2))
	mustExec(t, db, "INSERT INTO T_NAMES (id, [a?b:c]) VALUES (?, 'it''s :no ? @here\\')", 3)

	rows, err := db.Query("SELECT id FROM T_NAMES /* :x ? */ WHERE id = :a OR id = :b OR id + 1 = :a ORDER BY id;", sql.Named("a", 2), sql.Named("b", 3))
	if got := fmt.Sprint(all(t, rows, err)); got != "[[1] [2] [3]]" {
		t.Error(got)
	}
	rows, err = db.Query("SELECT [a?b:c] FROM T_NAMES WHERE id = ?", 3)
	if got := fmt.Sprint(all(t, rows, err)); got != `[[it's :no ? @here\]]` {
		t.Error(got)
	}

	for query, args := range map[string][]any{
		"SELECT ? FROM Types":              {},
		"SELECT ID FROM Types":             {1},
		"SELECT ID FROM Types WHERE ID=?":  {1, 2},
		"SELECT ID FROM Types WHERE ID=:a": {1},
		"SELECT ID FROM Types WHERE ID= ?": {sql.Named("a", 1)},
		"SELECT ID FROM Types WHERE ID=@a": {sql.Named("b", 1)},
		"SELECT :a, ? FROM Types":          {1, 2},
		"SELECT :a, :b FROM Types":         {sql.Named("a", 1), sql.Named("a", 1)},
	} {
		_, err := db.Exec(query, args...)
		var e *fourd.Error
		if !errors.As(err, &e) || e.SQLState != "07002" {
			t.Errorf("%s: %v", query, err)
		}
	}
	for _, query := range []string{"SELECT ID FROM Types; DROP TABLE Types", "DELETE FROM Types;\n-- x\n;x"} {
		if _, err := db.Exec(query); !errors.Is(err, fourd.ErrUnsupported) {
			t.Errorf("%s: %v", query, err)
		}
	}
	if _, err := db.Exec("SELECT \x00"); err == nil {
		t.Error("a NUL byte was accepted")
	}

	// database/sql checks the number of arguments of prepared statements.
	statement, err := db.Prepare("SELECT id FROM T_NAMES WHERE id = :a OR id = :a")
	if err != nil {
		t.Fatal(err)
	}
	defer statement.Close()
	if _, err := statement.Query(sql.Named("a", 1), sql.Named("b", 1)); err == nil {
		t.Error("too many arguments were accepted")
	}
	rows, err = statement.Query(sql.Named("a", 1))
	if got := fmt.Sprint(all(t, rows, err)); got != "[[1]]" {
		t.Error(got)
	}
	mustExec(t, db, "DROP TABLE T_NAMES")
}

func TestUnsuitableArguments(t *testing.T) {
	db := open(t, testConfig(t))
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{uint64(1) << 63, map[string]any{}, struct{}{}, []int{1}, 1i, "\xff\xfe", time.Date(40000, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(-1, 1, 1, 0, 0, 0, 0, time.UTC)} {
		if _, err := db.Exec("DELETE FROM Types WHERE ID = ?", v); err == nil {
			t.Errorf("%T %v was accepted", v, v)
		}
	}
}

func TestTransactions(t *testing.T) {
	db := open(t, testConfig(t))
	createTable(t, db, "T_TXN", "id INT32")
	// 4D cannot roll back the first record a table ever had: it stays, unreadable.
	mustExec(t, db, "INSERT INTO T_TXN (id) VALUES (0)")
	expect := func(want string) {
		t.Helper()
		rows, err := db.Query("SELECT id FROM T_TXN ORDER BY id")
		if got := fmt.Sprint(all(t, rows, err)); got != want {
			t.Errorf("%s instead of %s", got, want)
		}
	}
	for id, end := range []func(*sql.Tx) error{(*sql.Tx).Rollback, (*sql.Tx).Commit} {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, tx, "INSERT INTO T_TXN (id) VALUES (?)", id+1)
		var n int
		if err := tx.QueryRow("SELECT COUNT(*) FROM T_TXN").Scan(&n); err != nil || n != 2 {
			t.Error(n, err)
		}
		if err := end(tx); err != nil {
			t.Error(err)
		}
		if err := tx.Commit(); err != sql.ErrTxDone {
			t.Error(err)
		}
	}
	expect("[[0] [2]]")

	for _, o := range []sql.TxOptions{{Isolation: sql.LevelSerializable}, {ReadOnly: true}} {
		if _, err := db.BeginTx(context.Background(), &o); !errors.Is(err, fourd.ErrUnsupported) {
			t.Error(o, err)
		}
	}
	mustExec(t, db, "DROP TABLE T_TXN")
}

// 4D ends a transaction at an error, and would carry out what follows for good.
func TestTransactionError(t *testing.T) {
	db := open(t, testConfig(t))
	createTable(t, db, "T_TXNERR", "id INT32 NOT NULL, PRIMARY KEY (id)")
	mustExec(t, db, "INSERT INTO T_TXNERR (id) VALUES (1)")
	for _, end := range []func(*sql.Tx) error{(*sql.Tx).Commit, (*sql.Tx).Rollback} {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, tx, "INSERT INTO T_TXNERR (id) VALUES (2)")
		if _, err := tx.Exec("INSERT INTO T_TXNERR (id) VALUES (1)"); !errors.Is(err, fourd.ErrDuplicate) {
			t.Error(err)
		}
		var e *fourd.Error
		if _, err := tx.Exec("INSERT INTO T_TXNERR (id) VALUES (3)"); !errors.As(err, &e) || e.SQLState != "25P02" {
			t.Error(err)
		}
		if err := end(tx); (err == nil) != (e != nil && reflect.ValueOf(end).Pointer() == reflect.ValueOf((*sql.Tx).Rollback).Pointer()) {
			t.Error(err)
		}
		rows, err := db.Query("SELECT id FROM T_TXNERR")
		if got := fmt.Sprint(all(t, rows, err)); got != "[[1]]" {
			t.Error(got)
		}
	}
	mustExec(t, db, "DROP TABLE T_TXNERR")
}

// Ending the context of a transaction rolls it back.
func TestTransactionContext(t *testing.T) {
	db := open(t, testConfig(t))
	createTable(t, db, "T_TXNCTX", "id INT32")
	mustExec(t, db, "INSERT INTO T_TXNCTX (id) VALUES (0)")
	ctx, cancel := context.WithCancel(context.Background())
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, tx, "INSERT INTO T_TXNCTX (id) VALUES (1)")
	cancel()
	eventually(t, "the end of the transaction", func() bool { return tx.Commit() != nil })
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM T_TXNCTX").Scan(&n); err != nil || n != 1 {
		t.Error(n, err)
	}
	mustExec(t, db, "DROP TABLE T_TXNCTX")
}

func TestErrors(t *testing.T) {
	db := open(t, testConfig(t))
	createTable(t, db, "T_ERR", "id INT32 NOT NULL, name VARCHAR(10), must INT32 NOT NULL, PRIMARY KEY (id)")
	mustExec(t, db, "INSERT INTO T_ERR (id, must) VALUES (1, 1)")
	for _, c := range []struct {
		query string
		args  []any
		code  int64
		state string
		is    error
	}{
		{"SELEC", nil, 1301, "42000", fourd.ErrSyntax},
		{"SELECT * FROM missing", nil, 1101, "42S02", fourd.ErrNoTable},
		{"SELECT missing FROM T_ERR", nil, 1102, "42S22", fourd.ErrNoColumn},
		{"INSERT INTO T_ERR (id, must) VALUES (1, 1)", nil, 1248, "23000", fourd.ErrDuplicate},
		{"INSERT INTO T_ERR (id, must) VALUES (9, NULL)", nil, 1248, "23000", fourd.ErrDuplicate},
		{"SELECT id FROM T_ERR WHERE id = 'x'", nil, 1108, "HY004", fourd.ErrType},
		{"SELECT id FROM T_ERR WHERE id = ?", []any{"1"}, 1108, "HY004", fourd.ErrType},
		{"CREATE TABLE T_ERR (id INT32)", nil, 1136, "42S01", fourd.ErrTableExists},
	} {
		_, err := db.Exec(c.query, c.args...)
		var e *fourd.Error
		if !errors.As(err, &e) {
			t.Errorf("%s: %v", c.query, err)
			continue
		}
		if e.Code != c.code || e.SQLState != c.state || !errors.Is(err, c.is) || errors.Is(err, driver.ErrBadConn) {
			t.Errorf("%s: %#v", c.query, e)
		}
		if !strings.Contains(err.Error(), fmt.Sprintf("4D error %d, SQLSTATE %s", c.code, c.state)) {
			t.Error(err)
		}
	}
	result, err := db.Exec("INSERT INTO T_ERR (id, must) VALUES (2, 1)") // still usable
	if err != nil {
		t.Fatal(err)
	}
	if _, err := result.LastInsertId(); !errors.Is(err, fourd.ErrUnsupported) {
		t.Error(err)
	}
	mustExec(t, db, "DROP TABLE T_ERR")
}

func TestLogin(t *testing.T) {
	config := testConfig(t)
	config.User, config.Password = "nobody", "confidential"
	err := open(t, config).Ping()
	var e *fourd.Error
	if !errors.As(err, &e) || e.Code != 1105 || e.SQLState != "28000" || !errors.Is(err, fourd.ErrLogin) || errors.Is(err, fourd.ErrConnection) {
		t.Errorf("%#v", err)
	}
	if strings.Contains(err.Error(), "confidential") {
		t.Error(err)
	}
}

func TestPaging(t *testing.T) {
	config := testConfig(t)
	config.PageSize = 10
	db := open(t, config)
	createTable(t, db, "T_PAGES", "id INT32, name VARCHAR(20)")
	insert, err := db.Prepare("INSERT INTO T_PAGES (id, name) VALUES (?, ?)")
	if err != nil {
		t.Fatal(err)
	}
	defer insert.Close()
	const count = 30 // a multiple of the page size
	for i := range count {
		if _, err := insert.Exec(i, fmt.Sprint("name ", i)); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []int{0, 1, 9, 10, 11, 20, 25, 30} {
		rows, err := db.Query("SELECT id, name FROM T_PAGES WHERE id < ? ORDER BY id", n)
		got := all(t, rows, err)
		if len(got) != n {
			t.Errorf("%d rows instead of %d", len(got), n)
		}
		for i, row := range got {
			if !reflect.DeepEqual(row, []any{int64(i), fmt.Sprint("name ", i)}) {
				t.Errorf("row %d is %v", i, row)
			}
		}
	}

	// Several results at a time, one of them abandoned.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	a, err := tx.Query("SELECT id FROM T_PAGES ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	b, err := tx.Query("SELECT id FROM T_PAGES ORDER BY id DESC")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 25 {
		var x, y int
		if !a.Next() || a.Scan(&x) != nil || x != i {
			t.Fatal(i, x, a.Err())
		}
		if i < 5 {
			if !b.Next() || b.Scan(&y) != nil || y != count-1-i {
				t.Fatal(i, y, b.Err())
			}
		} else if err := b.Close(); err != nil {
			t.Fatal(err)
		}
	}
	a.Close()
	if err := tx.Commit(); err != nil {
		t.Error(err)
	}
	mustExec(t, db, "DROP TABLE T_PAGES")
}

func TestCatalog(t *testing.T) {
	db := open(t, testConfig(t))
	ctx := context.Background()
	createTable(t, db, "T_CATALOG", "[my id] INT32 NOT NULL, name VARCHAR(20), born TIMESTAMP, PRIMARY KEY ([my id])")
	mustExec(t, db, "DROP VIEW IF EXISTS V_CATALOG")
	mustExec(t, db, "CREATE VIEW V_CATALOG AS SELECT name FROM T_CATALOG")
	tables, err := fourd.Tables(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if want := []fourd.Table{{Name: "T_CATALOG"}, {Name: "Types"}, {Name: "V_CATALOG", View: true}}; !reflect.DeepEqual(tables, want) {
		t.Errorf("%+v", tables)
	}
	columns, err := fourd.Columns(ctx, db, "t_catalog")
	if err != nil {
		t.Fatal(err)
	}
	if want := []fourd.Column{
		{Name: "my id", Type: "INT", PrimaryKey: true},
		{Name: "name", Type: "VARCHAR", Length: 20, Nullable: true},
		{Name: "born", Type: "DATE", Nullable: true},
	}; !reflect.DeepEqual(columns, want) {
		t.Errorf("%+v", columns)
	}
	columns, err = fourd.Columns(ctx, db, "Types")
	if err != nil || len(columns) != 13 || !columns[0].AutoIncrement || !columns[0].PrimaryKey || columns[12].Type != "OBJECT" {
		t.Errorf("%+v %v", columns, err)
	}
	if _, err := fourd.Columns(ctx, db, "missing"); !errors.Is(err, fourd.ErrNoTable) {
		t.Error(err)
	}
	mustExec(t, db, "DROP VIEW V_CATALOG")
	mustExec(t, db, "DROP TABLE "+fourd.QuoteIdentifier("T_CATALOG"))
	if q := fourd.QuoteIdentifier("a]; DROP TABLE [b"); q != "[a; DROP TABLE [b]" {
		t.Error(q)
	}
}

const selectIDs = `C 002 EXECUTE-STATEMENT\r\nSTATEMENT-BASE64:U0VMRUNUIElEIEZST00gVHlwZXM=\r\nOutput-Mode:release\r\nFIRST-PAGE-SIZE:100\r\n\r\n
`
const oneID = `S 002 OK\r\nStatement-ID:1\r\nCommand-Count:1\r\nResult-Type:Result-Set\r\nColumn-Count:1\r\nRow-Count:1\r\nColumn-Types:VK_LONG\r\nColumn-Aliases-Base64:W0lEXSA=\r\nColumn-Updateability:N\r\nRow-Count-Sent:1\r\n\r\n1\007\000\000\000
C 003 CLOSE-STATEMENT\r\nSTATEMENT-ID:1\r\n\r\n
S 003 OK\r\n\r\n
`

func byHand(t testing.TB, text string, o replay.Options) (fourd.Config, *replay.Server) {
	server := replay.Replay(t, text, o)
	return fourd.Config{Host: "127.0.0.1", Port: server.Port, User: "Designer"}, server
}

// If the connection breaks after the statement was sent, it is reported and
// never repeated.
func TestConnectionLostDuringStatement(t *testing.T) {
	for name, end := range map[string]string{"no answer": "X\n", "half an answer": `S 002 OK\r\nStatement` + "\nX\n"} {
		config, server := byHand(t, login+selectIDs+end+"--\n"+login+selectIDs+oneID, replay.Options{})
		db := open(t, config)
		_, err := db.Query("SELECT ID FROM Types")
		var e *fourd.Error
		if !errors.As(err, &e) || e.SQLState != "08S01" || !errors.Is(err, fourd.ErrConnection) || errors.Is(err, driver.ErrBadConn) {
			t.Errorf("%s: %#v", name, err)
		}
		if server.Accepted() != 1 {
			t.Errorf("%s: the statement was sent again", name)
		}
		// The pool replaces the connection.
		rows, err := db.Query("SELECT ID FROM Types")
		if got := fmt.Sprint(all(t, rows, err)); got != "[[7]]" {
			t.Error(got)
		}
	}
}

// A connection that broke while idle is replaced without anybody noticing.
func TestConnectionLostWhileIdle(t *testing.T) {
	config, server := byHand(t, login+selectIDs+oneID+"X\n--\n"+login+selectIDs+oneID, replay.Options{})
	db := open(t, config)
	for range 2 {
		rows, err := db.Query("SELECT ID FROM Types")
		if got := fmt.Sprint(all(t, rows, err)); got != "[[7]]" {
			t.Error(got)
		}
		eventually(t, "the end of the connection", func() bool { return server.Accepted() == 2 || server.Open() == 0 })
	}
	if server.Accepted() != 2 {
		t.Error(server.Accepted(), "connections")
	}
}

func TestConnectionLostInTransaction(t *testing.T) {
	start := `C 002 EXECUTE-STATEMENT\r\nSTATEMENT-BASE64:U1RBUlQgVFJBTlNBQ1RJT04=\r\nOutput-Mode:release\r\nFIRST-PAGE-SIZE:100\r\n\r\n
S 002 OK\r\nStatement-ID:0\r\nCommand-Count:1\r\nResult-Type:Update-Count\r\nColumn-Count:1\r\nRow-Count:1\r\nColumn-Types:VK_LONG8\r\nRow-Count-Sent:1\r\n\r\n\000\000\000\000\000\000\000\000
X
`
	config, server := byHand(t, login+start, replay.Options{})
	db := open(t, config)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the end of the connection", func() bool { return server.Open() == 0 })
	if _, err = tx.Exec("DELETE FROM Types"); !errors.Is(err, fourd.ErrConnection) {
		t.Error(err)
	}
	if server.Accepted() != 1 {
		t.Error("the statement was sent outside the transaction")
	}
	if err := tx.Commit(); err == nil {
		t.Error("the lost transaction was committed")
	}
}

func TestReadTimeout(t *testing.T) {
	config, _ := byHand(t, login+selectIDs, replay.Options{})
	config.ReadTimeout = 200 * time.Millisecond
	db := open(t, config)
	start := time.Now()
	_, err := db.Query("SELECT ID FROM Types")
	if !errors.Is(err, fourd.ErrConnection) || !strings.Contains(err.Error(), "timed out") || time.Since(start) > 5*time.Second {
		t.Error(err, time.Since(start))
	}
}

func TestConnectFailures(t *testing.T) {
	loginOnly, _, _ := strings.Cut(login, "\n")
	silent, _ := byHand(t, loginOnly, replay.Options{})
	silent.ConnectTimeout = 200 * time.Millisecond
	nobody := fourd.Config{Host: "127.0.0.1", Port: 1}
	unknown := fourd.Config{Host: "host.invalid"}
	for name, config := range map[string]fourd.Config{"silent": silent, "nobody": nobody, "unknown": unknown} {
		start := time.Now()
		err := open(t, config).Ping()
		var e *fourd.Error
		if !errors.As(err, &e) || e.SQLState != "08001" || time.Since(start) > 10*time.Second {
			t.Errorf("%s: %v after %v", name, err, time.Since(start))
		}
	}
}
