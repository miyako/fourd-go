// Package wire holds what the driver and its backend have in common: types,
// parameters, rows and errors. It knows nothing of cgo.
package wire

import (
	"context"
	"time"
)

// Type is a wire type of 4D's SQL server.
type Type uint8

// The numbers are those of FOURD_TYPE in fourd.h.
const (
	Boolean   Type = 1
	Byte      Type = 2
	Word      Type = 3
	Long      Type = 4
	Long8     Type = 5
	Real      Type = 6
	Float     Type = 7
	Date      Type = 8 // VK_TIME
	Timestamp Type = 9
	Duration  Type = 10
	Text      Type = 11
	String    Type = 12
	Blob      Type = 13
	Image     Type = 14
	Object    Type = 15
)

// Column describes a column of a result.
type Column struct {
	Name string
	Type Type
}

// Page is a part of a result: Rows rows, encoded as Decoder reads them.
type Page struct {
	Rows int
	Data []byte
	More bool // another page is to be fetched
}

// Error is a failure reported by the server or by the backend.
type Error struct {
	Code    int64 // 4D's number, -1 if the network failed, 0 for a local failure
	Message string
	Lost    bool // the connection cannot be used any more
}

func (e *Error) Error() string { return e.Message }

// Options say how to connect. TLSMode counts from 0, disabled, to 4, verify_full.
type Options struct {
	Host        string
	Port        int
	User        string
	Password    string
	Timeout     time.Duration // for everything up to and including the login
	ReadTimeout time.Duration
	PageSize    int
	ImageTypes  string
	TLSMode     int
	CAFile      string
	CertFile    string
	KeyFile     string
	TLSHostname string
}

// Backend is a connection to a server. Its methods, but for Abort, are called
// one at a time. When a context ends, the running call returns the context's
// error and the connection is of no more use.
type Backend interface {
	// Exec runs a statement. Parameters are encoded with the Append functions.
	Exec(ctx context.Context, sql string, count int, parameters []byte) (*Reply, error)
	// Alive reports whether a request may be sent. It does not wait.
	Alive() bool
	TLSActive() bool
	// Abort interrupts the running call, if any. The connection is of no more use.
	Abort()
	// Close logs out if the connection still works, and frees everything.
	Close() error
}

// Reply is what a statement returned.
type Reply struct {
	Columns  []Column // nil if there is no result set
	Affected int64
	First    Page
	Rest     Rest // set if First.More
}

// Rest is the part of a result that is still on the server.
type Rest interface {
	Fetch(ctx context.Context) (Page, error)
	// Close closes the statement on the server. It is called once.
	Close()
}
