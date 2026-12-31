//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestModuleShortKeyMirror(t *testing.T) {
	v := NewVM()

	execPy(t, v, `
import types

m = types.ModuleType("syn_short_keys")
m.x = 1
m.ab = 2
m.Index = type("Index", (), {})
m.sixchr = 6
m.sevench = 7
m.LongAttributeName = type("LongAttributeName", (), {})
`)

	h, ok := v.GetGlobal("m")
	if !ok {
		t.Fatal("global 'm' not found")
	}
	// wrapCvmModuleForGo takes ownership of the CVM module ref and releases it on Close.
	goMod := v.wrapCvmModuleForGo("syn_short_keys", h.val)
	h.val = 0

	if !goMod.IsModule() {
		t.Fatalf("wrapCvmModuleForGo returned %v, want module", goMod)
	}
	gd := goMod.AsModule().Dict

	for _, key := range []string{"x", "ab", "Index", "sixchr", "sevench", "LongAttributeName"} {
		got, exists := gd.Get(val.InternString(key))
		if !exists {
			t.Errorf("mirrored module dict missing key %q (len=%d)", key, len(key))
			continue
		}
		if got.IsNone() {
			t.Errorf("mirrored module dict key %q unexpectedly mapped to None", key)
		}
	}

	if got, ok := gd.Get(val.InternString("Index")); !ok || !got.IsType() {
		t.Errorf("key 'Index' = (%v, %v), want (type, true)", got, ok)
	}
	if got, ok := gd.Get(val.InternString("LongAttributeName")); !ok || !got.IsType() {
		t.Errorf("key 'LongAttributeName' = (%v, %v), want (type, true)", got, ok)
	}
	if got, ok := gd.Get(val.InternString("sixchr")); !ok || !got.IsInt64() || got.AsInt64() != 6 {
		t.Errorf("key 'sixchr' = (%v, %v), want (6, true)", got, ok)
	}
	if got, ok := gd.Get(val.InternString("sevench")); !ok || !got.IsInt64() || got.AsInt64() != 7 {
		t.Errorf("key 'sevench' = (%v, %v), want (7, true)", got, ok)
	}

	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("leak detected after Close: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}
