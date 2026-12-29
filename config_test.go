package fourd_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	fourd "github.com/miyako/go-fourd"
	"github.com/miyako/go-fourd/internal/clib"
)

func TestDSN(t *testing.T) {
	for dsn, want := range map[string]fourd.Config{
		"fourd://db.example.com": {Host: "db.example.com"},
		"fourd://":               {},
		"fourd:///?page_size=5":  {PageSize: 5},
		"fourd://u@h:1/":         {Host: "h", Port: 1, User: "u"},
		"fourd://us%40er:p%2Fw%3A%23@[::1]:19812/":      {Host: "::1", Port: 19812, User: "us@er", Password: "p/w:#"},
		"fourd://h?connect_timeout=5&read_timeout=1.5s": {Host: "h", ConnectTimeout: 5 * time.Second, ReadTimeout: 1500 * time.Millisecond},
		"fourd://h/?image_types=png+jpg&sslmode=disabled&sslrootcert=a.pem&sslcert=b.pem&sslkey=c.pem&sslhostname=x": {
			Host: "h", ImageTypes: "png jpg", SSLMode: fourd.SSLDisabled, SSLRootCert: "a.pem", SSLCert: "b.pem", SSLKey: "c.pem", SSLHostname: "x"},
	} {
		got, err := fourd.ParseDSN(dsn)
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v", dsn, got, err)
		}
		again, err := fourd.ParseDSN(fourd.FormatDSN(got))
		if want.Host == "" {
			want.Host = "localhost"
		}
		if err != nil || again != want {
			t.Errorf("%s became %s: %v", dsn, fourd.FormatDSN(got), err)
		}
	}
	for _, dsn := range []string{
		"", "mysql://h/", "fourd:h", "fourd://h/database", "fourd://h:x/", "fourd://h:0/", "fourd://h:70000/", "fourd://h/#x",
		"fourd://h/?page_size=0", "fourd://h/?page_size=x", "fourd://h/?connect_timeout=0", "fourd://h/?read_timeout=-1",
		"fourd://h/?read_timeout=x", "fourd://h/?sslmode=maybe", "fourd://h/?image_types=png;jpg", "fourd://h/?image_types=png%0Ajpg", "fourd://h/?nonsense=1",
		"fourd://h/?page_size=1&page_size=2", "fourd://h/?sslkey=x", "fourd://a%00b@h/",
		"fourd://user:pa/confidential@h/", "fourd://user:confidential%@h/", "fourd://user:confidential:@@h:1:/", "fourd://user:#confidential@h/",
		"fourd://user:?confidential@h/", "fourd://user: confidential@h",
	} {
		c, err := fourd.ParseDSN(dsn)
		if err == nil {
			t.Errorf("%s is %+v", dsn, c)
		} else if strings.Contains(err.Error(), "confidential") {
			t.Errorf("the error shows the password: %v", err)
		}
		if _, err := sql.Open("fourd", dsn); err == nil {
			t.Errorf("sql.Open accepts %s", dsn)
		}
	}
}

func TestPasswordIsHidden(t *testing.T) {
	c := fourd.Config{Host: "h", User: "u", Password: "confidential"}
	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "config", c)
	for _, s := range []string{c.String(), fmt.Sprintf("%v %+v %#v %s", c, c, &c, &c), log.String()} {
		if strings.Contains(s, "confidential") || !strings.Contains(s, "***") {
			t.Error(s)
		}
	}
	if !strings.Contains(fourd.FormatDSN(c), "confidential") {
		t.Error("FormatDSN hides the password")
	}
}

func TestTLSNeedsTag(t *testing.T) {
	if clib.HasTLS {
		t.Skip("built with TLS")
	}
	for _, mode := range []fourd.SSLMode{fourd.SSLPreferred, fourd.SSLRequired, fourd.SSLVerifyCA, fourd.SSLVerifyFull} {
		_, err := fourd.NewConnector(fourd.Config{SSLMode: mode})
		if err == nil || !strings.Contains(err.Error(), "-tags fourd_openssl") {
			t.Errorf("%s: %v", mode, err)
		}
	}
}
