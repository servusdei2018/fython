//go:build !cvm || !cgo

package cvm

// Available reports whether the C23 VM backend is compiled into this binary.
const Available = false
