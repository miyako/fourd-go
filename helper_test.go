package fourd_test

import (
	"bytes"
	"database/sql"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	fourd "github.com/miyako/go-fourd"
	"github.com/miyako/go-fourd/internal/replay"
)

// The tests replay recorded conversations with a real 4D.
//
//	FOURD_TEST_DSN       run against this server (testdata/fixture/serve.sh) instead
//	FOURD_TEST_RECORD=1  with a DSN: replace the recordings
var (
	liveDSN   = os.Getenv("FOURD_TEST_DSN")
	recording = os.Getenv("FOURD_TEST_RECORD") != ""
)

func liveConfig(t testing.TB) fourd.Config {
	t.Helper()
	if liveDSN == "" {
		t.Skip("needs a 4D server; set FOURD_TEST_DSN")
	}
	config, err := fourd.ParseDSN(liveDSN)
	if err != nil {
		t.Fatal(err)
	}
	return config
}

// testConfig returns the settings for the test's own recording, or for the live
// server.
func testConfig(t testing.TB) fourd.Config {
	t.Helper()
	file := filepath.Join("testdata", "recordings", t.Name()+".txt")
	config := fourd.Config{Host: "127.0.0.1", User: "Designer", ReadTimeout: 20 * time.Second}
	if liveDSN == "" {
		config.Port = replay.Replay(t, readFile(t, file), replay.Options{}).Port
		return config
	}
	config = liveConfig(t)
	if recording {
		port := orInt(config.Port, 19812)
		config.Port = replay.Record(t, file, net.JoinHostPort(config.Host, strconv.Itoa(port))).Port
		config.Host = "127.0.0.1"
	}
	return config
}

func orInt(n, fallback int) int {
	if n == 0 {
		return fallback
	}
	return n
}

func readFile(t testing.TB, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// open returns a pool with a single connection, as the order of connections
// matters in a recording.
func open(t testing.TB, config fourd.Config) *sql.DB {
	t.Helper()
	connector, err := fourd.NewConnector(config)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func mustExec(t testing.TB, db interface {
	Exec(string, ...any) (sql.Result, error)
}, query string, args ...any) int64 {
	t.Helper()
	result, err := db.Exec(query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func createTable(t testing.TB, db *sql.DB, name, columns string) {
	t.Helper()
	mustExec(t, db, "DROP TABLE IF EXISTS "+name)
	mustExec(t, db, "CREATE TABLE "+name+" ("+columns+")")
}

// all returns the rows as slices of whatever the driver returns.
func all(t testing.TB, rows *sql.Rows, err error) [][]any {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var result [][]any
	for rows.Next() {
		row := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range row {
			pointers[i] = &row[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatal(err)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

// goroutinesOfDriver returns the stacks of goroutines that run code of this
// module, other than tests and their servers.
func goroutinesOfDriver() []string {
	buffer := make([]byte, 1<<20)
	buffer = buffer[:runtime.Stack(buffer, true)]
	var found []string
	for _, stack := range bytes.Split(buffer, []byte("\n\n")) {
		s := string(stack)
		if strings.Contains(s, "miyako/go-fourd") && !strings.Contains(s, "go-fourd/internal/replay") &&
			!strings.Contains(s, "testing.tRunner") && !strings.Contains(s, "testing.(*M)") {
			found = append(found, s)
		}
	}
	return found
}

func eventually(t testing.TB, what string, condition func() bool) {
	t.Helper()
	for range 500 {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("%s did not happen", what)
}

// login and reply build conversations by hand.
const login = `C 001 LOGIN\r\nUSER-NAME-BASE64:RGVzaWduZXI=\r\nUSER-PASSWORD-BASE64:\r\nPREFERRED-IMAGE-TYPES:\r\nREPLY-WITH-BASE64-TEXT:Y\r\nPROTOCOL-VERSION:13.0\r\n\r\n
S 001 OK\r\nServer-Version:13.0\r\nProtocol-Version:13.0\r\n\r\n
`
