package vm

import (
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
	"weak"

	"github.com/servusdei2018/fython/pkg/val"
)

type weakKeyBucket struct {
	dict *val.PyDict
	key  val.Value
	ref  *val.PyWeakRef
}

type weakValueBucket struct {
	dict *val.PyDict
	key  val.Value
}

type weakSetBucket struct {
	dict *val.PyDict
	key  val.Value
}

type weakFinalizerRec struct {
	self         val.Value
	selfAddr     uintptr
	referentAddr uintptr
	objWP        weak.Pointer[val.ObjectHeader]
	fn           val.Value
	fnArgs       []val.Value
	fnKwnames    []val.Value
	alive        atomic.Bool
	atexit       atomic.Bool
}

type weakReferentEntry struct {
	wp        weak.Pointer[val.ObjectHeader]
	canonical weak.Pointer[val.PyWeakRef]
	refs      []weak.Pointer[val.PyWeakRef]
	proxies   []weak.Pointer[val.PyWeakProxy]
	methods   []weak.Pointer[val.ObjectHeader]
	keyB      []weakKeyBucket
	valB      []weakValueBucket
	setB      []weakSetBucket
	finals    []*weakFinalizerRec
	engine    *Engine
}

type referentCleanupArg struct {
	addr  uintptr
	entry *weakReferentEntry
	eng   *Engine
}

var (
	weakReferentMu          sync.RWMutex
	weakReferents           = make(map[uintptr]*weakReferentEntry)
	weakFinalBySelf         = make(map[uintptr]*weakFinalizerRec)
	weakrefTypesOnce        sync.Once
	weakrefNewOnce          sync.Once
	WeakKeyDictionaryType   *val.PyType
	WeakValueDictionaryType *val.PyType
	WeakSetType             *val.PyType
	FinalizeType            *val.PyType
	WeakMethodType          *val.PyType
)

func isWeakrefableValue(v val.Value) bool {
	if v.IsNone() || v.IsBool() || v.IsInt64() || v.IsFloat64() || v.IsInlineStr() {
		return false
	}
	k := v.Kind()
	tp := v.Type()
	switch k {
	case val.KindBigInt, val.KindComplex:
		if tp == val.BigIntType || tp == val.ComplexType || tp == val.BoolType || tp == val.IntType || tp == val.FloatType {
			return false
		}
	case val.KindString:
		if tp == val.StrType {
			return false
		}
	case val.KindBytes:
		if tp == val.BytesType {
			return false
		}
	case val.KindByteArray:
		if tp == val.ByteArrayType {
			return false
		}
	case val.KindTuple:
		if tp == val.TupleType {
			return false
		}
	case val.KindList:
		if tp == val.ListType {
			return false
		}
	case val.KindDict:
		if tp == val.DictType {
			return false
		}
	case val.KindRange, val.KindSlice, val.KindEllipsis, val.KindNotImplemented:
		return false
	case val.KindSet:
		if tp == val.SetType || tp == val.FrozenSetType {
			return true
		}
	case val.KindType:
		return true
	case val.KindCode:
		return true
	case val.KindFunction, val.KindBuiltinFunc, val.KindBoundMethod, val.KindModule:
		return true
	case val.KindWeakRef, val.KindWeakProxy:
		return false
	}
	if tp == nil {
		return false
	}
	if tp.Flags&val.FlagHeapType == 0 {
		if tp == val.ObjectType || tp == val.NoneType || tp == val.BoolType || tp == val.IntType || tp == val.FloatType || tp == val.StrType || tp == val.BytesType || tp == val.ByteArrayType || tp == val.TupleType || tp == val.ListType || tp == val.DictType {
			return false
		}
		if tp == val.SetType || tp == val.FrozenSetType || tp == val.TypeType || tp == val.FunctionType || tp == val.BuiltinFuncType || tp == val.BoundMethodType || tp == val.ModuleType {
			return true
		}
		if tp.Flags&val.FlagForbidDynamicAttrs == 0 {
			return true
		}
		return false
	}
	hasWeakrefInMRO := false
	for _, b := range tp.MRO {
		if b == nil || b.Dict == nil {
			continue
		}
		if sv, ok := b.Dict.Get(val.DunderSlots); ok {
			var names []string
			switch {
			case sv.IsAnyString():
				names = append(names, sv.AsString())
			case sv.IsTuple():
				for _, it := range sv.AsTuple().Items {
					if it.IsAnyString() {
						names = append(names, it.AsString())
					}
				}
			case sv.IsList():
				for _, it := range sv.AsList().Items {
					if it.IsAnyString() {
						names = append(names, it.AsString())
					}
				}
			}
			for _, n := range names {
				if n == "__weakref__" || n == "__dict__" {
					hasWeakrefInMRO = true
				}
			}
		}
	}
	if hasWeakrefInMRO {
		return true
	}
	for _, b := range tp.MRO {
		if b == val.IntType || b == val.BytesType || b == val.TupleType {
			return false
		}
	}
	if tp.Dict != nil {
		if _, ok := tp.Dict.Get(val.DunderSlots); ok {
			// A class with __slots__ still inherits weakrefability if a
			// non-object base in its MRO exposes __weakref__ (e.g. a
			// non-slotted heap class, or a weakrefable extension base).
			inheritedWeakref := false
			for _, b := range tp.MRO[1:] {
				if b == nil || b == val.ObjectType || b == val.NoneType || b == val.BoolType || b == val.IntType || b == val.FloatType || b == val.StrType || b == val.BytesType || b == val.ByteArrayType || b == val.TupleType || b == val.ListType || b == val.DictType {
					continue
				}
				if b.Flags&val.FlagHeapType != 0 {
					if b.Dict != nil {
						if _, hasSl := b.Dict.Get(val.DunderSlots); !hasSl {
							inheritedWeakref = true
							break
						}
					}
					continue
				}
				if b.Flags&val.FlagForbidDynamicAttrs == 0 && (b.Flags&val.FlagHasCExtBase != 0 || b == val.SetType || b == val.FrozenSetType) {
					inheritedWeakref = true
					break
				}
			}
			if !inheritedWeakref {
				return false
			}
		}
	}
	return true
}

func weakrefTypeName(v val.Value) string {
	if tp := v.Type(); tp != nil {
		return tp.Name
	}
	return "object"
}

func ensureReferentEntry(hdr *val.ObjectHeader, e *Engine) (*weakReferentEntry, uintptr) {
	addr := uintptr(unsafe.Pointer(hdr))
	weakReferentMu.RLock()
	en := weakReferents[addr]
	weakReferentMu.RUnlock()
	if en != nil && en.wp.Value() == hdr {
		return en, addr
	}
	weakReferentMu.Lock()
	defer weakReferentMu.Unlock()
	if en = weakReferents[addr]; en != nil && en.wp.Value() == hdr {
		return en, addr
	}
	en = &weakReferentEntry{engine: e}
	en.wp = weak.Make(hdr)
	weakReferents[addr] = en
	runtime.AddCleanup(hdr, onReferentDeath, referentCleanupArg{addr: addr, entry: en, eng: e})
	return en, addr
}

func onReferentDeath(arg referentCleanupArg) {
	weakReferentMu.Lock()
	cur := weakReferents[arg.addr]
	if cur != arg.entry {
		weakReferentMu.Unlock()
		return
	}
	delete(weakReferents, arg.addr)
	type cbItem struct {
		cb val.Value
		rv val.Value
	}
	var cbs []cbItem
	for _, wp := range arg.entry.refs {
		if r := wp.Value(); r != nil {
			if !r.IsDead.Load() {
				r.IsDead.Store(true)
				if !r.Callback.IsNone() {
					cbs = append(cbs, cbItem{cb: r.Callback, rv: val.NewWeakRefVal(r)})
				}
			}
		}
	}
	if canon := arg.entry.canonical.Value(); canon != nil {
		if !canon.IsDead.Load() {
			canon.IsDead.Store(true)
			if !canon.Callback.IsNone() {
				cbs = append(cbs, cbItem{cb: canon.Callback, rv: val.NewWeakRefVal(canon)})
			}
		}
	}
	for _, kb := range arg.entry.keyB {
		if kb.ref != nil && !kb.ref.IsDead.Load() {
			kb.ref.IsDead.Store(true)
		}
	}
	type pcbItem struct {
		cb val.Value
		pv val.Value
	}
	var pcbs []pcbItem
	for _, wp := range arg.entry.proxies {
		if p := wp.Value(); p != nil {
			if !p.Callback.IsNone() {
				pcbs = append(pcbs, pcbItem{cb: p.Callback, pv: val.NewWeakProxyVal(p)})
			}
		}
	}
	type methodCb struct {
		cb val.Value
		wm val.Value
	}
	var methodCbs []methodCb
	// WeakMethod callbacks: fire once when either func or self dies.
	for _, wmWP := range arg.entry.methods {
		wmHdr := wmWP.Value()
		if wmHdr == nil {
			continue
		}
		wmVal := val.ObjectVal(wmHdr)
		inst, ok := wmVal.AsInstance(), true
		_ = inst
		_ = ok
		// Retrieve callback and func/self refs without needing ExecContext.
		var cbVal val.Value
		var fRefVal, sRefVal val.Value
		if inst := wmVal.AsInstance(); inst != nil {
			if v, ok := inst.GetAttr(val.InternString("_cb")); ok {
				cbVal = v
			} else {
				cbVal = val.NoneVal()
			}
			if v, ok := inst.GetAttr(val.InternString("_func_ref")); ok {
				fRefVal = v
			}
			if v, ok := inst.GetAttr(val.InternString("_self_ref")); ok {
				sRefVal = v
			}
		} else {
			continue
		}
		if cbVal.IsNone() {
			continue
		}
		// Remove wm from the other referent's method list to ensure once-only.
		for _, rv := range []val.Value{fRefVal, sRefVal} {
			if !rv.IsWeakRef() {
				continue
			}
			otherHdr := rv.AsWeakRef().WP.Value()
			if otherHdr == nil || otherHdr == arg.entry.wp.Value() {
				continue
			}
			otherAddr := uintptr(unsafe.Pointer(otherHdr))
			if otherEn := weakReferents[otherAddr]; otherEn != nil && otherEn.wp.Value() == otherHdr {
				n := 0
				for _, owp := range otherEn.methods {
					if owp.Value() != wmHdr {
						otherEn.methods[n] = owp
						n++
					}
				}
				otherEn.methods = otherEn.methods[:n]
			}
		}
		methodCbs = append(methodCbs, methodCb{cb: cbVal, wm: wmVal})
	}
	keyB := append([]weakKeyBucket(nil), arg.entry.keyB...)
	valB := append([]weakValueBucket(nil), arg.entry.valB...)
	setB := append([]weakSetBucket(nil), arg.entry.setB...)
	finals := append([]*weakFinalizerRec(nil), arg.entry.finals...)
	for _, f := range finals {
		delete(weakFinalBySelf, f.selfAddr)
	}
	weakReferentMu.Unlock()
	for _, kb := range keyB {
		if kb.dict != nil {
			kb.dict.Delete(kb.key)
		}
	}
	for _, vb := range valB {
		if vb.dict != nil {
			vb.dict.Delete(vb.key)
		}
	}
	for _, sb := range setB {
		if sb.dict != nil {
			sb.dict.Delete(sb.key)
		}
	}
	eng := arg.eng
	if eng == nil {
		eng = arg.entry.engine
	}
	if eng == nil {
		return
	}
	for _, c := range cbs {
		vm := eng.AcquireVM()
		vm.Vectorcall(c.cb, []val.Value{c.rv}, nil)
		if vm.execCtx.HasException() {
			exc := vm.execCtx.ActiveException
			vm.execCtx.ClearException()
			reportWeakCallbackError(vm, exc, c.rv, "Exception ignored while calling weakref callback")
		}
		eng.ReleaseVM(vm)
	}
	for _, c := range pcbs {
		vm := eng.AcquireVM()
		vm.Vectorcall(c.cb, []val.Value{c.pv}, nil)
		if vm.execCtx.HasException() {
			exc := vm.execCtx.ActiveException
			vm.execCtx.ClearException()
			reportWeakCallbackError(vm, exc, c.pv, "Exception ignored while calling weakref callback")
		}
		eng.ReleaseVM(vm)
	}
	for _, m := range methodCbs {
		vm := eng.AcquireVM()
		vm.Vectorcall(m.cb, []val.Value{m.wm}, nil)
		if vm.execCtx.HasException() {
			exc := vm.execCtx.ActiveException
			vm.execCtx.ClearException()
			reportWeakCallbackError(vm, exc, m.wm, "Exception ignored while calling weakref callback")
		}
		eng.ReleaseVM(vm)
	}
	for _, f := range finals {
		if !f.alive.CompareAndSwap(true, false) {
			continue
		}
		vm := eng.AcquireVM()
		var kwNames []val.Value
		var fullArgs []val.Value
		fullArgs = append(fullArgs, f.fnArgs...)
		if len(f.fnKwnames) > 0 {
			for i := 0; i+1 < len(f.fnKwnames); i += 2 {
				kwNames = append(kwNames, f.fnKwnames[i])
				fullArgs = append(fullArgs, f.fnKwnames[i+1])
			}
		}
		vm.Vectorcall(f.fn, fullArgs, kwNames)
		if vm.execCtx.HasException() {
			exc := vm.execCtx.ActiveException
			vm.execCtx.ClearException()
			reportWeakCallbackError(vm, exc, f.self, "Exception ignored while calling weakref.finalize")
		}
		eng.ReleaseVM(vm)
	}
}

func reportWeakCallbackError(vm *VM, exc val.Value, obj val.Value, prefix string) {
	if sysVal, ok := vm.modules.Get(nameSys); ok && sysVal.IsModule() {
		if hook := val.GetAttrCtx(&vm.execCtx, sysVal, val.InternString("unraisablehook")); !hook.IsNone() && !hook.IsUnbound() {
			if hook.IsFunction() {
				excType := exc.Type()
				var typeVal val.Value
				if excType != nil {
					typeVal = val.TypeVal(excType)
				} else {
					typeVal = val.NoneVal()
				}
				if hookTypeVal, ok := sysVal.AsModule().Dict.Get(val.InternString("UnraisableHookArgs")); ok {
					hookArgs := vm.Vectorcall(hookTypeVal, []val.Value{typeVal, exc, val.NoneVal(), val.NewStringVal(prefix), obj}, nil)
					if !vm.execCtx.HasException() {
						vm.Vectorcall(hook, []val.Value{hookArgs}, nil)
						vm.execCtx.ClearException()
						return
					}
					vm.execCtx.ClearException()
				}
				vm.Vectorcall(hook, []val.Value{exc}, nil)
				vm.execCtx.ClearException()
				return
			}
		}
	}
	fmt.Fprintf(os.Stderr, "%s: %s: %s\n", prefix, exc.Type().Name, exc.String())
}

func liveRefCountLocked(en *weakReferentEntry) int {
	n := 0
	if r := en.canonical.Value(); r != nil && !r.IsDead.Load() && r.WP.Value() != nil {
		n++
	}
	for _, wp := range en.refs {
		if r := wp.Value(); r != nil && !r.IsDead.Load() && r.WP.Value() != nil {
			n++
		}
	}
	for _, wp := range en.proxies {
		if p := wp.Value(); p != nil && p.WP.Value() != nil {
			n++
		}
	}
	for _, kb := range en.keyB {
		if kb.ref != nil && !kb.ref.IsDead.Load() && kb.ref.WP.Value() != nil {
			n++
		}
	}
	return n
}

func collectLiveWeakrefsLocked(en *weakReferentEntry) []val.Value {
	var out []val.Value
	if r := en.canonical.Value(); r != nil && !r.IsDead.Load() && r.WP.Value() != nil {
		out = append(out, val.NewWeakRefVal(r))
	}
	for _, wp := range en.refs {
		if r := wp.Value(); r != nil && !r.IsDead.Load() && r.WP.Value() != nil {
			out = append(out, val.NewWeakRefVal(r))
		}
	}
	for _, wp := range en.proxies {
		if p := wp.Value(); p != nil && p.WP.Value() != nil {
			out = append(out, val.NewWeakProxyVal(p))
		}
	}
	for _, kb := range en.keyB {
		if kb.ref != nil && !kb.ref.IsDead.Load() && kb.ref.WP.Value() != nil {
			out = append(out, val.NewWeakRefVal(kb.ref))
		}
	}
	return out
}

func weakSetIterate(ctx *val.ExecContext, iterable val.Value, fn func(item val.Value)) {
	if iterable.IsList() {
		for _, it := range iterable.AsList().Items {
			fn(it)
			if ctx.HasException() {
				return
			}
		}
		return
	}
	if iterable.IsTuple() {
		for _, it := range iterable.AsTuple().Items {
			fn(it)
			if ctx.HasException() {
				return
			}
		}
		return
	}
	if iterable.IsSet() {
		for _, it := range iterable.AsSet().Items() {
			fn(it)
			if ctx.HasException() {
				return
			}
		}
		return
	}
	if tp := iterable.Type(); tp != nil && tp.Slots.TpIter != nil {
		it := tp.Slots.TpIter(ctx, iterable)
		if ctx.HasException() {
			return
		}
		if it.IsIter() {
			for {
				nv, ok := it.AsIter().NextCtx(ctx)
				if !ok {
					break
				}
				fn(nv)
				if ctx.HasException() {
					return
				}
			}
			return
		}
	}
	if dunder, _, ok := iterable.Type().LookupMRO(val.InternString("__iter__")); ok {
		it := ctx.Invoke1(dunder, iterable)
		if ctx.HasException() {
			return
		}
		if it.IsIter() {
			for {
				nv, ok := it.AsIter().NextCtx(ctx)
				if !ok {
					break
				}
				fn(nv)
				if ctx.HasException() {
					return
				}
			}
		}
	}
}

func weakSetLiveList(ctx *val.ExecContext, self val.Value, dataKey val.Value) []val.Value {
	dataVal := val.GetAttrCtx(ctx, self, dataKey)
	if !dataVal.IsDict() {
		return nil
	}
	data := dataVal.AsDict()
	var out []val.Value
	for _, ent := range data.Items() {
		if ent.Value.IsWeakRef() {
			if hdr := ent.Value.AsWeakRef().WP.Value(); hdr != nil {
				out = append(out, val.ObjectVal(hdr))
			}
		}
	}
	return out
}

func weakrefEngineForCtx(ctx *val.ExecContext, fallback *Engine) *Engine {
	if ctx != nil && ctx.VM != nil {
		if vm, ok := ctx.VM.(*VM); ok && vm != nil && vm.engine != nil {
			return vm.engine
		}
	}
	return fallback
}

func createWeakRefFromArgs(ctx *val.ExecContext, fallback *Engine, cls *val.PyType,
	args []val.Value, kwnames []val.Value) val.Value {
	if len(kwnames) > 0 {
		ctx.Raise(val.NewException(val.TypeErrorType, "ref() takes no keyword arguments"))
		return val.NoneVal()
	}
	if len(args) < 1 {
		ctx.Raise(val.NewException(val.TypeErrorType, "ref() takes at least 1 argument"))
		return val.NoneVal()
	}
	if len(args) > 2 {
		ctx.Raise(val.NewException(val.TypeErrorType, "ref() takes at most 2 arguments"))
		return val.NoneVal()
	}
	ob := args[0]
	if !isWeakrefableValue(ob) {
		ctx.Raise(val.NewException(val.TypeErrorType, "cannot create weak reference to '"+weakrefTypeName(ob)+"' object"))
		return val.NoneVal()
	}
	callback := val.NoneVal()
	if len(args) > 1 {
		callback = args[1]
		if !callback.IsNone() && !val.IsCallable(callback) {
			ctx.Raise(val.NewException(val.TypeErrorType, "'"+weakrefTypeName(callback)+"' object is not callable"))
			return val.NoneVal()
		}
	}
	e := weakrefEngineForCtx(ctx, fallback)
	hdr := ob.HeaderPtr()
	en, _ := ensureReferentEntry(hdr, e)
	if cls == nil {
		cls = val.WeakRefType
	}
	weakReferentMu.Lock()
	if cls == val.WeakRefType && callback.IsNone() {
		if canon := en.canonical.Value(); canon != nil && !canon.IsDead.Load() && canon.WP.Value() == hdr {
			rv := val.NewWeakRefVal(canon)
			weakReferentMu.Unlock()
			return rv
		}
		pyRef := &val.PyWeakRef{WP: weak.Make(hdr), Callback: callback}
		rv := val.NewWeakRefVal(pyRef)
		en.canonical = weak.Make(pyRef)
		weakReferentMu.Unlock()
		return rv
	}
	pyRef := &val.PyWeakRef{WP: weak.Make(hdr), Callback: callback}
	rv := val.NewWeakRefValOfType(pyRef, cls)
	en.refs = append(en.refs, weak.Make(pyRef))
	if len(en.refs) > 32 {
		n := 0
		for _, wp := range en.refs {
			if wp.Value() != nil {
				en.refs[n] = wp
				n++
			}
		}
		en.refs = en.refs[:n]
	}
	weakReferentMu.Unlock()
	if callback.IsFunction() && callback.AsFunction().Globals != nil {
		callback.AsFunction().Globals.MarkShared()
	}
	return rv
}

func ensureWeakRefTypeNew(e *Engine) {
	weakrefNewOnce.Do(func() {
		newFn := val.NewBuiltinFuncVal("ReferenceType.__new__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 || !args[0].IsType() {
				if ctx != nil {
					ctx.Raise(val.NewException(val.TypeErrorType, "ReferenceType.__new__(X): X is not a type object"))
				}
				return val.NoneVal()
			}
			cls := args[0].AsType()
			if cls != val.WeakRefType && !val.IsSubclass(cls, val.WeakRefType) {
				if ctx != nil {
					ctx.Raise(val.NewException(val.TypeErrorType, "ReferenceType.__new__(X): X is not a subtype of ReferenceType"))
				}
				return val.NoneVal()
			}
			return createWeakRefFromArgs(ctx, e, cls, args[1:], kwnames)
		})
		val.WeakRefType.Dict.Set(val.DunderNew, newFn)
		val.WeakRefType.Dict.Set(val.DunderGetAttr, val.NewBuiltinFuncVal("ReferenceType.__getattr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				if ctx != nil {
					ctx.Raise(val.NewException(val.TypeErrorType, "__getattr__ requires a weakref"))
				}
				return val.NoneVal()
			}
			self := args[0]
			name := args[1]
			if !self.IsWeakRef() {
				if self.IsInstance() {
					if ctx != nil {
						ctx.Raise(val.NewException(val.AttributeErrorType, "'"+weakrefTypeName(self)+"' object has no attribute '"+name.AsString()+"'"))
					}
					return val.NoneVal()
				}
				if ctx != nil {
					ctx.Raise(val.NewException(val.TypeErrorType, "__getattr__ requires a weakref"))
				}
				return val.NoneVal()
			}
			ref := self.AsWeakRef()
			if name.StringEquals("__callback__") {
				return ref.Callback
			}
			tp := self.Type()
			if tp != nil && tp != val.WeakRefType && tp.Flags&val.FlagForbidDynamicAttrs == 0 {
				if name.StringEquals("__dict__") {
					if ref.Attrs == nil {
						ref.Attrs = val.NewDictVal(4).AsDict()
					}
					return val.DictVal(ref.Attrs)
				}
				if ref.Attrs != nil {
					if v, ok := ref.Attrs.Get(val.InternValue(name)); ok {
						return v
					}
				}
			}
			if ctx != nil {
				ctx.Raise(val.NewException(val.AttributeErrorType, "'"+weakrefTypeName(self)+"' object has no attribute '"+name.AsString()+"'"))
			}
			return val.NoneVal()
		}))
		val.WeakRefType.Dict.Set(val.DunderSetAttr, val.NewBuiltinFuncVal("ReferenceType.__setattr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 3 {
				if ctx != nil {
					ctx.Raise(val.NewException(val.TypeErrorType, "__setattr__ requires a weakref"))
				}
				return val.NoneVal()
			}
			self := args[0]
			name := args[1]
			value := args[2]
			if !self.IsWeakRef() {
				if inst := self.AsInstanceChecked(); inst != nil {
					if name.StringEquals("__dict__") {
						if !value.IsDict() {
							if ctx != nil {
								ctx.Raise(val.NewException(val.TypeErrorType, "__dict__ must be set to a dictionary"))
							}
							return val.NoneVal()
						}
					}
					inst.SetAttr(val.InternValue(name), value)
					return val.NoneVal()
				}
				if ctx != nil {
					ctx.Raise(val.NewException(val.TypeErrorType, "__setattr__ requires a weakref"))
				}
				return val.NoneVal()
			}
			ref := self.AsWeakRef()
			tp := self.Type()
			if tp == nil || tp == val.WeakRefType || tp.Flags&val.FlagForbidDynamicAttrs != 0 {
				if ctx != nil {
					ctx.Raise(val.NewException(val.AttributeErrorType, "'"+weakrefTypeName(self)+"' object has no attribute '"+name.AsString()+"' and no __dict__ for setting new attributes"))
				}
				return val.NoneVal()
			}
			if name.StringEquals("__dict__") {
				if !value.IsDict() {
					if ctx != nil {
						ctx.Raise(val.NewException(val.TypeErrorType, "__dict__ must be set to a dictionary"))
					}
					return val.NoneVal()
				}
				ref.Attrs = value.AsDict()
				return val.NoneVal()
			}
			if ref.Attrs == nil {
				ref.Attrs = val.NewDictVal(4).AsDict()
			}
			ref.Attrs.Set(val.InternValue(name), value)
			return val.NoneVal()
		}))
		val.WeakRefType.InvalidateVersion()
	})
}

func (e *Engine) createWeakrefCModule() val.Value {
	modVal := val.NewModuleVal("_weakref", "")
	mod := modVal.AsModule()

	ensureWeakRefTypeNew(e)
	// CPython exposes weakref.ref as the ReferenceType constructor.
	mod.Dict.Set(val.InternString("ref"), val.TypeVal(val.WeakRefType))
	mod.Dict.Set(val.InternString("ReferenceType"), val.TypeVal(val.WeakRefType))

	// _weakref.proxy(ob, callback=None)
	proxyFn := val.NewBuiltinFuncVal("proxy", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(kwnames) > 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "_weakref.proxy() takes no keyword arguments"))
			return val.NoneVal()
		}
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "proxy() takes at least 1 argument"))
			return val.NoneVal()
		}
		if len(args) > 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "proxy() takes at most 2 arguments"))
			return val.NoneVal()
		}
		ob := args[0]
		if !isWeakrefableValue(ob) {
			ctx.Raise(val.NewException(val.TypeErrorType, "cannot create weak reference to '"+weakrefTypeName(ob)+"' object"))
			return val.NoneVal()
		}
		hdr := ob.HeaderPtr()
		callback := val.NoneVal()
		if len(args) > 1 {
			callback = args[1]
			if !callback.IsNone() && !val.IsCallable(callback) {
				ctx.Raise(val.NewException(val.TypeErrorType, "'"+weakrefTypeName(callback)+"' object is not callable"))
				return val.NoneVal()
			}
		}
		isCallable := val.IsCallable(ob)
		pyProxy := &val.PyWeakProxy{WP: weak.Make(hdr), Callback: callback, IsCallable: isCallable}
		proxyVal := val.NewWeakProxyVal(pyProxy)
		en, _ := ensureReferentEntry(hdr, e)
		weakReferentMu.Lock()
		en.proxies = append(en.proxies, weak.Make(pyProxy))
		weakReferentMu.Unlock()
		if !callback.IsNone() && callback.IsFunction() && callback.AsFunction().Globals != nil {
			callback.AsFunction().Globals.MarkShared()
		}
		return proxyVal
	})
	mod.Dict.Set(val.InternString("proxy"), proxyFn)
	mod.Dict.Set(val.InternString("ProxyType"), val.TypeVal(val.WeakProxyType))
	mod.Dict.Set(val.InternString("CallableProxyType"), val.TypeVal(val.CallableWeakProxyType))

	// getweakrefcount(ob)
	mod.Dict.Set(val.InternString("getweakrefcount"), val.NewBuiltinFuncVal("getweakrefcount", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getweakrefcount() takes exactly 1 argument"))
			return val.NoneVal()
		}
		hdr := args[0].HeaderPtr()
		if hdr == nil {
			return val.Int64Val(0)
		}
		addr := uintptr(unsafe.Pointer(hdr))
		weakReferentMu.Lock()
		en := weakReferents[addr]
		if en == nil || en.wp.Value() != hdr {
			weakReferentMu.Unlock()
			return val.Int64Val(0)
		}
		// compact dropped refs
		n := 0
		for _, wp := range en.refs {
			if wp.Value() != nil {
				en.refs[n] = wp
				n++
			}
		}
		en.refs = en.refs[:n]
		m := 0
		for _, wp := range en.proxies {
			if wp.Value() != nil {
				en.proxies[m] = wp
				m++
			}
		}
		en.proxies = en.proxies[:m]
		c := liveRefCountLocked(en)
		weakReferentMu.Unlock()
		return val.Int64Val(int64(c))
	}))

	// getweakrefs(ob)
	mod.Dict.Set(val.InternString("getweakrefs"), val.NewBuiltinFuncVal("getweakrefs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getweakrefs() takes exactly 1 argument"))
			return val.NoneVal()
		}
		hdr := args[0].HeaderPtr()
		if hdr == nil {
			return val.NewListVal()
		}
		addr := uintptr(unsafe.Pointer(hdr))
		weakReferentMu.Lock()
		en := weakReferents[addr]
		if en == nil || en.wp.Value() != hdr {
			weakReferentMu.Unlock()
			return val.NewListVal()
		}
		n := 0
		for _, wp := range en.refs {
			if wp.Value() != nil {
				en.refs[n] = wp
				n++
			}
		}
		en.refs = en.refs[:n]
		m := 0
		for _, wp := range en.proxies {
			if wp.Value() != nil {
				en.proxies[m] = wp
				m++
			}
		}
		en.proxies = en.proxies[:m]
		out := collectLiveWeakrefsLocked(en)
		weakReferentMu.Unlock()
		return val.NewListVal(out...)
	}))

	// _remove_dead_weakref(dict, key)
	mod.Dict.Set(val.InternString("_remove_dead_weakref"), val.NewBuiltinFuncVal("_remove_dead_weakref", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "_remove_dead_weakref() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		d := args[0]
		key := args[1]
		if d.IsDict() {
			d.AsDict().Delete(key)
		}
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("ReferenceError"), val.TypeVal(val.ReferenceErrorType))
	return modVal
}

func initWeakrefTypes(e *Engine) {
	weakrefTypesOnce.Do(func() {
		// WeakKeyDictionary
		WeakKeyDictionaryType = val.MustNewType("WeakKeyDictionary", []*val.PyType{val.ObjectType}, nil)
		WeakKeyDictionaryType.Dict.Set(val.InternString("__class_getitem__"), val.NewClassMethodVal(val.NewBuiltinFuncVal("__class_getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			initTypingTypes()
			if len(args) < 2 {
				return val.NoneVal()
			}
			var gaArgs []val.Value
			if args[1].IsTuple() {
				gaArgs = args[1].AsTuple().Items
			} else {
				gaArgs = []val.Value{args[1]}
			}
			return newGenericAlias(args[0], gaArgs)
		})))

		dataKey := val.InternString("_data")

		WeakKeyDictionaryType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__init__() missing 1 required positional argument: 'self'"))
				return val.NoneVal()
			}
			self := args[0]
			dataDict := val.NewDictVal(16)
			dataDict.AsDict().MarkShared()
			val.SetAttrCtx(ctx, self, dataKey, dataDict)
			val.SetAttrCtx(ctx, self, val.InternString("data"), dataDict)
			if len(args) > 1 && args[1].IsDict() {
				srcDict := args[1].AsDict()
				setitem, _, _ := self.Type().LookupMRO(val.DunderSetItem)
				for _, entry := range srcDict.Items() {
					ctx.Invoke3(setitem, self, entry.Key, entry.Value)
				}
			}
			return val.NoneVal()
		}))

		WeakKeyDictionaryType.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal("__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__getitem__() requires self and key"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()

			hdr := key.HeaderPtr()
			if hdr == nil {
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			addr := uintptr(unsafe.Pointer(hdr))
			valKey := val.Int64Val(int64(addr))
			res, ok := data.Get(valKey)
			if !ok {
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			return res
		}))

		WeakKeyDictionaryType.Dict.Set(val.InternString("__setitem__"), val.NewBuiltinFuncVal("__setitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 3 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__setitem__() requires self, key, and value"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			valToSet := args[2]
			if !isWeakrefableValue(key) {
				ctx.Raise(val.NewException(val.TypeErrorType, "cannot create weak reference to '"+weakrefTypeName(key)+"' object"))
				return val.NoneVal()
			}
			hdr := key.HeaderPtr()
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			addr := uintptr(unsafe.Pointer(hdr))
			valKey := val.Int64Val(int64(addr))
			data.Set(valKey, valToSet)
			en, _ := ensureReferentEntry(hdr, e)
			weakReferentMu.Lock()
			// replace existing bucket for same dict+key if present
			found := false
			for i, kb := range en.keyB {
				if kb.dict == data && kb.key == valKey {
					if kb.ref != nil && kb.ref.WP.Value() == hdr {
						found = true
						break
					}
					en.keyB[i].ref = &val.PyWeakRef{WP: weak.Make(hdr), Callback: val.NoneVal()}
					found = true
					break
				}
			}
			if !found {
				kbRef := &val.PyWeakRef{WP: weak.Make(hdr), Callback: val.NoneVal()}
				en.keyB = append(en.keyB, weakKeyBucket{dict: data, key: valKey, ref: kbRef})
			}
			weakReferentMu.Unlock()
			return val.NoneVal()
		}))

		WeakKeyDictionaryType.Dict.Set(val.InternString("__delitem__"), val.NewBuiltinFuncVal("__delitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__delitem__() requires self and key"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			hdr := key.HeaderPtr()
			if hdr == nil {
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			addr := uintptr(unsafe.Pointer(hdr))
			valKey := val.Int64Val(int64(addr))
			if !data.Delete(valKey) {
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			weakReferentMu.Lock()
			if en := weakReferents[addr]; en != nil && en.wp.Value() == hdr {
				n := 0
				for _, kb := range en.keyB {
					if kb.dict != data || kb.key != valKey {
						en.keyB[n] = kb
						n++
					}
				}
				en.keyB = en.keyB[:n]
			}
			weakReferentMu.Unlock()
			return val.NoneVal()
		}))

		WeakKeyDictionaryType.Dict.Set(val.InternString("__contains__"), val.NewBuiltinFuncVal("__contains__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.BoolVal(false)
			}
			self := args[0]
			key := args[1]
			hdr := key.HeaderPtr()
			if hdr == nil {
				return val.BoolVal(false)
			}
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			addr := uintptr(unsafe.Pointer(hdr))
			_, ok := data.Get(val.Int64Val(int64(addr)))
			return val.BoolVal(ok)
		}))

		WeakKeyDictionaryType.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal("__len__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.Int64Val(0)
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			return val.Int64Val(int64(data.Len()))
		}))

		WeakKeyDictionaryType.Dict.Set(val.InternString("get"), val.NewBuiltinFuncVal("get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "get() requires at least key argument"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			dflt := val.NoneVal()
			if len(args) > 2 {
				dflt = args[2]
			}
			hdr := key.HeaderPtr()
			if hdr == nil {
				return dflt
			}
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			addr := uintptr(unsafe.Pointer(hdr))
			v, ok := data.Get(val.Int64Val(int64(addr)))
			if !ok {
				return dflt
			}
			return v
		}))
		WeakKeyDictionaryType.Dict.Set(val.InternString("clear"), val.NewBuiltinFuncVal("clear", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey)
			if data.IsDict() {
				data.AsDict().Clear()
			}
			return val.NoneVal()
		}))
		WeakKeyDictionaryType.InvalidateVersion()

		// WeakValueDictionary
		WeakValueDictionaryType = val.MustNewType("WeakValueDictionary", []*val.PyType{val.ObjectType}, nil)
		WeakValueDictionaryType.Dict.Set(val.InternString("__class_getitem__"), val.NewClassMethodVal(val.NewBuiltinFuncVal("__class_getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			initTypingTypes()
			if len(args) < 2 {
				return val.NoneVal()
			}
			var gaArgs []val.Value
			if args[1].IsTuple() {
				gaArgs = args[1].AsTuple().Items
			} else {
				gaArgs = []val.Value{args[1]}
			}
			return newGenericAlias(args[0], gaArgs)
		})))

		WeakValueDictionaryType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__init__() missing 1 required positional argument: 'self'"))
				return val.NoneVal()
			}
			self := args[0]
			dataDict := val.NewDictVal(16)
			dataDict.AsDict().MarkShared()
			val.SetAttrCtx(ctx, self, dataKey, dataDict)
			val.SetAttrCtx(ctx, self, val.InternString("data"), dataDict)
			if len(args) > 1 && args[1].IsDict() {
				srcDict := args[1].AsDict()
				setitem, _, _ := self.Type().LookupMRO(val.DunderSetItem)
				for _, entry := range srcDict.Items() {
					ctx.Invoke3(setitem, self, entry.Key, entry.Value)
				}
			}
			return val.NoneVal()
		}))

		WeakValueDictionaryType.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal("__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__getitem__() requires self and key"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			wrVal, ok := data.Get(key)
			if !ok {
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			if !wrVal.IsWeakRef() {
				return wrVal
			}
			res := wrVal.AsWeakRef().WP.Value()
			if res == nil {
				data.Delete(key)
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			return val.ObjectVal(res)
		}))

		WeakValueDictionaryType.Dict.Set(val.InternString("clear"), val.NewBuiltinFuncVal("clear", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey)
			if data.IsDict() {
				data.AsDict().Clear()
			}
			return val.NoneVal()
		}))

		WeakValueDictionaryType.Dict.Set(val.InternString("__setitem__"), val.NewBuiltinFuncVal("__setitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 3 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__setitem__() requires self, key, and value"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			targetVal := args[2]
			if !isWeakrefableValue(targetVal) {
				ctx.Raise(val.NewException(val.TypeErrorType, "cannot create weak reference to '"+weakrefTypeName(targetVal)+"' object"))
				return val.NoneVal()
			}
			hdr := targetVal.HeaderPtr()
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			pyRef := &val.PyWeakRef{WP: weak.Make(hdr), Callback: val.NoneVal()}
			refVal := val.NewWeakRefVal(pyRef)
			data.Set(key, refVal)
			en, _ := ensureReferentEntry(hdr, e)
			weakReferentMu.Lock()
			en.refs = append(en.refs, weak.Make(pyRef))
			en.valB = append(en.valB, weakValueBucket{dict: data, key: key})
			weakReferentMu.Unlock()
			return val.NoneVal()
		}))

		WeakValueDictionaryType.Dict.Set(val.InternString("__delitem__"), val.NewBuiltinFuncVal("__delitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__delitem__() requires self and key"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			wrVal, ok := data.Get(key)
			if !ok {
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			if !data.Delete(key) {
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			if wrVal.IsWeakRef() {
				if hdr := wrVal.AsWeakRef().WP.Value(); hdr != nil {
					addr := uintptr(unsafe.Pointer(hdr))
					weakReferentMu.Lock()
					if en := weakReferents[addr]; en != nil && en.wp.Value() == hdr {
						n := 0
						for _, vb := range en.valB {
							if vb.dict != data || vb.key != key {
								en.valB[n] = vb
								n++
							}
						}
						en.valB = en.valB[:n]
					}
					weakReferentMu.Unlock()
				}
			}
			return val.NoneVal()
		}))

		WeakValueDictionaryType.Dict.Set(val.InternString("__contains__"), val.NewBuiltinFuncVal("__contains__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.BoolVal(false)
			}
			self := args[0]
			key := args[1]
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			wrVal, ok := data.Get(key)
			if !ok {
				return val.BoolVal(false)
			}
			if !wrVal.IsWeakRef() {
				return val.BoolVal(true)
			}
			return val.BoolVal(wrVal.AsWeakRef().WP.Value() != nil)
		}))

		WeakValueDictionaryType.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal("__len__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.Int64Val(0)
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			return val.Int64Val(int64(data.Len()))
		}))

		WeakValueDictionaryType.Dict.Set(val.InternString("get"), val.NewBuiltinFuncVal("get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "get() requires at least key argument"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			dflt := val.NoneVal()
			if len(args) > 2 {
				dflt = args[2]
			}
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			wrVal, ok := data.Get(key)
			if !ok {
				return dflt
			}
			if !wrVal.IsWeakRef() {
				return wrVal
			}
			res := wrVal.AsWeakRef().WP.Value()
			if res == nil {
				data.Delete(key)
				return dflt
			}
			return val.ObjectVal(res)
		}))

		WeakValueDictionaryType.Dict.Set(val.InternString("clear"), val.NewBuiltinFuncVal("clear", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey)
			if data.IsDict() {
				data.AsDict().Clear()
			}
			return val.NoneVal()
		}))
		WeakValueDictionaryType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewIterVal(val.NewListVal())
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey)
			if !data.IsDict() {
				return val.NewIterVal(val.NewListVal())
			}
			d := data.AsDict()
			var liveKeys []val.Value
			for _, e := range d.Entries {
				if !e.Active {
					continue
				}
				if e.Value.IsWeakRef() && e.Value.AsWeakRef().WP.Value() == nil {
					continue
				}
				liveKeys = append(liveKeys, e.Key)
			}
			return val.NewIterVal(val.NewListFromOwnedSlice(liveKeys))
		}))

		WeakValueDictionaryType.Dict.Set(val.InternString("keys"), val.NewBuiltinFuncVal("keys", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewListVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey)
			if !data.IsDict() {
				return val.NewListVal()
			}
			d := data.AsDict()
			var liveKeys []val.Value
			for _, e := range d.Entries {
				if !e.Active {
					continue
				}
				if e.Value.IsWeakRef() && e.Value.AsWeakRef().WP.Value() == nil {
					continue
				}
				liveKeys = append(liveKeys, e.Key)
			}
			return val.NewListFromOwnedSlice(liveKeys)
		}))
		WeakValueDictionaryType.InvalidateVersion()

		// WeakSet
		WeakSetType = val.MustNewType("WeakSet", []*val.PyType{val.ObjectType}, nil)

		WeakSetType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__init__() missing 1 required positional argument: 'self'"))
				return val.NoneVal()
			}
			self := args[0]
			dataDict := val.NewDictVal(16)
			dataDict.AsDict().MarkShared()
			val.SetAttrCtx(ctx, self, dataKey, dataDict)
			val.SetAttrCtx(ctx, self, val.InternString("data"), dataDict)
			if len(args) > 1 {
				addFn, _, _ := self.Type().LookupMRO(val.InternString("add"))
				weakSetIterate(ctx, args[1], func(item val.Value) {
					ctx.Invoke2(addFn, self, item)
				})
			}
			return val.NoneVal()
		}))

		WeakSetType.Dict.Set(val.InternString("add"), val.NewBuiltinFuncVal("add", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "add() requires self and item"))
				return val.NoneVal()
			}
			self := args[0]
			item := args[1]
			if !isWeakrefableValue(item) {
				ctx.Raise(val.NewException(val.TypeErrorType, "cannot create weak reference to '"+weakrefTypeName(item)+"' object"))
				return val.NoneVal()
			}
			hdr := item.HeaderPtr()
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			addr := uintptr(unsafe.Pointer(hdr))
			valKey := val.Int64Val(int64(addr))
			pyRef := &val.PyWeakRef{WP: weak.Make(hdr), Callback: val.NoneVal()}
			refVal := val.NewWeakRefVal(pyRef)
			data.Set(valKey, refVal)
			en, _ := ensureReferentEntry(hdr, e)
			weakReferentMu.Lock()
			en.refs = append(en.refs, weak.Make(pyRef))
			en.setB = append(en.setB, weakSetBucket{dict: data, key: valKey})
			weakReferentMu.Unlock()
			return val.NoneVal()
		}))

		WeakSetType.Dict.Set(val.InternString("discard"), val.NewBuiltinFuncVal("discard", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NoneVal()
			}
			self := args[0]
			item := args[1]
			hdr := item.HeaderPtr()
			if hdr == nil {
				return val.NoneVal()
			}
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			addr := uintptr(unsafe.Pointer(hdr))
			valKey := val.Int64Val(int64(addr))
			data.Delete(valKey)
			weakReferentMu.Lock()
			if en := weakReferents[addr]; en != nil && en.wp.Value() == hdr {
				n := 0
				for _, sb := range en.setB {
					if sb.dict != data || sb.key != valKey {
						en.setB[n] = sb
						n++
					}
				}
				en.setB = en.setB[:n]
			}
			weakReferentMu.Unlock()
			return val.NoneVal()
		}))

		WeakSetType.Dict.Set(val.InternString("__contains__"), val.NewBuiltinFuncVal("__contains__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.BoolVal(false)
			}
			self := args[0]
			item := args[1]
			hdr := item.HeaderPtr()
			if hdr == nil {
				return val.BoolVal(false)
			}
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			addr := uintptr(unsafe.Pointer(hdr))
			_, ok := data.Get(val.Int64Val(int64(addr)))
			return val.BoolVal(ok)
		}))

		WeakSetType.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal("__len__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.Int64Val(0)
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			return val.Int64Val(int64(data.Len()))
		}))
		WeakSetType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewIterVal(val.NewListVal())
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			var live []val.Value
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					if hdr := ent.Value.AsWeakRef().WP.Value(); hdr != nil {
						live = append(live, val.ObjectVal(hdr))
					}
				}
			}
			return val.NewIterVal(val.NewListVal(live...))
		}))
		WeakSetType.Dict.Set(val.InternString("update"), val.NewBuiltinFuncVal("update", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			addFn, _, _ := self.Type().LookupMRO(val.InternString("add"))
			for _, other := range args[1:] {
				weakSetIterate(ctx, other, func(item val.Value) {
					ctx.Invoke2(addFn, self, item)
				})
				if ctx.HasException() {
					return val.NoneVal()
				}
			}
			return val.NoneVal()
		}))
		WeakSetType.Dict.Set(val.InternString("remove"), val.NewBuiltinFuncVal("remove", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "remove() requires self and item"))
				return val.NoneVal()
			}
			self := args[0]
			item := args[1]
			hdr := item.HeaderPtr()
			if hdr == nil {
				ctx.Raise(val.NewException(val.KeyErrorType, item.String()))
				return val.NoneVal()
			}
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			addr := uintptr(unsafe.Pointer(hdr))
			valKey := val.Int64Val(int64(addr))
			if _, ok := data.Get(valKey); !ok {
				ctx.Raise(val.NewException(val.KeyErrorType, item.String()))
				return val.NoneVal()
			}
			data.Delete(valKey)
			weakReferentMu.Lock()
			if en := weakReferents[addr]; en != nil && en.wp.Value() == hdr {
				n := 0
				for _, sb := range en.setB {
					if sb.dict != data || sb.key != valKey {
						en.setB[n] = sb
						n++
					}
				}
				en.setB = en.setB[:n]
			}
			weakReferentMu.Unlock()
			return val.NoneVal()
		}))
		WeakSetType.Dict.Set(val.InternString("pop"), val.NewBuiltinFuncVal("pop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.KeyErrorType, "pop from empty WeakSet"))
				return val.NoneVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					if hdr := ent.Value.AsWeakRef().WP.Value(); hdr != nil {
						obj := val.ObjectVal(hdr)
						data.Delete(ent.Key)
						addr := uintptr(unsafe.Pointer(hdr))
						weakReferentMu.Lock()
						if en := weakReferents[addr]; en != nil && en.wp.Value() == hdr {
							n := 0
							for _, sb := range en.setB {
								if sb.dict != data || sb.key != ent.Key {
									en.setB[n] = sb
									n++
								}
							}
							en.setB = en.setB[:n]
						}
						weakReferentMu.Unlock()
						return obj
					}
				}
			}
			ctx.Raise(val.NewException(val.KeyErrorType, "pop from empty WeakSet"))
			return val.NoneVal()
		}))
		WeakSetType.Dict.Set(val.InternString("copy"), val.NewBuiltinFuncVal("copy", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			inst := ctx.Invoke0(val.TypeVal(WeakSetType))
			if ctx.HasException() {
				return val.NoneVal()
			}
			addFn, _, _ := WeakSetType.LookupMRO(val.InternString("add"))
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					if hdr := ent.Value.AsWeakRef().WP.Value(); hdr != nil {
						ctx.Invoke2(addFn, inst, val.ObjectVal(hdr))
					}
				}
			}
			return inst
		}))
		WeakSetType.Dict.Set(val.InternString("clear"), val.NewBuiltinFuncVal("clear", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					if hdr := ent.Value.AsWeakRef().WP.Value(); hdr != nil {
						addr := uintptr(unsafe.Pointer(hdr))
						weakReferentMu.Lock()
						if en := weakReferents[addr]; en != nil && en.wp.Value() == hdr {
							n := 0
							for _, sb := range en.setB {
								if sb.dict != data {
									en.setB[n] = sb
									n++
								}
							}
							en.setB = en.setB[:n]
						}
						weakReferentMu.Unlock()
					}
				}
			}
			data.Clear()
			return val.NoneVal()
		}))
		weakSetBinop := func(name string, fn func(a, b []val.Value) []val.Value) {
			WeakSetType.Dict.Set(val.InternString(name), val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 2 {
					ctx.Raise(val.NewException(val.TypeErrorType, name+"() requires 2 arguments"))
					return val.NoneVal()
				}
				aLive := weakSetLiveList(ctx, args[0], dataKey)
				bLive := weakSetLiveList(ctx, args[1], dataKey)
				res := fn(aLive, bLive)
				inst := ctx.Invoke0(val.TypeVal(WeakSetType))
				if ctx.HasException() {
					return val.NoneVal()
				}
				addFn, _, _ := WeakSetType.LookupMRO(val.InternString("add"))
				for _, it := range res {
					ctx.Invoke2(addFn, inst, it)
				}
				return inst
			}))
		}
		weakSetBinop("union", func(a, b []val.Value) []val.Value {
			seen := map[uintptr]bool{}
			var out []val.Value
			for _, v := range a {
				addr := uintptr(unsafe.Pointer(v.HeaderPtr()))
				if !seen[addr] {
					seen[addr] = true
					out = append(out, v)
				}
			}
			for _, v := range b {
				addr := uintptr(unsafe.Pointer(v.HeaderPtr()))
				if !seen[addr] {
					seen[addr] = true
					out = append(out, v)
				}
			}
			return out
		})
		weakSetBinop("intersection", func(a, b []val.Value) []val.Value {
			inB := map[uintptr]val.Value{}
			for _, v := range b {
				inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] = v
			}
			var out []val.Value
			for _, v := range a {
				if _, ok := inB[uintptr(unsafe.Pointer(v.HeaderPtr()))]; ok {
					out = append(out, v)
				}
			}
			return out
		})
		weakSetBinop("difference", func(a, b []val.Value) []val.Value {
			inB := map[uintptr]bool{}
			for _, v := range b {
				inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] = true
			}
			var out []val.Value
			for _, v := range a {
				if !inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] {
					out = append(out, v)
				}
			}
			return out
		})
		weakSetBinop("symmetric_difference", func(a, b []val.Value) []val.Value {
			inA := map[uintptr]val.Value{}
			for _, v := range a {
				inA[uintptr(unsafe.Pointer(v.HeaderPtr()))] = v
			}
			inB := map[uintptr]val.Value{}
			for _, v := range b {
				inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] = v
			}
			var out []val.Value
			for k, v := range inA {
				if _, ok := inB[k]; !ok {
					out = append(out, v)
				}
			}
			for k, v := range inB {
				if _, ok := inA[k]; !ok {
					out = append(out, v)
				}
			}
			return out
		})
		WeakSetType.Dict.Set(val.InternString("isdisjoint"), val.NewBuiltinFuncVal("isdisjoint", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.BoolVal(true)
			}
			aLive := weakSetLiveList(ctx, args[0], dataKey)
			bLive := weakSetLiveList(ctx, args[1], dataKey)
			inB := map[uintptr]bool{}
			for _, v := range bLive {
				inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] = true
			}
			for _, v := range aLive {
				if inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] {
					return val.BoolVal(false)
				}
			}
			return val.BoolVal(true)
		}))
		WeakSetType.Dict.Set(val.InternString("issubset"), val.NewBuiltinFuncVal("issubset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.BoolVal(true)
			}
			aLive := weakSetLiveList(ctx, args[0], dataKey)
			bLive := weakSetLiveList(ctx, args[1], dataKey)
			inB := map[uintptr]bool{}
			for _, v := range bLive {
				inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] = true
			}
			for _, v := range aLive {
				if !inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] {
					return val.BoolVal(false)
				}
			}
			return val.BoolVal(true)
		}))
		WeakSetType.Dict.Set(val.InternString("issuperset"), val.NewBuiltinFuncVal("issuperset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.BoolVal(true)
			}
			aLive := weakSetLiveList(ctx, args[0], dataKey)
			bLive := weakSetLiveList(ctx, args[1], dataKey)
			inA := map[uintptr]bool{}
			for _, v := range aLive {
				inA[uintptr(unsafe.Pointer(v.HeaderPtr()))] = true
			}
			for _, v := range bLive {
				if !inA[uintptr(unsafe.Pointer(v.HeaderPtr()))] {
					return val.BoolVal(false)
				}
			}
			return val.BoolVal(true)
		}))
		WeakSetType.Dict.Set(val.InternString("__or__"), val.NewBuiltinFuncVal("__or__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NotImplementedVal()
			}
			if fn, _, ok := WeakSetType.LookupMRO(val.InternString("union")); ok {
				return ctx.Invoke2(fn, args[0], args[1])
			}
			return val.NotImplementedVal()
		}))
		WeakSetType.Dict.Set(val.InternString("__and__"), val.NewBuiltinFuncVal("__and__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NotImplementedVal()
			}
			if fn, _, ok := WeakSetType.LookupMRO(val.InternString("intersection")); ok {
				return ctx.Invoke2(fn, args[0], args[1])
			}
			return val.NotImplementedVal()
		}))
		WeakSetType.Dict.Set(val.InternString("__sub__"), val.NewBuiltinFuncVal("__sub__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NotImplementedVal()
			}
			if fn, _, ok := WeakSetType.LookupMRO(val.InternString("difference")); ok {
				return ctx.Invoke2(fn, args[0], args[1])
			}
			return val.NotImplementedVal()
		}))
		WeakSetType.Dict.Set(val.InternString("__xor__"), val.NewBuiltinFuncVal("__xor__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NotImplementedVal()
			}
			if fn, _, ok := WeakSetType.LookupMRO(val.InternString("symmetric_difference")); ok {
				return ctx.Invoke2(fn, args[0], args[1])
			}
			return val.NotImplementedVal()
		}))
		WeakSetType.Dict.Set(val.InternString("__le__"), val.NewBuiltinFuncVal("__le__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NotImplementedVal()
			}
			if fn, _, ok := WeakSetType.LookupMRO(val.InternString("issubset")); ok {
				return ctx.Invoke2(fn, args[0], args[1])
			}
			return val.NotImplementedVal()
		}))
		WeakSetType.Dict.Set(val.InternString("__lt__"), val.NewBuiltinFuncVal("__lt__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NotImplementedVal()
			}
			aLive := weakSetLiveList(ctx, args[0], dataKey)
			bLive := weakSetLiveList(ctx, args[1], dataKey)
			if len(aLive) >= len(bLive) {
				return val.BoolVal(false)
			}
			inB := map[uintptr]bool{}
			for _, v := range bLive {
				inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] = true
			}
			for _, v := range aLive {
				if !inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] {
					return val.BoolVal(false)
				}
			}
			return val.BoolVal(true)
		}))
		WeakSetType.Dict.Set(val.InternString("__ge__"), val.NewBuiltinFuncVal("__ge__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NotImplementedVal()
			}
			if fn, _, ok := WeakSetType.LookupMRO(val.InternString("issuperset")); ok {
				return ctx.Invoke2(fn, args[0], args[1])
			}
			return val.NotImplementedVal()
		}))
		WeakSetType.Dict.Set(val.InternString("__gt__"), val.NewBuiltinFuncVal("__gt__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NotImplementedVal()
			}
			aLive := weakSetLiveList(ctx, args[0], dataKey)
			bLive := weakSetLiveList(ctx, args[1], dataKey)
			if len(aLive) <= len(bLive) {
				return val.BoolVal(false)
			}
			inA := map[uintptr]bool{}
			for _, v := range aLive {
				inA[uintptr(unsafe.Pointer(v.HeaderPtr()))] = true
			}
			for _, v := range bLive {
				if !inA[uintptr(unsafe.Pointer(v.HeaderPtr()))] {
					return val.BoolVal(false)
				}
			}
			return val.BoolVal(true)
		}))
		WeakSetType.Dict.Set(val.InternString("intersection_update"), val.NewBuiltinFuncVal("intersection_update", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			keep := map[uintptr]bool{}
			for _, other := range args[1:] {
				for _, v := range weakSetLiveList(ctx, other, dataKey) {
					keep[uintptr(unsafe.Pointer(v.HeaderPtr()))] = true
				}
			}
			if len(args) == 1 {
				return val.NoneVal()
			}
			// intersect with first other only for simplicity when multiple? use first
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			for _, ent := range data.Items() {
				keepIt := false
				if ent.Value.IsWeakRef() {
					if hdr := ent.Value.AsWeakRef().WP.Value(); hdr != nil {
						if keep[uintptr(unsafe.Pointer(hdr))] {
							// need intersection across all others: check each
							okAll := true
							for _, other := range args[1:] {
								found := false
								for _, v := range weakSetLiveList(ctx, other, dataKey) {
									if v.HeaderPtr() == hdr {
										found = true
										break
									}
								}
								if !found {
									okAll = false
									break
								}
							}
							keepIt = okAll
						}
					}
				}
				if !keepIt {
					data.Delete(ent.Key)
				}
			}
			return val.NoneVal()
		}))
		WeakSetType.Dict.Set(val.InternString("difference_update"), val.NewBuiltinFuncVal("difference_update", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			remove := map[uintptr]bool{}
			for _, other := range args[1:] {
				for _, v := range weakSetLiveList(ctx, other, dataKey) {
					remove[uintptr(unsafe.Pointer(v.HeaderPtr()))] = true
				}
			}
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					if hdr := ent.Value.AsWeakRef().WP.Value(); hdr != nil {
						if remove[uintptr(unsafe.Pointer(hdr))] {
							data.Delete(ent.Key)
						}
					}
				}
			}
			return val.NoneVal()
		}))
		WeakSetType.Dict.Set(val.InternString("symmetric_difference_update"), val.NewBuiltinFuncVal("symmetric_difference_update", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NoneVal()
			}
			self := args[0]
			other := args[1]
			aLive := weakSetLiveList(ctx, self, dataKey)
			bLive := weakSetLiveList(ctx, other, dataKey)
			inA := map[uintptr]bool{}
			for _, v := range aLive {
				inA[uintptr(unsafe.Pointer(v.HeaderPtr()))] = true
			}
			inB := map[uintptr]bool{}
			for _, v := range bLive {
				inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] = true
			}
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			addFn, _, _ := self.Type().LookupMRO(val.InternString("add"))
			discardFn, _, _ := self.Type().LookupMRO(val.InternString("discard"))
			for _, v := range aLive {
				if inB[uintptr(unsafe.Pointer(v.HeaderPtr()))] {
					ctx.Invoke2(discardFn, self, v)
				}
			}
			for _, v := range bLive {
				if !inA[uintptr(unsafe.Pointer(v.HeaderPtr()))] {
					ctx.Invoke2(addFn, self, v)
				}
			}
			_ = data
			return val.NoneVal()
		}))
		WeakSetType.InvalidateVersion()

		// WeakKeyDictionary extras
		wkdKeysFn := val.NewBuiltinFuncVal("keys", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewListVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			var out []val.Value
			for _, ent := range data.Items() {
				addr := uintptr(ent.Key.AsInt64())
				weakReferentMu.RLock()
				en := weakReferents[addr]
				var hdr *val.ObjectHeader
				if en != nil {
					hdr = en.wp.Value()
				}
				weakReferentMu.RUnlock()
				if hdr != nil {
					out = append(out, val.ObjectVal(hdr))
				} else {
					data.Delete(ent.Key)
				}
			}
			return val.NewListVal(out...)
		})
		WeakKeyDictionaryType.Dict.Set(val.InternString("keys"), wkdKeysFn)
		WeakKeyDictionaryType.Dict.Set(val.DunderIter, val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewIterVal(val.NewListVal())
			}
			return val.NewIterVal(wkdKeysFn.AsBuiltinFunc().Fn(ctx, wkdKeysFn, args[:1], nil))
		}))
		WeakKeyDictionaryType.Dict.Set(val.InternString("values"), val.NewBuiltinFuncVal("values", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewListVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			var out []val.Value
			for _, ent := range data.Items() {
				addr := uintptr(ent.Key.AsInt64())
				weakReferentMu.RLock()
				en := weakReferents[addr]
				live := en != nil && en.wp.Value() != nil
				weakReferentMu.RUnlock()
				if live {
					out = append(out, ent.Value)
				} else {
					data.Delete(ent.Key)
				}
			}
			return val.NewListVal(out...)
		}))
		WeakKeyDictionaryType.Dict.Set(val.InternString("items"), val.NewBuiltinFuncVal("items", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewListVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			var out []val.Value
			for _, ent := range data.Items() {
				addr := uintptr(ent.Key.AsInt64())
				weakReferentMu.RLock()
				en := weakReferents[addr]
				var hdr *val.ObjectHeader
				if en != nil {
					hdr = en.wp.Value()
				}
				weakReferentMu.RUnlock()
				if hdr != nil {
					out = append(out, val.NewTupleVal(val.ObjectVal(hdr), ent.Value))
				} else {
					data.Delete(ent.Key)
				}
			}
			return val.NewListVal(out...)
		}))
		WeakKeyDictionaryType.Dict.Set(val.InternString("copy"), val.NewBuiltinFuncVal("copy", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			inst := ctx.Invoke0(val.TypeVal(WeakKeyDictionaryType))
			if ctx.HasException() {
				return val.NoneVal()
			}
			setitem, _, _ := WeakKeyDictionaryType.LookupMRO(val.DunderSetItem)
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			for _, ent := range data.Items() {
				addr := uintptr(ent.Key.AsInt64())
				weakReferentMu.RLock()
				en := weakReferents[addr]
				var hdr *val.ObjectHeader
				if en != nil {
					hdr = en.wp.Value()
				}
				weakReferentMu.RUnlock()
				if hdr != nil {
					ctx.Invoke3(setitem, inst, val.ObjectVal(hdr), ent.Value)
				}
			}
			return inst
		}))
		WeakKeyDictionaryType.Dict.Set(val.InternString("setdefault"), val.NewBuiltinFuncVal("setdefault", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "setdefault() requires key"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			dflt := val.NoneVal()
			if len(args) > 2 {
				dflt = args[2]
			}
			if !isWeakrefableValue(key) {
				ctx.Raise(val.NewException(val.TypeErrorType, "cannot create weak reference to '"+weakrefTypeName(key)+"' object"))
				return val.NoneVal()
			}
			hdr := key.HeaderPtr()
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			addr := uintptr(unsafe.Pointer(hdr))
			valKey := val.Int64Val(int64(addr))
			if v, ok := data.Get(valKey); ok {
				weakReferentMu.RLock()
				en := weakReferents[addr]
				live := en != nil && en.wp.Value() == hdr
				weakReferentMu.RUnlock()
				if live {
					return v
				}
			}
			setitem, _, _ := self.Type().LookupMRO(val.DunderSetItem)
			ctx.Invoke3(setitem, self, key, dflt)
			return dflt
		}))
		WeakKeyDictionaryType.Dict.Set(val.InternString("pop"), val.NewBuiltinFuncVal("pop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "pop() requires key"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			dflt := val.NoneVal()
			hasDflt := len(args) > 2
			if hasDflt {
				dflt = args[2]
			}
			hdr := key.HeaderPtr()
			if hdr == nil {
				if hasDflt {
					return dflt
				}
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			addr := uintptr(unsafe.Pointer(hdr))
			valKey := val.Int64Val(int64(addr))
			v, ok := data.Get(valKey)
			if !ok {
				if hasDflt {
					return dflt
				}
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			data.Delete(valKey)
			weakReferentMu.Lock()
			if en := weakReferents[addr]; en != nil {
				n := 0
				for _, kb := range en.keyB {
					if kb.dict != data || kb.key != valKey {
						en.keyB[n] = kb
						n++
					}
				}
				en.keyB = en.keyB[:n]
			}
			weakReferentMu.Unlock()
			return v
		}))
		WeakKeyDictionaryType.Dict.Set(val.InternString("popitem"), val.NewBuiltinFuncVal("popitem", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.KeyErrorType, "popitem(): dictionary is empty"))
				return val.NoneVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			for _, ent := range data.Items() {
				addr := uintptr(ent.Key.AsInt64())
				weakReferentMu.RLock()
				en := weakReferents[addr]
				var hdr *val.ObjectHeader
				if en != nil {
					hdr = en.wp.Value()
				}
				weakReferentMu.RUnlock()
				if hdr == nil {
					data.Delete(ent.Key)
					continue
				}
				data.Delete(ent.Key)
				weakReferentMu.Lock()
				if en := weakReferents[addr]; en != nil {
					n := 0
					for _, kb := range en.keyB {
						if kb.dict != data || kb.key != ent.Key {
							en.keyB[n] = kb
							n++
						}
					}
					en.keyB = en.keyB[:n]
				}
				weakReferentMu.Unlock()
				return val.NewTupleVal(val.ObjectVal(hdr), ent.Value)
			}
			ctx.Raise(val.NewException(val.KeyErrorType, "popitem(): dictionary is empty"))
			return val.NoneVal()
		}))
		WeakKeyDictionaryType.Dict.Set(val.InternString("keyrefs"), val.NewBuiltinFuncVal("keyrefs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewListVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			var out []val.Value
			for _, ent := range data.Items() {
				addr := uintptr(ent.Key.AsInt64())
				weakReferentMu.RLock()
				en := weakReferents[addr]
				var ref *val.PyWeakRef
				if en != nil {
					for _, kb := range en.keyB {
						if kb.dict == data && kb.key == ent.Key && kb.ref != nil && kb.ref.WP.Value() != nil {
							ref = kb.ref
							break
						}
					}
				}
				weakReferentMu.RUnlock()
				if ref != nil {
					out = append(out, val.NewWeakRefVal(ref))
				}
			}
			return val.NewListVal(out...)
		}))
		WeakKeyDictionaryType.Dict.Set(val.InternString("update"), val.NewBuiltinFuncVal("update", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			setitem, _, _ := self.Type().LookupMRO(val.DunderSetItem)
			for _, other := range args[1:] {
				if other.IsDict() {
					for _, ent := range other.AsDict().Items() {
						ctx.Invoke3(setitem, self, ent.Key, ent.Value)
						if ctx.HasException() {
							return val.NoneVal()
						}
					}
				} else {
					weakSetIterate(ctx, other, func(pair val.Value) {
						if pair.IsTuple() && len(pair.AsTuple().Items) == 2 {
							ctx.Invoke3(setitem, self, pair.AsTuple().Items[0], pair.AsTuple().Items[1])
						}
					})
					if ctx.HasException() {
						return val.NoneVal()
					}
				}
			}
			return val.NoneVal()
		}))
		WeakKeyDictionaryType.InvalidateVersion()

		// WeakValueDictionary extras
		WeakValueDictionaryType.Dict.Set(val.InternString("keys"), val.NewBuiltinFuncVal("keys", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewListVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			var out []val.Value
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					if ent.Value.AsWeakRef().WP.Value() == nil {
						data.Delete(ent.Key)
						continue
					}
				}
				out = append(out, ent.Key)
			}
			return val.NewListVal(out...)
		}))
		WeakValueDictionaryType.Dict.Set(val.InternString("values"), val.NewBuiltinFuncVal("values", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewListVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			var out []val.Value
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					if hdr := ent.Value.AsWeakRef().WP.Value(); hdr != nil {
						out = append(out, val.ObjectVal(hdr))
					} else {
						data.Delete(ent.Key)
					}
				} else {
					out = append(out, ent.Value)
				}
			}
			return val.NewListVal(out...)
		}))
		WeakValueDictionaryType.Dict.Set(val.InternString("items"), val.NewBuiltinFuncVal("items", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewListVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			var out []val.Value
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					if hdr := ent.Value.AsWeakRef().WP.Value(); hdr != nil {
						out = append(out, val.NewTupleVal(ent.Key, val.ObjectVal(hdr)))
					} else {
						data.Delete(ent.Key)
					}
				} else {
					out = append(out, val.NewTupleVal(ent.Key, ent.Value))
				}
			}
			return val.NewListVal(out...)
		}))
		WeakValueDictionaryType.Dict.Set(val.InternString("copy"), val.NewBuiltinFuncVal("copy", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			inst := ctx.Invoke0(val.TypeVal(WeakValueDictionaryType))
			if ctx.HasException() {
				return val.NoneVal()
			}
			setitem, _, _ := WeakValueDictionaryType.LookupMRO(val.DunderSetItem)
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					if hdr := ent.Value.AsWeakRef().WP.Value(); hdr != nil {
						ctx.Invoke3(setitem, inst, ent.Key, val.ObjectVal(hdr))
					}
				} else {
					ctx.Invoke3(setitem, inst, ent.Key, ent.Value)
				}
			}
			return inst
		}))
		WeakValueDictionaryType.Dict.Set(val.InternString("setdefault"), val.NewBuiltinFuncVal("setdefault", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "setdefault() requires key"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			dflt := val.NoneVal()
			if len(args) > 2 {
				dflt = args[2]
			}
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			if wr, ok := data.Get(key); ok {
				if wr.IsWeakRef() {
					if hdr := wr.AsWeakRef().WP.Value(); hdr != nil {
						return val.ObjectVal(hdr)
					}
					data.Delete(key)
				} else {
					return wr
				}
			}
			if !dflt.IsNone() {
				if !isWeakrefableValue(dflt) {
					ctx.Raise(val.NewException(val.TypeErrorType, "cannot create weak reference to '"+weakrefTypeName(dflt)+"' object"))
					return val.NoneVal()
				}
				setitem, _, _ := self.Type().LookupMRO(val.DunderSetItem)
				ctx.Invoke3(setitem, self, key, dflt)
				return dflt
			}
			return dflt
		}))
		WeakValueDictionaryType.Dict.Set(val.InternString("pop"), val.NewBuiltinFuncVal("pop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "pop() requires key"))
				return val.NoneVal()
			}
			self := args[0]
			key := args[1]
			hasDflt := len(args) > 2
			dflt := val.NoneVal()
			if hasDflt {
				dflt = args[2]
			}
			data := val.GetAttrCtx(ctx, self, dataKey).AsDict()
			wr, ok := data.Get(key)
			if !ok {
				if hasDflt {
					return dflt
				}
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			data.Delete(key)
			weakReferentMu.Lock()
			for _, en := range weakReferents {
				n := 0
				for _, vb := range en.valB {
					if vb.dict != data || vb.key != key {
						en.valB[n] = vb
						n++
					}
				}
				en.valB = en.valB[:n]
			}
			weakReferentMu.Unlock()
			if wr.IsWeakRef() {
				if hdr := wr.AsWeakRef().WP.Value(); hdr != nil {
					return val.ObjectVal(hdr)
				}
				if hasDflt {
					return dflt
				}
				ctx.Raise(val.NewException(val.KeyErrorType, key.String()))
				return val.NoneVal()
			}
			return wr
		}))
		WeakValueDictionaryType.Dict.Set(val.InternString("popitem"), val.NewBuiltinFuncVal("popitem", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.KeyErrorType, "popitem(): dictionary is empty"))
				return val.NoneVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					hdr := ent.Value.AsWeakRef().WP.Value()
					if hdr == nil {
						data.Delete(ent.Key)
						continue
					}
					data.Delete(ent.Key)
					weakReferentMu.Lock()
					for _, en := range weakReferents {
						n := 0
						for _, vb := range en.valB {
							if vb.dict != data || vb.key != ent.Key {
								en.valB[n] = vb
								n++
							}
						}
						en.valB = en.valB[:n]
					}
					weakReferentMu.Unlock()
					return val.NewTupleVal(ent.Key, val.ObjectVal(hdr))
				}
				data.Delete(ent.Key)
				return val.NewTupleVal(ent.Key, ent.Value)
			}
			ctx.Raise(val.NewException(val.KeyErrorType, "popitem(): dictionary is empty"))
			return val.NoneVal()
		}))
		WeakValueDictionaryType.Dict.Set(val.InternString("valuerefs"), val.NewBuiltinFuncVal("valuerefs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewListVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			var out []val.Value
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					if ent.Value.AsWeakRef().WP.Value() != nil {
						out = append(out, ent.Value)
					} else {
						data.Delete(ent.Key)
					}
				}
			}
			return val.NewListVal(out...)
		}))
		WeakValueDictionaryType.Dict.Set(val.InternString("itervaluerefs"), val.NewBuiltinFuncVal("itervaluerefs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewIterVal(val.NewListVal())
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey).AsDict()
			var out []val.Value
			for _, ent := range data.Items() {
				if ent.Value.IsWeakRef() {
					if ent.Value.AsWeakRef().WP.Value() != nil {
						out = append(out, ent.Value)
					} else {
						data.Delete(ent.Key)
					}
				}
			}
			return val.NewIterVal(val.NewListVal(out...))
		}))
		WeakValueDictionaryType.Dict.Set(val.InternString("update"), val.NewBuiltinFuncVal("update", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			setitem, _, _ := self.Type().LookupMRO(val.DunderSetItem)
			for _, other := range args[1:] {
				if other.IsDict() {
					for _, ent := range other.AsDict().Items() {
						ctx.Invoke3(setitem, self, ent.Key, ent.Value)
						if ctx.HasException() {
							return val.NoneVal()
						}
					}
				} else {
					weakSetIterate(ctx, other, func(pair val.Value) {
						if pair.IsTuple() && len(pair.AsTuple().Items) == 2 {
							ctx.Invoke3(setitem, self, pair.AsTuple().Items[0], pair.AsTuple().Items[1])
						}
					})
					if ctx.HasException() {
						return val.NoneVal()
					}
				}
			}
			return val.NoneVal()
		}))
		WeakValueDictionaryType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewIterVal(val.NewListVal())
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey)
			if !data.IsDict() {
				return val.NewIterVal(val.NewListVal())
			}
			d := data.AsDict()
			var liveKeys []val.Value
			for _, e := range d.Entries {
				if !e.Active {
					continue
				}
				if e.Value.IsWeakRef() && e.Value.AsWeakRef().WP.Value() == nil {
					continue
				}
				liveKeys = append(liveKeys, e.Key)
			}
			return val.NewIterVal(val.NewListFromOwnedSlice(liveKeys))
		}))

		WeakValueDictionaryType.Dict.Set(val.InternString("keys"), val.NewBuiltinFuncVal("keys", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewListVal()
			}
			data := val.GetAttrCtx(ctx, args[0], dataKey)
			if !data.IsDict() {
				return val.NewListVal()
			}
			d := data.AsDict()
			var liveKeys []val.Value
			for _, e := range d.Entries {
				if !e.Active {
					continue
				}
				if e.Value.IsWeakRef() && e.Value.AsWeakRef().WP.Value() == nil {
					continue
				}
				liveKeys = append(liveKeys, e.Key)
			}
			return val.NewListFromOwnedSlice(liveKeys)
		}))
		WeakValueDictionaryType.InvalidateVersion()

		// WeakMethod: subclass of ReferenceType holding weak refs to func and self
		WeakMethodType = val.MustNewType("WeakMethod", []*val.PyType{val.WeakRefType}, nil)
		WeakMethodType.Dict.Set(val.DunderNew, val.ObjectNewBuiltin)
		weakMethodFuncKey := val.InternString("_func_ref")
		weakMethodSelfKey := val.InternString("_self_ref")
		weakMethodCbKey := val.InternString("_cb")
		weakMethodHashKey := val.InternString("_hash_cache")
		WeakMethodType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(kwnames) > 0 {
				ctx.Raise(val.NewException(val.TypeErrorType, "WeakMethod() takes no keyword arguments"))
				return val.NoneVal()
			}
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "WeakMethod() requires method"))
				return val.NoneVal()
			}
			self := args[0]
			meth := args[1]
			cb := val.NoneVal()
			if len(args) > 2 {
				cb = args[2]
				if !cb.IsNone() && !val.IsCallable(cb) {
					ctx.Raise(val.NewException(val.TypeErrorType, "'"+weakrefTypeName(cb)+"' object is not callable"))
					return val.NoneVal()
				}
			}
			if !meth.IsBoundMethod() {
				tn := "method"
				if meth.Type() != nil {
					tn = meth.Type().Name
					if meth.IsFunction() || meth.IsBuiltinFunc() {
						tn = "function"
					}
				}
				ctx.Raise(val.NewException(val.TypeErrorType, "argument should be a bound method, not "+tn))
				return val.NoneVal()
			}
			bm := meth.AsBoundMethod()
			funcVal := bm.Func
			selfVal := bm.Self
			if !isWeakrefableValue(funcVal) || !isWeakrefableValue(selfVal) {
				ctx.Raise(val.NewException(val.TypeErrorType, "cannot create weak reference to bound method"))
				return val.NoneVal()
			}
			fHdr := funcVal.HeaderPtr()
			sHdr := selfVal.HeaderPtr()
			fEn, _ := ensureReferentEntry(fHdr, e)
			sEn, _ := ensureReferentEntry(sHdr, e)
			weakReferentMu.Lock()
			fRef := &val.PyWeakRef{WP: weak.Make(fHdr), Callback: val.NoneVal()}
			sRef := &val.PyWeakRef{WP: weak.Make(sHdr), Callback: val.NoneVal()}
			fEn.refs = append(fEn.refs, weak.Make(fRef))
			sEn.refs = append(sEn.refs, weak.Make(sRef))
			if !cb.IsNone() {
				wmWP := weak.Make(self.HeaderPtr())
				fEn.methods = append(fEn.methods, wmWP)
				if sEn != fEn {
					sEn.methods = append(sEn.methods, wmWP)
				}
			}
			weakReferentMu.Unlock()
			val.SetAttrCtx(ctx, self, weakMethodFuncKey, val.NewWeakRefVal(fRef))
			val.SetAttrCtx(ctx, self, weakMethodSelfKey, val.NewWeakRefVal(sRef))
			val.SetAttrCtx(ctx, self, weakMethodCbKey, cb)
			val.SetAttrCtx(ctx, self, val.InternString("__callback__"), cb)
			return val.NoneVal()
		}))
		WeakMethodType.Dict.Set(val.InternString("__call__"), val.NewBuiltinFuncVal("__call__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			fRefVal := val.GetAttrCtx(ctx, self, weakMethodFuncKey)
			sRefVal := val.GetAttrCtx(ctx, self, weakMethodSelfKey)
			if !fRefVal.IsWeakRef() || !sRefVal.IsWeakRef() {
				return val.NoneVal()
			}
			fHdr := fRefVal.AsWeakRef().WP.Value()
			sHdr := sRefVal.AsWeakRef().WP.Value()
			if fHdr == nil || sHdr == nil {
				// fire callback once if present and not yet fired via attr
				return val.NoneVal()
			}
			return val.NewBoundMethodVal(val.ObjectVal(sHdr), val.ObjectVal(fHdr))
		}))
		WeakMethodType.Dict.Set(val.InternString("__eq__"), val.NewBuiltinFuncVal("__eq__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.BoolVal(false)
			}
			a, b := args[0], args[1]
			if a.HeaderPtr() == b.HeaderPtr() && a == b {
				return val.BoolVal(true)
			}
			af := val.GetAttrCtx(ctx, a, weakMethodFuncKey)
			as := val.GetAttrCtx(ctx, a, weakMethodSelfKey)
			bf := val.GetAttrCtx(ctx, b, weakMethodFuncKey)
			bs := val.GetAttrCtx(ctx, b, weakMethodSelfKey)
			if !af.IsWeakRef() || !as.IsWeakRef() || !bf.IsWeakRef() || !bs.IsWeakRef() {
				return val.BoolVal(false)
			}
			afh := af.AsWeakRef().WP.Value()
			ash := as.AsWeakRef().WP.Value()
			bfh := bf.AsWeakRef().WP.Value()
			bsh := bs.AsWeakRef().WP.Value()
			if afh == nil || ash == nil || bfh == nil || bsh == nil {
				return val.BoolVal(false)
			}
			return val.BoolVal(afh == bfh && ash == bsh)
		}))
		WeakMethodType.Dict.Set(val.InternString("__ne__"), val.NewBuiltinFuncVal("__ne__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.BoolVal(true)
			}
			eqFn, _, _ := WeakMethodType.LookupMRO(val.DunderEq)
			eq := ctx.Invoke2(eqFn, args[0], args[1])
			if eq.IsBool() {
				return val.BoolVal(!eq.AsBool())
			}
			return val.BoolVal(true)
		}))
		WeakMethodType.Dict.Set(val.InternString("__hash__"), val.NewBuiltinFuncVal("__hash__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '__hash__' needs an argument"))
				return val.NoneVal()
			}
			self := args[0]
			if inst := self.AsInstance(); inst != nil {
				if hv, ok := inst.GetAttr(weakMethodHashKey); ok && hv.IsInt64() {
					return hv
				}
			}
			fRefVal := val.GetAttrCtx(ctx, self, weakMethodFuncKey)
			sRefVal := val.GetAttrCtx(ctx, self, weakMethodSelfKey)
			if !fRefVal.IsWeakRef() || !sRefVal.IsWeakRef() {
				ctx.Raise(val.NewException(val.TypeErrorType, "weak object has gone away"))
				return val.NoneVal()
			}
			fHdr := fRefVal.AsWeakRef().WP.Value()
			sHdr := sRefVal.AsWeakRef().WP.Value()
			if fHdr == nil || sHdr == nil {
				ctx.Raise(val.NewException(val.TypeErrorType, "weak object has gone away"))
				return val.NoneVal()
			}
			h1, _, _ := val.TryHashValue(ctx, val.ObjectVal(fHdr))
			h2, _, _ := val.TryHashValue(ctx, val.ObjectVal(sHdr))
			combined := int64(h1)*1000003 ^ int64(h2)
			if combined == -1 {
				combined = -2
			}
			hv := val.Int64Val(combined)
			val.SetAttrCtx(ctx, self, weakMethodHashKey, hv)
			return hv
		}))
		WeakMethodType.SyncDunderSlots()
		WeakMethodType.InvalidateVersion()

		// finalize
		FinalizeType = val.MustNewType("finalize", []*val.PyType{val.ObjectType}, nil)

		FinalizeType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 3 {
				ctx.Raise(val.NewException(val.TypeErrorType, "finalize() requires self, obj, and func"))
				return val.NoneVal()
			}
			self := args[0]
			obj := args[1]
			fn := args[2]
			if !isWeakrefableValue(obj) {
				ctx.Raise(val.NewException(val.TypeErrorType, "cannot create weak reference to '"+weakrefTypeName(obj)+"' object"))
				return val.NoneVal()
			}
			if !val.IsCallable(fn) {
				ctx.Raise(val.NewException(val.TypeErrorType, "'"+weakrefTypeName(fn)+"' object is not callable"))
				return val.NoneVal()
			}
			hdr := obj.HeaderPtr()
			kwStart := len(args) - len(kwnames)
			posExtra := []val.Value{}
			if len(args) > 3 {
				end := len(args)
				if len(kwnames) > 0 {
					end = kwStart
				}
				posExtra = append(posExtra, args[3:end]...)
			}
			flatKw := []val.Value{}
			if len(kwnames) > 0 {
				for i, kn := range kwnames {
					flatKw = append(flatKw, kn, args[kwStart+i])
				}
			}
			en, addr := ensureReferentEntry(hdr, e)
			rec := &weakFinalizerRec{
				self:         self,
				selfAddr:     uintptr(unsafe.Pointer(self.HeaderPtr())),
				referentAddr: addr,
				objWP:        weak.Make(hdr),
				fn:           fn,
				fnArgs:       append([]val.Value(nil), posExtra...),
				fnKwnames:    append([]val.Value(nil), flatKw...),
			}
			rec.alive.Store(true)
			rec.atexit.Store(true)
			weakReferentMu.Lock()
			en.finals = append(en.finals, rec)
			weakFinalBySelf[rec.selfAddr] = rec
			weakReferentMu.Unlock()
			return val.NoneVal()
		}))

		FinalizeType.Dict.Set(val.InternString("__call__"), val.NewBuiltinFuncVal("__call__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			selfAddr := uintptr(unsafe.Pointer(self.HeaderPtr()))
			weakReferentMu.Lock()
			rec := weakFinalBySelf[selfAddr]
			weakReferentMu.Unlock()
			if rec == nil || !rec.alive.CompareAndSwap(true, false) {
				return val.NoneVal()
			}
			var kwNames []val.Value
			var fullArgs []val.Value
			fullArgs = append(fullArgs, rec.fnArgs...)
			if len(rec.fnKwnames) > 0 {
				for i := 0; i+1 < len(rec.fnKwnames); i += 2 {
					kwNames = append(kwNames, rec.fnKwnames[i])
					fullArgs = append(fullArgs, rec.fnKwnames[i+1])
				}
			}
			vmInstance := ctx.VM.(*VM)
			return vmInstance.Vectorcall(rec.fn, fullArgs, kwNames)
		}))

		FinalizeType.Dict.Set(val.InternString("detach"), val.NewBuiltinFuncVal("detach", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			selfAddr := uintptr(unsafe.Pointer(self.HeaderPtr()))
			weakReferentMu.Lock()
			rec := weakFinalBySelf[selfAddr]
			if rec == nil || !rec.alive.Load() {
				// dead: CPython returns None
				// check if obj dead via objWP
				if rec != nil && rec.objWP.Value() == nil {
					weakReferentMu.Unlock()
					return val.NoneVal()
				}
				if rec == nil {
					weakReferentMu.Unlock()
					return val.NoneVal()
				}
			}
			rec.alive.Store(false)
			// remove from entry list
			if en := weakReferents[rec.referentAddr]; en != nil {
				n := 0
				for _, f := range en.finals {
					if f != rec {
						en.finals[n] = f
						n++
					}
				}
				en.finals = en.finals[:n]
			}
			delete(weakFinalBySelf, selfAddr)
			fnArgs := append([]val.Value(nil), rec.fnArgs...)
			fnKw := append([]val.Value(nil), rec.fnKwnames...)
			objHdr := rec.objWP.Value()
			fn := rec.fn
			weakReferentMu.Unlock()
			if objHdr == nil {
				return val.NoneVal()
			}
			objVal := val.ObjectVal(objHdr)
			// build (obj, func, args tuple, kwargs dict)
			argTup := val.NewTupleVal(fnArgs...)
			kwDict := val.NewDictVal(len(fnKw) / 2)
			for i := 0; i+1 < len(fnKw); i += 2 {
				kwDict.AsDict().Set(fnKw[i], fnKw[i+1])
			}
			return val.NewTupleVal(objVal, fn, argTup, kwDict)
		}))
		FinalizeType.Dict.Set(val.InternString("peek"), val.NewBuiltinFuncVal("peek", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			selfAddr := uintptr(unsafe.Pointer(self.HeaderPtr()))
			weakReferentMu.RLock()
			rec := weakFinalBySelf[selfAddr]
			weakReferentMu.RUnlock()
			if rec == nil || !rec.alive.Load() {
				return val.NoneVal()
			}
			objHdr := rec.objWP.Value()
			if objHdr == nil {
				return val.NoneVal()
			}
			objVal := val.ObjectVal(objHdr)
			argTup := val.NewTupleVal(append([]val.Value(nil), rec.fnArgs...)...)
			kwDict := val.NewDictVal(len(rec.fnKwnames) / 2)
			for i := 0; i+1 < len(rec.fnKwnames); i += 2 {
				kwDict.AsDict().Set(rec.fnKwnames[i], rec.fnKwnames[i+1])
			}
			return val.NewTupleVal(objVal, rec.fn, argTup, kwDict)
		}))
		FinalizeType.Dict.Set(val.InternString("alive"), val.NewPropertyVal(
			val.NewBuiltinFuncVal("alive.get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 1 {
					return val.BoolVal(false)
				}
				selfAddr := uintptr(unsafe.Pointer(args[0].HeaderPtr()))
				weakReferentMu.RLock()
				rec := weakFinalBySelf[selfAddr]
				weakReferentMu.RUnlock()
				if rec == nil {
					return val.BoolVal(false)
				}
				return val.BoolVal(rec.alive.Load())
			}),
			val.NewBuiltinFuncVal("alive.set", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				ctx.Raise(val.NewException(val.AttributeErrorType, "property 'alive' of 'finalize' object has no setter"))
				return val.NoneVal()
			}),
			val.NoneVal(),
		))
		FinalizeType.Dict.Set(val.InternString("atexit"), val.NewPropertyVal(
			val.NewBuiltinFuncVal("atexit.get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 1 {
					return val.BoolVal(true)
				}
				selfAddr := uintptr(unsafe.Pointer(args[0].HeaderPtr()))
				weakReferentMu.RLock()
				rec := weakFinalBySelf[selfAddr]
				weakReferentMu.RUnlock()
				if rec == nil {
					return val.BoolVal(true)
				}
				return val.BoolVal(rec.atexit.Load())
			}),
			val.NewBuiltinFuncVal("atexit.set", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 2 {
					return val.NoneVal()
				}
				selfAddr := uintptr(unsafe.Pointer(args[0].HeaderPtr()))
				weakReferentMu.RLock()
				rec := weakFinalBySelf[selfAddr]
				weakReferentMu.RUnlock()
				if rec != nil {
					rec.atexit.Store(args[1].IsTruthy())
				}
				return val.NoneVal()
			}),
			val.NoneVal(),
		))
		FinalizeType.InvalidateVersion()
	})
}

func (e *Engine) createWeakrefModule() val.Value {
	cModVal := e.createWeakrefCModule()
	cMod := cModVal.AsModule()

	modVal := val.NewModuleVal("weakref", "")
	mod := modVal.AsModule()

	// Copy all symbols from _weakref
	for _, entry := range cMod.Dict.Items() {
		mod.Dict.Set(entry.Key, entry.Value)
	}

	initWeakrefTypes(e)

	mod.Dict.Set(val.InternString("WeakKeyDictionary"), val.TypeVal(WeakKeyDictionaryType))
	mod.Dict.Set(val.InternString("WeakValueDictionary"), val.TypeVal(WeakValueDictionaryType))
	mod.Dict.Set(val.InternString("WeakSet"), val.TypeVal(WeakSetType))
	mod.Dict.Set(val.InternString("finalize"), val.TypeVal(FinalizeType))
	mod.Dict.Set(val.InternString("WeakMethod"), val.TypeVal(WeakMethodType))

	mod.Dict.Set(val.InternString("ReferenceError"), val.TypeVal(val.ReferenceErrorType))
	return modVal
}
