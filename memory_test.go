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
// memory from C. A leak of the rows alone would be about 10 MB for every 1,000 of
// them. (The process's size would not do as a measure: the race detector's memory
// comes in jumps, and macOS compresses what is leaked.)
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
	// The allocator of some macOS versions counts blocks that it keeps for later,
	// up to some limit. A leak has none: it grows in each of these.
	n, _ := cmem.InUse()
	sizes := []int64{n}
	for range 5 {
		for range 10 {
			round()
		}
		n, _ := cmem.InUse()
		sizes = append(sizes, n)
		if n < sizes[len(sizes)-2]+50_000 { // 50 bytes for each query
			t.Log("bytes:", sizes)
			return
		}
	}
	t.Error("C code leaks memory; bytes:", sizes)
}
