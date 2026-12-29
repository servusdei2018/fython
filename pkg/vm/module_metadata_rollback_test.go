package vm

import (
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestFormatExceptionErrorUsesExceptionArgsZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())

	plain := val.NewException(val.ValueErrorType, "boom")
	lazy := val.NewLazyAttributeError(val.IntType, val.NewStringVal("missing"))
	multi := val.NewException(val.RuntimeErrorType, "")
	multi.AsInstance().SetAttr(val.InternString("args"), val.NewTupleVal(val.Int64Val(1), val.Int64Val(2)))

	h0, c0, r0 := arena.LiveCounts()

	if got := formatExceptionError(plain).Error(); got != "ValueError: boom" {
		t.Fatalf("plain error = %q", got)
	}
	if got := formatExceptionError(lazy).Error(); !strings.HasPrefix(got, "AttributeError: ") || !strings.Contains(got, "missing") {
		t.Fatalf("lazy AttributeError = %q", got)
	}
	if got := formatExceptionError(multi).Error(); !strings.HasPrefix(got, "RuntimeError: ") || !strings.Contains(got, "1") || !strings.Contains(got, "2") {
		t.Fatalf("multi-arg error = %q", got)
	}

	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("formatExceptionError leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestModuleMetadataAndRegistrationRollbackZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())

	engine := NewEngine()
	v := engine.NewVM()
	dst := val.NewModuleVal("testmod", "/tmp/dst.so")
	src := val.NewModuleVal("testmod", "/tmp/src.so")
	src.AsModule().Package = "testpkg"
	src.AsModule().Dict.Set(val.InternString("__package__"), val.NewStringVal("testpkg"))
	src.AsModule().Dict.Set(val.InternString("__loader__"), val.NewStringVal("loader"))
	src.AsModule().Dict.Set(val.InternString("__spec__"), val.NewStringVal("spec"))
	src.AsModule().Dict.Set(val.InternString("__path__"), val.NewListVal(val.NewStringVal("/tmp/pkg")))
	created := val.NewModuleVal("testmod", "/tmp/created.so")
	created.AsModule().Dict.Set(val.InternString("__name__"), val.NewStringVal("testmod"))

	h0, c0, r0 := arena.LiveCounts()

	copyModuleMetadata(dst, src)
	dm := dst.AsModule()
	if dm.Name != "testmod" || dm.Package != "testpkg" || dm.File != "/tmp/src.so" {
		t.Fatalf("copied module fields = name=%q package=%q file=%q", dm.Name, dm.Package, dm.File)
	}
	for _, key := range []string{"__name__", "__package__", "__file__", "__spec__", "__loader__", "__path__"} {
		if _, ok := dm.Dict.Get(val.InternString(key)); !ok {
			t.Fatalf("copyModuleMetadata missing %s", key)
		}
	}

	prev, hadPrev := registerCreatedModule(v, "testmod", created)
	if hadPrev {
		t.Fatal("registerCreatedModule unexpectedly saw a previous entry")
	}
	if got, ok := v.modules.Get(val.InternString("testmod")); !ok || got.HeaderPtr() != created.HeaderPtr() {
		t.Fatalf("registered module = %v ok=%v", got, ok)
	}
	restoreModuleOnFailure(v, "testmod", prev, hadPrev)
	if _, ok := v.modules.Get(val.InternString("testmod")); ok {
		t.Fatal("restoreModuleOnFailure did not delete the created module")
	}

	// Restoring a previous entry must put the previous module back.
	old := val.NewModuleVal("testmod", "/tmp/old.so")
	v.modules.Set(val.InternString("testmod"), old)
	prev, hadPrev = registerCreatedModule(v, "testmod", created)
	if !hadPrev || prev.HeaderPtr() != old.HeaderPtr() {
		t.Fatalf("registerCreatedModule previous = %v hadPrev=%v", prev, hadPrev)
	}
	restoreModuleOnFailure(v, "testmod", prev, hadPrev)
	if got, ok := v.modules.Get(val.InternString("testmod")); !ok || got.HeaderPtr() != old.HeaderPtr() {
		t.Fatalf("restored module = %v ok=%v, want %v", got, ok, old)
	}

	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("module metadata/registration leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
