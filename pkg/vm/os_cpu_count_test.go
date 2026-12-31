package vm

import (
	"runtime"
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestOSCPUCount(t *testing.T) {
	e := NewEngine()
	osMod := e.createOSModule()
	fn, ok := osMod.AsModule().Dict.Get(val.InternString("cpu_count"))
	if !ok {
		t.Fatal("os.cpu_count missing from Go-native os module")
	}

	var ctx val.ExecContext
	got := fn.AsBuiltinFunc().Fn(&ctx, fn, nil, nil)
	if ctx.HasException() {
		t.Fatalf("os.cpu_count() raised unexpected exception: %v", ctx.ActiveException)
	}
	if !got.IsInt64() {
		t.Fatalf("os.cpu_count() returned %v (kind=%v), want int", got, got.Kind())
	}
	if want := int64(runtime.NumCPU()); got.AsInt64() != want {
		t.Fatalf("os.cpu_count() = %d, want %d", got.AsInt64(), want)
	}

	_ = fn.AsBuiltinFunc().Fn(&ctx, fn, []val.Value{val.Int64Val(1)}, nil)
	if !ctx.HasException() {
		t.Fatal("os.cpu_count(1) did not raise TypeError")
	}
	if !val.IsInstance(ctx.ActiveException, val.TypeErrorType) {
		t.Fatalf("os.cpu_count(1) raised %v, want TypeError", ctx.ActiveException)
	}
}
