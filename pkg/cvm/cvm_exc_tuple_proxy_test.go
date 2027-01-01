//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
)

func TestExcTupleMatchesGoProxySubclassZeroLeak(t *testing.T) {
	v := NewVM()
	defer func() {
		v.Close()
		if live := v.LiveObjects(); live != 0 {
			t.Fatalf("leaked CVM objects: live=%d", live)
		}
		if handles := v.LiveGoHandles(); handles != 0 {
			t.Fatalf("leaked Go handles: handles=%d", handles)
		}
	}()

	src := `
import binascii

assert issubclass(binascii.Error, ValueError)

caught_single = False
try:
    raise binascii.Error("single")
except ValueError as exc:
    caught_single = isinstance(exc, binascii.Error)
assert caught_single

caught_tuple_first = False
try:
    raise binascii.Error("tuple-first")
except (ValueError, TypeError) as exc:
    caught_tuple_first = isinstance(exc, binascii.Error)
assert caught_tuple_first

caught_tuple_second = False
try:
    raise binascii.Error("tuple-second")
except (TypeError, ValueError) as exc:
    caught_tuple_second = isinstance(exc, binascii.Error)
assert caught_tuple_second

caught_miss_rethrow = False
try:
    try:
        raise binascii.Error("miss")
    except (TypeError, KeyError):
        assert False, "should not match (TypeError, KeyError)"
except ValueError as exc:
    caught_miss_rethrow = isinstance(exc, binascii.Error)
assert caught_miss_rethrow
`
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	h, err := v.Exec(co)
	if h != nil {
		h.Release()
	}
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
}
