package vm

import (
	"slices"
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

var reprDunderName = val.InternString("__repr__")

type reprGuardProxy struct {
	value  val.Value
	marker string
}

var (
	reprProxyList      = newReprGuardProxy("[...]")
	reprProxyTuple     = newReprGuardProxy("(...)")
	reprProxyDict      = newReprGuardProxy("{...}")
	reprProxySet       = newReprGuardProxy("set(...)")
	reprProxyFrozenSet = newReprGuardProxy("frozenset(...)")
	reprProxyDictView  = newReprGuardProxy("...")
	reprProxyMapping   = newReprGuardProxy("mappingproxy(...)")
	reprProxyDefault   = newReprGuardProxy("...")
)

func newReprGuardProxy(marker string) reprGuardProxy {
	dict := val.NewDictVal(4).AsDict()
	dict.Set(reprDunderName, val.NewBuiltinFuncVal("_repr_guard.__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewStringVal(marker)
	}))
	tp := val.MustNewType("_repr_guard", []*val.PyType{val.ObjectType}, dict)
	inst := val.NewInstanceOfType(tp)
	return reprGuardProxy{value: inst, marker: marker}
}

func vmForExecContext(ctx *val.ExecContext) *VM {
	if ctx == nil || ctx.VM == nil {
		return nil
	}
	vm, _ := ctx.VM.(*VM)
	return vm
}

func reprGuardUsesNative(v val.Value) bool {
	switch v.Kind() {
	case val.KindList, val.KindTuple, val.KindDict, val.KindSet, val.KindDictView, val.KindMappingProxy:
	default:
		return false
	}
	tp := v.Type()
	if tp == nil || tp == val.ObjectType {
		return false
	}
	fn, owner, ok := tp.LookupMRO(reprDunderName)
	if !ok || fn.HeaderPtr() == nil || owner == nil || owner == val.ObjectType {
		return false
	}
	nativeOwner := func(o *val.PyType) bool {
		switch o {
		case val.ListType, val.TupleType, val.DictType, val.SetType, val.FrozenSetType,
			val.DictKeysType, val.DictValuesType, val.DictItemsType, val.MappingProxyType:
			return true
		}
		return false
	}
	if owner == tp {
		return nativeOwner(owner)
	}
	return nativeOwner(owner)
}

func reprGuardMarker(v val.Value) string {
	switch v.Kind() {
	case val.KindList:
		return reprProxyList.marker
	case val.KindTuple:
		return reprProxyTuple.marker
	case val.KindDict:
		return reprProxyDict.marker
	case val.KindSet:
		if v.Type() == val.FrozenSetType {
			return reprProxyFrozenSet.marker
		}
		return reprProxySet.marker
	case val.KindDictView:
		return reprProxyDictView.marker
	case val.KindMappingProxy:
		return reprProxyMapping.marker
	}
	return reprProxyDefault.marker
}

func reprGuardProxyValue(v val.Value) val.Value {
	switch v.Kind() {
	case val.KindList:
		return reprProxyList.value
	case val.KindTuple:
		return reprProxyTuple.value
	case val.KindDict:
		return reprProxyDict.value
	case val.KindSet:
		if v.Type() == val.FrozenSetType {
			return reprProxyFrozenSet.value
		}
		return reprProxySet.value
	case val.KindDictView:
		return reprProxyDictView.value
	case val.KindMappingProxy:
		return reprProxyMapping.value
	}
	return reprProxyDefault.value
}

func (vm *VM) reprActiveContains(v val.Value) bool {
	if vm == nil || len(vm.reprActive) == 0 {
		return false
	}
	h := v.HeaderPtr()
	if h == nil {
		return false
	}
	return slices.Contains(vm.reprActive, h)
}

func (vm *VM) reprActivePush(v val.Value) {
	h := v.HeaderPtr()
	if h == nil {
		return
	}
	vm.reprActive = append(vm.reprActive, h)
}

func (vm *VM) reprActivePop() {
	n := len(vm.reprActive)
	if n == 0 {
		return
	}
	vm.reprActive[n-1] = nil
	vm.reprActive = vm.reprActive[:n-1]
}

func (vm *VM) pyReprCtx(ctx *val.ExecContext, v val.Value) string {
	if v.IsAnyString() && v.Type() == val.StrType {
		return wtf8StrRepr(v.AsString())
	}
	if vm != nil && reprGuardUsesNative(v) {
		if vm.reprActiveContains(v) {
			return reprGuardMarker(v)
		}
		vm.reprActivePush(v)
		defer vm.reprActivePop()
	}
	return val.PyRepr(ctx, v)
}

func (vm *VM) pyStrCtx(ctx *val.ExecContext, v val.Value) string {
	if vm != nil && reprGuardUsesNative(v) {
		if vm.reprActiveContains(v) {
			return reprGuardMarker(v)
		}
		vm.reprActivePush(v)
		defer vm.reprActivePop()
	}
	return val.PyStr(ctx, v)
}

func (vm *VM) pyASCIICtx(ctx *val.ExecContext, v val.Value) string {
	if vm != nil && reprGuardUsesNative(v) {
		if vm.reprActiveContains(v) {
			return reprGuardMarker(v)
		}
		vm.reprActivePush(v)
		defer vm.reprActivePop()
	}
	return val.PyASCII(ctx, v)
}

func pyReprInContext(ctx *val.ExecContext, v val.Value) string {
	return vmForExecContext(ctx).pyReprCtx(ctx, v)
}

func pyStrInContext(ctx *val.ExecContext, v val.Value) string {
	return vmForExecContext(ctx).pyStrCtx(ctx, v)
}

func (vm *VM) maskActiveReprValue(v val.Value, seen map[*val.ObjectHeader]bool) (val.Value, bool) {
	if vm == nil {
		return v, false
	}
	if reprGuardUsesNative(v) && vm.reprActiveContains(v) {
		return reprGuardProxyValue(v), true
	}
	if v.HeaderPtr() == nil {
		return v, false
	}
	switch v.Kind() {
	case val.KindTuple:
		if v.Type() != val.TupleType {
			return v, false
		}
		if seen[v.HeaderPtr()] {
			return v, false
		}
		seen[v.HeaderPtr()] = true
		items := v.AsTuple().Items
		var out []val.Value
		changed := false
		for i, item := range items {
			masked, itemChanged := vm.maskActiveReprValue(item, seen)
			if itemChanged && out == nil {
				out = make([]val.Value, len(items))
				copy(out, items)
			}
			if out != nil {
				out[i] = masked
			}
			changed = changed || itemChanged
		}
		delete(seen, v.HeaderPtr())
		if changed {
			return val.NewTupleVal(out...), true
		}
	case val.KindList:
		if v.Type() != val.ListType {
			return v, false
		}
		if seen[v.HeaderPtr()] {
			return v, false
		}
		seen[v.HeaderPtr()] = true
		items := v.AsList().Items
		var out []val.Value
		changed := false
		for i, item := range items {
			masked, itemChanged := vm.maskActiveReprValue(item, seen)
			if itemChanged && out == nil {
				out = make([]val.Value, len(items))
				copy(out, items)
			}
			if out != nil {
				out[i] = masked
			}
			changed = changed || itemChanged
		}
		delete(seen, v.HeaderPtr())
		if changed {
			return val.NewListVal(out...), true
		}
	case val.KindDict:
		if v.Type() != val.DictType {
			return v, false
		}
		if seen[v.HeaderPtr()] {
			return v, false
		}
		seen[v.HeaderPtr()] = true
		entries := v.AsDict().ActiveEntries()
		var out *val.PyDict
		changed := false
		for i, e := range entries {
			mk, kc := vm.maskActiveReprValue(e.Key, seen)
			mv, vc := vm.maskActiveReprValue(e.Value, seen)
			if (kc || vc) && out == nil {
				out = val.NewDictVal(len(entries)).AsDict()
				for _, prev := range entries[:i] {
					out.Set(prev.Key, prev.Value)
				}
			}
			if out != nil {
				out.Set(mk, mv)
			}
			changed = changed || kc || vc
		}
		delete(seen, v.HeaderPtr())
		if changed && out != nil {
			return val.DictVal(out), true
		}
	case val.KindSet:
		tp := v.Type()
		if tp != val.SetType && tp != val.FrozenSetType {
			return v, false
		}
		if seen[v.HeaderPtr()] {
			return v, false
		}
		seen[v.HeaderPtr()] = true
		items := v.AsSet().Items()
		var out []val.Value
		changed := false
		for i, item := range items {
			masked, itemChanged := vm.maskActiveReprValue(item, seen)
			if itemChanged && out == nil {
				out = make([]val.Value, len(items))
				copy(out, items)
			}
			if out != nil {
				out[i] = masked
			}
			changed = changed || itemChanged
		}
		delete(seen, v.HeaderPtr())
		if changed {
			if tp == val.FrozenSetType {
				return val.NewFrozenSetVal(out...), true
			}
			return val.NewSetVal(out...), true
		}
	}
	return v, false
}

func formatUsesMappingKey(fmtStr string) bool {
	for i := 0; i < len(fmtStr); i++ {
		if fmtStr[i] != '%' {
			continue
		}
		if i+1 < len(fmtStr) && fmtStr[i+1] == '%' {
			i++
			continue
		}
		if i+1 < len(fmtStr) && fmtStr[i+1] == '(' {
			return true
		}
	}
	return false
}

func (vm *VM) maskActiveMappingValues(v val.Value, seen map[*val.ObjectHeader]bool) (val.Value, bool) {
	if v.Type() != val.DictType {
		return v, false
	}
	entries := v.AsDict().ActiveEntries()
	var out *val.PyDict
	changed := false
	for i, e := range entries {
		mv, vc := vm.maskActiveReprValue(e.Value, seen)
		if vc && out == nil {
			out = val.NewDictVal(len(entries)).AsDict()
			for _, prev := range entries[:i] {
				out.Set(prev.Key, prev.Value)
			}
		}
		if out != nil {
			out.Set(e.Key, mv)
		}
		changed = changed || vc
	}
	if changed && out != nil {
		return val.DictVal(out), true
	}
	return v, false
}

func (vm *VM) modCtx(ctx *val.ExecContext, a, b val.Value) val.Value {
	if vm != nil && len(vm.reprActive) > 0 && (a.IsAnyString() || a.IsBytes() || a.IsByteArray()) {
		if a.IsAnyString() && b.IsDict() && formatUsesMappingKey(a.AsString()) {
			if masked, changed := vm.maskActiveMappingValues(b, make(map[*val.ObjectHeader]bool)); changed {
				b = masked
			}
		} else {
			if masked, changed := vm.maskActiveReprValue(b, make(map[*val.ObjectHeader]bool)); changed {
				b = masked
			}
		}
	}
	return val.ModCtx(ctx, a, b)
}

var installStrGuardOnce sync.Once

// InstallStrTypeReprGuard wraps the native str constructor so recursive
// container string conversion shares the active-container guard.
func InstallStrTypeReprGuard() {
	installStrGuardOnce.Do(func() {
		orig := val.StrType.Slots.TpCall
		if orig == nil {
			return
		}
		val.StrType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			vm := vmForExecContext(ctx)
			if len(kwnames) == 0 && len(args) == 1 {
				arg := args[0]
				if arg.Type() != nil && arg.Type() != val.StrType {
					if fn, owner, ok := arg.Type().LookupMRO(val.InternString("__str__")); ok &&
						owner != val.StrType && owner != val.ObjectType {
						var res val.Value
						if fn.IsFunction() || fn.IsBuiltinFunc() {
							res = ctx.Invoke1(fn, arg)
						} else {
							bound := val.BindDunder(ctx, fn, arg)
							if ctx.HasException() {
								return val.NoneVal()
							}
							res = ctx.Invoke0(bound)
						}
						if res.IsAnyString() {
							return res
						}
						return val.NewStringVal(res.String())
					}
				}
				if vm != nil && reprGuardUsesNative(arg) {
					if vm.reprActiveContains(arg) {
						return val.NewStringVal(reprGuardMarker(arg))
					}
					vm.reprActivePush(arg)
					defer vm.reprActivePop()
				}
			}
			return orig(ctx, callable, args, kwnames)
		}
	})
}

func init() {
	InstallStrTypeReprGuard()
}
