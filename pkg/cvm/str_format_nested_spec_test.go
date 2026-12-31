//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestStrFormatNestedSpecZeroLeak(t *testing.T) {
	_ = val.ArenaBorrowStub(val.NoneVal())
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	v := NewVM()

	execPy(t, v, `
assert "{value: .{digits:d}f}".format(digits=1, value=1.5) == " 1.5"
assert "{value:{width:d}.{digits:d}f}".format(value=3.14159, width=6, digits=2) == "  3.14"
assert "{0:.{1:d}f}".format(2.71828, 3) == "2.718"
assert "{:.{}f}".format(1.25, 1) == "1.2"
assert "{val!r:>{w:d}}".format(val="hi", w=6) == "  'hi'"

class Cfg:
    digits = 2

assert "{value:.{cfg.digits:d}f}".format(value=1.234, cfg=Cfg()) == "1.23"
assert "{value:.{m[d]:d}f}".format(value=1.234, m={"d": 1}) == "1.2"

missing_kw = False
try:
    "{value:.{missing:d}f}".format(value=1.5)
except KeyError:
    missing_kw = True
assert missing_kw
`)

	v.Close()
	if lo := v.LiveObjects(); lo != 0 {
		t.Fatalf("LiveObjects() = %d, want 0", lo)
	}
	if lh := v.LiveGoHandles(); lh != 0 {
		t.Fatalf("LiveGoHandles() = %d, want 0", lh)
	}
	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak after Close: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
