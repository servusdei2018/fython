//go:build !cgo

package capi

const hasDirectCgoTrampolines = false

// overrideHotDispatchSlots is a no-op when cgo is disabled; all dispatch slots
// continue to route through purego.NewCallback.
func overrideHotDispatchSlots(_ []uintptr) {}
