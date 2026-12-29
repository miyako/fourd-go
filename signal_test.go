//go:build unix

package fourd_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	fourd "github.com/miyako/go-fourd"
	"github.com/miyako/go-fourd/internal/replay"
)

// The Go runtime interrupts its threads with signals. The C library would take
// that for a broken connection.
func TestSignals(t *testing.T) {
	config, _ := byHand(t, login+selectIDs+oneID, replay.Options{Repeat: true})
	config.ReadTimeout = 10 * time.Second // on Linux, recv() then ignores SA_RESTART
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			default:
				syscall.Kill(os.Getpid(), syscall.SIGURG)
			}
		}
	}()
	for range 100 {
		db := open(t, config)
		rows, err := db.Query("SELECT ID FROM Types")
		if got := fmt.Sprint(all(t, rows, err)); got != "[[7]]" {
			t.Error(got)
		}
		db.Close()
	}
	close(done)
	<-stopped
}

// select() cannot take descriptors over 1023, so nothing must use it.
func TestManyFiles(t *testing.T) {
	for range 1100 {
		f, err := os.Open(os.DevNull)
		if err != nil {
			t.Skip(err)
		}
		defer f.Close()
	}
	config, _ := byHand(t, login+selectIDs+oneID, replay.Options{})
	rows, err := open(t, config).Query("SELECT ID FROM Types")
	if got := fmt.Sprint(all(t, rows, err)); got != "[[7]]" {
		t.Error(got)
	}
}

func residentKiB(t *testing.T) int {
	debug.FreeOSMemory()
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		t.Skip(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Thousands of queries, with rows, pages and errors, do not take more and more
// memory. A leak of a single result of each query would be about 20 MB.
func TestStableMemory(t *testing.T) {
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
	before := residentKiB(t)
	for range 20 {
		round()
	}
	if after := residentKiB(t); after > before+12*1024 {
		t.Errorf("%d KiB became %d KiB", before, after)
	} else {
		t.Logf("%d KiB, then %d KiB", before, after)
	}
}
