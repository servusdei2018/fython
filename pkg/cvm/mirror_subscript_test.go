//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestMirrorTypeMpSubscriptDelegatesToGetItemZeroLeak(t *testing.T) {
	v := NewVM()

	execPy(t, v, `
class BaseLookup:
    def __getitem__(self, key):
        return ("base", key)

class SubLookup(BaseLookup):
    pass

obj = SubLookup()
`)

	h, ok := v.GetGlobal("obj")
	if !ok {
		t.Fatal("missing global obj")
	}
	goObj := v.cvmValToGoVal(h.val, nil)
	h.Release()

	ctx := &val.ExecContext{}
	res := val.GetItemCtx(ctx, goObj, val.NewStringVal("k"))
	if !res.IsTuple() || len(res.AsTuple().Items) != 2 {
		t.Fatalf("GetItemCtx(type=%s, hasMpSub=%v) returned %v (kind=%v), want 2-tuple ('base', 'k')", goObj.Type().Name, goObj.Type().Slots.MpSubscript != nil, res, res.Kind())
	}
	if got0, got1 := res.AsTuple().Items[0].String(), res.AsTuple().Items[1].String(); got0 != "base" || got1 != "k" {
		t.Fatalf("GetItemCtx tuple = (%q, %q), want ('base', 'k')", got0, got1)
	}

	execPy(t, v, `obj = None`)
	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("mirror subscript leak: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}
