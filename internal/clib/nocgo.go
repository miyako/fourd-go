//go:build !cgo

// Package clib is the backend of the driver. It needs cgo.
package clib

import (
	"context"

	"github.com/miyako/go-fourd/internal/wire"
)

// Version returns the version of the C library.
func Version() string { return "none" }

// Live returns 0.
func Live() int { return 0 }

// Dial fails, as there is no library to do it.
func Dial(context.Context, *wire.Options) (wire.Backend, error) {
	return nil, &wire.Error{Message: "go-fourd was built without cgo: set CGO_ENABLED=1 and install a C compiler"}
}
