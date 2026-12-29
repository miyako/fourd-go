package fourd_test

import (
	"bytes"
	"database/sql"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	fourd "github.com/miyako/go-fourd"
)

const allTypes = "id INT32, flag BOOLEAN, tiny INT16, huge INT64, amount REAL, exact NUMERIC, big_day TIMESTAMP, span INTERVAL, code VARCHAR(20), body CLOB, raw BLOB, uid UUID"

func TestTypes(t *testing.T) {
	db := open(t, testConfig(t))
	createTable(t, db, "T_TYPES", allTypes)
	mustExec(t, db, `INSERT INTO T_TYPES (id, flag, tiny, huge, amount, exact, big_day, span, code, body, raw, uid)
		VALUES (-5, TRUE, 32000, 9007199254740993, 0.1, 42, '2024-02-29', '08:30:15.250', 'abc', 'long text', X'00FF10', '00112233445566778899AABBCCDDEEFF')`)
	mustExec(t, db, "INSERT INTO T_TYPES (id) VALUES (NULL)")

	rows, err := db.Query("SELECT id AS id, flag AS flag, tiny AS tiny, huge AS huge, amount AS amount, exact AS exact, big_day AS big_day, span AS span, code AS code, body AS body, raw AS raw, uid AS uid FROM T_TYPES ORDER BY code DESC")
	if err != nil {
		t.Fatal(err)
	}
	types, err := rows.ColumnTypes()
	if err != nil {
		t.Fatal(err)
	}
	got := all(t, rows, nil)
	want := []any{int64(-5), true, int64(32000), int64(9007199254740993), 0.1, int64(42),
		time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC), fourd.Duration(8*time.Hour + 30*time.Minute + 15250*time.Millisecond),
		"abc", "long text", []byte{0, 0xff, 0x10}, "00112233445566778899AABBCCDDEEFF"}
	if len(got) != 2 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
	if len(got) == 2 && !reflect.DeepEqual(got[1], make([]any, len(want))) {
		t.Errorf("not all NULL: %#v", got[1])
	}

	names := []string{"INT", "BOOLEAN", "SMALLINT", "INT64", "REAL", "INT64", "DATE", "TIME", "VARCHAR", "TEXT", "BLOB", "VARCHAR"}
	for i, column := range types {
		if column.DatabaseTypeName() != names[i] {
			t.Errorf("%s is a %s", column.Name(), column.DatabaseTypeName())
		}
		if column.ScanType() != reflect.TypeOf(want[i]) {
			t.Errorf("%s scans as %v", column.Name(), column.ScanType())
		}
		if _, ok := column.Nullable(); ok {
			t.Errorf("%s claims to know whether it is nullable", column.Name())
		}
		length, ok := column.Length()
		if unlimited := names[i] == "TEXT" || names[i] == "BLOB"; ok != unlimited || ok && length != math.MaxInt64 {
			t.Errorf("%s has the length %d, %v", column.Name(), length, ok)
		}
	}
	mustExec(t, db, "DROP TABLE T_TYPES")
}

func TestPictureAndObject(t *testing.T) {
	config := testConfig(t)
	for _, c := range []struct {
		types string
		null  bool
	}{{"", false}, {"jpg", true}, {"jpg png", false}} {
		config.ImageTypes = c.types
		db := open(t, config)
		var photo, extra []byte
		var json string
		if err := db.QueryRow("SELECT photo, extra, CAST(extra AS VARCHAR) FROM Types WHERE ID = 1").Scan(&photo, &extra, &json); err != nil {
			t.Fatal(err)
		}
		if c.null != (photo == nil) || !c.null && !bytes.HasPrefix(photo, []byte("\x89PNG")) {
			t.Errorf("image types %q: %.8q", c.types, photo)
		}
		if len(extra) == 0 || json != `{"rank":1,"name":"seed"}` {
			t.Errorf("%q %s", extra, json)
		}
		db.Close()
	}
}

func TestParameters(t *testing.T) {
	db := open(t, testConfig(t))
	createTable(t, db, "T_PARAMS", "id INT32, flag BOOLEAN, huge INT64, amount REAL, code VARCHAR(20), born TIMESTAMP, span INTERVAL, raw BLOB")
	insert, err := db.Prepare("INSERT INTO T_PARAMS (id, flag, huge, amount, code, born, span, raw) VALUES (?, ?, ?, ?, ?, ?, ?, ?)")
	if err != nil {
		t.Fatal(err)
	}
	defer insert.Close()

	type text string
	type number uint8
	seven, tokyo := 7, time.FixedZone("Tokyo", 9*3600)
	born := time.Date(2024, 2, 29, 23, 59, 58, 123456789, tokyo)
	bornUTC := time.Date(2024, 2, 29, 23, 59, 58, 123000000, time.UTC) // same calendar and clock
	for i, c := range []struct{ in, out []any }{
		{
			[]any{1, true, int64(math.MaxInt64), 1.5, "one", born, 90 * time.Minute, []byte{0, 1, 2, 255}},
			[]any{int64(1), true, int64(math.MaxInt64), 1.5, "one", bornUTC, fourd.Duration(90 * time.Minute), []byte{0, 1, 2, 255}},
		}, {
			[]any{nil, nil, nil, nil, nil, nil, nil, nil},
			[]any{nil, nil, nil, nil, nil, nil, nil, nil},
		}, {
			[]any{number(3), false, int64(math.MinInt64), float32(0.25), text("it's ünï 𝄞"), time.Time{}, 100 * time.Hour, []byte(nil)},
			[]any{int64(3), false, int64(math.MinInt64), 0.25, "it's ünï 𝄞", time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), fourd.Duration(100 * time.Hour), nil},
		}, {
			[]any{&seven, sql.NullBool{}, sql.NullInt64{Int64: -1, Valid: true}, 0, "", sql.NullTime{Time: born, Valid: true}, fourd.Duration(0), bytes.Repeat([]byte("x"), 1000)},
			[]any{int64(7), nil, int64(-1), 0.0, "", bornUTC, fourd.Duration(0), bytes.Repeat([]byte("x"), 1000)},
		}, {
			[]any{(*int)(nil), sql.Null[bool]{V: true, Valid: true}, uint64(math.MaxInt64), -0.1, "\x00\\'?:a", nil, fourd.NullDuration{Duration: -time.Second, Valid: true}, nil},
			[]any{nil, true, int64(math.MaxInt64), -0.1, "\x00\\'?:a", nil, fourd.Duration(-time.Second), nil},
		}, {
			// 4D does not keep an empty BLOB apart from NULL.
			[]any{int8(-8), nil, nil, nil, strings.Repeat("ß", 20), nil, sql.Null[fourd.Duration]{V: 26 * fourd.Duration(time.Hour), Valid: true}, []byte{}},
			[]any{int64(-8), nil, nil, nil, strings.Repeat("ß", 20), nil, fourd.Duration(26 * time.Hour), nil},
		}, {
			[]any{nil, nil, nil, nil, nil, nil, sql.Null[time.Duration]{V: time.Millisecond, Valid: true}, nil},
			[]any{nil, nil, nil, nil, nil, nil, fourd.Duration(time.Millisecond), nil},
		},
	} {
		mustExec(t, db, "DELETE FROM T_PARAMS")
		result, err := insert.Exec(c.in...)
		if err != nil {
			t.Errorf("%d: %v", i, err)
			continue
		}
		if n, _ := result.RowsAffected(); n != 1 {
			t.Errorf("%d: %d rows", i, n)
		}
		rows, err := db.Query("SELECT id, flag, huge, amount, code, born, span, raw FROM T_PARAMS")
		if got := all(t, rows, err); len(got) != 1 || !reflect.DeepEqual(got[0], c.out) {
			t.Errorf("%d:\ngot  %#v\nwant %#v", i, got, c.out)
		}
	}

	// The same types find the row again.
	mustExec(t, db, "DELETE FROM T_PARAMS")
	if _, err := insert.Exec(1, true, int64(1)<<40, 0.1, "one", born, 90*time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	checkFound(t, db, "code = ?", "one")
	checkFound(t, db, "id = ?", 1)
	checkFound(t, db, "flag = ?", true)
	checkFound(t, db, "huge = ?", int64(1)<<40)
	checkFound(t, db, "amount = ?", 0.1)
	checkFound(t, db, "born = ?", born)
	checkFound(t, db, "span = ?", 90*time.Minute)
	mustExec(t, db, "DROP TABLE T_PARAMS")
}

func checkFound(t *testing.T, db *sql.DB, condition string, value any) {
	t.Helper()
	var id int
	if err := db.QueryRow("SELECT id FROM T_PARAMS WHERE "+condition, value).Scan(&id); err != nil || id != 1 {
		t.Errorf("%s with %v: %d, %v", condition, value, id, err)
	}
}

func TestScanTargets(t *testing.T) {
	db := open(t, testConfig(t))
	createTable(t, db, "T_SCAN", "id INT32, span INTERVAL, born TIMESTAMP, code VARCHAR(10)")
	mustExec(t, db, "INSERT INTO T_SCAN (id, span, born, code) VALUES (1, ?, '2024-02-29', 'x')", 30*time.Hour) // a literal must be under 24:00
	mustExec(t, db, "INSERT INTO T_SCAN (id) VALUES (2)")
	query := func(id int, column string, dest any) error {
		return db.QueryRow("SELECT "+column+" FROM T_SCAN WHERE id = ?", id).Scan(dest)
	}

	var d time.Duration
	var fd fourd.Duration
	var nd fourd.NullDuration
	var gd sql.Null[time.Duration]
	var gf sql.Null[fourd.Duration]
	var gt sql.Null[time.Time]
	var gs sql.Null[string]
	var pd *time.Duration
	for _, dest := range []any{&d, &fd, &nd, &gd, &gf, &pd} {
		if err := query(1, "span", dest); err != nil {
			t.Errorf("%T: %v", dest, err)
		}
	}
	const want = 30 * time.Hour
	if d != want || time.Duration(fd) != want || nd != (fourd.NullDuration{Duration: want, Valid: true}) ||
		gd != (sql.Null[time.Duration]{V: want, Valid: true}) || gf.V != fd || pd == nil || *pd != want {
		t.Error(d, fd, nd, gd, gf, pd)
	}
	if err := query(1, "born", &gt); err != nil || !gt.Valid || gt.V.Day() != 29 {
		t.Error(gt, err)
	}
	if err := query(1, "code", &gs); err != nil || gs.V != "x" {
		t.Error(gs, err)
	}
	for _, dest := range []any{&nd, &gd, &gf, &pd} {
		if err := query(2, "span", dest); err != nil {
			t.Errorf("%T: %v", dest, err)
		}
	}
	if nd.Valid || nd.Duration != 0 || gd.Valid || gf.Valid || pd != nil {
		t.Error(nd, gd, gf, pd)
	}
	for _, dest := range []any{&d, &fd} {
		if err := query(2, "span", dest); err == nil {
			t.Errorf("NULL fits into a %T", dest)
		}
	}
	if err := query(2, "born", &gt); err != nil || gt.Valid {
		t.Error(gt, err)
	}
	mustExec(t, db, "DROP TABLE T_SCAN")
}

func TestDuration(t *testing.T) {
	for text, d := range map[string]time.Duration{
		"00:00:00":      0,
		"08:30:15.250":  8*time.Hour + 30*time.Minute + 15250*time.Millisecond,
		"-00:00:00.001": -time.Millisecond,
		"100:00:59":     100*time.Hour + 59*time.Second,
	} {
		if s := fourd.Duration(d).String(); s != text {
			t.Errorf("%v is %s, not %s", d, s, text)
		}
		var back fourd.Duration
		if err := back.Scan(text); err != nil || time.Duration(back) != d {
			t.Errorf("%s: %v, %v", text, time.Duration(back), err)
		}
		if err := back.Scan([]byte(text)); err != nil || time.Duration(back) != d {
			t.Errorf("%s: %v, %v", text, time.Duration(back), err)
		}
	}
	for _, v := range []any{"", "1", "1:2", "a:00:00", "00:60:00", "00:00:60", "00:00:00.x", "--1:00:00", "4000000000:00:00", "4294967295:59:59", 1, nil} {
		var d fourd.Duration
		if err := d.Scan(v); err == nil {
			t.Errorf("%v is %v", v, d)
		}
	}
}

func TestLargeValues(t *testing.T) {
	config := liveConfig(t)
	db := open(t, config)
	createTable(t, db, "T_LARGE", "id INT32, body CLOB, raw BLOB")
	raw := make([]byte, 1<<20)
	for i := range raw {
		raw[i] = byte(i * i >> 8)
	}
	body := strings.Repeat("aé漢𝄞", 1<<18)
	mustExec(t, db, "INSERT INTO T_LARGE (id, body, raw) VALUES (?, ?, ?)", 1, body, raw)
	var gotBody string
	var gotRaw []byte
	if err := db.QueryRow("SELECT body, raw FROM T_LARGE").Scan(&gotBody, &gotRaw); err != nil {
		t.Fatal(err)
	}
	if gotBody != body || !bytes.Equal(gotRaw, raw) {
		t.Error("large values have changed")
	}
	mustExec(t, db, "DROP TABLE T_LARGE")
}
