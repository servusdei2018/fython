//go:build cvm && cgo

package cvm

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/capi"
	"github.com/servusdei2018/fython/pkg/val"
)

func TestMirrorTypeLookupSeesDundersAndDynamicAttrs(t *testing.T) {
	v := NewVM()
	execPy(t, v, `
class Base:
    def method(self):
        return "base"

class Sub(Base):
    def __custom_hook__(self, x):
        return ("hook", x)
    def method(self):
        return "sub"
`)

	hSub, ok := v.GetGlobal("Sub")
	if !ok {
		t.Fatal("global 'Sub' not found")
	}
	subCV := hSub.val
	hSub.Release()

	mt := v.mirroredGoTypeForCvm(unsafe.Pointer(uintptr(subCV)))
	if mt == nil {
		t.Fatal("mirroredGoTypeForCvm returned nil")
	}

	arena := val.GetDefaultArena()
	subShadow := arena.ShadowType(mt)

	hookName := val.ArenaToStub(val.NewStringVal("__custom_hook__"))
	methodName := val.ArenaToStub(val.NewStringVal("method"))
	missName := val.ArenaToStub(val.NewStringVal("no_such_attr"))
	dynName := val.ArenaToStub(val.NewStringVal("__dynamic_attr__"))
	defer func() {
		capi.Py_DecRef(hookName)
		capi.Py_DecRef(methodName)
		capi.Py_DecRef(missName)
		capi.Py_DecRef(dynName)
	}()

	// Dunder defined on the CVM subclass must be visible as a borrowed ref.
	gotHook := capi.PyType_Lookup(subShadow, hookName)
	if gotHook == nil {
		t.Fatal("PyType_Lookup(__custom_hook__) returned nil")
	}
	if capi.HasError() {
		t.Fatalf("unexpected error after hit: %v", capi.ErrOccurred())
	}

	// Overridden method must resolve to the subclass definition, not Base.
	gotMethod := capi.PyType_Lookup(subShadow, methodName)
	if gotMethod == nil {
		t.Fatal("PyType_Lookup(method) returned nil")
	}

	// Repeated lookup must return the exact same borrowed stub.
	gotHook2 := capi.PyType_Lookup(subShadow, hookName)
	if gotHook2 != gotHook {
		t.Fatalf("repeated PyType_Lookup returned different pointer: %p != %p", gotHook2, gotHook)
	}

	// Missing attribute must return nil with no exception set.
	if gotMiss := capi.PyType_Lookup(subShadow, missName); gotMiss != nil {
		t.Fatalf("PyType_Lookup(no_such_attr) = %p, want nil", gotMiss)
	}
	if capi.HasError() {
		t.Fatalf("PyType_Lookup miss set exception: %v", capi.ErrOccurred())
	}

	// Dynamic class attribute added after mirroring must become visible.
	execPy(t, v, `Sub.__dynamic_attr__ = 42`)
	gotDyn := capi.PyType_Lookup(subShadow, dynName)
	if gotDyn == nil {
		t.Fatal("PyType_Lookup(__dynamic_attr__) returned nil after dynamic add")
	}
	dynVal := val.ArenaFromStub(gotDyn)
	if !dynVal.IsInt64() || dynVal.AsInt64() != 42 {
		t.Fatalf("PyType_Lookup(__dynamic_attr__) = %v, want 42", dynVal)
	}

	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("leak detected after Close: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}
