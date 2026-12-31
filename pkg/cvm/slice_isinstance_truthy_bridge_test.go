//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestSliceBridgeRoundTripIsNative(t *testing.T) {
	v := NewVM()

	sl := val.NewSliceVal(val.Int64Val(1), val.Int64Val(10), val.Int64Val(2))
	if err := v.SetGlobal("s", sl); err != nil {
		v.Close()
		t.Fatalf("SetGlobal failed: %v", err)
	}

	execPy(t, v, `
is_callable = callable(s)
cls_is_slice = s.__class__ is slice
is_slice_inst = isinstance(s, slice)
start_ok = s.start == 1
stop_ok = s.stop == 10
step_ok = s.step == 2
eq_op = s == slice(1, 10, 2)
eq_self = s.__eq__(s)
detail = f"callable={is_callable} cls={s.__class__!r} is_slice_cls={cls_is_slice} inst={is_slice_inst} start={s.start!r} stop={s.stop!r} step={s.step!r} eq_op={eq_op!r} eq_self={eq_self!r}"
result_ok = (not is_callable) and cls_is_slice and is_slice_inst and start_ok and stop_ok and step_ok and (eq_op is True or eq_self is True or eq_self is NotImplemented)
s = None
`)

	res, ok := v.GetGlobal("result_ok")
	if !ok {
		v.Close()
		t.Fatal("missing global result_ok")
	}
	got, _ := res.ToGo().(bool)
	res.Release()
	if !got {
		dh, _ := v.GetGlobal("detail")
		detail := ""
		if dh != nil {
			detail, _ = dh.ToGo().(string)
			dh.Release()
		}
		v.Close()
		t.Fatalf("expected bridged Go slice to remain a native slice: %s", detail)
	}

	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("leak after Close: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}

func TestIsInstanceProxyHonorsMetaclassInstanceCheck(t *testing.T) {
	v := NewVM()

	execPy(t, v, `
import hashlib

class MetaWithCheck(type):
    def __instancecheck__(cls, inst):
        return hasattr(inst, "hexdigest")

class DigestLike(metaclass=MetaWithCheck):
    pass

class MetaFalse(type):
    def __instancecheck__(cls, inst):
        return False

class NeverMatch(metaclass=MetaFalse):
    pass

h = hashlib.sha256()
matched = isinstance(h, DigestLike)
not_matched = not isinstance(h, NeverMatch)
result_ok = matched and not_matched
h = None
`)

	res, ok := v.GetGlobal("result_ok")
	if !ok {
		v.Close()
		t.Fatal("missing global result_ok")
	}
	got, _ := res.ToGo().(bool)
	res.Release()
	if !got {
		v.Close()
		t.Fatal("expected isinstance(go_proxy_obj, MetaWithCheck) to consult metaclass __instancecheck__")
	}

	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("leak after Close: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}

func TestShortCircuitOrAndConsultsUserTruthyAndUnwinds(t *testing.T) {
	v := NewVM()

	execPy(t, v, `
class FalsyBool:
    def __bool__(self):
        return False

class FalsyLen:
    def __len__(self):
        return 0

class BoomBool:
    def __bool__(self):
        raise ValueError("bool boom")

fb = FalsyBool()
fl = FalsyLen()
sentinel = object()

or_bool = (fb or True) is True
and_bool = (fb and sentinel) is fb
or_len = (fl or True) is True
and_len = (fl and sentinel) is fl

caught = False
try:
    _ = BoomBool() or True
except ValueError as e:
    caught = str(e) == "bool boom"

caught_and = False
try:
    _ = BoomBool() and sentinel
except ValueError as e:
    caught_and = str(e) == "bool boom"

fb = None
fl = None
sentinel = None
result_ok = or_bool and and_bool and or_len and and_len and caught and caught_and
`)

	res, ok := v.GetGlobal("result_ok")
	if !ok {
		v.Close()
		t.Fatal("missing global result_ok")
	}
	got, _ := res.ToGo().(bool)
	res.Release()
	if !got {
		v.Close()
		t.Fatal("expected or/and short-circuit ops to honor __bool__, __len__, and propagate exceptions")
	}

	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("leak after Close: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}
