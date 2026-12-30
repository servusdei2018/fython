package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestTypeCheckDunderDescriptorBinding(t *testing.T) {
	src := `
def make_tag_abc(name, tag):
    def _check(inst):
        return getattr(inst, "_tag", None) == tag

    @classmethod
    def _instancecheck(cls, inst):
        seen_cm.append(cls.__name__)
        return _check(inst) and not isinstance(inst, type)

    @classmethod
    def _subclasscheck(cls, sub):
        seen_cm.append(cls.__name__)
        if not isinstance(sub, type):
            raise TypeError("issubclass() arg 1 must be a class")
        return _check(sub)

    dct = {"__instancecheck__": _instancecheck, "__subclasscheck__": _subclasscheck}
    meta = type("TagMeta", (type,), dct)
    return meta(name, (), dct)

seen_cm = []
TagABC = make_tag_abc("TagABC", "ok")

class Match:
    _tag = "ok"

class Miss:
    _tag = "no"

cm_inst_match = isinstance(Match(), TagABC)
cm_inst_miss = isinstance(Miss(), TagABC)
cm_inst_tuple = isinstance(Match(), (int, TagABC))
cm_inst_cls = isinstance(Match, TagABC)
cm_sub_match = issubclass(Match, TagABC)
cm_sub_miss = issubclass(Miss, TagABC)

# Regular method on metaclass receives the class itself as first argument.
seen_meta = []
class RegularMeta(type):
    def __instancecheck__(cls, inst):
        seen_meta.append(cls.__name__)
        return getattr(inst, "_r", False)
    def __subclasscheck__(cls, sub):
        seen_meta.append(cls.__name__)
        return getattr(sub, "_r", False)

class RegABC(metaclass=RegularMeta):
    pass

class RegMatch:
    _r = True

reg_inst = isinstance(RegMatch(), RegABC)
reg_sub = issubclass(RegMatch, RegABC)

# Staticmethod on metaclass receives only the instance/subclass argument.
class StaticMeta(type):
    @staticmethod
    def __instancecheck__(inst):
        return getattr(inst, "_s", False)
    @staticmethod
    def __subclasscheck__(sub):
        return getattr(sub, "_s", False)

class StaticABC(metaclass=StaticMeta):
    pass

class StaticMatch:
    _s = True

static_inst = isinstance(StaticMatch(), StaticABC)
static_sub = issubclass(StaticMatch, StaticABC)
`
	_, v := runPy(t, src)
	wantBools := map[string]bool{
		"cm_inst_match": true,
		"cm_inst_miss":  false,
		"cm_inst_tuple": true,
		"cm_inst_cls":   false,
		"cm_sub_match":  true,
		"cm_sub_miss":   false,
		"reg_inst":      true,
		"reg_sub":       true,
		"static_inst":   true,
		"static_sub":    true,
	}
	for name, want := range wantBools {
		got := getGlobal(t, v, name)
		if got.Kind() != val.KindBool || got.IsTruthy() != want {
			t.Errorf("%s = %v (kind=%v), want %v", name, got, got.Kind(), want)
		}
	}
	seenCM := getGlobal(t, v, "seen_cm")
	if !seenCM.IsList() || len(seenCM.AsList().Items) == 0 {
		t.Fatalf("seen_cm = %v, want non-empty list", seenCM)
	}
	for i, item := range seenCM.AsList().Items {
		if item.AsString() != "TagMeta" {
			t.Errorf("seen_cm[%d] = %q, want %q", i, item.AsString(), "TagMeta")
		}
	}
	seen := getGlobal(t, v, "seen_meta")
	if !seen.IsList() || len(seen.AsList().Items) != 2 {
		t.Fatalf("seen_meta = %v, want list of length 2", seen)
	}
	for i, item := range seen.AsList().Items {
		if item.AsString() != "RegABC" {
			t.Errorf("seen_meta[%d] = %q, want %q", i, item.AsString(), "RegABC")
		}
	}
}
