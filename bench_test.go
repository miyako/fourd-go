package fourd_test

import (
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/miyako/go-fourd/internal/replay"
)

func utf16Cell(b []byte, s string) []byte {
	units := utf16.Encode([]rune(s))
	b = binary.LittleEndian.AppendUint32(append(b, '1'), uint32(-len(units)))
	for _, u := range units {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return b
}

// manyRows is a conversation about rows of an integer, a text, a real, a date
// and a NULL, that the client reads `times` times in pages.
func manyRows(rows, page, times int) string {
	const query = "SELECT id, name, amount, day, note FROM T"
	cells := func(from, to int) string {
		var b []byte
		for i := from; i < to; i++ {
			b = binary.LittleEndian.AppendUint32(append(b, '1'), uint32(i))
			b = utf16Cell(b, fmt.Sprintf("Name of row number %d", i))
			b = binary.LittleEndian.AppendUint64(append(b, '1'), math.Float64bits(float64(i)/4))
			b = append(b, '1', 0xe8, 7, 2, 29, 0, 0, 0, 0)
			b = append(b, '0')
		}
		return replay.Escape(b)
	}
	var s strings.Builder
	s.WriteString(login)
	id := 2
	for range times {
		fmt.Fprintf(&s, `C %03d EXECUTE-STATEMENT\r\nSTATEMENT-BASE64:%s\r\nOutput-Mode:release\r\nFIRST-PAGE-SIZE:%d\r\n\r\n`+"\n",
			id, base64.StdEncoding.EncodeToString([]byte(query)), page)
		fmt.Fprintf(&s, `S %03d OK\r\nStatement-ID:1\r\nCommand-Count:1\r\nResult-Type:Result-Set\r\nColumn-Count:5\r\nRow-Count:%d\r\n`+
			`Column-Types:VK_LONG VK_STRING VK_REAL VK_TIMESTAMP VK_TEXT\r\nColumn-Aliases-Base64:%s\r\nColumn-Updateability:N N N N N\r\nRow-Count-Sent:%d\r\n\r\n%s`+"\n",
			id, rows, base64.StdEncoding.EncodeToString([]byte("[id] [name] [amount] [day] [note] ")), min(rows, page), cells(0, min(rows, page)))
		id++
		for from := page; from < rows; from += page {
			to := min(from+page, rows)
			fmt.Fprintf(&s, `C %03d FETCH-RESULT\r\nSTATEMENT-ID:1\r\nCOMMAND-INDEX:000\r\nFIRST-ROW-INDEX:%d\r\nLAST-ROW-INDEX:%d\r\nOUTPUT-MODE:RELEASE\r\n\r\n`+"\n", id, from, to-1)
			fmt.Fprintf(&s, `S %03d OK\r\n\r\n%s`+"\n", id, cells(from, to))
			id++
		}
		fmt.Fprintf(&s, `C %03d CLOSE-STATEMENT\r\nSTATEMENT-ID:1\r\n\r\n`+"\n"+`S %03d OK\r\n\r\n`+"\n", id, id)
		id++
	}
	return s.String()
}

func readMany(t testing.TB, db *sql.DB, want int) {
	rows, err := db.Query("SELECT id, name, amount, day, note FROM T")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for ; rows.Next(); n++ {
		var id int
		var name string
		var amount float64
		var day time.Time
		var note sql.NullString
		if err := rows.Scan(&id, &name, &amount, &day, &note); err != nil {
			t.Fatal(err)
		}
		if id != n || amount != float64(n)/4 || !strings.HasSuffix(name, fmt.Sprint(" ", n)) || day.Day() != 29 || note.Valid {
			t.Fatal(id, name, amount, day, note)
		}
	}
	if err := rows.Err(); err != nil || n != want {
		t.Fatal(n, err)
	}
}

func TestManyRows(t *testing.T) {
	config, _ := byHand(t, manyRows(10_000, 100, 1), replay.Options{})
	readMany(t, open(t, config), 10_000)
}

// The server is the stand-in, so this measures the driver and the loopback
// interface, not 4D.
func BenchmarkRead10000Rows(b *testing.B) {
	for _, page := range []int{100, 1000, 10_000} {
		b.Run(fmt.Sprint("page=", page), func(b *testing.B) {
			config, _ := byHand(b, manyRows(10_000, page, 1), replay.Options{Repeat: true})
			config.PageSize = page
			b.ReportAllocs()
			for b.Loop() { // each on a connection of its own
				db := open(b, config)
				readMany(b, db, 10_000)
				db.Close()
			}
		})
	}
}

// The same with 4D.
func BenchmarkRead10000RowsLive(b *testing.B) {
	config := liveConfig(b)
	db := open(b, config)
	createTable(b, db, "T_BENCH", "id INT32, name VARCHAR(40), amount REAL, born TIMESTAMP, note CLOB")
	insert, err := db.Prepare("INSERT INTO T_BENCH (id, name, amount, born) VALUES (?, ?, ?, ?)")
	if err != nil {
		b.Fatal(err)
	}
	day := time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC)
	for i := range 10_000 {
		if _, err := insert.Exec(i, fmt.Sprintf("Name of row number %d", i), float64(i)/4, day); err != nil {
			b.Fatal(err)
		}
	}
	insert.Close()
	for _, page := range []int{100, 1000, 10_000} {
		b.Run(fmt.Sprint("page=", page), func(b *testing.B) {
			config.PageSize = page
			db := open(b, config)
			b.ReportAllocs()
			for b.Loop() {
				rows, err := db.Query("SELECT id, name, amount, born, note FROM T_BENCH")
				if err != nil {
					b.Fatal(err)
				}
				n := 0
				for ; rows.Next(); n++ {
					var id int
					var name string
					var amount float64
					var born time.Time
					var note sql.NullString
					if err := rows.Scan(&id, &name, &amount, &born, &note); err != nil {
						b.Fatal(err)
					}
				}
				if err := rows.Err(); err != nil || n != 10_000 {
					b.Fatal(n, err)
				}
			}
		})
	}
	mustExec(b, db, "DROP TABLE T_BENCH")
}
