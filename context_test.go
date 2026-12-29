package fourd_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	fourd "github.com/miyako/go-fourd"
	"github.com/miyako/go-fourd/internal/clib"
	"github.com/miyako/go-fourd/internal/replay"
)

func checkNothingLeft(t *testing.T, server *replay.Server) {
	t.Helper()
	eventually(t, "the end of all goroutines", func() bool { return len(goroutinesOfDriver()) == 0 })
	if left := goroutinesOfDriver(); len(left) > 0 {
		t.Error(strings.Join(left, "\n\n"))
	}
	eventually(t, "the end of all connections in C", func() bool { return clib.Live() == 0 })
	if server != nil {
		eventually(t, "the end of all sockets", func() bool { return server.Open() == 0 })
	}
}

// A thousand cancelled queries leave nothing behind. CI runs this under the
// leak detector of AddressSanitizer as well, which sees the C allocations.
func TestCancel(t *testing.T) {
	config, server := byHand(t, login+selectIDs, replay.Options{Repeat: true})
	connector, err := fourd.NewConnector(config)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	var wg sync.WaitGroup
	for worker := range 10 {
		wg.Go(func() {
			for i := range 100 {
				// From before the connection is made until after the statement was sent.
				after := time.Duration((worker+i)%20) * 200 * time.Microsecond
				ctx, cancel := context.WithCancel(context.Background())
				want := context.Canceled
				if i%2 == 0 {
					cancel()
					ctx, cancel = context.WithTimeout(context.Background(), after)
					want = context.DeadlineExceeded
				} else {
					time.AfterFunc(after, cancel)
				}
				start := time.Now()
				rows, err := db.QueryContext(ctx, "SELECT ID FROM Types")
				if err == nil {
					rows.Close()
				}
				if !errors.Is(err, want) || time.Since(start) > 10*time.Second {
					t.Errorf("%v instead of %v after %v", err, want, time.Since(start))
				}
				cancel()
			}
		})
	}
	wg.Wait()
	db.Close()
	checkNothingLeft(t, server)
}

func TestCancelFetch(t *testing.T) {
	// The first of two rows, and no answer to the request for the second.
	first := strings.NewReplacer("FIRST-PAGE-SIZE:100", "FIRST-PAGE-SIZE:1").Replace(selectIDs) +
		`S 002 OK\r\nStatement-ID:1\r\nCommand-Count:1\r\nResult-Type:Result-Set\r\nColumn-Count:1\r\nRow-Count:2\r\nColumn-Types:VK_LONG\r\nColumn-Aliases-Base64:W0lEXSA=\r\nColumn-Updateability:N\r\nRow-Count-Sent:1\r\n\r\n1\007\000\000\000
C 003 FETCH-RESULT\r\nSTATEMENT-ID:1\r\nCOMMAND-INDEX:000\r\nFIRST-ROW-INDEX:1\r\nLAST-ROW-INDEX:1\r\nOUTPUT-MODE:RELEASE\r\n\r\n
`
	config, server := byHand(t, login+first, replay.Options{})
	config.PageSize = 1
	db := open(t, config)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	rows, err := db.QueryContext(ctx, "SELECT ID FROM Types")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for rows.Next() {
		n++
	}
	if n != 1 || !errors.Is(rows.Err(), context.DeadlineExceeded) {
		t.Error(n, rows.Err())
	}
	db.Close()
	checkNothingLeft(t, server)
}

// Cancelling while connecting must not wait for the connection.
func TestCancelConnect(t *testing.T) {
	loginOnly, _, _ := strings.Cut(login, "\n")
	config, server := byHand(t, loginOnly, replay.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	db := open(t, config)
	if err := db.PingContext(ctx); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Error(err, time.Since(start))
	}
	db.Close()
	checkNothingLeft(t, server)
}

// Rows that are never closed are freed with their connection.
func TestForgottenRows(t *testing.T) {
	config := testConfig(t)
	config.PageSize = 1
	db := open(t, config)
	createTable(t, db, "T_FORGET", "id INT32")
	for i := range 3 {
		mustExec(t, db, "INSERT INTO T_FORGET (id) VALUES (?)", i)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rows, err := conn.QueryContext(context.Background(), "SELECT id FROM T_FORGET")
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Error(rows.Err())
	}
	if _, err := conn.ExecContext(context.Background(), "DROP TABLE T_FORGET"); err != nil {
		t.Log(err) // 4D may keep it while the result is open
	}
	conn.Raw(func(c any) error { return c.(interface{ Close() error }).Close() })
	if rows.Next() {
		t.Error("a row from a closed connection")
	}
	rows.Close()
	conn.Close()
	db.Close()
	checkNothingLeft(t, nil)
}

// Many short cancelled queries against 4D itself; it must stay well.
func TestCancelLive(t *testing.T) {
	config := liveConfig(t)
	db := open(t, config)
	db.SetMaxOpenConns(4)
	for i := range 200 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(i%40)*50*time.Microsecond)
		rows, err := db.QueryContext(ctx, "SELECT C.COLUMN_NAME FROM _USER_COLUMNS C, _USER_TABLES T")
		if err == nil {
			for rows.Next() {
			}
			err = rows.Err()
			rows.Close()
		}
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			t.Error(i, err)
		}
		cancel()
	}
	if err := db.Ping(); err != nil {
		t.Error(err)
	}
	db.Close()
	checkNothingLeft(t, nil)
}
