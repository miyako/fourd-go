//go:build !cgo || !fourd_openssl

package clib

// HasTLS reports whether the library was built with OpenSSL.
const HasTLS = false
