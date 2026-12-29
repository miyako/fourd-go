// Package replay stands between the tests and a 4D SQL server.
//
// Record forwards to a real server and writes the conversation down. Replay
// plays the server's part from such a file, and demands that the client sends
// exactly what it sent when recorded.
//
// A recording is text, in the format of PDO_4D's tests: C (client) and S
// (server) lines with C-style escapes, "--" between connections, "X" where the
// server hangs up by itself, and # for comments.
package replay

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

var logout = regexp.MustCompile(`^\d+ LOGOUT\r\n\r\n$`)

var goodbye = []byte("000 OK\r\n\r\n")

type step struct {
	kind byte // C, S or X
	data []byte
}

func parse(text string) ([][]step, error) {
	conversations := [][]step{nil}
	for n, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case line == "" || line[0] == '#':
		case line == "--":
			conversations = append(conversations, nil)
		case line[0] == 'C' || line[0] == 'S' || line[0] == 'X':
			data, err := unescape(line[min(2, len(line)):])
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", n+1, err)
			}
			last := &conversations[len(conversations)-1]
			*last = append(*last, step{line[0], data})
		default:
			return nil, fmt.Errorf("line %d starts with %q", n+1, line[0])
		}
	}
	return conversations, nil
}

const letters = "a\ab\bt\tn\nv\vf\fr\r"

// Escape writes data as in a recording.
func Escape(data []byte) string {
	var b strings.Builder
	for _, c := range data {
		if i := strings.IndexByte(letters, c); c < ' ' && i > 0 {
			b.WriteByte('\\')
			b.WriteByte(letters[i-1])
		} else if c == '\\' {
			b.WriteString(`\\`)
		} else if c < ' ' || c >= 0x7f {
			fmt.Fprintf(&b, `\%03o`, c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func unescape(s string) ([]byte, error) {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			out = append(out, s[i])
			continue
		}
		if i++; i == len(s) {
			return nil, errors.New("backslash at the end")
		}
		if s[i] == '\\' {
			out = append(out, '\\')
		} else if n := strings.IndexByte(letters, s[i]); n >= 0 && n%2 == 0 {
			out = append(out, letters[n+1])
		} else if i+3 <= len(s) {
			c, err := strconv.ParseUint(s[i:i+3], 8, 8)
			if err != nil {
				return nil, err
			}
			out = append(out, byte(c))
			i += 2
		} else {
			return nil, fmt.Errorf("unknown escape \\%c", s[i])
		}
	}
	return out, nil
}

// Server is a running stand-in. It stops at the end of the test.
type Server struct {
	Port int

	listener net.Listener
	wg       sync.WaitGroup
	mu       sync.Mutex
	open     map[net.Conn]bool
	accepted int
}

func listen(t testing.TB) *Server {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Port: l.Addr().(*net.TCPAddr).Port, listener: l, open: map[net.Conn]bool{}}
}

// Open returns the number of connections that are open.
func (s *Server) Open() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.open)
}

// Accepted returns the number of connections there have been.
func (s *Server) Accepted() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accepted
}

func (s *Server) track(c net.Conn, open bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if open {
		s.open[c] = true
	} else {
		delete(s.open, c)
		c.Close()
	}
}

// serve calls handle for each connection, with its number.
func (s *Server) serve(handle func(int, net.Conn)) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := s.listener.Accept()
			if err != nil {
				return
			}
			s.track(c, true)
			s.mu.Lock()
			n := s.accepted
			s.accepted++
			s.mu.Unlock()
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer s.track(c, false)
				handle(n, c)
			}()
		}
	}()
}

func (s *Server) stop() {
	s.listener.Close()
	s.mu.Lock()
	for c := range s.open {
		c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

// Options change what Replay does.
type Options struct {
	TLS    *tls.Config // speak TLS
	Repeat bool        // every connection plays the first conversation
	NoTLS  bool        // hang up on clients that try TLS; they do not count
}

// Replay plays the recording in text.
func Replay(t testing.TB, text string, o Options) *Server {
	t.Helper()
	conversations, err := parse(text)
	if err != nil {
		t.Fatal(err)
	}
	s := listen(t)
	t.Cleanup(s.stop)
	s.serve(func(n int, c net.Conn) {
		if o.TLS != nil {
			tc := tls.Server(c, o.TLS)
			if tc.Handshake() != nil {
				return // the client refused; it says why
			}
			c = tc
		}
		if o.NoTLS {
			b := bufio.NewReader(c)
			if first, err := b.Peek(1); err != nil || first[0] == 0x16 {
				return
			}
			c = peeked{c, b}
			n = 0
		}
		if o.Repeat {
			n = 0
		}
		if n >= len(conversations) {
			t.Error("there is one connection more than was recorded")
			return
		}
		if err := play(c, conversations[n]); err != nil {
			t.Errorf("connection %d: %v", n+1, err)
		}
	})
	return s
}

type peeked struct {
	net.Conn
	r io.Reader
}

func (p peeked) Read(b []byte) (int, error) { return p.r.Read(b) }

func play(c net.Conn, steps []step) error {
	for _, step := range steps {
		switch step.kind {
		case 'S':
			if _, err := c.Write(step.data); err != nil {
				return nil // the client left early, as it may
			}
		case 'X':
			return nil
		case 'C':
			got := make([]byte, len(step.data))
			n := 0
			var err error
			for n < len(got) && err == nil {
				var more int
				more, err = c.Read(got[n:])
				n += more
				if logout.Match(got[:n]) && !bytes.Equal(got[:n], step.data) {
					c.Write(goodbye) // the client may leave early
					return nil
				}
			}
			if n == 0 {
				return nil
			}
			if !bytes.Equal(got, step.data) {
				return fmt.Errorf("the client sent\n  %s\ninstead of\n  %s", Escape(got[:n]), Escape(step.data))
			}
		}
	}
	// Whatever the recording, the client may say goodbye.
	extra := make([]byte, 65536)
	n, _ := c.Read(extra)
	if n > 0 && !logout.Match(extra[:n]) {
		return fmt.Errorf("after the end of the recording, the client sent\n  %s", Escape(extra[:n]))
	}
	c.Write(goodbye)
	return nil
}

// Record forwards to the server at address, and writes file when the test is
// over, unless it failed.
func Record(t testing.TB, file, address string) *Server {
	t.Helper()
	s := listen(t)
	var mu sync.Mutex
	logs := map[int][]step{}
	s.serve(func(n int, client net.Conn) {
		server, err := net.Dial("tcp", address)
		if err != nil {
			t.Error(err)
			return
		}
		forward := func(kind byte, from, to net.Conn) {
			buffer := make([]byte, 65536)
			for {
				count, err := from.Read(buffer)
				if count > 0 {
					mu.Lock()
					log := logs[n]
					if len(log) == 0 || log[len(log)-1].kind != kind {
						log = append(log, step{kind: kind})
					}
					last := &log[len(log)-1]
					last.data = append(last.data, buffer[:count]...)
					logs[n] = log
					mu.Unlock()
					to.Write(buffer[:count])
				}
				if err != nil {
					to.Close()
					return
				}
			}
		}
		done := make(chan struct{})
		go func() {
			forward('S', server, client)
			close(done)
		}()
		forward('C', client, server)
		<-done
	})
	t.Cleanup(func() {
		s.stop()
		if t.Failed() {
			return
		}
		var b strings.Builder
		for n := range len(logs) {
			if n > 0 {
				b.WriteString("--\n")
			}
			for _, step := range logs[n] {
				fmt.Fprintf(&b, "%c %s\n", step.kind, Escape(step.data))
			}
		}
		if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
			t.Error(err)
		}
	})
	return s
}
