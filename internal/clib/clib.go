//go:build cgo

// Package clib is the backend of the driver: SQLlib_4D's C library behind cgo.
// It is the only package that uses cgo.
//
// The C files, except shim.c and shim.h, are copied from SQLlib_4D by
// scripts/vendor-sqllib.sh and must not be edited here.
package clib

/*
#cgo CFLAGS: -fvisibility=hidden
#cgo windows LDFLAGS: -lws2_32
#cgo fourd_openssl CFLAGS: -DFOURD_WITH_TLS
#cgo fourd_openssl pkg-config: openssl
#include <stdlib.h>
#include "shim.h"
*/
import "C"

import (
	"bytes"
	"context"
	"math"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/miyako/fourd-go/internal/wire"
)

// How long a connection that is no longer wanted may take to say goodbye.
const closeTimeout = 5 * time.Second

// C's own time limits come that much later than the end of the context, so that
// the context's error is the one that is reported.
const afterContext = 2 * time.Second

// Version returns the version of the C library.
func Version() string { return C.GoString(C.fgo_library_version()) }

var live atomic.Int64

// Live returns the number of connections that are not freed. Tests use it.
func Live() int { return int(live.Load()) }

type conn struct {
	mu   sync.Mutex // held during calls into C, except for Abort
	c    *C.fgo_conn
	rest map[*rest]struct{}

	abortMu sync.Mutex // guards the lifetime of c against Abort
	freed   bool
}

// Dial connects and logs in.
func Dial(ctx context.Context, o *wire.Options) (wire.Backend, error) {
	dialCtx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	b, err := dial(dialCtx, o)
	if err == nil {
		return b, nil
	}
	ended := dialCtx.Err() != nil // asked first, because ctx ends first
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if ended {
		return nil, &wire.Error{Code: -1, Lost: true, Message: "no answer within " + o.Timeout.String()}
	}
	return nil, err
}

func dial(ctx context.Context, o *wire.Options) (wire.Backend, error) {
	addresses, err := resolve(ctx, o.Host)
	if err != nil {
		return nil, &wire.Error{Code: -1, Lost: true, Message: err.Error()}
	}
	for i, address := range addresses {
		// An address that swallows packets must not use up the others' time.
		deadline, _ := ctx.Deadline()
		share := time.Until(deadline) / time.Duration(len(addresses)-i)
		if i == len(addresses)-1 {
			share += afterContext
		}
		var b *conn
		var reached bool
		b, reached, err = dialAddress(ctx, o, address, share)
		if err == nil {
			return b, nil
		}
		if reached || ctx.Err() != nil {
			break
		}
	}
	return nil, err
}

func resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if address, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{address}, nil
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for i := range addresses {
		addresses[i] = addresses[i].Unmap()
	}
	if strings.EqualFold(host, "localhost") {
		// Windows takes two seconds to find out that nobody listens on ::1.
		slices.SortStableFunc(addresses, func(a, b netip.Addr) int { return a.BitLen() - b.BitLen() })
	}
	return addresses, nil
}

func milliseconds(d time.Duration) C.uint {
	if d <= 0 {
		return 0
	}
	return C.uint(min(max(d.Milliseconds(), 1), math.MaxInt32))
}

func dialAddress(ctx context.Context, o *wire.Options, address netip.Addr, share time.Duration) (_ *conn, reached bool, _ error) {
	b := &conn{c: C.fgo_new(), rest: map[*rest]struct{}{}}
	if b.c == nil {
		return nil, false, &wire.Error{Message: "cannot initialize the 4D SQL client library"}
	}
	live.Add(1)
	deadline, _ := ctx.Deadline()
	options := C.fgo_options{
		address:            C.CString(address.String()),
		host:               C.CString(o.Host),
		port:               C.uint(o.Port),
		user:               C.CString(o.User),
		password:           C.CString(o.Password),
		image_types:        C.CString(o.ImageTypes),
		address_timeout_ms: max(milliseconds(share), 1),
		connect_timeout_ms: max(milliseconds(time.Until(deadline)+afterContext), 1),
		read_timeout_ms:    milliseconds(o.ReadTimeout),
		page_size:          C.uint(o.PageSize),
		tls_mode:           C.int(o.TLSMode),
		tls_ca_file:        C.CString(o.CAFile),
		tls_cert_file:      C.CString(o.CertFile),
		tls_key_file:       C.CString(o.KeyFile),
		tls_hostname:       C.CString(o.TLSHostname),
	}
	defer func() {
		C.fgo_free_secret(options.password)
		for _, s := range []*C.char{options.address, options.host, options.user, options.image_types,
			options.tls_ca_file, options.tls_cert_file, options.tls_key_file, options.tls_hostname} {
			C.free(unsafe.Pointer(s))
		}
	}()
	var failure C.fgo_error
	var status C.int
	aborted := b.interruptible(ctx, func() { status = C.fgo_connect(b.c, &options, &failure) })
	if status == 0 && !aborted {
		return b, true, nil
	}
	b.free()
	if aborted {
		return nil, true, ctx.Err()
	}
	return nil, failure.reached != 0, newError(&failure)
}

func newError(failure *C.fgo_error) error {
	message := C.GoString(&failure.message[0])
	return &wire.Error{Code: int64(failure.code), Lost: failure.lost != 0, Message: strings.ToValidUTF8(message, "\uFFFD")}
}

// interruptible runs f, which calls into C, and aborts the connection if ctx
// ends meanwhile. It reports whether that happened.
func (b *conn) interruptible(ctx context.Context, f func()) (aborted bool) {
	if ctx.Done() == nil {
		f()
		return false
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		b.Abort()
		close(done)
	})
	f()
	if stop() {
		return false
	}
	<-done
	return true
}

func (b *conn) Abort() {
	b.abortMu.Lock()
	defer b.abortMu.Unlock()
	if !b.freed {
		C.fgo_abort(b.c)
	}
}

func (b *conn) Alive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.freed && C.fgo_is_alive(b.c) != 0
}

func (b *conn) TLSActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.freed && C.fgo_is_tls_active(b.c) != 0
}

// withTimeout runs f, which calls into C, and aborts the connection if it takes
// longer than closeTimeout.
func (b *conn) withTimeout(f func()) {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	b.interruptible(ctx, f)
}

func (b *conn) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.freed {
		return nil
	}
	b.withTimeout(func() {
		for r := range b.rest {
			C.fgo_free_result(b.c, r.r)
			r.r = nil
		}
		b.rest = nil
		C.fgo_log_out(b.c)
	})
	b.free()
	return nil
}

func (b *conn) free() {
	b.abortMu.Lock()
	defer b.abortMu.Unlock()
	C.fgo_free(b.c)
	b.c = nil
	b.freed = true
	live.Add(-1)
}

var errClosed = &wire.Error{Code: -1, Lost: true, Message: "the connection is closed"}

func (b *conn) Exec(ctx context.Context, sql string, count int, parameters []byte) (*wire.Reply, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.freed {
		return nil, errClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	text := append(append(make([]byte, 0, len(sql)+1), sql...), 0)
	var result *C.fgo_result
	var page C.fgo_page
	var failure C.fgo_error
	var status C.int
	aborted := b.interruptible(ctx, func() {
		status = C.fgo_exec(b.c, (*C.char)(unsafe.Pointer(&text[0])), C.uint(count),
			(*C.uchar)(unsafe.SliceData(parameters)), C.size_t(len(parameters)), &result, &page, &failure)
	})
	defer C.fgo_release_page(&page)
	if status != 0 {
		if aborted {
			return nil, ctx.Err()
		}
		return nil, newError(&failure)
	}
	// The statement was carried out, even if the context ended a moment later.
	reply := &wire.Reply{Affected: int64(page.affected), First: newPage(&page)}
	if page.is_result_set != 0 {
		reply.Columns = newColumns(C.GoBytes(unsafe.Pointer(page.columns), C.int(page.columns_length)), int(page.column_count))
	}
	if result != nil {
		r := &rest{b: b, r: result}
		b.rest[r] = struct{}{}
		reply.Rest = r
	}
	return reply, nil
}

func newColumns(data []byte, count int) []wire.Column {
	columns := make([]wire.Column, count)
	for i := range columns {
		end := 1 + bytes.IndexByte(data[1:], 0)
		columns[i] = wire.Column{Type: wire.Type(data[0]), Name: strings.ToValidUTF8(string(data[1:end]), "\uFFFD")}
		data = data[end+1:]
	}
	return columns
}

func newPage(page *C.fgo_page) wire.Page {
	data := make([]byte, int(page.rows_length))
	copy(data, unsafe.Slice((*byte)(unsafe.Pointer(page.rows)), len(data)))
	return wire.Page{Rows: int(page.row_count), Data: data, More: page.more != 0}
}

type rest struct {
	b *conn
	r *C.fgo_result // nil once freed
}

func (r *rest) Fetch(ctx context.Context) (wire.Page, error) {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if r.r == nil {
		return wire.Page{}, errClosed
	}
	if err := ctx.Err(); err != nil {
		return wire.Page{}, err
	}
	var page C.fgo_page
	var failure C.fgo_error
	var status C.int
	aborted := r.b.interruptible(ctx, func() { status = C.fgo_fetch(r.b.c, r.r, &page, &failure) })
	defer C.fgo_release_page(&page)
	if status != 0 {
		if aborted {
			return wire.Page{}, ctx.Err()
		}
		return wire.Page{}, newError(&failure)
	}
	return newPage(&page), nil
}

func (r *rest) Close() {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if r.r == nil {
		return
	}
	r.b.withTimeout(func() { C.fgo_free_result(r.b.c, r.r) })
	r.r = nil
	delete(r.b.rest, r)
}
