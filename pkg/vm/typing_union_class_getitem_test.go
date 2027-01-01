package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestTypingUnionClassGetItemDirectAndSubscript(t *testing.T) {
	eng, v := runPySource(t, `
import typing

direct = typing.Union.__class_getitem__((int, str))
sub = typing.Union[int, str]
single = typing.Union[int]

result = (
    repr(direct) == repr(sub)
    and direct == sub
    and single is int
    and (int | str) == direct
)
`)
	defer eng.ReleaseVM(v)
	got, ok := v.Globals().Get(val.InternString("result"))
	if !ok || !got.IsBool() || !got.AsBool() {
		t.Fatalf("expected True for Union.__class_getitem__ direct and subscript checks, got %v (ok=%v)", got, ok)
	}
}
