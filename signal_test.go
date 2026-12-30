//go:build unix

package fourd_test

import (
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/miyako/fourd-go/internal/replay"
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
