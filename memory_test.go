//go:build cgo

package fourd_test

import (
	"errors"
	"testing"

	fourd "github.com/miyako/fourd-go"
	"github.com/miyako/fourd-go/internal/cmem"
	"github.com/miyako/fourd-go/internal/replay"
)

// Thousands of queries, with rows, pages and errors, do not take more and more
// memory from C. A leak of the rows would be about 12 KB for each query. (The
// process's size would not do as a measure: the race detector's memory comes in
// jumps, and macOS compresses what is leaked.)
//
// The limit is not zero because the count of macOS 15 drifts: it grows by up to 270
// bytes for each query, while the tool heap finds no more blocks than before.
// Smaller leaks are for the leak sanitizer, which CI runs on Linux.
func TestStableMemory(t *testing.T) {
	if _, ok := cmem.InUse(); !ok {
		t.Skip("this C library does not tell how much memory is in use")
	}
	const failure = `C 002 EXECUTE-STATEMENT\r\nSTATEMENT-BASE64:U0VMRUM=\r\nOutput-Mode:release\r\nFIRST-PAGE-SIZE:100\r\n\r\n
S 002 ERROR\r\nError-Code:1301\r\nError-Component-Code:1\r\nError-Description:Failed to parse statement.\r\n\r\n
`
	good, _ := byHand(t, manyRows(150, 100, 100), replay.Options{Repeat: true})
	bad, _ := byHand(t, login+failure, replay.Options{Repeat: true})
	round := func() {
		db := open(t, good)
		for range 100 {
			readMany(t, db, 150)
		}
		db.Close()
		db = open(t, bad)
		if _, err := db.Exec("SELEC"); !errors.Is(err, fourd.ErrSyntax) {
			t.Error(err)
		}
		db.Close()
	}
	for range 5 {
		round()
	}
	const queries = 2000
	before, _ := cmem.InUse()
	for range queries / 100 {
		round()
	}
	after, _ := cmem.InUse()
	t.Logf("%d bytes, then %d", before, after)
	if after > before+queries*1000 {
		t.Error("C code leaks memory")
	}
}
