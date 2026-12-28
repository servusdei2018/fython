//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
)

func TestTypeBaseReflectionZeroLeak(t *testing.T) {
	v := NewVM()
	co, err := compiler.CompileString(`
class DemoError(Exception):
    pass
class Left:
    pass
class Right:
    pass
class Both(Left, Right):
    pass
class PlainMeta(type):
    __base__ = 'meta-plain'
class WithMeta(metaclass=PlainMeta):
    pass
class WithMetaAndClassDict(metaclass=PlainMeta):
    __base__ = 'class-plain'
class DataMeta(type):
    @property
    def __base__(self):
        return 'meta-data'
class WithDataMeta(metaclass=DataMeta):
    __base__ = 'class-plain'
class ClassDict:
    __base__ = 'class-plain'
class InstanceBase:
    __base__ = 'class-plain'
base_name = DemoError.__base__.__name__
object_base_is_none = object.__base__ is None
both_base_is_left = Both.__base__ is Left
type_base_is_object = type.__base__ is object
metaclass_own_base = PlainMeta.__base__ is type
class_dict_base_is_object = ClassDict.__base__ is object
with_meta_base = WithMeta.__base__ == 'meta-plain'
with_meta_shadow_base = WithMetaAndClassDict.__base__ == 'class-plain'
with_data_meta_base = WithDataMeta.__base__ == 'meta-data'
instance_base = InstanceBase().__base__ == 'class-plain'
class_dict_raw = ClassDict.__dict__['__base__'] == 'class-plain'
type_dict_has_base = '__base__' in type.__dict__
`)
	if err != nil {
		v.Close()
		t.Fatalf("compile failed: %v", err)
	}
	h, err := v.Exec(co)
	if err != nil {
		v.Close()
		t.Fatalf("exec failed: %v", err)
	}
	if h != nil {
		h.Release()
	}

	if h, ok := v.GetGlobal("base_name"); !ok {
		v.Close()
		t.Fatal("missing global base_name")
	} else {
		got := h.ToGo()
		h.Release()
		if got != "Exception" {
			v.Close()
			t.Fatalf("base_name = %#v, want Exception", got)
		}
	}
	for _, name := range []string{
		"object_base_is_none",
		"both_base_is_left",
		"type_base_is_object",
		"metaclass_own_base",
		"class_dict_base_is_object",
		"with_meta_base",
		"with_meta_shadow_base",
		"with_data_meta_base",
		"instance_base",
		"class_dict_raw",
		"type_dict_has_base",
	} {
		h, ok := v.GetGlobal(name)
		if !ok {
			v.Close()
			t.Fatalf("missing global %s", name)
		}
		got := h.ToGo()
		h.Release()
		if got != true {
			v.Close()
			t.Fatalf("%s = %#v, want true", name, got)
		}
	}

	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
