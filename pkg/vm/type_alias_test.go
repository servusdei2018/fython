package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

func TestPEP695TypeAliasSubscription(t *testing.T) {
	src := `
type A[T] = list[T]
alias = A[int]
if alias.__origin__ is not A:
    raise SystemExit("origin mismatch")
if alias.__args__ != (int,):
    raise SystemExit("args mismatch")
if len(A.__type_params__) != 1:
    raise SystemExit("type params mismatch")
ok = True
`
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatal(err)
	}
	v := vm.NewVM()
	v.RunCode(co)
	if exc := v.LastException(); exc.HeaderPtr() != nil && !exc.IsNone() {
		msg := exc.String()
		if exc.IsInstance() {
			if args, ok := exc.AsInstance().GetAttr(val.InternString("args")); ok {
				msg = args.String()
			}
		}
		t.Fatalf("PEP 695 alias failed: %s", msg)
	}
	okVal, ok := v.GetGlobal("ok")
	if !ok || !okVal.IsTruthy() {
		t.Fatalf("PEP 695 alias did not complete: ok=%v, %v", okVal, ok)
	}
}
