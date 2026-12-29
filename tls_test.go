package fourd_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fourd "github.com/miyako/go-fourd"
	"github.com/miyako/go-fourd/internal/clib"
	"github.com/miyako/go-fourd/internal/replay"
)

type authority struct {
	certificate *x509.Certificate
	key         *ecdsa.PrivateKey
	file        string // PEM
}

var serial int64

func newCertificate(t *testing.T, template *x509.Certificate, by *authority) (der []byte, key *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial++
	template.SerialNumber = big.NewInt(serial)
	template.BasicConstraintsValid = true
	parent, signer := template, key
	if by != nil {
		parent, signer = by.certificate, by.key
	}
	der, err = x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	return der, key
}

func newAuthority(t *testing.T, name string) *authority {
	t.Helper()
	der, key := newCertificate(t, &x509.Certificate{
		Subject: pkix.Name{CommonName: name}, IsCA: true, KeyUsage: x509.KeyUsageCertSign,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}, nil)
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), name+".pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return &authority{certificate, key, file}
}

func (a *authority) issue(t *testing.T, expires time.Time) tls.Certificate {
	t.Helper()
	der, key := newCertificate(t, &x509.Certificate{
		Subject:   pkix.Name{CommonName: "sql.example.test"},
		DNSNames:  []string{"sql.example.test"},
		NotBefore: time.Now().Add(-2 * time.Hour), NotAfter: expires,
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}, a)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// ask returns the answer to a query, after "TLS" or "plain".
func ask(t *testing.T, config fourd.Config) (string, error) {
	t.Helper()
	ctx := context.Background()
	db := open(t, config)
	conn, err := db.Conn(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	kind := "plain"
	conn.Raw(func(c any) error {
		if c.(interface{ TLSActive() bool }).TLSActive() {
			kind = "TLS"
		}
		return nil
	})
	rows, err := conn.QueryContext(ctx, "SELECT ID FROM Types")
	return fmt.Sprint(kind, " ", len(all(t, rows, err))), nil
}

func TestTLS(t *testing.T) {
	if !clib.HasTLS {
		t.Skip("needs -tags fourd_openssl")
	}
	good, other := newAuthority(t, "good"), newAuthority(t, "other")
	current := good.issue(t, time.Now().Add(time.Hour))
	expired := good.issue(t, time.Now().Add(-time.Hour))
	const name = "sql.example.test"
	const conversation = login + selectIDs + oneID
	for _, c := range []struct {
		title       string
		certificate tls.Certificate
		config      fourd.Config
		want        string // empty for an error
	}{
		{"preferred", current, fourd.Config{SSLMode: fourd.SSLPreferred}, "TLS 1"},
		{"required", current, fourd.Config{SSLMode: fourd.SSLRequired}, "TLS 1"},
		{"required, expired", expired, fourd.Config{SSLMode: fourd.SSLRequired}, "TLS 1"},
		{"verify_ca", current, fourd.Config{SSLMode: fourd.SSLVerifyCA, SSLRootCert: good.file}, "TLS 1"},
		{"verify_ca, other name", current, fourd.Config{SSLMode: fourd.SSLVerifyCA, SSLRootCert: good.file, SSLHostname: "x.test"}, "TLS 1"},
		{"verify_ca, other CA", current, fourd.Config{SSLMode: fourd.SSLVerifyCA, SSLRootCert: other.file}, ""},
		{"verify_ca, system's CAs", current, fourd.Config{SSLMode: fourd.SSLVerifyCA}, ""},
		{"verify_ca, expired", expired, fourd.Config{SSLMode: fourd.SSLVerifyCA, SSLRootCert: good.file}, ""},
		{"verify_full", current, fourd.Config{SSLMode: fourd.SSLVerifyFull, SSLRootCert: good.file, SSLHostname: name}, "TLS 1"},
		{"verify_full, other name", current, fourd.Config{SSLMode: fourd.SSLVerifyFull, SSLRootCert: good.file, SSLHostname: "x.test"}, ""},
		{"verify_full, address", current, fourd.Config{SSLMode: fourd.SSLVerifyFull, SSLRootCert: good.file}, ""},
		{"verify_full, other CA", current, fourd.Config{SSLMode: fourd.SSLVerifyFull, SSLRootCert: other.file, SSLHostname: name}, ""},
		{"verify_full, expired", expired, fourd.Config{SSLMode: fourd.SSLVerifyFull, SSLRootCert: good.file, SSLHostname: name}, ""},
		{"missing CA file", current, fourd.Config{SSLMode: fourd.SSLVerifyFull, SSLRootCert: "missing.pem", SSLHostname: name}, ""},
	} {
		t.Run(c.title, func(t *testing.T) {
			server := replay.Replay(t, conversation, replay.Options{TLS: &tls.Config{Certificates: []tls.Certificate{c.certificate}}})
			config := c.config
			config.Host, config.Port, config.User = "127.0.0.1", server.Port, "Designer"
			got, err := ask(t, config)
			if got != c.want {
				t.Errorf("%q, %v", got, err)
			}
			if c.want == "" && !errors.Is(err, fourd.ErrConnection) {
				t.Error(err)
			}
			if err != nil {
				t.Log(err)
			}
		})
	}

	t.Run("no TLS", func(t *testing.T) {
		server := replay.Replay(t, conversation, replay.Options{NoTLS: true})
		config := fourd.Config{Host: "127.0.0.1", Port: server.Port, User: "Designer", SSLMode: fourd.SSLPreferred}
		if got, err := ask(t, config); got != "plain 1" {
			t.Error(got, err)
		}
		config.SSLMode = fourd.SSLRequired
		if got, err := ask(t, config); err == nil {
			t.Error(got)
		} else {
			t.Log(err)
		}
	})

	t.Run("client certificate", func(t *testing.T) {
		clients := x509.NewCertPool()
		clients.AddCert(good.certificate)
		server := replay.Replay(t, conversation, replay.Options{TLS: &tls.Config{
			Certificates: []tls.Certificate{current}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clients}})
		client := good.issue(t, time.Now().Add(time.Hour))
		key, err := x509.MarshalPKCS8PrivateKey(client.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), "client.pem")
		text := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: client.Certificate[0]}),
			pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})...)
		if err := os.WriteFile(file, text, 0o600); err != nil {
			t.Fatal(err)
		}
		config := fourd.Config{Host: "127.0.0.1", Port: server.Port, User: "Designer", SSLMode: fourd.SSLRequired, SSLCert: file}
		if got, err := ask(t, config); got != "TLS 1" {
			t.Error(got, err)
		}
	})

	// The server accepts, and says nothing during the handshake.
	t.Run("silence", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		config := fourd.Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, SSLMode: fourd.SSLRequired}
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		start := time.Now()
		if err := open(t, config).PingContext(ctx); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
			t.Error(err, time.Since(start))
		}
	})
	checkNothingLeft(t, nil)
}

// Runs with a server on TLS: FOURD_TEST_DSN='fourd://Designer@127.0.0.1:19835/?sslmode=required'
func TestTLSLive(t *testing.T) {
	config := liveConfig(t)
	if !clib.HasTLS {
		t.Skip("needs -tags fourd_openssl")
	}
	want := "TLS"
	if !strings.Contains(liveDSN, "sslmode=") {
		config.SSLMode, want = fourd.SSLPreferred, "plain"
	}
	if got, err := ask(t, config); err != nil || !strings.HasPrefix(got, want) {
		t.Error(got, err)
	}
}
