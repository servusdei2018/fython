package vm

import (
	"errors"
	"fmt"
	"math/bits"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/unicodedata"
	"github.com/servusdei2018/fython/pkg/val"
)

// Run executes the top-level bytecode slice with the given constant pool and local variable count.
// Hot loop state (code, consts, ip, baseOffset, sp, stack) is kept in local variables so the Go
// compiler allocates them to CPU registers across loop iterations.
func (vm *VM) Run(code []uint32, consts []val.Value, numLocals int) (res val.Value) {
	vm.unhandledException = val.NoneVal()
	defer func() {
		if r := recover(); r != nil {
			if re, ok := r.(runtime.Error); ok {
				panic(re)
			}
			if r == ErrTimeoutExceeded || r == ErrStepLimitExceeded || r == ErrMaxStackDepthExceeded {
				panic(r)
			}
			vm.unhandledException = panicToPyException(r)
			res = val.NoneVal()
		}
	}()
	// The root code object is reused across calls, so that the Tier-2 state
	// of an unchanged instruction stream survives. A different stream resets
	// it, because the published instruction slice would not match.
	if !sameCodeStream(vm.rootCO.Code, code) || !sameConstStream(vm.rootCO.Consts, consts) {
		vm.rootCO.Code = code
		vm.rootCO.Consts = consts
		vm.rootCO.NumLocals = numLocals
		vm.rootCO.MaxStackSize = numLocals + 64
		vm.rootCO.IsTier2Optimized = 0
		vm.rootCO.Hotness = 0
		vm.rootCO.regCode.Store(nil)
		vm.rootCO.regState.Store(0)
		vm.rootCO.stream = nil
		vm.rootCO.ParamShapeComputed = false
		vm.rootCO.computeParamShape()
		vm.rootCache.active = nil
		vm.rootCache.codePtr = nil
		vm.rootCache.codeLen = 0
		vm.rootCache.privateActive = false
		vm.rootCache.tier2Done = 0
		vm.rootCache.regCode = nil
		vm.rootCache.regEntryInstalled = false
		vm.rootCache.regIC = nil
		vm.rootCache.regAttrPIC = nil
		vm.rootCache.regMethodPIC = nil
		vm.rootCache.regTransitionIC.reset()
		vm.rootCache.attrErrHandlers.reset()
		if len(vm.rootCache.ic) > 0 {
			clear(vm.rootCache.ic)
			clear(vm.rootCache.methodPIC)
			clear(vm.rootCache.attrPIC)
			vm.rootCache.kwPIC.clearEntries()
		}
	}
	vm.rootCO.initStream()
	return vm.runFrame(&vm.rootCO, 0, numLocals, 0, nil, vm.globals, val.NoneVal(), vm.stack, nil, nil)
}

// sameCodeStream reports whether two instruction slices are the same buffer.
func sameCodeStream(a, b []uint32) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	return &a[0] == &b[0]
}

// sameConstStream reports whether two constant pools are the same buffer.
func sameConstStream(a, b []val.Value) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	return &a[0] == &b[0]
}

// Per-VM code-cache registry paging. A VM's inline caches are addressed by the
// process-global code-object id, which can be arbitrarily large, so the
// directory is split into fixed-size pages: a VM that touches only a few code
// objects allocates only the directory prefix and the pages it actually uses
// instead of a flat slice sized to the maximum id.
const (
	codeCachePageShift = 8
	codeCachePageSize  = 1 << codeCachePageShift // 256 entries (2 KB per touched page)
	codeCachePageMask  = codeCachePageSize - 1
)

// forEachCodeCache invokes fn for every live inline cache registered on vm,
// skipping untouched pages and empty slots.
func (vm *VM) forEachCodeCache(fn func(*VMCodeCache)) {
	for _, page := range vm.codeCachePages {
		if page == nil {
			continue
		}
		for _, cache := range page {
			if cache != nil {
				fn(cache)
			}
		}
	}
}

// RunCode executes a *CodeObject on the VM.
func (vm *VM) RunCode(co *CodeObject) (res val.Value) {
	vm.unhandledException = val.NoneVal()
	defer func() {
		if r := recover(); r != nil {
			if re, ok := r.(runtime.Error); ok {
				panic(re)
			}
			if r == ErrTimeoutExceeded || r == ErrStepLimitExceeded || r == ErrMaxStackDepthExceeded {
				panic(r)
			}
			vm.unhandledException = panicToPyException(r)
			res = val.NoneVal()
		}
	}()
	var cells []val.Value
	if len(co.CellVars) > 0 {
		cells = vm.makeModuleCells(co)
	}
	return vm.runFrame(co, 0, co.NumLocals, 0, cells, vm.globals, val.NoneVal(), vm.stack, nil, nil)
}

// RunCodeWithGlobals executes a *CodeObject using a custom module globals dictionary.
func (vm *VM) RunCodeWithGlobals(co *CodeObject, globals *val.PyDict) val.Value {
	return vm.runNestedCode(co, globals, val.NoneVal(), nil)
}

func (vm *VM) vmStackTop() int {
	top := 0
	limit := min(vm.activeFrameIdx, len(vm.frames))
	for i := range limit {
		f := &vm.frames[i]
		if co := f.codeObject(); co != nil && f.stackIsVM() {
			end := f.baseOffset + 256
			if co.NumLocals+co.MaxStackSize > 256 {
				end = f.baseOffset + co.NumLocals + co.MaxStackSize
			}
			if end > top {
				top = end
			}
			if f.retSP > top {
				top = f.retSP
			}
		}
	}
	if vm.activeCO != nil && len(vm.execCtx.Stack) > 0 && len(vm.stack) > 0 && &vm.execCtx.Stack[0] == &vm.stack[0] {
		end := vm.activeBaseOffset + 256
		if vm.activeCO.NumLocals+vm.activeCO.MaxStackSize > 256 {
			end = vm.activeBaseOffset + vm.activeCO.NumLocals + vm.activeCO.MaxStackSize
		}
		if end > top {
			top = end
		}
		if vm.execCtx.SP > top {
			top = vm.execCtx.SP
		}
	}
	return top
}

func (vm *VM) nextNestedStackAndFrame(extraSlots int) (int, int) {
	if vm.activeCO == nil {
		need := extraSlots + 256
		if need > len(vm.stack) {
			wasVM := len(vm.execCtx.Stack) > 0 && len(vm.stack) > 0 && &vm.execCtx.Stack[0] == &vm.stack[0]
			vm.stack = ensureStack(vm.stack, need)
			if wasVM {
				vm.execCtx.Stack = vm.stack
			}
		}
		return 0, 0
	}
	base := vm.vmStackTop()
	nextFrame := vm.activeFrameIdx + 1
	vm.ensureFrameCapacity(nextFrame + 4)
	need := base + extraSlots + 256
	if need > len(vm.stack) {
		wasVM := len(vm.execCtx.Stack) > 0 && len(vm.stack) > 0 && &vm.execCtx.Stack[0] == &vm.stack[0]
		vm.stack = ensureStack(vm.stack, need)
		if wasVM {
			vm.execCtx.Stack = vm.stack
		}
	}
	return base, nextFrame
}

func (vm *VM) ensureFrameCapacity(minFrames int) {
	if minFrames <= len(vm.frames) {
		return
	}
	newCap := len(vm.frames) * 2
	if newCap < minFrames {
		newCap = minFrames + 32
	}
	oldFrames := vm.frames
	newFrames := vm.engine.acquireFrameSlab(newCap)
	copy(newFrames, oldFrames)
	vm.frames = newFrames
	vm.engine.releaseFrameSlab(oldFrames)
}

func (vm *VM) makeModuleCells(co *CodeObject) []val.Value {
	nCells := len(co.CellVars)
	nFree := len(co.FreeVars)
	total := nCells + nFree
	if total == 0 {
		return nil
	}
	cells := make([]val.Value, total)
	for i := range nCells {
		cells[i] = val.NewCellVal(val.UnboundVal())
	}
	for j := range nFree {
		cells[nCells+j] = val.NewCellVal(val.UnboundVal())
	}
	return cells
}

func (vm *VM) runNestedCode(co *CodeObject, globals *val.PyDict, locals val.Value, cells []val.Value) val.Value {
	extra := co.NumLocals + max(co.MaxStackSize, len(co.Code)) + 64
	base, nextFrame := vm.nextNestedStackAndFrame(extra)
	savedSP := vm.execCtx.SP
	savedFrameIdx := vm.activeFrameIdx
	vm.unhandledException = val.NoneVal()
	if cells == nil && len(co.CellVars) > 0 {
		cells = vm.makeModuleCells(co)
	}
	res := vm.runFrame(co, base, base+co.NumLocals, nextFrame, cells, globals, locals, vm.stack, nil, nil)
	vm.execCtx.SP = savedSP
	vm.activeFrameIdx = savedFrameIdx
	return res
}

func (vm *VM) currentGlobals() *val.PyDict {
	return vm.frameGlobals(vm.activeFrameIdx)
}

func (vm *VM) currentLocalsVal() val.Value {
	vm.flushActiveFrame()
	if vm.activeCO != nil && vm.activeFrameIdx >= 0 && vm.activeFrameIdx < len(vm.frames) {
		f := &vm.frames[vm.activeFrameIdx]
		if (f.flags&frameFlagHasAux) != 0 && vm.activeFrameIdx < len(vm.frameAux) {
			loc := vm.frameAux[vm.activeFrameIdx].locals
			if !loc.IsNone() && loc.HeaderPtr() != nil {
				return loc
			}
		}
		if co := f.codeObject(); co != nil && co != &vm.rootCO && len(co.VarNames) > 0 {
			frameVal := vm.materializeFrame(vm.activeFrameIdx)
			if frameVal.IsFrame() {
				fr := frameVal.AsFrame()
				if !fr.LocalsProxy.IsNone() && fr.LocalsProxy.HeaderPtr() != nil {
					return fr.LocalsProxy
				}
				proxy := &val.PyLocalsProxy{Frame: fr}
				fr.LocalsProxy = val.NewLocalsProxyVal(proxy)
				return fr.LocalsProxy
			}
		}
	}
	return val.NoneVal()
}

func (vm *VM) runClassBodyWithLocals(co *CodeObject, globals *val.PyDict, namespace val.Value, cells []val.Value) {
	vm.runNestedCode(co, globals, namespace, cells)
	if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
		exc := vm.unhandledException
		vm.unhandledException = val.NoneVal()
		panic(exc)
	}
}

func collectPEP695TypeParams(ns *val.PyDict) []val.Value {
	if ns == nil {
		return nil
	}
	var params []val.Value
	for i := range ns.Entries {
		e := &ns.Entries[i]
		if !e.Active {
			continue
		}
		if e.Key.IsAnyString() && e.Key.AsString() == "__firstlineno__" {
			break
		}
		if e.Value.HeaderPtr() == nil {
			continue
		}
		tp := e.Value.Type()
		if tp == val.TypeVarType || tp == val.ParamSpecType || tp == val.TypeVarTupleType {
			params = append(params, e.Value)
		}
	}
	return params
}

func (vm *VM) buildClass(classBody, nameVal val.Value, origBases []val.Value, kwdsVal val.Value, globals *val.PyDict) val.Value {
	// Step 1: Base Resolution via __mro_entries__ (PEP 560)
	var resolvedBases []val.Value
	hasMROEntries := false
	for _, b := range origBases {
		if !b.IsType() {
			bType := b.Type()
			if mroEntryFn, _, ok := bType.LookupMRO(val.DunderMroEntries); ok {
				hasMROEntries = true
				tupleVal := val.NewTupleVal(origBases...)
				entries := vm.Vectorcall(mroEntryFn, []val.Value{b, tupleVal}, nil)
				if !entries.IsTuple() {
					panic("TypeError: __mro_entries__ must return a tuple")
				}
				resolvedBases = append(resolvedBases, entries.AsTuple().Items...)
				continue
			}
			// Instance-level __mro_entries__ (e.g. assigned on a function
			// object, as typing.NamedTuple does).
			if fnDict := instanceAttrDict(b); fnDict != nil {
				if entryFn, ok := fnDict.Get(val.DunderMroEntries); ok && !entryFn.IsNone() {
					hasMROEntries = true
					entries := vm.Vectorcall(entryFn, []val.Value{val.NewTupleVal(origBases...)}, nil)
					if !entries.IsTuple() {
						panic("TypeError: __mro_entries__ must return a tuple")
					}
					resolvedBases = append(resolvedBases, entries.AsTuple().Items...)
					continue
				}
			}
		}
		resolvedBases = append(resolvedBases, b)
	}

	// Step 2: Determine the Most Derived Metaclass
	var explicitMeta val.Value
	var kwdsDict *val.PyDict
	if kwdsVal.IsDict() {
		kwdsDict = kwdsVal.AsDict()
		if metaV, ok := kwdsDict.Get(nameMetaclass); ok {
			explicitMeta = metaV
			kwdsDict.Delete(nameMetaclass)
		}
	}

	var meta *val.PyType
	var metaCallable val.Value

	if !explicitMeta.IsNone() && explicitMeta.HeaderPtr() != nil {
		if explicitMeta.IsType() {
			meta = explicitMeta.AsType()
		} else {
			metaCallable = explicitMeta
		}
	}

	if meta == nil && metaCallable.HeaderPtr() == nil {
		meta = val.TypeType
	}

	if meta != nil {
		for _, b := range resolvedBases {
			if b.IsType() {
				bMeta := b.AsType().Header.Type
				if bMeta == nil {
					bMeta = val.TypeType
				}
				switch {
				case val.IsSubclass(bMeta, meta):
					meta = bMeta
				case val.IsSubclass(meta, bMeta):
					// meta is already a subclass of bMeta, keep meta
				default:
					panic("TypeError: metaclass conflict: the metaclass of a derived class must be a (non-strict) subclass of the metaclasses of all its bases")
				}
			}
		}
	}

	// Step 3: __prepare__ Hook
	var namespace val.Value
	if meta != nil {
		if prepCallable, ok := vmGetAttrSafe(&vm.execCtx, val.TypeVal(meta), "__prepare__"); ok && !prepCallable.IsNone() && prepCallable.HeaderPtr() != nil {
			prepArgs := []val.Value{nameVal, val.NewTupleVal(resolvedBases...)}
			var prepKWNames []val.Value
			if kwdsDict != nil {
				for _, item := range kwdsDict.Items() {
					prepArgs = append(prepArgs, item.Value)
					prepKWNames = append(prepKWNames, item.Key)
				}
			}
			namespace = vm.Vectorcall(prepCallable, prepArgs, prepKWNames)
			if vm.execCtx.HasException() {
				return val.NoneVal()
			}
		}
	}
	if namespace.IsNone() || namespace.HeaderPtr() == nil {
		namespace = val.NewDictVal(16)
	}

	// Step 4: Class Body Execution & Zero-Arg super() (__class__ Cell)
	var co *CodeObject
	var closure []val.Value
	var closurePtrs []*val.PyCell
	switch {
	case classBody.Kind() == val.KindCode:
		co = AsCodeObject(classBody)
	case classBody.IsFunction():
		fn := classBody.AsFunction()
		co = AsCodeObject(fn.Code)
		closure = fn.Closure
		closurePtrs = fn.CellPtrs
	default:
		panic("TypeError: class body must be code object or function")
	}

	var bodyCells []val.Value
	var classCell val.Value
	classCellIdx := -1

	nCells := len(co.CellVars)
	nFree := len(co.FreeVars)
	if nCells+nFree > 0 {
		bodyCells = make([]val.Value, nCells+nFree)
		for i := range nCells {
			c := val.NewCellVal(val.UnboundVal())
			bodyCells[i] = c
			if co.CellVars[i].StringEquals("__class__") {
				classCell = c
				classCellIdx = i
			}
		}
		for j := range nFree {
			switch {
			case j < len(closurePtrs) && closurePtrs[j] != nil:
				bodyCells[nCells+j] = val.ObjectVal(&closurePtrs[j].Header)
			case j < len(closure) && closure[j].HeaderPtr() != nil:
				bodyCells[nCells+j] = closure[j]
			default:
				bodyCells[nCells+j] = val.NewCellVal(val.UnboundVal())
			}
		}
	}

	if classCellIdx >= 0 {
		if namespace.IsDict() {
			namespace.AsDict().Set(nameClassCell, classCell)
		}
	}

	if globals == nil {
		globals = vm.globals
	}
	if globals != nil {
		if modName, ok := globals.Get(nameDunderName); ok {
			if namespace.IsDict() {
				namespace.AsDict().Set(nameModule, modName)
			} else {
				val.SetItemCtx(&vm.execCtx, namespace, nameModule, modName)
			}
		}
	}
	qualName := co.QualName
	if qualName == "" {
		qualName = co.Name
	}
	vm.runClassBodyWithLocals(co, globals, namespace, bodyCells)

	// PEP 487: __init_subclass__ and __class_getitem__ defined in a class body
	// are implicit classmethods.
	if namespace.IsDict() {
		wrapImplicitClassMethods(namespace.AsDict())
	}

	// PEP 560: __orig_bases__ must be visible to __init_subclass__ (typing.Generic).
	if hasMROEntries && namespace.IsDict() {
		namespace.AsDict().Set(val.DunderOrigBases, val.NewTupleVal(origBases...))
	}

	var pep695Params []val.Value
	if namespace.IsDict() {
		pep695Params = collectPEP695TypeParams(namespace.AsDict())
		if len(pep695Params) > 0 {
			tpTuple := val.NewTupleVal(pep695Params...)
			namespace.AsDict().Set(nameTypeParams, tpTuple)
			namespace.AsDict().Set(nameParameters, tpTuple)
		}
	}

	// Step 5: Class Creation via Metaclass
	createArgs := []val.Value{nameVal, val.NewTupleVal(resolvedBases...), namespace}
	var createKWNames []val.Value
	if kwdsDict != nil {
		for _, item := range kwdsDict.Items() {
			createArgs = append(createArgs, item.Value)
			createKWNames = append(createKWNames, item.Key)
		}
	}

	if metaCallable.HeaderPtr() == nil && meta != nil {
		metaCallable = val.TypeVal(meta)
	}
	newClsVal := vm.Vectorcall(metaCallable, createArgs, createKWNames)
	if newClsVal.IsType() {
		t := newClsVal.AsType()
		installHeapDictDescriptor(t)
		if qualName != "" {
			t.QualName = qualName
		} else if t.QualName == "" {
			t.QualName = t.Name
		}
		if len(pep695Params) > 0 {
			tpTuple := val.NewTupleVal(pep695Params...)
			t.Dict.Set(nameTypeParams, tpTuple)
			t.Dict.Set(nameParameters, tpTuple)
		}
	}

	// Step 6: Bind __class__ Closure Cell
	if classCellIdx >= 0 {
		bodyCells[classCellIdx].AsCell().Value = newClsVal
	}
	if namespace.IsDict() {
		if cc, ok := namespace.AsDict().Get(nameClassCell); ok {
			if cc.IsCell() {
				cc.AsCell().Value = newClsVal
			}
		}
	}

	if newClsVal.IsType() && hasMROEntries {
		newClsVal.AsType().Dict.Set(val.DunderOrigBases, val.NewTupleVal(origBases...))
	}

	return newClsVal
}

func wrapImplicitClassMethods(ns *val.PyDict) {
	for _, name := range []string{"__init_subclass__", "__class_getitem__"} {
		key := val.InternString(name)
		v, ok := ns.Get(key)
		if !ok || v.IsClassMethod() || v.IsStaticMethod() {
			continue
		}
		if v.IsFunction() || v.IsBuiltinFunc() {
			ns.Set(key, val.NewClassMethodVal(v))
		}
	}
}

var typeDictDescriptorOnce sync.Once

func ensureTypeDictDescriptor() {
	typeDictDescriptorOnce.Do(func() {
		if val.TypeType.Dict == nil {
			return
		}
		if _, exists := val.TypeType.Dict.Get(nameDunderDict); !exists {
			getter := val.NewBuiltinFuncVal("type.__dict__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) != 1 || !args[0].IsType() {
					ctx.Raise(val.NewTypeError("descriptor '__dict__' requires a 'type' object"))
					return val.NoneVal()
				}
				tp := args[0].AsType()
				if tp.Dict != nil {
					return val.NewMappingProxyVal(val.ObjectVal(&tp.Dict.Header))
				}
				return val.NewMappingProxyVal(val.NewDictVal(0))
			})
			val.TypeType.Dict.Set(nameDunderDict, val.NewPropertyVal(getter, val.Value{}, val.Value{}))
			val.TypeType.InvalidateVersion()
		}
	})
}

func attrsSlotPtr(obj val.Value) (**val.PyDict, bool) {
	tp := obj.Type()
	switch {
	case obj.IsCInstance():
		ci := obj.AsCInstance()
		return &ci.Dict, true
	case obj.IsModule():
		return &obj.AsModule().Dict, true
	case obj.IsDict() && tp != val.DictType:
		return &obj.AsDict().Attrs, true
	case obj.IsList() && tp != val.ListType:
		return &obj.AsList().Attrs, true
	case obj.IsTuple() && tp != val.TupleType:
		return &obj.AsTuple().Attrs, true
	case obj.IsProperty() && tp != val.PropertyType:
		return &obj.AsProperty().Attrs, true
	default:
		return nil, false
	}
}

func installHeapDictDescriptor(t *val.PyType) {
	if t == nil || t.Dict == nil || t.Flags&val.FlagHeapType == 0 || val.IsSubclass(t, val.TypeType) {
		return
	}
	if _, hasSlots := t.Dict.Get(val.DunderSlots); hasSlots {
		return
	}
	if _, ok := t.Dict.Get(nameDunderDict); ok {
		return
	}
	fget := val.NewBuiltinFuncVal(t.Name+".__dict__.__get__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewAttributeError("'" + t.Name + "' object has no attribute '__dict__'"))
			return val.NoneVal()
		}
		obj := args[0]
		if obj.IsInstance() {
			inst := obj.AsInstance()
			if inst.Header.Type != nil && inst.Header.Type.Flags&val.FlagForbidDynamicAttrs != 0 {
				ctx.Raise(val.NewAttributeError("'" + inst.Header.Type.Name + "' object has no attribute '__dict__'"))
				return val.NoneVal()
			}
			return val.NewInstanceDictProxy(inst)
		}
		if slot, ok := attrsSlotPtr(obj); ok {
			if obj.Type() != nil && obj.Type().Flags&val.FlagForbidDynamicAttrs != 0 {
				ctx.Raise(val.NewAttributeError("'" + obj.Type().Name + "' object has no attribute '__dict__'"))
				return val.NoneVal()
			}
			if *slot == nil {
				*slot = val.NewDictVal(4).AsDict()
			}
			return val.DictVal(*slot)
		}
		ctx.Raise(val.NewAttributeError("'" + t.Name + "' object has no attribute '__dict__'"))
		return val.NoneVal()
	})
	fset := val.NewBuiltinFuncVal(t.Name+".__dict__.__set__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewAttributeError("'" + t.Name + "' object has no attribute '__dict__'"))
			return val.NoneVal()
		}
		obj := args[0]
		if obj.IsInstance() {
			inst := obj.AsInstance()
			if inst.Header.Type != nil && inst.Header.Type.Flags&val.FlagForbidDynamicAttrs != 0 {
				ctx.Raise(val.NewAttributeError("'" + inst.Header.Type.Name + "' object has no attribute '__dict__'"))
				return val.NoneVal()
			}
			val.ReplaceInstanceDict(ctx, inst, args[1])
			return val.NoneVal()
		}
		if slot, ok := attrsSlotPtr(obj); ok {
			if obj.Type() != nil && obj.Type().Flags&val.FlagForbidDynamicAttrs != 0 {
				ctx.Raise(val.NewAttributeError("'" + obj.Type().Name + "' object has no attribute '__dict__'"))
				return val.NoneVal()
			}
			if !args[1].IsDict() {
				ctx.Raise(val.NewTypeError("__dict__ must be set to a dictionary, not a '" + args[1].Type().Name + "'"))
				return val.NoneVal()
			}
			*slot = args[1].AsDict()
			return val.NoneVal()
		}
		ctx.Raise(val.NewAttributeError("'" + t.Name + "' object has no attribute '__dict__'"))
		return val.NoneVal()
	})
	fdel := val.NewBuiltinFuncVal(t.Name+".__dict__.__delete__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		ctx.Raise(val.NewTypeError("cannot delete __dict__"))
		return val.NoneVal()
	})
	t.Dict.Set(nameDunderDict, val.NewPropertyVal(fget, fset, fdel))
	t.InvalidateVersion()
}

// Vectorcall invokes a Python or native callable using a contiguous argument slice and optional keyword names.
func (vm *VM) Vectorcall(callable val.Value, args []val.Value, kwnames []val.Value) (res val.Value) {
	defer func() {
		if r := recover(); r != nil {
			if re, isRT := r.(runtime.Error); isRT {
				panic(re)
			}
			vm.execCtx.Raise(panicToPyException(r))
			res = val.NoneVal()
		}
	}()
	base, _ := vm.nextNestedStackAndFrame(len(args) + 64)
	savedStack := vm.execCtx.Stack
	onAltStack := len(savedStack) > 0 && len(vm.stack) > 0 && &savedStack[0] != &vm.stack[0]
	if onAltStack {
		vm.execCtx.Stack = vm.stack
		defer func() {
			vm.execCtx.Stack = savedStack
		}()
	}
	copy(vm.stack[base:base+len(args)], args)
	return vm.callFromHook(&vm.execCtx, callable, base, len(args), kwnames)
}

// Call invokes a callable with positional arguments.
func (vm *VM) Call(callable val.Value, args ...val.Value) val.Value {
	return vm.Vectorcall(callable, args, nil)
}

// callSimpleFuncFromHook is a lean re-entry path for exact-arity, non-generator,
// non-coroutine, cell-free Python functions invoked from hooks (e.g., list.sort
// key/comparison dunders). It reuses the cached VMCodeCache directly and avoids
// redundant stack/cache/generator/cell checks while preserving full unwind and
// panic-restore invariants.
func (vm *VM) callSimpleFuncFromHook(ctx *val.ExecContext, co *CodeObject, fnGlobals *val.PyDict, argBase, nargs int) val.Value {
	numLocals := max(co.NumLocals, co.NumParams)
	minStack := argBase + max(256, numLocals+max(co.MaxStackSize, len(co.Code))+64)
	stack := ctx.Stack
	wasVMStack := len(stack) > 0 && len(vm.stack) > 0 && &stack[0] == &vm.stack[0]
	if minStack > len(stack) {
		switch {
		case wasVMStack:
			vm.stack = ensureStack(vm.stack, minStack)
			stack = vm.stack
			ctx.Stack = stack
		case minStack <= 1024:
			// Pooled growth for generator/non-VM stacks: acquire an exact
			// tier (64/256/512/1024) and copy. Do not release the old slice
			// here because active caller frames, generators, coroutines,
			// frameAux, or enclosing callSimpleFuncFromHook defers may still
			// hold and restore it. Growth beyond 1024 falls back to ensureStack.
			s, _ := vm.acquireGeneratorStack(minStack)
			copy(s, stack)
			stack = s
			ctx.Stack = stack
		default:
			stack = ensureStack(stack, minStack)
			ctx.Stack = stack
		}
	}
	for i := nargs; i < numLocals; i++ {
		stack[argBase+i] = val.NoneVal()
	}
	spAfterBind := argBase + numLocals

	savedActiveState := vm.activeState
	if savedActiveState != nil {
		vm.flushActiveFrame()
	}
	savedCtxStack := stack
	savedCtxSP := ctx.SP
	savedActiveCO := vm.activeCO
	savedActiveBaseOffset := vm.activeBaseOffset
	savedActiveCells := vm.activeCells
	savedActiveCellPtrs := vm.activeCellPtrs
	savedActiveFrameIdx := vm.activeFrameIdx

	nextFrame := 0
	if savedActiveCO != nil {
		nextFrame = savedActiveFrameIdx + 1
	}
	if nextFrame+4 > len(vm.frames) {
		vm.ensureFrameCapacity(nextFrame + 4)
	}

	st := vm.acquireLoopState()
	defer func() {
		if st.frameIdx > vm.maxFrameIdx {
			vm.maxFrameIdx = st.frameIdx
		}
		if st.stackIsVM {
			hw := st.base + 256
			if st.curCO != nil && st.curCO.NumLocals+st.curCO.MaxStackSize > 256 {
				hw = st.base + st.curCO.NumLocals + st.curCO.MaxStackSize
			}
			if hw > vm.maxSP {
				vm.maxSP = hw
			}
		}
		if wasVMStack {
			vm.execCtx.Stack = vm.stack
		} else {
			vm.execCtx.Stack = savedCtxStack
		}
		vm.execCtx.SP = savedCtxSP
		vm.activeCO = savedActiveCO
		vm.activeBaseOffset = savedActiveBaseOffset
		vm.activeCells = savedActiveCells
		vm.activeCellPtrs = savedActiveCellPtrs
		vm.activeFrameIdx = savedActiveFrameIdx
		vm.activeState = savedActiveState
		vm.releaseLoopState(st)
	}()

	vm.execCtx.Stack = stack
	vm.execCtx.SP = spAfterBind

	st.curCO = co
	st.frameIdx = nextFrame
	st.startFrameIdx = nextFrame
	st.genFrameIdx = -1
	if nextFrame > vm.maxFrameIdx {
		vm.maxFrameIdx = nextFrame
	}
	st.base = argBase
	st.globals = fnGlobals
	st.curLocals = val.NoneVal()
	st.ip = co.EntryIP
	st.sp = spAfterBind
	st.periodicTick = 0
	st.stack = stack
	st.stackIsVM = wasVMStack
	if wasVMStack && minStack > vm.maxSP {
		vm.maxSP = minStack
	}

	cc := vm.fastCalleeCache(co)
	if cc != nil && cc.owner == vm && atomic.LoadInt32(&co.StreamGen) == cc.streamGen {
		st.cache = cc
		st.codePtr = cc.codePtr
		st.codeLen = cc.codeLen
		st.consts = cc.frameConsts(co)
		if cc.tier2Done == 0 {
			maybeOptimizeCodeObject(vm, co, cc)
			if atomic.LoadInt32(&co.StreamGen) != cc.streamGen {
				st.codePtr, st.codeLen = vm.loadWindow(co, cc)
			} else {
				st.codePtr = cc.codePtr
				st.codeLen = cc.codeLen
			}
		}
	} else {
		cc = vm.cacheFor(co)
		st.cache = cc
		st.codePtr, st.codeLen = vm.loadWindow(co, cc)
		st.consts = cc.frameConsts(co)
		if atomic.LoadInt32(&co.IsTier2Optimized) == 0 {
			maybeOptimizeCodeObject(vm, co, cc)
			if atomic.LoadInt32(&co.StreamGen) != cc.streamGen {
				st.codePtr, st.codeLen = vm.loadWindow(co, cc)
			}
		}
	}

	vm.activeCO = co
	vm.activeBaseOffset = argBase
	vm.activeCells = nil
	vm.activeCellPtrs = nil
	vm.activeFrameIdx = nextFrame
	vm.activeState = st
	vm.unhandledException = val.NoneVal()

	res := vm.runLoopWithGlobals(st)
	if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
		exc := vm.unhandledException
		vm.unhandledException = val.NoneVal()
		ctx.Raise(exc)
		return val.NoneVal()
	}
	return res
}

// callFromHook executes a callable whose arguments are already placed on vm.stack[argBase : argBase+nargs].
func (vm *VM) callFromHook(ctx *val.ExecContext, callable val.Value, argBase int, nargs int, kwnames []val.Value) (res val.Value) {
	defer func() {
		if r := recover(); r != nil {
			if re, isRT := r.(runtime.Error); isRT {
				panic(re)
			}
			ctx.Raise(panicToPyException(r))
			res = val.NoneVal()
		}
	}()
	switch callable.Kind() {
	case val.KindBuiltinFunc:
		savedSP := ctx.SP
		ctx.SP = argBase + nargs
		res := callable.AsBuiltinFunc().Fn(ctx, callable, ctx.Stack[argBase:argBase+nargs], kwnames)
		ctx.SP = savedSP
		return res

	case val.KindFunction:
		fn := callable.AsFunction()
		co := AsCodeObject(fn.Code)
		fnGlobals := fn.Globals
		if fnGlobals == nil {
			fnGlobals = vm.globals
		}
		if co.IsGenerator {
			return vm.instantiateGenerator(co, callable, fn.Defaults, fn.KwDefaults, ctx.Stack, argBase, nargs, kwnames, fnGlobals, false)
		}
		if co.IsCoroutine {
			return vm.instantiateCoroutine(co, callable, fn.Defaults, fn.KwDefaults, ctx.Stack, argBase, nargs, kwnames, fnGlobals, false)
		}
		if co.IsAsyncGenerator {
			return vm.instantiateAsyncGenerator(co, callable, fn.Defaults, fn.KwDefaults, ctx.Stack, argBase, nargs, kwnames, fnGlobals)
		}
		if len(kwnames) == 0 && co.SimplePositionalOnly && co.KWOnlyArgCount == 0 &&
			!co.IsGenerator && !co.IsCoroutine && !co.HasCells &&
			nargs == co.PositionalParamCount && len(fn.Defaults) == 0 && fn.KwDefaults == nil {
			return vm.callSimpleFuncFromHook(ctx, co, fnGlobals, argBase, nargs)
		}
		numLocals := max(co.NumLocals, co.NumParams)
		need := argBase + numLocals + co.MaxStackSize + 256
		if need > len(ctx.Stack) {
			if len(ctx.Stack) > 0 && len(vm.stack) > 0 && &ctx.Stack[0] == &vm.stack[0] {
				vm.stack = ensureStack(vm.stack, need)
				ctx.Stack = vm.stack
			} else {
				ctx.Stack = ensureStack(ctx.Stack, need)
			}
		}
		var spAfterBind int
		if len(kwnames) == 0 && co.SimplePositionalOnly && co.KWOnlyArgCount == 0 &&
			!co.IsGenerator && !co.IsCoroutine &&
			nargs == co.PositionalParamCount && len(fn.Defaults) == 0 && fn.KwDefaults == nil {
			for i := nargs; i < numLocals; i++ {
				ctx.Stack[argBase+i] = val.NoneVal()
			}
			spAfterBind = argBase + numLocals
		} else {
			var okBind bool
			spAfterBind, okBind = vm.bindFunctionArgsSafeWithCache(co, fn.Defaults, fn.KwDefaults, ctx.Stack, argBase, nargs, kwnames, nil, -1)
			if !okBind || ctx.HasException() {
				return val.NoneVal()
			}
		}
		savedSP := ctx.SP
		savedFrameIdx := vm.activeFrameIdx
		nextFrame := 0
		if vm.activeCO != nil {
			nextFrame = vm.activeFrameIdx + 1
		}
		vm.ensureFrameCapacity(nextFrame + 4)
		var cells []val.Value
		if co.DirectCaptureCount > 0 {
			copy(ctx.Stack[argBase+co.DirectCaptureBase:], fn.Closure[:co.DirectCaptureCount])
		}
		if len(co.CellVars) != 0 || (len(co.FreeVars) != 0 && co.DirectCaptureCount == 0) {
			cells = vm.setupCalleeCells(co, callable, ctx.Stack, argBase, nargs)
		}
		vm.unhandledException = val.NoneVal()
		res := vm.runFrame(co, argBase, spAfterBind, nextFrame, cells, fnGlobals, val.NoneVal(), ctx.Stack, nil, nil)
		ctx.SP = savedSP
		vm.activeFrameIdx = savedFrameIdx
		if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
			exc := vm.unhandledException
			vm.unhandledException = val.NoneVal()
			ctx.Raise(exc)
			return val.NoneVal()
		}
		return res

	case val.KindCode:
		co := AsCodeObject(callable)
		if co.IsGenerator {
			return vm.instantiateGenerator(co, callable, nil, nil, ctx.Stack, argBase, nargs, kwnames, vm.globals, false)
		}
		if co.IsCoroutine {
			return vm.instantiateCoroutine(co, callable, nil, nil, ctx.Stack, argBase, nargs, kwnames, vm.globals, false)
		}
		if co.IsAsyncGenerator {
			return vm.instantiateAsyncGenerator(co, callable, nil, nil, ctx.Stack, argBase, nargs, kwnames, vm.globals)
		}
		need := argBase + co.NumLocals + co.MaxStackSize + 256
		if need > len(ctx.Stack) {
			if len(ctx.Stack) > 0 && len(vm.stack) > 0 && &ctx.Stack[0] == &vm.stack[0] {
				vm.stack = ensureStack(vm.stack, need)
				ctx.Stack = vm.stack
			} else {
				ctx.Stack = ensureStack(ctx.Stack, need)
			}
		}
		spAfterBind, okBind := vm.bindFunctionArgsSafeWithCache(co, nil, nil, ctx.Stack, argBase, nargs, kwnames, nil, -1)
		if !okBind || ctx.HasException() {
			return val.NoneVal()
		}
		savedSP := ctx.SP
		savedFrameIdx := vm.activeFrameIdx
		nextFrame := 0
		if vm.activeCO != nil {
			nextFrame = vm.activeFrameIdx + 1
		}
		vm.ensureFrameCapacity(nextFrame + 4)
		cells := vm.setupCalleeCells(co, callable, ctx.Stack, argBase, nargs)
		vm.unhandledException = val.NoneVal()
		res := vm.runFrame(co, argBase, spAfterBind, nextFrame, cells, vm.globals, val.NoneVal(), ctx.Stack, nil, nil)
		ctx.SP = savedSP
		vm.activeFrameIdx = savedFrameIdx
		if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
			exc := vm.unhandledException
			vm.unhandledException = val.NoneVal()
			ctx.Raise(exc)
			return val.NoneVal()
		}
		return res

	case val.KindBoundMethod:
		bm := callable.AsBoundMethod()
		if argBase+1+nargs >= len(ctx.Stack) {
			if len(ctx.Stack) > 0 && len(vm.stack) > 0 && &ctx.Stack[0] == &vm.stack[0] {
				vm.stack = ensureStack(vm.stack, argBase+1+nargs+256)
				ctx.Stack = vm.stack
			} else {
				ctx.Stack = ensureStack(ctx.Stack, argBase+1+nargs+256)
			}
		}
		copy(ctx.Stack[argBase+1:argBase+1+nargs], ctx.Stack[argBase:argBase+nargs])
		ctx.Stack[argBase] = bm.Self
		return vm.callFromHook(ctx, bm.Func, argBase, nargs+1, kwnames)

	case val.KindStaticMethod:
		sm := callable.AsStaticMethod()
		return vm.callFromHook(ctx, sm.Callable, argBase, nargs, kwnames)

	default:
		// Instance __call__ is distinct from the type's constructor slot.
		// Builtin types such as partial set Slots.TpCall to build instances
		// and put the instance call in the type dict.
		if callable.IsType() {
			if tpCall := callable.Type().Slots.TpCall; tpCall != nil {
				savedSP := ctx.SP
				ctx.SP = argBase + nargs
				res := tpCall(ctx, callable, ctx.Stack[argBase:argBase+nargs], kwnames)
				ctx.SP = savedSP
				return res
			}
		} else {
			if fn, _, ok := callable.Type().LookupMRO(val.DunderCall); ok && fn.HeaderPtr() != nil && !fn.IsUnbound() {
				// NoBind builtins (e.g. _typing._idfunc as NewType.__call__) must not
				// receive self: f(5) is f.__call__(5), not type(f).__call__(f, 5).
				if fn.IsBuiltinFunc() && fn.AsBuiltinFunc().NoBind {
					return vm.callFromHook(ctx, fn, argBase, nargs, kwnames)
				}
				if fn.Kind() == val.KindMemberDescr {
					bound := fn.Type().Slots.TpDescrGet(ctx, fn, callable, callable.Type())
					if ctx.HasException() {
						return val.NoneVal()
					}
					return vm.callFromHook(ctx, bound, argBase, nargs, kwnames)
				}
				if argBase+1+nargs >= len(ctx.Stack) {
					if len(ctx.Stack) > 0 && len(vm.stack) > 0 && &ctx.Stack[0] == &vm.stack[0] {
						vm.stack = ensureStack(vm.stack, argBase+1+nargs+256)
						ctx.Stack = vm.stack
					} else {
						ctx.Stack = ensureStack(ctx.Stack, argBase+1+nargs+256)
					}
				}
				copy(ctx.Stack[argBase+1:argBase+1+nargs], ctx.Stack[argBase:argBase+nargs])
				ctx.Stack[argBase] = callable
				return vm.callFromHook(ctx, fn, argBase, nargs+1, kwnames)
			}
		}
		vm.flushActiveFrame()
		name := ""
		file := ""
		line := 0
		if vm.activeCO != nil {
			name = vm.activeCO.Name
			file = vm.activeCO.FileName
			if vm.activeFrameIdx >= 0 && vm.activeFrameIdx < len(vm.frames) {
				line = vm.activeCO.LineAt(vm.frames[vm.activeFrameIdx].ip)
			}
		}
		ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("'%s' object is not callable in %s (%s:%d)", callable.Type().Name, name, file, line)))
		return val.NoneVal()
	}
}

func (vm *VM) buildSplitOrCombinedKwDict(extraKeys, extraVals []val.Value, callerCache *VMCodeCache, callerIP int) *val.PyDict {
	n := len(extraKeys)
	if callerCache != nil && callerIP >= 0 && callerIP < len(callerCache.active) {
		var sk *val.SplitDictKeys
		if p := callerCache.callKwSplit.get(callerIP); p != nil {
			sk = *p
		}
		if sk != nil {
			matched := sk.Count == n
			if matched {
				for i := range n {
					if sk.Keys[i] != extraKeys[i] && !val.StringEquals(sk.Keys[i], extraKeys[i]) {
						matched = false
						break
					}
				}
			}
			if matched && !sk.DisableSplit.Load() {
				for i := range n {
					v := extraVals[i]
					val.ClearEphemeral(v)
					val.DetachStringBuf(v)
					if vm.hasTrackedViews {
						markViewEscaped(v)
					}
				}
				return val.NewSplitDict(sk, extraVals, 0)
			}
			// Either DisableSplit is set or keys mismatched at a polymorphic call site:
			// fall back to a combined dict without replacing the cached slot.
		} else {
			if sk = buildSplitDictKeys(extraKeys); sk != nil {
				*callerCache.callKwSplit.ensure(callerIP) = sk
				for i := range n {
					v := extraVals[i]
					val.ClearEphemeral(v)
					val.DetachStringBuf(v)
					if vm.hasTrackedViews {
						markViewEscaped(v)
					}
				}
				return val.NewSplitDict(sk, extraVals, 0)
			}
		}
	}
	var d *val.PyDict
	if n <= 5 {
		d = val.NewSmallDictDirect(0)
	} else {
		d = val.NewDictVal(n).AsDict()
	}
	for i := range n {
		v := extraVals[i]
		val.ClearEphemeral(v)
		val.DetachStringBuf(v)
		if vm.hasTrackedViews {
			markViewEscaped(v)
		}
		d.Set(extraKeys[i], v)
	}
	return d
}

func identifierValuesEqual(a, b val.Value) bool {
	if a == b || val.StringEquals(a, b) {
		return true
	}
	if !a.IsAnyString() || !b.IsAnyString() {
		return false
	}
	as := a.AsString()
	bs := b.AsString()
	if as == bs {
		return true
	}
	na, ok := unicodedata.Normalize("NFKC", as)
	if !ok {
		return false
	}
	nb, ok := unicodedata.Normalize("NFKC", bs)
	return ok && na == nb
}

func paramIsKeywordOnly(co *CodeObject, idx int, paramNames []val.Value) bool {
	if idx < 0 || idx >= len(paramNames) || idx == co.VarArgsIdx || idx == co.VarKWIdx {
		return false
	}
	pn := paramNames[idx]
	if !pn.IsAnyString() {
		return false
	}
	if pn.AsString() != "" && pn.AsString()[0] == '*' {
		return false
	}
	count := 0
	for p := range idx {
		if p == co.VarArgsIdx || p == co.VarKWIdx || !paramNames[p].IsAnyString() {
			continue
		}
		if s := paramNames[p].AsString(); s != "" && s[0] == '*' {
			continue
		}
		count++
	}
	return count >= co.PosParamCount
}

func missingKeywordOnlyPanic(co *CodeObject, name val.Value) {
	panic(fmt.Sprintf("vm: TypeError: %s() missing 1 required keyword-only argument: '%s'", co.Name, name.AsString()))
}

func unexpectedKeywordPanic(co *CodeObject, name string) {
	panic(fmt.Sprintf("vm: TypeError: %s() got an unexpected keyword argument '%s'", co.Name, name))
}

func (vm *VM) bindFunctionArgsWithCache(co *CodeObject, defaults []val.Value, kwDefaults *val.PyDict, stack []val.Value, argBase int, nargs int, kwnames []val.Value, callerCache *VMCodeCache, callerIP int) int {
	numParams := co.NumParams
	if len(kwnames) == 0 && co.SimplePositionalOnly && nargs == co.PositionalParamCount &&
		len(defaults) == 0 && kwDefaults == nil {
		numLocals := max(co.NumLocals, numParams)
		for i := nargs; i < numLocals; i++ {
			stack[argBase+i] = val.NoneVal()
		}
		return argBase + numLocals
	}
	if !co.ParamShapeComputed {
		co.computeParamShape()
	}
	numLocals := max(co.NumLocals, numParams)

	paramNames := co.ParamNames
	varKWIdx := co.VarKWIdx
	varArgsIdx := co.VarArgsIdx
	posParamCount := co.PosParamCount
	kwOnlyCount := co.KWOnlyArgCount

	if len(kwnames) == 0 && kwOnlyCount == 0 && kwDefaults == nil {
		minPos := posParamCount - len(defaults)
		if co.Name != "" && nargs < minPos {
			panic(fmt.Sprintf("vm: TypeError: %s() missing %d required positional argument(s)", co.Name, minPos-nargs))
		}
		if varArgsIdx >= 0 {
			if nargs > posParamCount {
				stack[argBase+varArgsIdx] = val.NewTupleFromSlice(stack[argBase+posParamCount : argBase+nargs])
			} else {
				stack[argBase+varArgsIdx] = val.EmptyTupleVal()
			}
		} else if co.Name != "" && nargs > posParamCount {
			panic(fmt.Sprintf("vm: TypeError: %s() takes %d positional arguments but %d were given", co.Name, posParamCount, nargs))
		}
		if varKWIdx >= 0 {
			if co.VarKWSafe {
				stack[argBase+varKWIdx] = vm.acquireSmallDictFlags(0, val.FlagEphemeralFrameDict)
			} else {
				stack[argBase+varKWIdx] = val.NewDictVal(0)
			}
		}
		if nargs < posParamCount && len(defaults) > 0 {
			defStart := posParamCount - len(defaults)
			for i := nargs; i < posParamCount; i++ {
				if i >= defStart {
					stack[argBase+i] = defaults[i-defStart]
				}
			}
		}
		if varArgsIdx < 0 && numLocals < nargs {
			numLocals = nargs
		}
		return argBase + numLocals
	}

	kwCount := len(kwnames)
	posCount := nargs - kwCount
	if posCount < 0 {
		panic("vm: TypeError: invalid keyword argument count")
	}
	if varArgsIdx < 0 && co.Name != "" && posCount > posParamCount {
		panic(fmt.Sprintf("vm: TypeError: %s() takes %d positional arguments but %d were given", co.Name, posParamCount, posCount))
	}

	// Copy keyword argument values into VM scratch buffer before rearranging in-place.
	copy(vm.kwScratch[:kwCount], stack[argBase+posCount:argBase+nargs])
	// Positionals past the named parameters belong to *args. Take them now:
	// keyword-only parameters sit in the slots those extras occupy.
	posBound := min(posCount, posParamCount)
	var extraBuf [4]val.Value
	var extraPos []val.Value
	if varArgsIdx >= 0 && posCount > posParamCount {
		extraLen := posCount - posParamCount
		if extraLen <= len(extraBuf) {
			extraPos = extraBuf[:extraLen]
		} else {
			extraPos = make([]val.Value, extraLen)
		}
		copy(extraPos, stack[argBase+posParamCount:argBase+posCount])
	}
	useBitmask := numParams <= 64 && len(paramNames) <= 64
	var boundMask uint64
	var kwSet []bool
	if useBitmask {
		if posBound >= 64 {
			boundMask = ^uint64(0)
		} else {
			boundMask = (uint64(1) << posBound) - 1
		}
	} else {
		kwSet = make([]bool, max(numParams, len(paramNames)))
		for i := 0; i < posBound && i < len(kwSet); i++ {
			kwSet[i] = true
		}
	}

	useSplitCache := varKWIdx >= 0 && !co.VarKWSafe && !val.MultiThreadedFlag.Load() &&
		callerCache != nil && callerIP >= 0 && callerIP < len(callerCache.active)
	var extraKeysBuf [16]val.Value
	var extraValsBuf [16]val.Value
	extraCount := 0

	var kwDict *val.PyDict
	for i := range kwCount {
		kwName := kwnames[i]
		kwVal := vm.kwScratch[i]
		foundIdx := -1
		for p := range paramNames {
			if p == varArgsIdx || p == varKWIdx {
				continue
			}
			pn := paramNames[p]
			if (pn.HeaderPtr() == kwName.HeaderPtr() && pn == kwName) || val.StringEquals(pn, kwName) || identifierValuesEqual(pn, kwName) {
				foundIdx = p
				break
			}
		}
		switch {
		case foundIdx >= 0:
			if useBitmask {
				if foundIdx < posBound || (boundMask&(uint64(1)<<foundIdx)) != 0 {
					panic("vm: TypeError: multiple values for argument '" + kwName.AsString() + "'")
				}
				stack[argBase+foundIdx] = kwVal
				boundMask |= uint64(1) << foundIdx
			} else {
				if foundIdx < posBound || kwSet[foundIdx] {
					panic("vm: TypeError: multiple values for argument '" + kwName.AsString() + "'")
				}
				stack[argBase+foundIdx] = kwVal
				kwSet[foundIdx] = true
			}
		case varKWIdx >= 0:
			if useSplitCache && kwDict == nil && extraCount < 16 {
				extraKeysBuf[extraCount] = kwName
				extraValsBuf[extraCount] = kwVal
				extraCount++
			} else {
				if kwDict == nil {
					if co.VarKWSafe {
						kwDict = vm.acquireSmallDictFlags(4, val.FlagEphemeralFrameDict).AsDict()
					} else {
						kwDict = val.NewDictVal(max(4, extraCount+1)).AsDict()
					}
					for k := range extraCount {
						kwDict.Set(extraKeysBuf[k], extraValsBuf[k])
					}
					extraCount = 0
				}
				kwDict.Set(kwName, kwVal)
			}
		default:
			unexpectedKeywordPanic(co, kwName.AsString())
		}
	}

	if varKWIdx >= 0 {
		if kwDict == nil && extraCount > 0 {
			kwDict = vm.buildSplitOrCombinedKwDict(extraKeysBuf[:extraCount], extraValsBuf[:extraCount], callerCache, callerIP)
		}
		if kwDict == nil {
			if co.VarKWSafe {
				stack[argBase+varKWIdx] = vm.acquireSmallDictFlags(0, val.FlagEphemeralFrameDict)
			} else {
				stack[argBase+varKWIdx] = val.NewDictVal(0)
			}
		} else {
			stack[argBase+varKWIdx] = val.DictVal(kwDict)
		}
		if useBitmask {
			if varKWIdx < 64 {
				boundMask |= uint64(1) << varKWIdx
			}
		} else {
			kwSet[varKWIdx] = true
		}
	}

	if varArgsIdx >= 0 {
		if extraPos != nil {
			stack[argBase+varArgsIdx] = val.NewTupleFromSlice(extraPos)
		} else {
			stack[argBase+varArgsIdx] = val.EmptyTupleVal()
		}
		if useBitmask {
			if varArgsIdx < 64 {
				boundMask |= uint64(1) << varArgsIdx
			}
		} else {
			kwSet[varArgsIdx] = true
		}
	}

	defStart := posParamCount - len(defaults)
	if useBitmask {
		var allMask uint64
		if len(paramNames) == 64 {
			allMask = ^uint64(0)
		} else {
			allMask = (uint64(1) << len(paramNames)) - 1
		}
		missing := allMask &^ boundMask
		for missing != 0 {
			i := bits.TrailingZeros64(missing)
			missing &= missing - 1
			if i == varArgsIdx || i == varKWIdx {
				continue
			}
			switch {
			case i >= defStart && i < posParamCount && len(defaults) > 0:
				stack[argBase+i] = defaults[i-defStart]
			case kwDefaults != nil && i < len(paramNames):
				if v, ok := kwDefaults.Get(paramNames[i]); ok {
					stack[argBase+i] = v
				} else if paramIsKeywordOnly(co, i, paramNames) {
					missingKeywordOnlyPanic(co, paramNames[i])
				} else {
					panic("vm: TypeError: missing required argument '" + paramNames[i].AsString() + "' in " + co.Name)
				}
			default:
				if paramIsKeywordOnly(co, i, paramNames) {
					missingKeywordOnlyPanic(co, paramNames[i])
				}
				panic("vm: TypeError: missing required argument '" + paramNames[i].AsString() + "' in " + co.Name)
			}
		}
	} else {
		for i := range paramNames {
			if i == varArgsIdx || i == varKWIdx {
				continue
			}
			if !kwSet[i] {
				switch {
				case i >= defStart && i < posParamCount && len(defaults) > 0:
					stack[argBase+i] = defaults[i-defStart]
				case kwDefaults != nil && i < len(paramNames):
					if v, ok := kwDefaults.Get(paramNames[i]); ok {
						stack[argBase+i] = v
					} else if paramIsKeywordOnly(co, i, paramNames) {
						missingKeywordOnlyPanic(co, paramNames[i])
					} else {
						panic("vm: TypeError: missing required argument '" + paramNames[i].AsString() + "' in " + co.Name)
					}
				default:
					if paramIsKeywordOnly(co, i, paramNames) {
						missingKeywordOnlyPanic(co, paramNames[i])
					}
					panic("vm: TypeError: missing required argument '" + paramNames[i].AsString() + "' in " + co.Name)
				}
			}
		}
	}

	return argBase + numLocals
}

// cellBundle* fuse the closure value slice, cell pointer slice, and exact-count
// PyCell structs into a single heap allocation for functions with 1..4 total
// cell/free slots (replacing N+2 separate allocations without over-allocating
// unused PyCell structs when nFree > 0).
type cellBundle1 struct {
	vals  [1]val.Value
	ptrs  [1]*val.PyCell
	cells [1]val.PyCell
}

type cellBundle1Free1 struct {
	vals  [2]val.Value
	ptrs  [2]*val.PyCell
	cells [1]val.PyCell
}

type cellBundle2 struct {
	vals  [2]val.Value
	ptrs  [2]*val.PyCell
	cells [2]val.PyCell
}

type cellBundle1Free3 struct {
	vals  [4]val.Value
	ptrs  [4]*val.PyCell
	cells [1]val.PyCell
}

type cellBundle2Free2 struct {
	vals  [4]val.Value
	ptrs  [4]*val.PyCell
	cells [2]val.PyCell
}

type cellBundle4 struct {
	vals  [4]val.Value
	ptrs  [4]*val.PyCell
	cells [4]val.PyCell
}

func (vm *VM) setupCalleeCellsWithPool(callee *CodeObject, target val.Value, stack []val.Value, newBase int, argc int, usePool bool) ([]val.Value, []*val.PyCell) {
	nCells := len(callee.CellVars)
	nFree := len(callee.FreeVars)
	if callee.DirectCaptureCount > 0 {
		nFree = 0
	}
	if nCells == 0 && nFree == 0 {
		return nil, nil
	}
	if nCells == 0 && target.IsFunction() {
		fn := target.AsFunction()
		return fn.Closure, fn.CellPtrs
	}
	total := nCells + nFree
	if len(callee.CellParamIndices) != nCells {
		callee.InitCellParamIndices()
	}
	boundLimit := len(callee.ParamNames)
	if !target.IsFunction() && argc < boundLimit {
		boundLimit = argc
	}
	var res []val.Value
	var ptrs []*val.PyCell
	var cells []val.PyCell
	switch {
	case !usePool && total == 1:
		b := &cellBundle1{}
		res = b.vals[:]
		ptrs = b.ptrs[:]
		cells = b.cells[:1]
	case !usePool && total == 2 && nCells == 1:
		b := &cellBundle1Free1{}
		res = b.vals[:]
		ptrs = b.ptrs[:]
		cells = b.cells[:1]
	case !usePool && total == 2:
		b := &cellBundle2{}
		res = b.vals[:]
		ptrs = b.ptrs[:]
		cells = b.cells[:2]
	case !usePool && total <= 4 && nCells == 1:
		b := &cellBundle1Free3{}
		res = b.vals[:total]
		ptrs = b.ptrs[:total]
		cells = b.cells[:1]
	case !usePool && total <= 4 && nCells == 2:
		b := &cellBundle2Free2{}
		res = b.vals[:total]
		ptrs = b.ptrs[:total]
		cells = b.cells[:2]
	case !usePool && total <= 4:
		b := &cellBundle4{}
		res = b.vals[:total]
		ptrs = b.ptrs[:total]
		cells = b.cells[:nCells]
	case usePool:
		res, ptrs = vm.acquireGenCellSlices(total)
		if nCells > 1 {
			cells = make([]val.PyCell, nCells)
		}
	default:
		res = make([]val.Value, total)
		ptrs = make([]*val.PyCell, total)
		if nCells > 1 {
			cells = make([]val.PyCell, nCells)
		}
	}
	if cells != nil {
		for i := range nCells {
			initVal := val.NoneVal()
			if p := callee.CellParamIndices[i]; p >= 0 && p < boundLimit {
				initVal = stack[newBase+p]
			}
			c := &cells[i]
			c.Header = val.ObjectHeader{Kind: val.KindCell, Type: val.CellType}
			c.Value = initVal
			res[i] = val.ObjectVal(&c.Header)
			ptrs[i] = c
		}
	} else {
		for i := range nCells {
			initVal := val.NoneVal()
			if p := callee.CellParamIndices[i]; p >= 0 && p < boundLimit {
				initVal = stack[newBase+p]
			}
			cVal := val.NewCellVal(initVal)
			res[i] = cVal
			ptrs[i] = cVal.AsCell()
		}
	}
	if target.IsFunction() {
		fn := target.AsFunction()
		closure := fn.Closure
		closurePtrs := fn.CellPtrs
		for j := range nFree {
			if j < len(closurePtrs) && closurePtrs[j] != nil {
				ptrs[nCells+j] = closurePtrs[j]
				res[nCells+j] = val.ObjectVal(&closurePtrs[j].Header)
			} else if j < len(closure) {
				res[nCells+j] = closure[j]
				ptrs[nCells+j] = closure[j].AsCell()
			}
		}
	}
	return res, ptrs
}

func (vm *VM) setupCalleeCellsAndPtrs(callee *CodeObject, target val.Value, stack []val.Value, newBase int, argc int) ([]val.Value, []*val.PyCell) {
	return vm.setupCalleeCellsWithPool(callee, target, stack, newBase, argc, false)
}

func (vm *VM) setupCalleeCellsForFn(callee *CodeObject, fn *val.PyFunction, stack []val.Value, newBase int) ([]val.Value, []*val.PyCell) {
	var target val.Value
	if fn != nil {
		target = val.ObjectVal(&fn.Header)
	}
	return vm.setupCalleeCellsWithPool(callee, target, stack, newBase, len(callee.ParamNames), false)
}

func (vm *VM) setupCalleeCells(callee *CodeObject, target val.Value, stack []val.Value, newBase int, argc int) []val.Value {
	cells, ptrs := vm.setupCalleeCellsAndPtrs(callee, target, stack, newBase, argc)
	if len(cells) == 0 && len(ptrs) > 0 {
		out := make([]val.Value, len(ptrs))
		for i, p := range ptrs {
			if p != nil {
				out[i] = val.ObjectVal(&p.Header)
			}
		}
		return out
	}
	return cells
}

// reclaimViewSlot returns the memory view a slot held to the free list, once
// the slot is overwritten. A view that is still referenced somewhere else is
// kept alive.
func (vm *VM) reclaimViewSlot(old, incoming val.Value) {
	if old.Kind() != val.KindMemoryView || old == incoming {
		return
	}
	mv := old.AsMemoryView()
	if mv.Escaped {
		return
	}
	vm.recycleMemoryView(mv)
}

// reusableViewFor returns the memory view that the slot of the store
// instruction right after the slice already holds, when that view is not
// shared with anybody else. Reusing it keeps the slice loop free of
// allocations and of pointer stores the write barrier would have to record.
//
// The instruction after the slice is inspected, so the reuse only happens
// when the slice result is stored into a local slot right away.
func reusableViewFor(codePtr unsafe.Pointer, ip int, locals []val.Value) *val.PyMemoryView {
	next := *(*uint32)(unsafe.Add(codePtr, uintptr(ip+1)*4))
	nextOp := DecodeOpcode(next)
	if nextOp != OP_STORE_FAST && nextOp != OP_STORE_FAST_VIEW {
		return nil
	}
	slot := int(DecodeArgBx(next))
	if slot >= len(locals) {
		return nil
	}
	old := locals[slot]
	if old.Kind() != val.KindMemoryView {
		return nil
	}
	mv := old.AsMemoryView()
	if mv.Escaped {
		return nil
	}
	return mv
}

// viewSlotKey identifies the frame slot that owns a memory view.
func viewSlotKey(frameIdx int, slot int) uint32 {
	return uint32(frameIdx)<<16 | uint32(uint16(slot))
}

// markViewEscaped marks a memory view as shared, so that it is never
// recycled while another reference to it is still live.
func markViewEscaped(v val.Value) {
	if v.Kind() == val.KindMemoryView {
		v.AsMemoryView().Escaped = true
	}
}

// markViewsEscaped marks every memory view in vals as shared.
func markViewsEscaped(vals []val.Value) {
	for i := range vals {
		markViewEscaped(vals[i])
	}
}

// allocMemoryView allocates a fresh memoryview on the Go heap.
//
// Memoryviews used to be handed out from a fixed 1024-entry ring, which
// silently overwrote live views once more than 1024 of them existed. Every
// view is now an ordinary heap object, so all of them stay valid for as long
// as they are referenced.
func (vm *VM) allocMemoryView() *val.PyMemoryView {
	if n := len(vm.mvFree); n > 0 {
		mv := vm.mvFree[n-1]
		vm.mvFree = vm.mvFree[:n-1]
		return mv
	}
	return new(val.PyMemoryView)
}

// recycleMemoryView returns an unreferenced memory view to the per-VM free
// list, so that the next slice can reuse it without allocating.
func (vm *VM) recycleMemoryView(mv *val.PyMemoryView) {
	// The pointer fields are left alone: the slice that reuses the view
	// overwrites all of them, and clearing them here would add a write
	// barrier to every recycled view.
	mv.Suboffsets = nil
	mv.NDim = 0
	mv.Dim0 = 0
	mv.Stride0 = 0
	mv.ItemSize = 0
	mv.ReadOnly = false
	mv.Escaped = false
	mv.OwnerKey = 0
	vm.mvFree = append(vm.mvFree, mv)
}

func (vm *VM) initBuiltins() {
	vm.populateAllBuiltins(vm.builtins)
	if isInstVal, ok := vm.builtins.Get(nameIsInstance); ok {
		vm.builtinIsInstance = isInstVal
	}
	if nextVal, ok := vm.builtins.Get(nameBuiltinNext); ok {
		vm.builtinNext = nextVal
		if nextVal.IsBuiltinFunc() {
			nextVal.AsBuiltinFunc().FastID = val.BuiltinFastNext
		}
	}
	if anyVal, ok := vm.builtins.Get(val.InternString("any")); ok {
		vm.builtinAny = anyVal
		if anyVal.IsBuiltinFunc() {
			anyVal.AsBuiltinFunc().FastID = val.BuiltinFastAny
		}
	}
	if allVal, ok := vm.builtins.Get(val.InternString("all")); ok {
		vm.builtinAll = allVal
		if allVal.IsBuiltinFunc() {
			allVal.AsBuiltinFunc().FastID = val.BuiltinFastAll
		}
	}
	if sumVal, ok := vm.builtins.Get(val.InternString("sum")); ok {
		vm.builtinSum = sumVal
		if sumVal.IsBuiltinFunc() {
			sumVal.AsBuiltinFunc().FastID = val.BuiltinFastSum
		}
	}
	if minVal, ok := vm.builtins.Get(val.InternString("min")); ok {
		vm.builtinMin = minVal
		if minVal.IsBuiltinFunc() {
			minVal.AsBuiltinFunc().FastID = val.BuiltinFastMin
		}
	}
	if maxVal, ok := vm.builtins.Get(val.InternString("max")); ok {
		vm.builtinMax = maxVal
		if maxVal.IsBuiltinFunc() {
			maxVal.AsBuiltinFunc().FastID = val.BuiltinFastMax
		}
	}
	if absVal, ok := vm.builtins.Get(val.InternString("abs")); ok && absVal.IsBuiltinFunc() {
		absVal.AsBuiltinFunc().FastID = val.BuiltinFastAbs
	}
	if ordVal, ok := vm.builtins.Get(val.InternString("ord")); ok && ordVal.IsBuiltinFunc() {
		ordVal.AsBuiltinFunc().FastID = val.BuiltinFastOrd
	}
	if chrVal, ok := vm.builtins.Get(val.InternString("chr")); ok && chrVal.IsBuiltinFunc() {
		chrVal.AsBuiltinFunc().FastID = val.BuiltinFastChr
	}
	if idVal, ok := vm.builtins.Get(val.InternString("id")); ok && idVal.IsBuiltinFunc() {
		idVal.AsBuiltinFunc().FastID = val.BuiltinFastID
	}
	if hasattrVal, ok := vm.builtins.Get(nameHasattr); ok {
		vm.builtinHasattr = hasattrVal
	}
	if getattrVal, ok := vm.builtins.Get(nameGetattr); ok {
		vm.builtinGetattr = getattrVal
	}

	rangeVal := val.TypeVal(val.RangeType)
	vm.builtinRange = rangeVal
	vm.builtins.Set(val.InternString("range"), rangeVal)

	lenVal := val.NewBuiltinFuncVal("len", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "len() takes 1 argument"))
			return val.NoneVal()
		}
		a := args[0]
		// Only the exact built-in containers take the unboxed fast path: a
		// subclass may override __len__, which must be honoured via its SqLen
		// slot (CPython resolves __len__ through the type).
		if a.IsList() && a.Type() == val.ListType {
			return val.Int64Val(int64(len(a.AsList().Items)))
		}
		if a.IsTuple() && a.Type() == val.TupleType {
			return val.Int64Val(int64(len(a.AsTuple().Items)))
		}
		if a.IsDict() && a.Type() == val.DictType {
			return val.Int64Val(int64(a.AsDict().Len()))
		}
		if a.IsAnyString() && a.Type() == val.StrType {
			return val.Int64Val(int64(wtf8StringLen(a.AsString())))
		}
		if a.IsBytes() {
			return val.Int64Val(int64(len(a.AsBytes().Data)))
		}
		if a.IsByteArray() {
			return val.Int64Val(int64(len(a.AsByteArray().Data)))
		}
		if a.IsMemoryView() {
			mv := a.AsMemoryView()
			if mv.NDim > 0 {
				return val.Int64Val(int64(mv.Dim(0)))
			}
			if mv.ItemSize > 1 {
				return val.Int64Val(int64(len(mv.Buf) / mv.ItemSize))
			}
			return val.Int64Val(int64(len(mv.Buf)))
		}
		if sqLen := a.Type().Slots.SqLen; sqLen != nil {
			return val.Int64Val(sqLen(ctx, a))
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "object of type '"+a.Type().Name+"' has no len()"))
		return val.NoneVal()
	})
	lenVal.AsBuiltinFunc().FastID = val.BuiltinFastLen
	lenVal.AsBuiltinFunc().NoBind = true
	vm.builtinLen = lenVal
	vm.builtins.Set(val.InternString("len"), lenVal)
	if vm.strBuildBuf == nil {
		vm.strBuildBuf = make([]byte, 0, 1024)
	}

	vm.builtins.Set(val.InternString("int"), val.TypeVal(val.IntType))
	vm.builtins.Set(val.InternString("float"), val.TypeVal(val.FloatType))
	vm.builtins.Set(val.InternString("str"), val.TypeVal(val.StrType))
	vm.builtins.Set(val.InternString("list"), val.TypeVal(val.ListType))
	vm.builtins.Set(val.InternString("dict"), val.TypeVal(val.DictType))
	vm.builtins.Set(val.InternString("bool"), val.TypeVal(val.BoolType))
	vm.builtins.Set(val.InternString("tuple"), val.TypeVal(val.TupleType))
	vm.builtins.Set(val.InternString("object"), val.TypeVal(val.ObjectType))
	vm.builtins.Set(val.InternString("bytes"), val.TypeVal(val.BytesType))
	vm.builtins.Set(val.InternString("bytearray"), val.TypeVal(val.ByteArrayType))
	vm.builtins.Set(val.InternString("memoryview"), val.TypeVal(val.MemoryViewType))
	vm.builtins.Set(val.InternString("slice"), val.TypeVal(val.SliceType))
	ensureTypeDictDescriptor()
	vm.builtins.Set(val.InternString("type"), val.TypeVal(val.TypeType))
	vm.builtins.Set(val.InternString("classmethod"), val.TypeVal(val.ClassMethodType))
	vm.builtins.Set(val.InternString("staticmethod"), val.TypeVal(val.StaticMethodType))
	vm.builtins.Set(val.InternString("NotImplemented"), val.NotImplementedVal())

	superVal := val.NewBuiltinFuncVal("super", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 2 {
			if !args[0].IsType() {
				ctx.Raise(val.NewException(val.TypeErrorType, "super() argument 1 must be type, not"+args[0].Type().Name))
				return val.NoneVal()
			}
			return val.NewSuperVal(args[0].AsType(), args[1])
		}
		if len(args) == 1 {
			if !args[0].IsType() {
				ctx.Raise(val.NewException(val.TypeErrorType, "super() argument 1 must be type, not"+args[0].Type().Name))
				return val.NoneVal()
			}
			return val.NewSuperVal(args[0].AsType(), val.NoneVal())
		}
		if len(args) == 0 {
			vmInstance := ctx.VM.(*VM)
			co := vmInstance.activeCO
			if co == nil {
				ctx.Raise(val.NewException(val.RuntimeErrorType, "super(): no active code object"))
				return val.NoneVal()
			}
			base := vmInstance.activeBaseOffset
			activeCells := vmInstance.activeCells
			activeCellPtrs := vmInstance.activeCellPtrs
			cellAt := func(idx int) *val.PyCell {
				if idx < 0 {
					return nil
				}
				if idx < len(activeCellPtrs) && activeCellPtrs[idx] != nil {
					return activeCellPtrs[idx]
				}
				if idx < len(activeCells) && activeCells[idx].IsCell() {
					return activeCells[idx].AsCell()
				}
				return nil
			}

			stack := ctx.Stack
			if len(stack) == 0 {
				stack = vmInstance.stack
			}
			if base >= len(stack) {
				ctx.Raise(val.NewException(val.RuntimeErrorType, "super(): no arguments"))
				return val.NoneVal()
			}
			self := stack[base]
			if self.IsNone() && self.HeaderPtr() == nil {
				ctx.Raise(val.NewException(val.RuntimeErrorType, "super(): no arguments"))
				return val.NoneVal()
			}

			var thisClass *val.PyType
			found := false
			if c := cellAt(int(co.ClassCellIdx)); c != nil && !c.Value.IsUnbound() && c.Value.IsType() {
				thisClass = c.Value.AsType()
				found = true
			}

			if !found {
				for i, fv := range co.FreeVars {
					if fv.StringEquals("__class__") {
						if c := cellAt(len(co.CellVars) + i); c != nil && !c.Value.IsUnbound() && c.Value.IsType() {
							thisClass = c.Value.AsType()
							found = true
							break
						}
					}
				}
			}
			if !found {
				for i, cv := range co.CellVars {
					if cv.StringEquals("__class__") {
						if c := cellAt(i); c != nil && !c.Value.IsUnbound() && c.Value.IsType() {
							thisClass = c.Value.AsType()
							found = true
							break
						}
					}
				}
			}

			if !found || thisClass == nil {
				ctx.Raise(val.NewException(val.RuntimeErrorType, "super(): __class__ cell not found"))
				return val.NoneVal()
			}

			return val.NewSuperVal(thisClass, self)
		}
		ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("super() takes at most 2 arguments (%d given)", len(args))))
		return val.NoneVal()
	})
	superVal.AsBuiltinFunc().FastID = val.BuiltinFastSuper
	vm.builtinSuper = superVal
	vm.builtins.Set(val.InternString("super"), superVal)

	vm.builtins.Set(val.InternString("__build_class__"), val.NewBuiltinFuncVal("__build_class__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "__build_class__: not enough arguments"))
			return val.NoneVal()
		}
		classBody := args[0]
		nameVal := args[1]
		var bases []val.Value
		var kwdsDict *val.PyDict
		if len(kwnames) > 0 {
			kwdsDict = val.NewDictVal(len(kwnames)).AsDict()
			kwStart := len(args) - len(kwnames)
			if kwStart > 2 {
				bases = args[2:kwStart]
			}
			for i, kn := range kwnames {
				kwdsDict.Set(kn, args[kwStart+i])
			}
		} else if len(args) > 2 {
			bases = args[2:]
		}
		vmInstance := ctx.VM.(*VM)
		return vmInstance.buildClass(classBody, nameVal, bases, val.DictVal(kwdsDict), vmInstance.globals)
	}))

	vm.builtins.Set(val.InternString("__build_lazy_import__"), val.NewBuiltinFuncVal("__build_lazy_import__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 3 {
			ctx.Raise(val.NewException(val.TypeErrorType, "__build_lazy_import__ requires 3 arguments"))
			return val.NoneVal()
		}
		modName := args[0].AsString()
		symName := args[1].AsString()
		level := int(args[2].AsInt64())
		pkgName := ""
		if ctx != nil && ctx.VM != nil {
			vmInstance := ctx.VM.(*VM)
			activeGlobals := vmInstance.currentGlobals()
			if activeGlobals != nil {
				if v, ok := activeGlobals.Get(namePackage); ok && v.IsAnyString() {
					pkgName = v.AsString()
				} else if v, ok := activeGlobals.Get(nameDunderName); ok && v.IsAnyString() {
					pkgName = v.AsString()
				}
			}
		}
		return val.NewLazyImportVal(modName, symName, level, pkgName)
	}))

	vm.builtins.Set(val.InternString("dir"), val.NewBuiltinFuncVal("dir", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			vmInstance := ctx.VM.(*VM)
			namesMap := make(map[string]bool)
			co := vmInstance.activeCO
			if co != nil && (co.Flags&CO_OPTIMIZED) == 0 {
				var mapping *val.PyDict
				if vmInstance.activeState != nil {
					if curLocals := vmInstance.activeState.curLocals; curLocals.IsDict() {
						mapping = curLocals.AsDict()
					}
				}
				if mapping == nil {
					if vmInstance.activeFrameIdx >= 0 && vmInstance.activeFrameIdx < len(vmInstance.frames) {
						fVal := vmInstance.materializeFrame(vmInstance.activeFrameIdx)
						if fVal.IsFrame() {
							mapping = fVal.AsFrame().Globals
						}
					}
				}
				if mapping == nil {
					mapping = vmInstance.globals
				}
				if mapping != nil {
					for _, e := range mapping.Entries {
						if e.Active && e.Key.IsAnyString() {
							namesMap[e.Key.AsString()] = true
						}
					}
				}
			} else if co != nil {
				for _, p := range co.ParamNames {
					namesMap[p.AsString()] = true
				}
				for _, c := range co.CellVars {
					namesMap[c.AsString()] = true
				}
				for _, f := range co.FreeVars {
					namesMap[f.AsString()] = true
				}
			}
			var sortedNames []string
			for k := range namesMap {
				sortedNames = append(sortedNames, k)
			}
			sort.Strings(sortedNames)
			var listItems []val.Value
			for _, k := range sortedNames {
				listItems = append(listItems, val.InternString(k))
			}
			return val.NewListVal(listItems...)
		}

		obj := args[0]
		tp := obj.Type()
		if dirFn, owner, ok := tp.LookupMRO(val.DunderDir); ok && owner != val.ObjectType {
			res := ctx.Invoke1(dirFn, obj)
			if res.IsList() {
				items := append([]val.Value(nil), res.AsList().Items...)
				sort.SliceStable(items, func(i, j int) bool {
					return items[i].IsAnyString() && items[j].IsAnyString() && items[i].AsString() < items[j].AsString()
				})
				return val.NewListVal(items...)
			}
			return res
		}

		namesMap := make(map[string]bool)
		// For a class object, tp is its metaclass. CPython's dir(cls) is exactly
		// the union of the class MRO's __dict__s, so metaclass-only attributes
		// (mro, __subclasses__, __call__, ...) must not leak in. The obj.IsType()
		// arm below adds the class MRO; non-class objects still use tp.MRO.
		if !obj.IsType() {
			for _, base := range tp.MRO {
				if base.Dict != nil {
					for _, item := range base.Dict.Items() {
						if item.Key.IsAnyString() {
							namesMap[item.Key.AsString()] = true
						}
					}
				}
			}
		}
		switch {
		case obj.IsInstance():
			inst := obj.AsInstance()
			for cur := inst.Shape; cur != nil; cur = cur.Parent {
				if cur.AttrName.IsAnyString() && cur.AttrName.AsString() != "" {
					namesMap[cur.AttrName.AsString()] = true
				}
			}
		case obj.IsType():
			t := obj.AsType()
			for _, base := range t.MRO {
				if base.Dict != nil {
					for _, item := range base.Dict.Items() {
						if item.Key.IsAnyString() {
							namesMap[item.Key.AsString()] = true
						}
					}
				}
			}
		case obj.IsModule():
			mod := obj.AsModule()
			if modDirFn, ok := mod.Dict.Get(val.DunderDir); ok && !modDirFn.IsNone() && !modDirFn.IsUnbound() {
				res := ctx.Invoke0(modDirFn)
				items := val.ExtractIterableItems(ctx, res)
				sort.SliceStable(items, func(i, j int) bool {
					return items[i].IsAnyString() && items[j].IsAnyString() && items[i].AsString() < items[j].AsString()
				})
				return val.NewListVal(items...)
			}
			if mod.Dict != nil {
				for _, item := range mod.Dict.Items() {
					if item.Key.IsAnyString() {
						namesMap[item.Key.AsString()] = true
					}
				}
			}
		}
		var sortedNames []string
		for k := range namesMap {
			sortedNames = append(sortedNames, k)
		}
		sort.Strings(sortedNames)
		var listItems []val.Value
		for _, k := range sortedNames {
			listItems = append(listItems, val.InternString(k))
		}
		return val.NewListVal(listItems...)
	}))

	vm.builtins.Set(val.InternString("locals"), val.NewBuiltinFuncVal("locals", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		vmInstance := ctx.VM.(*VM)
		frameIdx := vmInstance.activeFrameIdx
		if frameIdx < 0 || frameIdx >= len(vmInstance.frames) {
			return val.DictVal(vmInstance.globals)
		}
		// If the active frame has an explicit locals mapping (e.g. class body or
		// exec(code, globals, locals)), return that mapping directly.
		if vmInstance.activeState != nil {
			if curLocals := vmInstance.activeState.curLocals; !curLocals.IsNone() && curLocals.HeaderPtr() != nil {
				return curLocals
			}
		}
		fVal := vmInstance.materializeFrame(frameIdx)
		if fVal.IsFrame() {
			f := fVal.AsFrame()
			// At module scope (non-optimized frame without separate locals),
			// Python's locals() IS globals() so bindings such as `from x import *`
			// are visible via locals().
			if co := AsCodeObject(f.CO); co != nil && (co.Flags&CO_OPTIMIZED) == 0 {
				return val.DictVal(f.Globals)
			}
			// In optimized function scopes, PEP 667 specifies that locals()
			// returns a fresh dict snapshot (while frame.f_locals returns the
			// live FrameLocalsProxy).
			return val.SnapshotFrameLocals(f)
		}
		return val.DictVal(vmInstance.globals)
	}))

	vm.builtins.Set(val.InternString("globals"), val.NewBuiltinFuncVal("globals", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		vmInstance := ctx.VM.(*VM)
		return val.DictVal(vmInstance.currentGlobals())
	}))

	vm.builtins.Set(val.InternString("open"), val.NewBuiltinFuncVal("open", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(kwnames) == 0 && len(args) == 2 && args[0].IsAnyString() && args[1].IsAnyString() {
			return openFileBuiltinCtx(ctx, args[0].AsString(), args[1].AsString())
		}
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			if v, ok := kwArg(args, kwnames, "file"); ok {
				pa = []val.Value{v}
			} else {
				ctx.Raise(val.NewException(val.TypeErrorType, "open() missing required argument 'file' (pos 1)"))
				return val.NoneVal()
			}
		}
		var fileVal val.Value
		if pa[0].IsInt64() {
			fileVal = pa[0]
		} else {
			file := pathArg(ctx, pa[0])
			if ctx.HasException() {
				return val.NoneVal()
			}
			fileVal = val.NewStringVal(file)
		}
		mode := "r"
		if len(pa) >= 2 && pa[1].IsAnyString() {
			mode = pa[1].AsString()
		} else if v, ok := kwArg(args, kwnames, "mode"); ok && v.IsAnyString() {
			mode = v.AsString()
		}
		var newlineVal = val.NoneVal()
		hasNewline := false
		if len(pa) >= 6 {
			newlineVal, hasNewline = pa[5], true
		} else if v, ok := kwArg(args, kwnames, "newline"); ok {
			newlineVal, hasNewline = v, true
		}
		openerVal := val.NoneVal()
		if len(pa) >= 8 {
			openerVal = pa[7]
		} else if v, ok := kwArg(args, kwnames, "opener"); ok {
			openerVal = v
		}
		var encVal = val.NoneVal()
		hasEnc := false
		if len(pa) >= 4 {
			encVal, hasEnc = pa[3], true
		} else if v, ok := kwArg(args, kwnames, "encoding"); ok {
			encVal, hasEnc = v, true
		}
		var errsVal = val.NoneVal()
		hasErrs := false
		if len(pa) >= 5 {
			errsVal, hasErrs = pa[4], true
		} else if v, ok := kwArg(args, kwnames, "errors"); ok {
			errsVal, hasErrs = v, true
		}
		keepFD := false
		if len(pa) >= 7 {
			keepFD = !pa[6].IsTruthy()
		} else if v, ok := kwArg(args, kwnames, "closefd"); ok {
			keepFD = !v.IsTruthy()
		}
		return openFileBuiltinValCtxEx(ctx, fileVal, mode, newlineVal, hasNewline, openerVal, encVal, hasEnc, errsVal, hasErrs, keepFD)
	}))

	// Built-in exception types
	vm.builtins.Set(val.InternString("BaseException"), val.TypeVal(val.BaseExceptionType))
	vm.builtins.Set(val.InternString("Exception"), val.TypeVal(val.ExceptionType))
	vm.builtins.Set(val.InternString("TypeError"), val.TypeVal(val.TypeErrorType))
	vm.builtins.Set(val.InternString("ValueError"), val.TypeVal(val.ValueErrorType))
	vm.builtins.Set(val.InternString("KeyError"), val.TypeVal(val.KeyErrorType))
	vm.builtins.Set(val.InternString("IndexError"), val.TypeVal(val.IndexErrorType))
	vm.builtins.Set(val.InternString("ZeroDivisionError"), val.TypeVal(val.ZeroDivisionErrorType))
	vm.builtins.Set(val.InternString("NameError"), val.TypeVal(val.NameErrorType))
	vm.builtins.Set(val.InternString("AttributeError"), val.TypeVal(val.AttributeErrorType))
	vm.builtins.Set(val.InternString("RuntimeError"), val.TypeVal(val.RuntimeErrorType))
	vm.builtins.Set(val.InternString("StopIteration"), val.TypeVal(val.StopIterationType))
	vm.builtins.Set(val.InternString("StopAsyncIteration"), val.TypeVal(val.StopAsyncIterationType))
	vm.builtins.Set(val.InternString("GeneratorExit"), val.TypeVal(val.GeneratorExitType))
	vm.builtins.Set(val.InternString("BufferError"), val.TypeVal(val.BufferErrorType))
	vm.builtins.Set(val.InternString("ReferenceError"), val.TypeVal(val.ReferenceErrorType))
	vm.builtins.Set(val.InternString("AssertionError"), val.TypeVal(val.AssertionErrorType))
	vm.builtins.Set(val.InternString("BaseExceptionGroup"), val.TypeVal(val.BaseExceptionGroupType))
	vm.builtins.Set(val.InternString("ExceptionGroup"), val.TypeVal(val.ExceptionGroupType))
	vm.builtins.Set(val.InternString("TypeVar"), val.NewBuiltinFuncVal("TypeVar", builtinTypeVarCall))
	vm.builtins.Set(val.InternString("TypeVarTuple"), val.TypeVal(val.TypeVarTupleType))
	vm.builtins.Set(val.InternString("ParamSpec"), val.TypeVal(val.ParamSpecType))
	vm.builtins.Set(val.InternString("TypeAliasType"), val.TypeVal(val.TypeAliasTypeType))

	vm.builtins.Set(val.InternString("go"), val.NewBuiltinFuncVal("go", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "go() takes at least 1 argument"))
			return val.NoneVal()
		}
		fn := args[0]
		var taskArgs []val.Value
		if len(args) > 1 {
			taskArgs = make([]val.Value, len(args)-1)
			copy(taskArgs, args[1:])
		}
		var eng *Engine
		var globals *val.PyDict
		var builtins *val.PyDict

		if ctx != nil && ctx.VM != nil {
			activeVM := ctx.VM.(*VM)
			eng = activeVM.engine
			globals = activeVM.globals
			builtins = activeVM.builtins
		}
		if eng == nil {
			eng = DefaultEngine()
		}
		if globals == nil {
			globals = val.NewDictVal(16).AsDict()
		}
		if builtins == nil {
			builtins = eng.builtins
		}
		val.SetMultiThreaded(true)

		go func() {
			workerVM := eng.AcquireVM()
			defer eng.ReleaseVM(workerVM)
			workerVM.globals = globals
			workerVM.builtins = builtins
			defer func() {
				_ = recover()
			}()
			workerVM.Vectorcall(fn, taskArgs, nil)
		}()

		return val.NoneVal()
	}))

	vm.builtins.Set(val.InternString("chan"), val.NewBuiltinFuncVal("chan", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		capacity := 0
		if len(args) > 0 && args[0].IsInt64() {
			capacity = max(int(args[0].AsInt64()), 0)
		}
		return val.NewChanVal(capacity)
	}))
}

func (vm *VM) acquireGenerator(name string, codeVal val.Value, stack []val.Value, poolCls uint8, globals *val.PyDict, ephemeral bool) (*val.PyGenerator, val.Value) {
	var flags uint8
	if ephemeral {
		flags = val.FlagEphemeralGen
	}
	if len(vm.genFreeList) > 0 {
		n := len(vm.genFreeList) - 1
		gen := vm.genFreeList[n]
		vm.genFreeList[n] = nil
		vm.genFreeList = vm.genFreeList[:n]
		gen.Header = val.ObjectHeader{Kind: val.KindGenerator, Flags: flags, Type: val.GeneratorType}
		gen.Name = name
		gen.Code = codeVal
		gen.State = val.GenCreated
		gen.Stack = stack
		gen.SP = 0
		gen.Base = 0
		gen.IP = 0
		gen.MaxSP = 0
		gen.PoolClass = poolCls
		gen.OwnCells = false
		gen.Cells = nil
		gen.CellPtrs = nil
		gen.Globals = globals
		gen.YieldVal = val.NoneVal()
		gen.RetVal = val.NoneVal()
		gen.LastSent = val.NoneVal()
		gen.YieldFrom = val.Value{}
		gen.SubGen = nil
		gen.LeafGen = nil
		gen.LeafReuseGen = 0
		gen.ReuseGen++
		return gen, val.ObjectVal(&gen.Header)
	}
	genVal := val.NewGeneratorWithStack(name, codeVal, stack, poolCls, nil, globals)
	gen := genVal.AsGenerator()
	gen.Header.Flags = flags
	return gen, genVal
}

func (vm *VM) releaseGenerator(gen *val.PyGenerator) {
	if gen == nil || (gen.Header.Flags&val.FlagEphemeralGen) == 0 || val.MultiThreadedFlag.Load() {
		return
	}
	vm.releaseGeneratorStack(gen)
	gen.Header.Flags &^= val.FlagEphemeralGen
	gen.Name = ""
	gen.Code = val.Value{}
	gen.State = val.GenClosed
	gen.SP = 0
	gen.Base = 0
	gen.IP = 0
	gen.MaxSP = 0
	gen.OwnCells = false
	gen.Cells = nil
	gen.CellPtrs = nil
	gen.Globals = nil
	gen.YieldVal = val.Value{}
	gen.RetVal = val.Value{}
	gen.LastSent = val.Value{}
	gen.YieldFrom = val.Value{}
	gen.SubGen = nil
	gen.LeafGen = nil
	gen.LeafReuseGen = 0
	if len(vm.genFreeList) < 128 {
		vm.genFreeList = append(vm.genFreeList, gen)
	}
}

func (vm *VM) acquireSuper(thisClass *val.PyType, self val.Value, ephemeral bool) val.Value {
	if ephemeral && !val.MultiThreadedFlag.Load() && len(vm.superFreeList) > 0 {
		n := len(vm.superFreeList) - 1
		sup := vm.superFreeList[n]
		vm.superFreeList[n] = nil
		vm.superFreeList = vm.superFreeList[:n]
		sup.Header = val.ObjectHeader{Kind: val.KindSuper, Flags: val.FlagEphemeralSuper, Type: val.SuperType}
		sup.ThisClass = thisClass
		sup.Self = self
		return val.ObjectVal(&sup.Header)
	}
	v := val.NewSuperVal(thisClass, self)
	if ephemeral && !val.MultiThreadedFlag.Load() {
		v.HeaderPtr().Flags |= val.FlagEphemeralSuper
	}
	return v
}

//go:noinline
func (vm *VM) releaseSuper(sup *val.PySuper) {
	if sup == nil || (sup.Header.Flags&val.FlagEphemeralSuper) == 0 || val.MultiThreadedFlag.Load() {
		return
	}
	sup.Header.Flags &^= val.FlagEphemeralSuper
	sup.ThisClass = nil
	sup.Self = val.Value{}
	if len(vm.superFreeList) < 64 {
		vm.superFreeList = append(vm.superFreeList, sup)
	}
}

func (vm *VM) acquireSmallDict(capacity int, ephemeral bool) val.Value {
	var flags uint8
	if ephemeral {
		flags = val.FlagEphemeralDict
	}
	return vm.acquireSmallDictFlags(capacity, flags)
}

func (vm *VM) acquireSmallDictFlags(capacity int, flags uint8) val.Value {
	if !val.MultiThreadedFlag.Load() {
		if capacity <= 5 {
			if n := len(vm.dictFreeList); n > 0 {
				d := vm.dictFreeList[n-1]
				vm.dictFreeList[n-1] = nil
				vm.dictFreeList = vm.dictFreeList[:n-1]
				d.Header = val.ObjectHeader{Kind: val.KindDict, Flags: flags, Type: val.DictType}
				if capacity > 0 {
					d.InitSmallInlineTable()
				}
				return val.DictVal(d)
			}
			v := val.NewDictVal(capacity)
			if flags != 0 {
				v.HeaderPtr().Flags |= flags
			}
			return v
		}
		if capacity <= 20 {
			if capacity <= 10 {
				if n := len(vm.dict16FreeList); n > 0 {
					d := vm.dict16FreeList[n-1]
					vm.dict16FreeList[n-1] = nil
					vm.dict16FreeList = vm.dict16FreeList[:n-1]
					d.Header = val.ObjectHeader{Kind: val.KindDict, Flags: flags, Type: val.DictType}
					d.InitDict16Table()
					return val.DictVal(d)
				}
			} else if n := len(vm.dict32FreeList); n > 0 {
				d := vm.dict32FreeList[n-1]
				vm.dict32FreeList[n-1] = nil
				vm.dict32FreeList = vm.dict32FreeList[:n-1]
				d.Header = val.ObjectHeader{Kind: val.KindDict, Flags: flags, Type: val.DictType}
				d.InitDict32Table()
				return val.DictVal(d)
			}
			if n := len(vm.mediumDictFreeList); n > 0 {
				d := vm.mediumDictFreeList[n-1]
				vm.mediumDictFreeList[n-1] = nil
				vm.mediumDictFreeList = vm.mediumDictFreeList[:n-1]
				d.Header = val.ObjectHeader{Kind: val.KindDict, Flags: flags, Type: val.DictType}
				d.InitMediumTable()
				return val.DictVal(d)
			}
			v := val.NewDictVal(capacity)
			if flags != 0 {
				v.HeaderPtr().Flags |= flags
			}
			return v
		}
	}
	return val.NewDictVal(capacity)
}

func (vm *VM) releaseSmallDict(d *val.PyDict) {
	vm.releaseSmallDictFlag(d, val.FlagEphemeralDict)
}

func (vm *VM) releaseSmallDictFlag(d *val.PyDict, flag uint8) {
	if d == nil || (d.Header.Flags&flag) == 0 || val.MultiThreadedFlag.Load() {
		return
	}
	if d.IsShared() || d.Live != nil || d.Attrs != nil || d.IsSplit() || d.Header.Type != val.DictType {
		d.Header.Flags &^= val.FlagEphemeralDict | val.FlagEphemeralFrameDict
		return
	}
	switch {
	case d.IsSmallInline():
		d.ResetForPool()
		if len(vm.dictFreeList) < 128 {
			vm.dictFreeList = append(vm.dictFreeList, d)
		}
	case d.IsDict16Poolable():
		d.ResetDict16ForPool()
		if len(vm.dict16FreeList) < 64 {
			vm.dict16FreeList = append(vm.dict16FreeList, d)
		}
	case d.IsDict32Poolable():
		d.ResetDict32ForPool()
		if len(vm.dict32FreeList) < 64 {
			vm.dict32FreeList = append(vm.dict32FreeList, d)
		}
	case d.IsMediumPoolable():
		d.ResetMediumForPool()
		if len(vm.mediumDictFreeList) < 64 {
			vm.mediumDictFreeList = append(vm.mediumDictFreeList, d)
		}
	default:
		d.Header.Flags &^= val.FlagEphemeralDict | val.FlagEphemeralFrameDict
	}
}

//go:noinline
func (vm *VM) releaseSmallDictVal(v val.Value) {
	if v.IsDict() {
		vm.releaseSmallDictFlag(v.AsDict(), val.FlagEphemeralDict)
	}
}

//go:noinline
func (vm *VM) releaseFrameSmallDictVal(v val.Value) {
	if v.IsDict() {
		vm.releaseSmallDictFlag(v.AsDict(), val.FlagEphemeralFrameDict)
	}
}

func (vm *VM) instantiateGenerator(co *CodeObject, callable val.Value, defaults []val.Value, kwDefaults *val.PyDict, callerStack []val.Value, argBase int, nargs int, kwnames []val.Value, globals *val.PyDict, ephemeral bool) val.Value {
	// Size from frame requirements; nested callSimpleFuncFromHook growth for
	// non-VM stacks uses pooled 64/256/512/1024 tiers (see callSimpleFuncFromHook)
	// to avoid ensureStack make() churn without over-allocating tiny generators.
	need := max(64, co.NumLocals+co.MaxStackSize+16)
	if hint := int(co.GenStackHint.Load()); hint > need {
		need = hint
	}
	genStack, poolCls := vm.acquireGeneratorStack(need)
	var codeVal val.Value
	if callable.IsFunction() {
		codeVal = callable.AsFunction().Code
	} else {
		codeVal = callable
	}
	gen, genVal := vm.acquireGenerator(co.Name, codeVal, genStack, poolCls, globals, ephemeral)
	spAfterBind, okBind := vm.bindFunctionArgsToSliceSafe(co, defaults, kwDefaults, gen.Stack, callerStack[argBase:argBase+nargs], kwnames)
	if !okBind || vm.execCtx.HasException() {
		vm.releaseGeneratorStack(gen)
		return val.NoneVal()
	}
	gen.SP = spAfterBind
	if co.DirectCaptureCount > 0 && callable.IsFunction() {
		copy(gen.Stack[co.DirectCaptureBase:], callable.AsFunction().Closure[:co.DirectCaptureCount])
	}
	if len(co.CellVars) > 0 || (len(co.FreeVars) > 0 && co.DirectCaptureCount == 0) {
		gen.Cells, gen.CellPtrs = vm.setupCalleeCellsWithPool(co, callable, gen.Stack, 0, nargs, true)
		if len(co.CellVars) > 0 || !callable.IsFunction() {
			gen.OwnCells = true
		}
	}
	if vm.genResumeHook != nil {
		gen.ResumeHook = vm.genResumeHook
	} else {
		gen.ResumeHook = vm.resumeGenerator
	}
	if vm.genReleaseHook != nil {
		gen.ReleaseHook = vm.genReleaseHook
	} else {
		gen.ReleaseHook = vm.releaseGeneratorStack
	}
	if vm.genCloseHook != nil {
		gen.CloseHook = vm.genCloseHook
	} else {
		gen.CloseHook = vm.closeGenerator
	}
	if vm.genRunningHook != nil {
		gen.IsRunningHook = vm.genRunningHook
	} else {
		gen.IsRunningHook = vm.isGeneratorRunning
	}
	return genVal
}

func (vm *VM) acquireCoroutine(name string, codeVal val.Value, stack []val.Value, poolCls uint8, globals *val.PyDict, ephemeral bool) (*val.PyCoroutine, val.Value) {
	var flags uint8
	if ephemeral {
		flags = val.FlagEphemeralCoro
	}
	if len(vm.coroFreeList) > 0 {
		n := len(vm.coroFreeList) - 1
		coro := vm.coroFreeList[n]
		vm.coroFreeList[n] = nil
		vm.coroFreeList = vm.coroFreeList[:n]
		coro.Header = val.ObjectHeader{Kind: val.KindCoroutine, Flags: flags, Type: val.CoroutineType}
		coro.Name = name
		coro.Code = codeVal
		coro.State = val.CoroCreated
		coro.Stack = stack
		coro.SP = 0
		coro.Base = 0
		coro.IP = 0
		coro.MaxSP = 0
		coro.PoolClass = poolCls
		coro.OwnCells = false
		coro.Cells = nil
		coro.CellPtrs = nil
		coro.Globals = globals
		coro.YieldVal = val.NoneVal()
		coro.RetVal = val.NoneVal()
		coro.LastSent = val.NoneVal()
		return coro, val.ObjectVal(&coro.Header)
	}

	coroVal := val.NewCoroutineWithStack(name, codeVal, stack, poolCls, nil, globals)
	coro := coroVal.AsCoroutine()
	coro.Header.Flags = flags
	if vm.coroResumeHook != nil {
		coro.ResumeHook = vm.coroResumeHook
	} else {
		coro.ResumeHook = vm.resumeCoroutine
	}
	if vm.coroReleaseHook != nil {
		coro.ReleaseHook = vm.coroReleaseHook
	} else {
		coro.ReleaseHook = vm.releaseCoroutineStack
	}
	return coro, coroVal
}

func (vm *VM) releaseCoroutine(coro *val.PyCoroutine) {
	if coro == nil || val.MultiThreadedFlag.Load() {
		return
	}
	vm.releaseCoroutineStack(coro)
	coro.Header.Flags &^= val.FlagEphemeralCoro
	coro.Name = ""
	coro.Code = val.Value{}
	coro.State = val.CoroClosed
	coro.SP = 0
	coro.Base = 0
	coro.IP = 0
	coro.MaxSP = 0
	coro.OwnCells = false
	coro.Cells = nil
	coro.CellPtrs = nil
	coro.Globals = nil
	coro.YieldVal = val.Value{}
	coro.RetVal = val.Value{}
	coro.LastSent = val.Value{}
	if len(vm.coroFreeList) < 128 {
		vm.coroFreeList = append(vm.coroFreeList, coro)
	}
}

func (vm *VM) releaseEphemeralCoroutine(coro *val.PyCoroutine) {
	if coro == nil || (coro.Header.Flags&val.FlagEphemeralCoro) == 0 || val.MultiThreadedFlag.Load() {
		return
	}
	vm.releaseCoroutine(coro)
}

// ReleaseCoroutine returns a closed coroutine to the VM's free list.
func (vm *VM) ReleaseCoroutine(coro *val.PyCoroutine) {
	vm.releaseCoroutine(coro)
}

// StepCoroutine advances a coroutine on this VM's execution context.
func (vm *VM) StepCoroutine(coro *val.PyCoroutine, sent val.Value) (val.Value, val.IterStatus) {
	return vm.resumeCoroutine(&vm.execCtx, coro, sent)
}

// ExecContext returns the execution context for this VM.
func (vm *VM) ExecContext() *val.ExecContext {
	return &vm.execCtx
}

// CallUserExcepthook invokes a user-installed sys.excepthook for an unhandled
// exception.
//
// It reports whether a user override was found and invoked. When it returns
// false the caller is responsible for rendering the traceback itself.
func (vm *VM) CallUserExcepthook(exc val.Value) bool {
	if vm.engine == nil || vm.modules == nil {
		return false
	}
	sysVal, ok := vm.modules.Get(nameSys)
	if !ok || !sysVal.IsModule() {
		return false
	}
	hook, ok := sysVal.AsModule().Dict.Get(nameExcepthook)
	if !ok || hook.IsNone() || hook.HeaderPtr() == nil {
		return false
	}
	// The default hook is also published as sys.__excepthook__, so a user
	// override can be detected by comparing the two.
	if def, ok := sysVal.AsModule().Dict.Get(nameDunderExcepthook); ok &&
		def.HeaderPtr() != nil && hook.HeaderPtr() == def.HeaderPtr() {
		return false
	}
	tb := val.NoneVal()
	if exc.IsInstance() {
		vm.materializeDeferredTB(exc)
		tb, _ = exc.AsInstance().GetAttr(nameTraceback)
	}
	vm.execCtx.SP = 0
	vm.Vectorcall(hook, []val.Value{val.TypeVal(exc.Type()), exc, tb}, nil)
	vm.execCtx.ClearException()
	return true
}

func (vm *VM) instantiateCoroutine(co *CodeObject, callable val.Value, defaults []val.Value, kwDefaults *val.PyDict, callerStack []val.Value, argBase int, nargs int, kwnames []val.Value, globals *val.PyDict, ephemeral bool) val.Value {
	need := max(64, co.NumLocals+max(co.MaxStackSize, len(co.Code))+16)
	coroStack, poolCls := vm.acquireGeneratorStack(need)
	var codeVal val.Value
	if callable.IsFunction() {
		codeVal = callable.AsFunction().Code
	} else {
		codeVal = callable
	}
	coro, coroVal := vm.acquireCoroutine(co.Name, codeVal, coroStack, poolCls, globals, ephemeral)
	spAfterBind, okBind := vm.bindFunctionArgsToSliceSafe(co, defaults, kwDefaults, coro.Stack, callerStack[argBase:argBase+nargs], kwnames)
	if !okBind || vm.execCtx.HasException() {
		vm.releaseCoroutineStack(coro)
		return val.NoneVal()
	}
	coro.SP = spAfterBind
	if co.DirectCaptureCount > 0 && callable.IsFunction() {
		copy(coro.Stack[co.DirectCaptureBase:], callable.AsFunction().Closure[:co.DirectCaptureCount])
	}
	if len(co.CellVars) > 0 || (len(co.FreeVars) > 0 && co.DirectCaptureCount == 0) {
		coro.Cells, coro.CellPtrs = vm.setupCalleeCellsWithPool(co, callable, coro.Stack, 0, nargs, true)
		if len(co.CellVars) > 0 || !callable.IsFunction() {
			coro.OwnCells = true
		}
	}
	return coroVal
}

func (vm *VM) bindFunctionArgsToSlice(co *CodeObject, defaults []val.Value, kwDefaults *val.PyDict, dst []val.Value, src []val.Value, kwnames []val.Value) int {
	numParams := co.NumParams
	numLocals := max(co.NumLocals, numParams)
	nargs := len(src)
	if len(kwnames) == 0 && co.SimplePositionalOnly && nargs == co.PositionalParamCount &&
		len(defaults) == 0 && kwDefaults == nil {
		if nargs <= len(dst) {
			copy(dst[:nargs], src)
		} else {
			copy(dst, src[:len(dst)])
		}
		return numLocals
	}
	if !co.ParamShapeComputed {
		co.computeParamShape()
	}

	paramNames := co.ParamNames
	varKWIdx := co.VarKWIdx
	varArgsIdx := co.VarArgsIdx
	posParamCount := co.PosParamCount
	kwOnlyCount := co.KWOnlyArgCount

	if len(kwnames) == 0 && kwOnlyCount == 0 && kwDefaults == nil {
		minPos := posParamCount - len(defaults)
		if co.Name != "" && nargs < minPos {
			panic(fmt.Sprintf("vm: TypeError: %s() missing %d required positional argument(s)", co.Name, minPos-nargs))
		}
		if varArgsIdx < 0 && co.Name != "" && nargs > posParamCount {
			panic(fmt.Sprintf("vm: TypeError: %s() takes %d positional arguments but %d were given", co.Name, posParamCount, nargs))
		}
		if nargs <= len(dst) {
			copy(dst[:nargs], src)
		} else {
			copy(dst, src[:len(dst)])
		}
		if varArgsIdx >= 0 {
			if nargs > posParamCount {
				dst[varArgsIdx] = val.NewTupleFromSlice(src[posParamCount:nargs])
			} else {
				dst[varArgsIdx] = val.EmptyTupleVal()
			}
		}
		if varKWIdx >= 0 {
			if co.VarKWSafe {
				dst[varKWIdx] = vm.acquireSmallDictFlags(0, val.FlagEphemeralFrameDict)
			} else {
				dst[varKWIdx] = val.NewDictVal(0)
			}
		}
		if nargs < posParamCount && len(defaults) > 0 {
			defStart := posParamCount - len(defaults)
			for i := nargs; i < posParamCount; i++ {
				if i >= defStart {
					dst[i] = defaults[i-defStart]
				}
			}
		}
		if varArgsIdx < 0 && numLocals < nargs {
			numLocals = nargs
		}
		return numLocals
	}

	kwCount := len(kwnames)
	posCount := nargs - kwCount
	if posCount < 0 {
		panic("vm: TypeError: invalid keyword argument count")
	}
	if varArgsIdx < 0 && co.Name != "" && posCount > posParamCount {
		panic(fmt.Sprintf("vm: TypeError: %s() takes %d positional arguments but %d were given", co.Name, posParamCount, posCount))
	}

	posBound := min(posCount, posParamCount)
	copy(dst[:posBound], src[:posBound])
	copy(vm.kwScratch[:kwCount], src[posCount:nargs])
	for i := range numParams {
		vm.kwSet[i] = false
	}
	for i := 0; i < posBound && i < numParams; i++ {
		vm.kwSet[i] = true
	}

	var kwDict *val.PyDict
	for i := range kwCount {
		kwName := kwnames[i]
		kwVal := vm.kwScratch[i]
		foundIdx := -1
		for p := range paramNames {
			if p == varArgsIdx || p == varKWIdx {
				continue
			}
			pn := paramNames[p]
			if (pn.HeaderPtr() == kwName.HeaderPtr() && pn == kwName) || val.StringEquals(pn, kwName) || identifierValuesEqual(pn, kwName) {
				foundIdx = p
				break
			}
		}
		switch {
		case foundIdx >= 0:
			if foundIdx < posBound || vm.kwSet[foundIdx] {
				panic("vm: TypeError: multiple values for argument '" + kwName.AsString() + "'")
			}
			dst[foundIdx] = kwVal
			vm.kwSet[foundIdx] = true
		case varKWIdx >= 0:
			if kwDict == nil {
				if co.VarKWSafe {
					kwDict = vm.acquireSmallDictFlags(4, val.FlagEphemeralFrameDict).AsDict()
				} else {
					kwDict = val.NewDictVal(4).AsDict()
				}
			}
			kwDict.Set(kwName, kwVal)
		default:
			unexpectedKeywordPanic(co, kwName.AsString())
		}
	}

	if varKWIdx >= 0 {
		if kwDict == nil {
			if co.VarKWSafe {
				dst[varKWIdx] = vm.acquireSmallDictFlags(0, val.FlagEphemeralFrameDict)
			} else {
				dst[varKWIdx] = val.NewDictVal(0)
			}
		} else {
			dst[varKWIdx] = val.DictVal(kwDict)
		}
		vm.kwSet[varKWIdx] = true
	}

	if varArgsIdx >= 0 {
		if posCount > posParamCount {
			extra := make([]val.Value, posCount-posParamCount)
			copy(extra, src[posParamCount:posCount])
			dst[varArgsIdx] = val.NewTupleVal(extra...)
		} else {
			dst[varArgsIdx] = val.NewTupleVal()
		}
		vm.kwSet[varArgsIdx] = true
	}

	defStart := posParamCount - len(defaults)
	for i := range paramNames {
		if i == varArgsIdx || i == varKWIdx {
			continue
		}
		if !vm.kwSet[i] {
			switch {
			case i >= defStart && i < posParamCount && len(defaults) > 0:
				dst[i] = defaults[i-defStart]
			case kwDefaults != nil && i < len(paramNames):
				if v, ok := kwDefaults.Get(paramNames[i]); ok {
					dst[i] = v
				} else if paramIsKeywordOnly(co, i, paramNames) {
					missingKeywordOnlyPanic(co, paramNames[i])
				} else {
					panic("vm: TypeError: missing required argument")
				}
			default:
				if paramIsKeywordOnly(co, i, paramNames) {
					missingKeywordOnlyPanic(co, paramNames[i])
				}
				panic("vm: TypeError: missing required argument")
			}
		}
	}

	return numLocals
}

func (vm *VM) bindFunctionArgsToSliceSafe(co *CodeObject, defaults []val.Value, kwDefaults *val.PyDict, dst []val.Value, src []val.Value, kwnames []val.Value) (nextSP int, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if re, isRT := r.(runtime.Error); isRT {
				panic(re)
			}
			vm.execCtx.Raise(panicToPyException(r))
			ok = false
		}
	}()
	nextSP = vm.bindFunctionArgsToSlice(co, defaults, kwDefaults, dst, src, kwnames)
	return nextSP, !vm.execCtx.HasException()
}

// resumeGeneratorUnpack2 resumes gen while advertising that the caller is a
// Tier-2 REG_FOR_ITER_UNPACK2 consumer that will copy both yielded elements out
// and drop the tuple immediately. The VM-scoped hint lets opBuildTuple reuse the
// generator's yield tuple in place; it is save/restored (panic-safely) so nested
// resumes cannot assert it on an unrelated consumer.
func (vm *VM) resumeGeneratorUnpack2(ctx *val.ExecContext, gen *val.PyGenerator, sentVal val.Value) (res val.Value, status val.IterStatus) {
	savedHint := vm.regGenUnpackHint
	savedTarget := vm.regGenUnpackTarget
	vm.regGenUnpackHint = 2
	vm.regGenUnpackTarget = gen
	defer func() {
		vm.regGenUnpackHint = savedHint
		vm.regGenUnpackTarget = savedTarget
	}()
	return vm.resumeGenerator(ctx, gen, sentVal)
}

func (vm *VM) resumeGenerator(ctx *val.ExecContext, gen *val.PyGenerator, sentVal val.Value) (val.Value, val.IterStatus) {
	if gen.State == val.GenClosed {
		return val.NoneVal(), val.IterExhausted
	}
	if gen.State == val.GenRunning {
		if ctx != nil {
			ctx.Raise(val.NewValueError("generator already executing"))
		}
		return val.NoneVal(), val.IterError
	}
	var thrownExc val.Value
	if ctx != nil && ctx.HasException() {
		thrownExc = ctx.ActiveException
		ctx.ClearException()
		if gen.State == val.GenCreated {
			gen.State = val.GenClosed
			vm.releaseGeneratorStack(gen)
			ctx.Raise(thrownExc)
			return val.NoneVal(), val.IterError
		}
	}

	target := gen
	var delegatedRoot *val.PyGenerator
	if gen.State == val.GenSuspended && gen.SubGen != nil {
		if leaf := gen.LeafGen; leaf != nil && leaf.State == val.GenSuspended && leaf.SubGen == nil && leaf.ReuseGen == gen.LeafReuseGen {
			target = leaf
			delegatedRoot = gen
		} else {
			t, runningErr := resolveDelegationLeaf(gen)
			if runningErr {
				if ctx != nil {
					ctx.Raise(val.NewValueError("generator already executing"))
				}
				return val.NoneVal(), val.IterError
			}
			target = t
			if target != gen {
				delegatedRoot = gen
				gen.LeafGen = target
				gen.LeafReuseGen = target.ReuseGen
			}
		}
	}

	hasThrown := !thrownExc.IsNone() && thrownExc.HeaderPtr() != nil
	if hasThrown && target.State == val.GenSuspended && target.YieldFrom.HeaderPtr() != nil {
		subiter := target.YieldFrom
		if !subiter.IsIter() {
			if throwMethod, ok := vm.lookupSubiterMethod(subiter, "throw"); ok {
				resVal := vm.Vectorcall(throwMethod, []val.Value{thrownExc}, nil)
				if !vm.execCtx.HasException() {
					target.YieldVal = resVal
					if delegatedRoot != nil {
						delegatedRoot.YieldVal = resVal
					}
					return resVal, val.IterYielded
				}
				exc := vm.execCtx.ActiveException
				vm.execCtx.ClearException()
				target.YieldFrom = val.Value{}
				if val.IsInstance(exc, val.StopIterationType) {
					target.Stack[target.SP-1] = stopIterationValue(exc)
					target.IP++
					thrownExc = val.Value{}
					hasThrown = false
				} else {
					thrownExc = exc
				}
			} else {
				target.YieldFrom = val.Value{}
			}
		} else {
			target.YieldFrom = val.Value{}
		}
	}

	if !hasThrown {
		switch target.State {
		case val.GenCreated:
			if !sentVal.IsNone() && sentVal.HeaderPtr() != nil {
				if ctx != nil {
					ctx.Raise(val.NewTypeError("can't send non-None value to a just-started generator"))
				}
				return val.NoneVal(), val.IterError
			}
		case val.GenSuspended:
			target.LastSent = sentVal
			co := AsCodeObject(target.Code)
			if target.SubGen == nil && target.YieldFrom.HeaderPtr() == nil && target.IP < len(co.Code) && Opcode(co.Code[target.IP]>>24) != OP_YIELD_FROM {
				target.Stack[target.SP] = sentVal
				target.SP++
			}
		}
	}

	if delegatedRoot != nil {
		delegatedRoot.State = val.GenRunning
	}
	target.State = val.GenRunning
	co := AsCodeObject(target.Code)
	nextFrame := 0
	if vm.activeCO != nil {
		nextFrame = vm.activeFrameIdx + 1
	}
	vm.ensureFrameCapacity(nextFrame + 4)
	vm.unhandledException = val.NoneVal()
	if hasThrown {
		vm.execCtx.Raise(thrownExc)
	}
	vm.pendingDelegatedRoot = delegatedRoot
	res := vm.runFrame(co, target.Base, target.SP, nextFrame, target.Cells, target.Globals, val.NoneVal(), target.Stack, target, nil)
	if gen.State == val.GenSuspended {
		return res, val.IterYielded
	}
	if gen.State == val.GenClosed && (vm.unhandledException.IsNone() || vm.unhandledException.HeaderPtr() == nil) {
		vm.releaseGeneratorStack(gen)
		return gen.RetVal, val.IterExhausted
	}
	if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
		vm.releaseGeneratorStack(gen)
		exc := vm.unhandledException
		vm.unhandledException = val.NoneVal()
		if ctx != nil {
			vm.excNeedsCallerTB = true
			ctx.Raise(exc)
		} else {
			panic(exc)
		}
		return val.NoneVal(), val.IterError
	}
	return res, val.IterExhausted
}

func (vm *VM) appendJoinItem(v val.Value) {
	idx := vm.joinCount
	vm.joinCount++
	if !v.IsAnyString() {
		if vm.joinErrMsg == "" {
			vm.joinErrMsg = fmt.Sprintf("sequence item %d: expected str instance, %s found", idx, v.Type().Name)
		}
		return
	}
	if vm.joinErrMsg != "" {
		return
	}
	if !vm.joinFirst {
		vm.joinSink.WriteString(vm.joinSep)
	}
	vm.joinFirst = false
	v.WriteToBuilder(vm.joinSink)
}

// joinGenerator drains gen in a single runLoopWithGlobals invocation,
// appending each yielded string into a separator-joined result. Plain
// yields and OP_YIELD_FROM delegation never leave the loop: they append
// straight into the sink. It returns the joined string and true on success.
// On failure it returns false with the exception set on ctx.
func (vm *VM) joinGenerator(ctx *val.ExecContext, sep string, gen *val.PyGenerator) (val.Value, bool) {
	if gen.State == val.GenClosed {
		return val.NewStringVal(""), true
	}
	if gen.State == val.GenRunning {
		if ctx != nil {
			ctx.Raise(val.NewValueError("generator already executing"))
		}
		return val.NoneVal(), false
	}
	if vm.activeJoinGen != nil {
		return val.Value{}, false
	}
	var thrownExc val.Value
	if ctx != nil && ctx.HasException() {
		thrownExc = ctx.ActiveException
		ctx.ClearException()
		if gen.State == val.GenCreated {
			gen.State = val.GenClosed
			vm.releaseGeneratorStack(gen)
			ctx.Raise(thrownExc)
			return val.NoneVal(), false
		}
	}
	vm.joinBuf.Reset()
	if vm.joinBuf.Cap() < 8192 {
		vm.joinBuf.Grow(8192)
	}
	savedGen, savedSink, savedSep, savedFirst, savedCount, savedErr := vm.activeJoinGen, vm.joinSink, vm.joinSep, vm.joinFirst, vm.joinCount, vm.joinErrMsg
	vm.activeJoinGen = gen
	vm.joinSink = &vm.joinBuf
	vm.joinSep = sep
	vm.joinFirst = true
	vm.joinCount = 0
	vm.joinErrMsg = ""
	restoreJoin := func() {
		vm.activeJoinGen, vm.joinSink, vm.joinSep, vm.joinFirst, vm.joinCount, vm.joinErrMsg = savedGen, savedSink, savedSep, savedFirst, savedCount, savedErr
	}
	co := AsCodeObject(gen.Code)
	nextFrame := 0
	if vm.activeCO != nil {
		nextFrame = vm.activeFrameIdx + 1
	}
	vm.ensureFrameCapacity(nextFrame + 4)
	vm.unhandledException = val.NoneVal()
	switch {
	case !thrownExc.IsNone() && thrownExc.HeaderPtr() != nil:
		vm.execCtx.Raise(thrownExc)
	case gen.State == val.GenSuspended:
		if gen.IP < len(co.Code) && Opcode(co.Code[gen.IP]>>24) != OP_YIELD_FROM {
			gen.Stack[gen.SP] = val.NoneVal()
			gen.SP++
		}
	case gen.State != val.GenCreated:
		restoreJoin()
		return val.Value{}, false
	}
	gen.State = val.GenRunning
	res := vm.runFrame(co, gen.Base, gen.SP, nextFrame, gen.Cells, gen.Globals, val.NoneVal(), gen.Stack, gen, nil)
	_ = res
	if gen.State == val.GenSuspended {
		if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
			exc := vm.unhandledException
			vm.unhandledException = val.NoneVal()
			if ctx != nil {
				ctx.Raise(exc)
			} else {
				panic(exc)
			}
			restoreJoin()
			return val.NoneVal(), false
		}
		gen.State = val.GenClosed
		vm.releaseGeneratorStack(gen)
		if ctx != nil {
			ctx.Raise(val.NewRuntimeError("join left generator suspended"))
		}
		restoreJoin()
		return val.NoneVal(), false
	}
	if gen.State == val.GenClosed && (vm.unhandledException.IsNone() || vm.unhandledException.HeaderPtr() == nil) {
		vm.releaseGeneratorStack(gen)
		if vm.joinErrMsg != "" {
			errMsg := vm.joinErrMsg
			restoreJoin()
			if ctx != nil {
				ctx.Raise(val.NewTypeError(errMsg))
			} else {
				vm.execCtx.Raise(val.NewTypeError(errMsg))
			}
			return val.NoneVal(), false
		}
		out := val.NewStringVal(vm.joinBuf.String())
		restoreJoin()
		return out, true
	}
	if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
		exc := vm.unhandledException
		vm.unhandledException = val.NoneVal()
		if ctx != nil {
			ctx.Raise(exc)
		} else {
			panic(exc)
		}
		restoreJoin()
		return val.NoneVal(), false
	}
	out := val.NewStringVal(vm.joinBuf.String())
	restoreJoin()
	return out, true
}

// inlineDunderCompare pushes an in-loop frame for dunder, a simple
// two-argument Python function whose receiver and argument already occupy
// stack[newBase:newBase+2]. Pending-comparison state is recorded on the
// caller frame so OP_RETURN can fall back to the generic comparison when
// the dunder answers NotImplemented.
//
//go:noinline
func (vm *VM) inlineDunderCompare(dunder val.Value, newBase, retSP int, cmpLeft, cmpRight val.Value, cmpOp uint8, st *loopState, ip int) (int, int) {
	dfn := dunder.AsFunction()
	dcallee := AsCodeObject(dfn.Code)
	curStack := st.stack
	minCap := max(newBase+256, newBase+dcallee.NumLocals+64)
	if minCap > len(curStack) {
		curStack = vm.growStack(st, curStack, minCap)
	}
	if st.frameIdx+2 > len(vm.frames) {
		vm.ensureFrameCapacity(st.frameIdx + 2)
	}
	frameIdx := st.frameIdx
	saved := &vm.frames[frameIdx]
	saved.cache = st.cache
	saved.ip = ip + 1
	saved.baseOffset = st.base
	saved.retSP = retSP
	saved.globals = st.globals
	saved.excStackLen = int32(len(vm.excStack))
	saved.initInstance = val.Value{}
	flags := (saved.flags & frameFlagHasShadow) | frameFlagCmp
	if st.stackIsVM {
		flags |= frameFlagStackIsVM
	}
	aux := vm.frameAuxAt(frameIdx)
	if st.cells != nil || st.cellPtrs != nil || !st.curLocals.IsNone() {
		aux.cells = st.cells
		aux.cellPtrs = st.cellPtrs
		aux.locals = st.curLocals
		flags |= frameFlagHasAux
	}
	aux.cmpLeft = cmpLeft
	aux.cmpRight = cmpRight
	aux.cmpOp = cmpOp
	saved.flags = flags
	st.curLocals = val.NoneVal()
	st.frameIdx++
	st.curCO = dcallee
	st.cache = vm.cacheFor(dcallee)
	st.codePtr, st.codeLen = vm.loadWindow(dcallee, st.cache)
	st.consts = st.cache.frameConsts(dcallee)
	st.base = newBase
	switch {
	case dcallee.DirectCaptureCount > 0:
		copy(curStack[newBase+dcallee.DirectCaptureBase:], dfn.Closure[:dcallee.DirectCaptureCount])
		if len(dcallee.CellVars) == 0 {
			st.cells = nil
			st.cellPtrs = nil
		} else {
			st.cells, st.cellPtrs = vm.setupCalleeCellsAndPtrs(dcallee, dunder, curStack, newBase, 2)
		}
	case len(dcallee.CellVars) == 0 && dfn.Closure != nil:
		st.cells = dfn.Closure
		st.cellPtrs = dfn.CellPtrs
	case len(dcallee.CellVars) == 0 && len(dcallee.FreeVars) == 0:
		st.cells = nil
		st.cellPtrs = nil
	default:
		st.cells, st.cellPtrs = vm.setupCalleeCellsAndPtrs(dcallee, dunder, curStack, newBase, 2)
	}
	if dfn.Globals != nil {
		st.globals = dfn.Globals
	}
	vm.activeCO = st.curCO
	vm.activeBaseOffset = st.base
	if vm.activeCellPtrs != nil || st.cellPtrs != nil {
		vm.activeCells = st.cells
		vm.activeCellPtrs = st.cellPtrs
	}
	vm.activeFrameIdx = st.frameIdx
	return dcallee.EntryIP, newBase + max(dcallee.NumLocals, 2)
}

func (vm *VM) resumeCoroutine(ctx *val.ExecContext, coro *val.PyCoroutine, sentVal val.Value) (val.Value, val.IterStatus) {
	if coro.State == val.CoroClosed {
		return coro.RetVal, val.IterExhausted
	}
	if coro.State == val.CoroRunning {
		if ctx != nil {
			ctx.Raise(val.NewValueError("coroutine already executing"))
		}
		return val.NoneVal(), val.IterError
	}
	var thrownExc val.Value
	if ctx != nil && ctx.HasException() {
		thrownExc = ctx.ActiveException
		ctx.ClearException()
		if coro.State == val.CoroCreated {
			coro.State = val.CoroClosed
			vm.releaseCoroutine(coro)
			ctx.Raise(thrownExc)
			return val.NoneVal(), val.IterError
		}
	}
	if thrownExc.IsNone() || thrownExc.HeaderPtr() == nil {
		switch coro.State {
		case val.CoroCreated:
			if !sentVal.IsNone() && sentVal.HeaderPtr() != nil {
				if ctx != nil {
					ctx.Raise(val.NewTypeError("can't send non-None value to a just-started coroutine"))
				}
				return val.NoneVal(), val.IterError
			}
		case val.CoroSuspended:
			coro.LastSent = sentVal
			co := AsCodeObject(coro.Code)
			if coro.IP < len(co.Code) && Opcode(co.Code[coro.IP]>>24) != OP_AWAIT && Opcode(co.Code[coro.IP]>>24) != OP_YIELD_FROM {
				coro.Stack[coro.SP] = sentVal
				coro.SP++
			}
		}
	}

	coro.State = val.CoroRunning
	co := AsCodeObject(coro.Code)
	nextFrame := 0
	if vm.activeCO != nil {
		nextFrame = vm.activeFrameIdx + 1
	}
	vm.ensureFrameCapacity(nextFrame + 4)
	vm.unhandledException = val.NoneVal()
	if !thrownExc.IsNone() && thrownExc.HeaderPtr() != nil {
		vm.execCtx.Raise(thrownExc)
	}
	res := vm.runFrame(co, coro.Base, coro.SP, nextFrame, coro.Cells, coro.Globals, val.NoneVal(), coro.Stack, nil, coro)
	if coro.State == val.CoroSuspended {
		return res, val.IterYielded
	}
	if coro.State == val.CoroClosed && (vm.unhandledException.IsNone() || vm.unhandledException.HeaderPtr() == nil) {
		return coro.RetVal, val.IterExhausted
	}
	if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
		exc := vm.unhandledException
		vm.unhandledException = val.NoneVal()
		if ctx != nil {
			ctx.Raise(exc)
		} else {
			panic(exc)
		}
		return val.NoneVal(), val.IterError
	}
	return res, val.IterExhausted
}

// deferredTBEntry records a single unwound frame without allocating a PyFrame
// or PyTraceback until __traceback__ / sys.exc_info() is actually observed.
type deferredTBEntry struct {
	co            *CodeObject
	ip            int
	globals       *val.PyDict
	cells         []val.Value
	inlineCallee  *CodeObject
	inlineIP      int
	inlineGlobals *val.PyDict
	inlineCells   []val.Value
}

func init() {
	val.MaterializeTracebackHook = func(ctx *val.ExecContext, exc val.Value) {
		if ctx != nil && ctx.VM != nil {
			if vm, ok := ctx.VM.(*VM); ok && vm != nil {
				vm.materializeDeferredTB(exc)
			}
		}
	}
	val.ClearDeferredTracebackHook = func(ctx *val.ExecContext, exc val.Value) {
		if ctx != nil && ctx.VM != nil {
			if vm, ok := ctx.VM.(*VM); ok && vm != nil {
				vm.clearDeferredTB(exc)
			}
		}
	}
}

func (vm *VM) clearDeferredTB(exc val.Value) {
	if vm.deferredTBExc == exc && vm.deferredTBExc.HeaderPtr() != nil {
		clear(vm.deferredTBs)
		vm.deferredTBs = vm.deferredTBs[:0]
		vm.deferredTBExc = val.Value{}
		vm.deferredTBBound = false
	}
}

func (vm *VM) materializeDeferredTB(exc val.Value) {
	if vm.deferredTBExc != exc || vm.deferredTBExc.HeaderPtr() == nil {
		return
	}
	entries := vm.deferredTBs
	vm.deferredTBExc = val.Value{}
	vm.deferredTBBound = false
	if len(entries) == 0 || !exc.IsInstance() {
		clear(entries)
		vm.deferredTBs = entries[:0]
		return
	}
	curTB, _ := exc.AsInstance().GetAttr(nameTraceback)
	if curTB.HeaderPtr() == nil {
		curTB = val.NoneVal()
	}
	for i := range entries {
		e := &entries[i]
		var inlineFrame *val.PyFrame
		if e.inlineCallee != nil {
			// Inlined callees keep eager frames: tb.tb_frame.f_back must
			// resolve to the caller frame exactly as before. Inline sites
			// are rare; the hot path below stays frame-free.
			inlineFrame = val.NewPyFrame(vm, -1, 0, NewCodeVal(e.inlineCallee), e.inlineGlobals, e.inlineCells)
			inlineFrame.IP = e.inlineIP
			inlineFrame.Detached = true
			calleeLine := e.inlineCallee.LineAt(e.inlineIP)
			curTB = val.NewTracebackVal(val.NewFrameVal(inlineFrame), calleeLine, e.inlineIP, curTB)
		}
		if e.co != nil {
			line := e.co.LineAt(e.ip)
			if inlineFrame != nil {
				// Preserve the inline frame's f_back chain with an eager
				// caller frame (rare inline path only).
				f := val.NewPyFrame(vm, -1, 0, NewCodeVal(e.co), e.globals, e.cells)
				f.IP = e.ip
				f.Detached = true
				frameVal := val.NewFrameVal(f)
				inlineFrame.Back = frameVal
				curTB = val.NewTracebackVal(frameVal, line, e.ip, curTB)
			} else {
				// Lazy node: no PyFrame until tb_frame is actually read.
				// Deferred frames are snapshot-free by design (locals were
				// never captured), so Code/Globals/LastI fully describe them.
				curTB = val.NewLazyTracebackVal(NewCodeVal(e.co), e.globals, line, e.ip, curTB)
			}
		}
	}
	clear(entries)
	vm.deferredTBs = entries[:0]
	exc.AsInstance().SetAttr(nameTraceback, curTB)
}

//go:noinline
func (vm *VM) unwind(st *loopState, ip int) (int, int, loopCtl) {
	exc := st.raiseExc
	st.raiseExc = val.Value{}

	if vm.deferredTBExc.HeaderPtr() != nil && vm.deferredTBExc != exc {
		vm.materializeDeferredTB(vm.deferredTBExc)
	}
	deferTB := exc.IsInstance() && !val.MultiThreadedFlag.Load()
	if deferTB {
		if vm.deferredTBExc != exc {
			vm.deferredTBExc = exc
			vm.deferredTBBound = false
			clear(vm.deferredTBs)
			vm.deferredTBs = vm.deferredTBs[:0]
		}
	}

	curTB := val.NoneVal()
	if exc.IsInstance() {
		curTB, _ = exc.AsInstance().GetAttr(nameTraceback)
	}
	hasTB := (!curTB.IsNone() || (deferTB && len(vm.deferredTBs) > 0)) && !vm.excNeedsCallerTB
	vm.excNeedsCallerTB = false
	// Frames popped for a caught handler skip the locals snapshot until the
	// traceback is actually observed. Uncaught escapes to top-level callers
	// keep the full snapshot so debuggers see locals.
	var pendingDetach []*val.PyFrame

	faultIP := ip
	st.ip = faultIP
	faultCO := st.curCO
	faultFrameIdx := st.frameIdx

	var inlineCalleeFrame *val.PyFrame
	var deferredInlineCallee *CodeObject
	var deferredInlineIP int
	var deferredInlineGlobals *val.PyDict
	var deferredInlineCells []val.Value
	if site := st.cache.findInlineSite(ip); site != nil {
		if ip < site.StubStart && site.Callee != nil {
			calleeIP := int(site.IPMap[ip-site.BodyStart])
			calleeGlobals := st.globals
			var calleeCells []val.Value
			if site.Fn != nil {
				if site.Fn.Globals != nil {
					calleeGlobals = site.Fn.Globals
				}
				calleeCells = site.Fn.Closure
			}
			if deferTB {
				deferredInlineCallee = site.Callee
				deferredInlineIP = calleeIP
				deferredInlineGlobals = calleeGlobals
				deferredInlineCells = calleeCells
			} else {
				inlineCalleeFrame = val.NewPyFrame(vm, -1, st.base, NewCodeVal(site.Callee), calleeGlobals, calleeCells)
				inlineCalleeFrame.IP = calleeIP
				inlineCalleeFrame.Detach()
				calleeLine := site.Callee.LineAt(calleeIP)
				curTB = val.NewTracebackVal(val.NewFrameVal(inlineCalleeFrame), calleeLine, calleeIP, curTB)
				hasTB = true
				if exc.IsInstance() {
					exc.AsInstance().SetAttr(nameTraceback, curTB)
				}
			}
			savedSlot := st.base + site.SavedSlot
			if savedSlot >= 0 && savedSlot < len(st.stack) {
				callerBase := int(st.stack[savedSlot].AsInt64())
				st.base = callerBase
				vm.activeBaseOffset = callerBase
			}
		}
		ip = site.GuardIP
		faultIP = site.GuardIP
		st.ip = faultIP
	}

	if faultFrameIdx >= 0 && faultFrameIdx < len(vm.frames) {
		fSlot := &vm.frames[faultFrameIdx]
		fSlot.cache = st.cache
		fSlot.ip = faultIP
		fSlot.baseOffset = st.base
		fSlot.globals = st.globals
		fSlot.flags &^= frameFlagSameGlobals
		if st.cells != nil || st.cellPtrs != nil || !st.curLocals.IsNone() {
			aux := vm.frameAuxAt(faultFrameIdx)
			aux.cells = st.cells
			aux.cellPtrs = st.cellPtrs
			aux.locals = st.curLocals
			fSlot.flags |= frameFlagHasAux
		}
		vm.activeFrameIdx = faultFrameIdx
	}

	for {
		co := st.curCO
		if co != nil && len(co.ExceptionTable) > 0 {
			faultIP := ip
			var matched *ExceptionEntry
			minSpan := int(^uint(0) >> 1)
			for i := range len(co.ExceptionTable) {
				entry := &co.ExceptionTable[i]
				if faultIP >= entry.StartIP && faultIP < entry.EndIP {
					span := entry.EndIP - entry.StartIP
					if span < minSpan {
						minSpan = span
						matched = entry
					}
				}
			}
			if matched != nil {
				switch {
				case deferTB && len(vm.deferredTBs) == 0:
					// Same-frame direct raise (try: 1/0 except in same frame):
					// record the raising frame lazily so e.__traceback__ is
					// not None. Deep chains already have deferred entries;
					// leave them untouched to preserve ordering.
					vm.deferredTBs = append(vm.deferredTBs, deferredTBEntry{
						co:            faultCO,
						ip:            faultIP,
						globals:       st.globals,
						cells:         st.cells,
						inlineCallee:  deferredInlineCallee,
						inlineIP:      deferredInlineIP,
						inlineGlobals: deferredInlineGlobals,
						inlineCells:   deferredInlineCells,
					})
					if vm.deferredTBExc != exc {
						vm.deferredTBExc = exc
						vm.deferredTBBound = false
					}
				case deferTB && deferredInlineCallee != nil:
					vm.deferredTBs = append(vm.deferredTBs, deferredTBEntry{
						inlineCallee:  deferredInlineCallee,
						inlineIP:      deferredInlineIP,
						inlineGlobals: deferredInlineGlobals,
						inlineCells:   deferredInlineCells,
					})
				case !deferTB && faultCO != nil && (!hasTB || inlineCalleeFrame != nil):
					// Eager same-frame capture (multi-threaded mode): the
					// handler lives in the raising frame, so the pop path
					// below never runs for it. Record the raising frame
					// eagerly so e.__traceback__ is not None, mirroring the
					// eager pop path (and CPython). The inline callee node,
					// if any, was already prepended above; link its Back.
					line := faultCO.LineAt(faultIP)
					frameVal := vm.materializeFrame(faultFrameIdx)
					if inlineCalleeFrame != nil {
						inlineCalleeFrame.Back = frameVal
					}
					curTB = val.NewTracebackVal(frameVal, line, faultIP, curTB)
					if exc.IsInstance() {
						exc.AsInstance().SetAttr(nameTraceback, curTB)
					}
				}
				sp := st.base + co.NumLocals + matched.TargetStackDepth
				if matched.EndIP == matched.StartIP+1 && matched.StartIP >= 0 && matched.StartIP < len(co.Code) &&
					matched.TargetIP >= 0 && matched.TargetIP < len(co.Code) &&
					Opcode(co.Code[matched.StartIP]>>24) == OP_AWAIT &&
					Opcode(co.Code[matched.TargetIP]>>24) == OP_DUP_TOP &&
					st.sp > st.base+co.NumLocals && st.sp <= len(st.stack) {
					// Async-for/comprehension synthetic handler: OP_AWAIT leaves
					// the awaitable in the result slot on error, and the handler
					// resumes the enclosing expression, so keep every live slot
					// below it instead of truncating to the compiler's recorded
					// depth (which omits outer call temporaries).
					sp = st.sp - 1
				}
				if matched.PushLasti {
					st.stack[sp] = val.Int64Val(int64(faultIP))
					sp++
				}
				st.stack[sp] = exc
				sp++
				if st.cache == nil {
					st.cache = vm.cacheFor(co)
				}
				vm.activeCO = co
				vm.activeBaseOffset = st.base
				vm.activeCells = st.cells
				vm.activeCellPtrs = st.cellPtrs
				vm.activeFrameIdx = st.frameIdx
				vm.frames[st.frameIdx].initInstance = val.Value{}
				vm.frames[st.frameIdx].flags &^= frameFlagInit | frameFlagCmp
				return matched.TargetIP, sp, ctlReload
			}
		}

		if (!hasTB || inlineCalleeFrame != nil || deferredInlineCallee != nil) && faultCO != nil {
			if deferTB {
				vm.deferredTBs = append(vm.deferredTBs, deferredTBEntry{
					co:            faultCO,
					ip:            faultIP,
					globals:       st.globals,
					cells:         st.cells,
					inlineCallee:  deferredInlineCallee,
					inlineIP:      deferredInlineIP,
					inlineGlobals: deferredInlineGlobals,
					inlineCells:   deferredInlineCells,
				})
				deferredInlineCallee = nil
				hasTB = true
			} else {
				line := faultCO.LineAt(faultIP)
				frameVal := vm.materializeFrame(faultFrameIdx)
				if inlineCalleeFrame != nil {
					inlineCalleeFrame.Back = frameVal
					inlineCalleeFrame = nil
				}
				curTB = val.NewTracebackVal(frameVal, line, faultIP, curTB)
				hasTB = true
				if exc.IsInstance() {
					exc.AsInstance().SetAttr(nameTraceback, curTB)
				}
			}
		}

		if st.curCO != nil && st.curCO.VarKWSafe && st.frameIdx != st.genFrameIdx && (vm.frames[st.frameIdx].flags&frameFlagHasShadow) == 0 {
			idx := st.base + st.curCO.VarKWIdx
			if idx >= 0 && idx < len(st.stack) {
				vm.releaseFrameSmallDictVal(st.stack[idx])
			}
		}

		var finishedGen *val.PyGenerator
		var finishedCoro *val.PyCoroutine
		if st.activeGen != nil && st.frameIdx == st.genFrameIdx {
			finishedGen = st.activeGen
			finishedGen.State = val.GenClosed
			vm.releaseGeneratorStack(finishedGen)
			if st.delegatedRoot != nil {
				parent := findDelegationParent(st.delegatedRoot, finishedGen)
				vm.releaseGenerator(finishedGen)
				if parent != nil {
					parent.SubGen = nil
					parent.LeafGen = nil
					parent.LeafReuseGen = 0
					parent.YieldFrom = val.Value{}
					if parent == st.delegatedRoot {
						st.delegatedRoot = nil
					} else {
						st.delegatedRoot.LeafGen = parent
						st.delegatedRoot.LeafReuseGen = parent.ReuseGen
						parent.State = val.GenRunning
					}
					vm.switchInlineGeneratorInPlace(st, parent)
					ip = parent.IP
					st.ip = ip
					faultIP = ip
					faultCO = st.curCO
					faultFrameIdx = st.frameIdx
					if st.frameIdx >= 0 && st.frameIdx < len(vm.frames) {
						fSlot := &vm.frames[st.frameIdx]
						fSlot.cache = st.cache
						fSlot.ip = ip
						fSlot.baseOffset = st.base
						fSlot.globals = st.globals
						fSlot.flags &^= frameFlagSameGlobals
						if st.cells != nil || st.cellPtrs != nil || !st.curLocals.IsNone() {
							aux := vm.frameAuxAt(st.frameIdx)
							aux.cells = st.cells
							aux.cellPtrs = st.cellPtrs
							aux.locals = st.curLocals
							fSlot.flags |= frameFlagHasAux
						}
					}
					if st.curCO != nil {
						if deferTB {
							vm.deferredTBs = append(vm.deferredTBs, deferredTBEntry{
								co:      st.curCO,
								ip:      ip,
								globals: st.globals,
								cells:   st.cells,
							})
							hasTB = true
						} else {
							line := st.curCO.LineAt(ip)
							frameVal := vm.materializeFrame(st.frameIdx)
							curTB = val.NewTracebackVal(frameVal, line, ip, curTB)
							hasTB = true
							if exc.IsInstance() {
								exc.AsInstance().SetAttr(nameTraceback, curTB)
							}
						}
					}
					continue
				}
				st.delegatedRoot = nil
			}
		} else if st.activeCoro != nil && st.frameIdx == st.genFrameIdx {
			finishedCoro = st.activeCoro
			finishedCoro.State = val.CoroClosed
			vm.releaseCoroutineStack(finishedCoro)
		}
		if st.activeAsyncGen != nil && st.frameIdx == st.genFrameIdx {
			st.activeAsyncGen.State = val.AsyncGenClosed
			st.activeAsyncGen.AgAwait = val.NoneVal()
			st.activeAsyncGen.SuspendedOnAwait = false
			vm.releaseAsyncGenStack(st.activeAsyncGen)
		}

		if st.frameIdx > st.startFrameIdx {
			if (vm.frames[st.frameIdx].flags & frameFlagHasShadow) != 0 {
				vm.frames[st.frameIdx].flags &^= frameFlagHasShadow
				if st.frameIdx < len(vm.frameAux) {
					if curShadow := vm.frameAux[st.frameIdx].shadowFrame; curShadow != nil {
						vm.frameAux[st.frameIdx].shadowFrame = nil
						if !curShadow.LocalsProxy.IsNone() || curShadow.ExtraLocals != nil || !curShadow.Back.IsNone() {
							curShadow.Detach()
						} else {
							pendingDetach = append(pendingDetach, curShadow)
						}
					}
				}
			}

			st.frameIdx--
			callerIdx := st.frameIdx
			caller := &vm.frames[callerIdx]
			if (caller.flags & frameFlagInit) != 0 {
				caller.flags &^= frameFlagInit
				caller.initInstance = val.Value{}
			}
			if (caller.flags & frameFlagCmp) != 0 {
				caller.flags &^= frameFlagCmp
				if callerIdx < len(vm.frameAux) {
					vm.frameAux[callerIdx].cmpLeft = val.Value{}
					vm.frameAux[callerIdx].cmpRight = val.Value{}
				}
			}
			if len(vm.excStack) > int(caller.excStackLen) {
				vm.excStack = vm.excStack[:caller.excStackLen]
			}
			callerIP := caller.ip - 1
			if (caller.flags&frameFlagGenOrCoro) != 0 && callerIdx < len(vm.frameAux) {
				aux := &vm.frameAux[callerIdx]
				mode := aux.genMode
				if mode == genModeYieldFrom || mode == genModeAwait {
					callerIP = caller.ip
				}
				if mode != genModeNone {
					st.stack = aux.stack
					st.stackIsVM = caller.stackIsVM()
					vm.execCtx.Stack = aux.stack
					st.activeGen = aux.activeGen
					st.delegatedRoot = aux.delegatedRoot
					st.activeCoro = aux.activeCoro
					st.activeAsyncGen = aux.activeAsyncGen
					st.genFrameIdx = aux.genFrameIdx
					aux.genMode = genModeNone
					aux.genDefault = val.Value{}
					aux.stack = nil
					aux.activeGen = nil
					aux.delegatedRoot = nil
					aux.activeCoro = nil
					aux.activeAsyncGen = nil
					if aux.joinState != nil {
						vm.releaseStrJoinState(aux.joinState)
						aux.joinState = nil
					}
					if aux.collectState != nil {
						vm.releaseCollectState(aux.collectState)
						aux.collectState = nil
					}
					if finishedGen != nil && (mode == genModeForIter || mode == genModeYieldFrom || mode == genModeAwait || mode == genModeStrJoin ||
						mode == genModeCollectList || mode == genModeCollectTuple || mode == genModeCollectSet || mode == genModeListExtend ||
						mode == genModeCollectDict || mode == genModeAny || mode == genModeAll || mode == genModeSum || mode == genModeMin || mode == genModeMax) {
						vm.releaseGenerator(finishedGen)
					}
					if finishedCoro != nil && (mode == genModeAwait || mode == genModeYieldFrom) {
						vm.releaseEphemeralCoroutine(finishedCoro)
					}
				}
				caller.flags &^= frameFlagGenOrCoro
			}
			cc := caller.cache
			callerCO := caller.codeObject()
			st.curCO = callerCO
			st.cache = cc
			if cc != nil {
				st.codePtr = cc.codePtr
				st.codeLen = cc.codeLen
				st.consts = cc.frameConsts(callerCO)
			}
			st.base = caller.baseOffset
			if (caller.flags&frameFlagHasAux) != 0 && callerIdx < len(vm.frameAux) {
				aux := &vm.frameAux[callerIdx]
				st.cells = aux.cells
				st.cellPtrs = aux.cellPtrs
				st.curLocals = aux.locals
				aux.cells = nil
				aux.cellPtrs = nil
				aux.locals = val.Value{}
				caller.flags &^= frameFlagHasAux
			} else {
				st.cells = nil
				st.cellPtrs = nil
				st.curLocals = val.NoneVal()
			}
			vm.activeCells = st.cells
			vm.activeCellPtrs = st.cellPtrs
			if (caller.flags & frameFlagSameGlobals) == 0 {
				st.globals = caller.globals
			}
			var poppedInlineCallee *val.PyFrame
			var poppedDefInlineCallee *CodeObject
			var poppedDefInlineIP int
			var poppedDefInlineGlobals *val.PyDict
			var poppedDefInlineCells []val.Value
			if site := st.cache.findInlineSite(callerIP); site != nil {
				if callerIP < site.StubStart && site.Callee != nil {
					calleeIP := int(site.IPMap[callerIP-site.BodyStart])
					calleeGlobals := st.globals
					var calleeCells []val.Value
					if site.Fn != nil {
						if site.Fn.Globals != nil {
							calleeGlobals = site.Fn.Globals
						}
						calleeCells = site.Fn.Closure
					}
					if deferTB {
						poppedDefInlineCallee = site.Callee
						poppedDefInlineIP = calleeIP
						poppedDefInlineGlobals = calleeGlobals
						poppedDefInlineCells = calleeCells
					} else {
						poppedInlineCallee = val.NewPyFrame(vm, -1, st.base, NewCodeVal(site.Callee), calleeGlobals, calleeCells)
						poppedInlineCallee.IP = calleeIP
						poppedInlineCallee.Detach()
						calleeLine := site.Callee.LineAt(calleeIP)
						curTB = val.NewTracebackVal(val.NewFrameVal(poppedInlineCallee), calleeLine, calleeIP, curTB)
					}
					savedSlot := st.base + site.SavedSlot
					if savedSlot >= 0 && savedSlot < len(st.stack) {
						callerBase := int(st.stack[savedSlot].AsInt64())
						st.base = callerBase
						caller.baseOffset = callerBase
						vm.activeBaseOffset = callerBase
					}
				}
				callerIP = site.GuardIP
				caller.ip = callerIP
			}
			ip = callerIP
			st.ip = callerIP

			if callerCO != nil {
				if deferTB {
					vm.deferredTBs = append(vm.deferredTBs, deferredTBEntry{
						co:            callerCO,
						ip:            callerIP,
						globals:       st.globals,
						cells:         st.cells,
						inlineCallee:  poppedDefInlineCallee,
						inlineIP:      poppedDefInlineIP,
						inlineGlobals: poppedDefInlineGlobals,
						inlineCells:   poppedDefInlineCells,
					})
					hasTB = true
				} else {
					line := callerCO.LineAt(callerIP)
					frameVal := vm.materializeFrame(st.frameIdx)
					if poppedInlineCallee != nil {
						poppedInlineCallee.Back = frameVal
					}
					curTB = val.NewTracebackVal(frameVal, line, callerIP, curTB)
					hasTB = true
					if exc.IsInstance() {
						exc.AsInstance().SetAttr(nameTraceback, curTB)
					}
				}
			}
			continue
		}

		if (vm.frames[st.frameIdx].flags & frameFlagHasShadow) != 0 {
			vm.frames[st.frameIdx].flags &^= frameFlagHasShadow
			if st.frameIdx < len(vm.frameAux) {
				if curShadow := vm.frameAux[st.frameIdx].shadowFrame; curShadow != nil {
					curShadow.Detach()
					vm.frameAux[st.frameIdx].shadowFrame = nil
				}
			}
		}
		for _, f := range pendingDetach {
			f.Detach()
		}
		if deferTB {
			vm.materializeDeferredTB(exc)
		}

		vm.unhandledException = exc
		val.ClearEphemeral(exc)
		vm.lastException = exc
		if st.activeGen != nil {
			st.activeGen.State = val.GenClosed
			vm.releaseGeneratorStack(st.activeGen)
		}
		if st.activeCoro != nil {
			st.activeCoro.State = val.CoroClosed
			vm.releaseCoroutineStack(st.activeCoro)
		}
		if st.activeAsyncGen != nil {
			st.activeAsyncGen.State = val.AsyncGenClosed
			st.activeAsyncGen.AgAwait = val.NoneVal()
			st.activeAsyncGen.SuspendedOnAwait = false
			vm.releaseAsyncGenStack(st.activeAsyncGen)
		}
		st.result = val.NoneVal()
		return 0, 0, ctlExit
	}
}

func ensureStack(stack []val.Value, minCap int) []val.Value {
	if minCap <= len(stack) {
		return stack
	}
	if minCap <= cap(stack) {
		return stack[:cap(stack)]
	}
	newCap := len(stack) * 2
	if newCap < minCap {
		newCap = minCap + 256
	}
	newStack := make([]val.Value, newCap)
	copy(newStack, stack)
	return newStack
}

// interpreterSafepoint is a safepoint for the Go runtime.
//
// The interpreter executes long stretches of bytecode without calling into the
// Go runtime, so the garbage collector could not preempt it and its mark
// phase stalled until the bytecode ran out. This function is called from the
// dispatch loop, which lets the collector finish a cycle and lets the
// scheduler run the other goroutines.
//
//go:noinline
func interpreterSafepoint() {
}

// The method names that the call fast paths compare against. They are
// interned once, so the comparison is a word compare instead of a call into
// the value package: the dispatch loop is too large for the Go inliner, so
// every call there is a real call.
var (
	nameStringIO = val.InternString("StringIO")
	nameEnter    = val.InternString("__enter__")
	nameGetValue = val.InternString("getvalue")
	nameRead     = val.InternString("read")
	nameWrite    = val.InternString("write")
)

// prepareStoreAttr prepares a value for an attribute store and resolves the
// instance the store targets. The interpreter loop used to make three
// separate calls for this, which cost more in call overhead than the checks
// themselves.
func (vm *VM) prepareStoreAttr(obj, v val.Value) (*val.PyInstance, *val.PyType, bool) {
	val.ClearEphemeral(v)
	if v.IsString() {
		val.DetachStringBuf(v)
	}
	if v.Kind() == val.KindMemoryView {
		v.AsMemoryView().Escaped = true
	}
	if !obj.IsInstance() {
		return nil, nil, false
	}
	inst := obj.AsInstance()
	typ := inst.Header.Type
	if inst.Shape == nil || typ == nil {
		return nil, nil, false
	}
	return inst, typ, true
}

// prepareReturnValue releases the spare capacity of a returned string and
// marks a returned memory view as shared.
func (vm *VM) prepareReturnValue(v val.Value) {
	if v.IsString() {
		val.DetachStringBuf(v)
	}
	if v.Kind() == val.KindMemoryView {
		v.AsMemoryView().Escaped = true
	}
}

// storeFastValue publishes a value into a local slot. It merges the three
// separate calls the interpreter loop used to make.
func (vm *VM) storeFastValue(old, incoming val.Value, key uint32) {
	if incoming.IsString() {
		val.DetachStringBuf(incoming)
	}
	if old.Kind() == val.KindMemoryView && old != incoming {
		mv := old.AsMemoryView()
		if !mv.Escaped {
			vm.recycleMemoryView(mv)
		}
	}
	if incoming.Kind() == val.KindMemoryView {
		mv := incoming.AsMemoryView()
		switch {
		case mv.OwnerKey == 0:
			mv.OwnerKey = key
		case mv.OwnerKey != key:
			mv.Escaped = true
		}
	}
}

func (vm *VM) runFrame(co *CodeObject, startBase int, startSP int, startFrameIdx int, startCells []val.Value, startGlobals *val.PyDict, startLocals val.Value, stack []val.Value, activeGen *val.PyGenerator, activeCoro *val.PyCoroutine) (res val.Value) {
	savedActiveState := vm.activeState
	if savedActiveState != nil {
		vm.flushActiveFrame()
	}
	savedCtxStack := vm.execCtx.Stack
	savedCtxSP := vm.execCtx.SP
	wasVMStack := len(savedCtxStack) > 0 && len(vm.stack) > 0 && &savedCtxStack[0] == &vm.stack[0]
	vm.execCtx.Stack = stack
	vm.execCtx.SP = startSP
	savedActiveCO := vm.activeCO
	savedActiveBaseOffset := vm.activeBaseOffset
	savedActiveCells := vm.activeCells
	savedActiveCellPtrs := vm.activeCellPtrs
	savedActiveFrameIdx := vm.activeFrameIdx
	st := vm.acquireLoopState()
	var cellPtrs []*val.PyCell
	ownCellPtrs := false
	switch {
	case activeGen != nil && len(activeGen.CellPtrs) > 0:
		cellPtrs = activeGen.CellPtrs
	case activeCoro != nil && len(activeCoro.CellPtrs) > 0:
		cellPtrs = activeCoro.CellPtrs
	case len(startCells) > 0:
		cellPtrs = vm.acquireGenCellPtrs(len(startCells))
		for i, c := range startCells {
			cellPtrs[i] = c.AsCell()
		}
		switch {
		case activeGen != nil:
			activeGen.CellPtrs = cellPtrs
		case activeCoro != nil:
			activeCoro.CellPtrs = cellPtrs
		default:
			ownCellPtrs = true
		}
	}
	defer func() {
		if st.frameIdx > vm.maxFrameIdx {
			vm.maxFrameIdx = st.frameIdx
		}
		if st.stackIsVM {
			hw := st.base + 256
			if st.curCO != nil && st.curCO.NumLocals+st.curCO.MaxStackSize > 256 {
				hw = st.base + st.curCO.NumLocals + st.curCO.MaxStackSize
			}
			if hw > vm.maxSP {
				vm.maxSP = hw
			}
		}
		if wasVMStack {
			vm.execCtx.Stack = vm.stack
		} else {
			vm.execCtx.Stack = savedCtxStack
		}
		vm.execCtx.SP = savedCtxSP
		vm.activeCO = savedActiveCO
		vm.activeBaseOffset = savedActiveBaseOffset
		vm.activeCells = savedActiveCells
		vm.activeCellPtrs = savedActiveCellPtrs
		vm.activeFrameIdx = savedActiveFrameIdx
		vm.activeState = savedActiveState
		st.cellPtrs = nil
		if ownCellPtrs {
			vm.releaseCellPtrSlice(cellPtrs)
		}
		vm.releaseLoopState(st)
	}()

	ip := co.EntryIP
	if activeGen != nil {
		if activeGen.State != val.GenCreated {
			ip = activeGen.IP
		}
	} else if activeCoro != nil {
		if activeCoro.State != val.CoroCreated {
			ip = activeCoro.IP
		}
	}
	globals := startGlobals
	if globals == nil {
		globals = vm.globals
	}

	st.curCO = co
	st.consts = co.Consts
	st.frameIdx = startFrameIdx
	st.startFrameIdx = startFrameIdx
	st.genFrameIdx = -1
	if activeGen != nil || activeCoro != nil {
		st.genFrameIdx = startFrameIdx
	}
	if startFrameIdx > vm.maxFrameIdx {
		vm.maxFrameIdx = startFrameIdx
	}
	st.base = startBase
	st.cells = startCells
	st.cellPtrs = cellPtrs
	st.globals = globals
	st.curLocals = startLocals
	st.activeGen = activeGen
	st.delegatedRoot = vm.pendingDelegatedRoot
	vm.pendingDelegatedRoot = nil
	st.activeCoro = activeCoro
	st.ip = ip
	st.sp = startSP
	st.periodicTick = 0

	vm.activeCO = co
	vm.activeBaseOffset = startBase
	vm.activeCells = startCells
	vm.activeCellPtrs = cellPtrs
	vm.activeFrameIdx = startFrameIdx

	minStack := startBase + max(256, co.NumLocals+max(co.MaxStackSize, len(co.Code))+64)
	if minStack > len(stack) {
		stack = vm.growStack(st, stack, minStack)
	}
	st.stack = stack
	st.stackIsVM = activeGen == nil && activeCoro == nil && len(vm.stack) > 0 && &stack[0] == &vm.stack[0]
	if st.stackIsVM && minStack > vm.maxSP {
		vm.maxSP = minStack
	}

	st.cache = vm.cacheFor(co)
	st.codePtr, st.codeLen = vm.loadWindow(co, st.cache)
	st.consts = st.cache.frameConsts(co)
	vm.activeState = st

	if st.cache.tier2Done == 0 && !co.IsGenerator && !co.IsCoroutine && !co.IsAsyncGenerator {
		maybeOptimizeCodeObject(vm, co, st.cache)
		if atomic.LoadInt32(&co.StreamGen) != st.cache.streamGen {
			st.codePtr, st.codeLen = vm.loadWindow(co, st.cache)
		} else {
			st.codePtr = st.cache.codePtr
			st.codeLen = st.cache.codeLen
		}
	}

	if (activeGen != nil || activeCoro != nil) && vm.execCtx.HasException() {
		exc := vm.execCtx.ActiveException
		vm.execCtx.ClearException()
		unwindIP := ip
		if unwindIP > 0 && (unwindIP >= st.codeLen || Opcode(*(*uint32)(unsafe.Add(st.codePtr, uintptr(unwindIP-1)*4))>>24) == OP_YIELD_VALUE) {
			unwindIP = ip - 1
		}
		st.raiseExc = exc
		newIP, newSP, ctl := vm.unwind(st, unwindIP)
		if ctl == ctlExit {
			return st.result
		}
		st.ip = newIP
		st.sp = newSP
	}

	return vm.runLoopWithGlobals(st)
}

func (vm *VM) runLoopWithGlobals(st *loopState) val.Value {
	var (
		ip            = st.ip
		sp            = st.sp
		stackPtr      = unsafe.Pointer(unsafe.SliceData(st.stack))
		locals        = unsafe.Add(stackPtr, uintptr(st.base)*16)
		constsPtr     = unsafe.Pointer(unsafe.SliceData(st.consts))
		codePtr       = st.codePtr
		ctl           loopCtl
		pushFn        *val.PyFunction
		pushCache     *VMCodeCache
		pushTotalArgs int
	)

	for {
		inst := *(*uint32)(unsafe.Add(codePtr, uintptr(ip)*4))
		op := Opcode(inst >> 24)
		recordOpcode(op)

		switch op {
		case OP_LOAD_CONST:
			bx := uint16(inst)
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = *(*val.Value)(unsafe.Add(constsPtr, uintptr(bx)*16))
			sp++
			ip++
			continue

		case OP_LOAD_FAST:
			bx := uint16(inst)
			if bx < 256 {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = *(*val.Value)(unsafe.Add(locals, uintptr(uint8(bx))*16))
				sp++
				ip++
				continue
			}
			ip, sp, ctl = vm.opLoadFastWide(st, inst, ip, sp)
		case OP_LOAD_FAST_CONST:
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = *(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst>>16))*16))
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp+1)*16)) = *(*val.Value)(unsafe.Add(constsPtr, uintptr(uint16(inst))*16))
			sp += 2
			ip += 2
			continue
		case OP_LOAD_CONST_2:
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = *(*val.Value)(unsafe.Add(constsPtr, uintptr(uint8(inst>>8))*16))
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp+1)*16)) = *(*val.Value)(unsafe.Add(constsPtr, uintptr(uint8(inst))*16))
			sp += 2
			ip += 2
			continue
		case OP_LOAD_CONST_FAST:
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = *(*val.Value)(unsafe.Add(constsPtr, uintptr(uint16(inst))*16))
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp+1)*16)) = *(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst>>16))*16))
			sp += 2
			ip += 2
			continue
		case OP_LOAD_FAST_2:
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = *(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst>>8))*16))
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp+1)*16)) = *(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst))*16))
			sp += 2
			ip += 2
			continue
		case OP_STORE_LOAD_FAST:
			v := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			dst := uint8(inst >> 8)
			srcReg := uint8(inst)
			*(*val.Value)(unsafe.Add(locals, uintptr(dst)*16)) = v
			if dst != srcReg {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = *(*val.Value)(unsafe.Add(locals, uintptr(srcReg)*16))
			}
			ip += 2
			continue
		case OP_POP_LOAD_FAST:
			if !vm.hasTrackedViews && uint16(inst) < 256 {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = *(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst))*16))
				ip += 2
				continue
			}
			ip, sp, ctl = vm.opPopLoadFastSlow(st, inst, ip, sp)
		case OP_LOAD_GLOBAL, OP_LOAD_GLOBAL_FAST, OP_STORE_FAST_LOAD_GLOBAL, OP_LOAD_FAST_LOAD_GLOBAL:
			// Fused tails share the OP_LOAD_GLOBAL body below: both arms perform
			// their infallible stack half first, reconstruct the native
			// OP_LOAD_GLOBAL word, force op and pre-advance ip onto the trailer
			// word, which is exactly the original global load's IC slot.
			if op == OP_STORE_FAST_LOAD_GLOBAL {
				sp--
				*(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst))*16)) = *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16))
				inst = Encode(OP_LOAD_GLOBAL, 0, uint16(uint8(inst>>8)))
				op = OP_LOAD_GLOBAL
				ip++
				goto opLoadGlobalBody
			}
			if op == OP_LOAD_FAST_LOAD_GLOBAL {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = *(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst))*16))
				sp++
				inst = Encode(OP_LOAD_GLOBAL, 0, uint16(uint8(inst>>8)))
				op = OP_LOAD_GLOBAL
				ip++
				goto opLoadGlobalBody
			}
		opLoadGlobalBody:
			if st.globals.Header.Type == val.DictType || st.globals.Header.Type == nil {
				globVer := atomic.LoadUint64(&st.globals.VersionTag)
				entry := &st.cache.ic[ip]
				if entry.ExpectedTypeVer == globVer &&
					(entry.Kind == ICKindGlobal || (entry.Kind == ICKindBuiltin && entry.ExpectedAuxVer == atomic.LoadUint64(&vm.builtins.VersionTag))) {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = entry.CachedVal
					if op == OP_LOAD_GLOBAL_FAST {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp+1)*16)) = *(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst))*16))
						sp += 2
						ip += 2
						continue
					}
					sp++
					ip++
					continue
				}
			}
			if op == OP_LOAD_GLOBAL_FAST {
				ip, sp, ctl = vm.opLoadGlobalFastSlow(st, inst, ip, sp)
			} else {
				ip, sp, ctl = vm.opLoadGlobalSlow(st, inst, ip, sp)
			}
		case OP_STORE_FAST:
			bx := uint16(inst)
			if bx < 256 {
				sp--
				*(*val.Value)(unsafe.Add(locals, uintptr(uint8(bx))*16)) = *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16))
				ip++
				continue
			}
			ip, sp, ctl = vm.opStoreFastWide(st, inst, ip, sp)
		case OP_STORE_FAST_VIEW:
			bx := uint16(inst)
			if !vm.hasTrackedViews && bx < 256 {
				sp--
				*(*val.Value)(unsafe.Add(locals, uintptr(uint8(bx))*16)) = *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16))
				ip++
				continue
			}
			ip, sp, ctl = vm.opStoreFastView(st, inst, ip, sp)
		case OP_BINARY_ADD:
			b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
			if a.IsInt64() && b.IsInt64() {
				ai, bi := a.AsInt64(), b.AsInt64()
				sum := ai + bi
				if ((ai ^ sum) & (bi ^ sum)) >= 0 {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(sum)
					sp--
					ip++
					continue
				}
			} else if a.IsFloat64() && b.IsFloat64() {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Float64Val(a.AsFloat64() + b.AsFloat64())
				sp--
				ip++
				continue
			}
			ip, sp, ctl = vm.opBinarySlow(st, OP_BINARY_ADD, ip, sp)
		case OP_BINARY_SUB:
			b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
			if a.IsInt64() && b.IsInt64() {
				ai, bi := a.AsInt64(), b.AsInt64()
				diff := ai - bi
				if ((ai ^ bi) & (ai ^ diff)) >= 0 {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(diff)
					sp--
					ip++
					continue
				}
			}
			ip, sp, ctl = vm.opBinarySlow(st, OP_BINARY_SUB, ip, sp)
		case OP_BINARY_SUBSCR, OP_LOAD_CONST_SUBSCR:
			if op == OP_LOAD_CONST_SUBSCR {
				// Infallible first half; ip++ lands on the OP_NOP trailer that
				// now occupies the subscript's original IP, so the shared body
				// below sees the exact ip the native OP_BINARY_SUBSCR would.
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = *(*val.Value)(unsafe.Add(constsPtr, uintptr(uint16(inst))*16))
				sp++
				ip++
				goto opBinarySubscrBody
			}
		opBinarySubscrBody:
			key := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			obj := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
			switch {
			case obj.IsList() && key.IsInt64() && obj.AsList().Header.Type == val.ListType:
				items := obj.AsList().Items
				k := key.AsInt64()
				if uint64(k) < uint64(len(items)) {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = items[k]
					sp--
					ip++
					continue
				}
			case obj.IsTuple() && key.IsInt64() && obj.AsTuple().Header.Type == val.TupleType:
				items := obj.AsTuple().Items
				k := key.AsInt64()
				if uint64(k) < uint64(len(items)) {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = items[k]
					sp--
					ip++
					continue
				}
			case val.IsInlineStrASCII(obj) && key.IsInt64():
				raw := obj.RawNum()
				k := key.AsInt64()
				if uint64(k) < (raw & 0xFF) {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.InlineByteCharVal(byte(raw >> ((uint(k) + 1) * 8)))
					sp--
					ip++
					continue
				}
			case obj.IsDict() && obj.AsDict().Header.Type == val.DictType &&
				(key.IsInt64() || key.IsInlineStr() || (key.IsString() && key.AsStringObj().Header.Type == val.StrType)):
				if v, ok := obj.AsDict().Get(key); ok {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = v
					sp--
					ip++
					continue
				}
			case obj.Kind() == val.KindInstance:
				if entry := &st.cache.ic[ip]; entry.Kind == ICKindGetItemDunder && !vm.hasTrackedViews {
					if (*val.PyInstance)(unsafe.Pointer(obj.HeaderPtr())).Shape != nil && (*val.PyInstance)(unsafe.Pointer(obj.HeaderPtr())).Shape.ID == entry.ExpectedShapeID {
						if (*val.PyInstance)(unsafe.Pointer(obj.HeaderPtr())).Header.Type != nil && (*val.PyInstance)(unsafe.Pointer(obj.HeaderPtr())).Header.Type.Version() == entry.ExpectedTypeVer {
							if cc := entry.CalleeCache; cc != nil && cc.owner == vm && cc.co != nil && atomic.LoadInt32(&cc.co.StreamGen) == cc.streamGen {
								st.periodicTick++
								if (st.periodicTick&0xFF) != 0 && st.frameIdx+2 <= len(vm.frames) && sp-2+max(256, cc.co.NumLocals+64) <= len(st.stack) {
									vm.frames[st.frameIdx].ip = ip
									pushFn = (*val.PyFunction)(unsafe.Pointer(entry.CachedVal.HeaderPtr()))
									pushCache = cc
									pushTotalArgs = 2
									goto pushFrame
								}
							}
						}
					}
				}
			}
			ip, sp, ctl = vm.opBinarySubscrSlow(st, ip, sp)
		case OP_JUMP_IF_FALSE:
			sp--
			cond := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16))
			if !cond.IsTruthy() {
				ip = int(uint16(inst))
			} else {
				ip++
			}
			continue
		case OP_JUMP_IF_TRUE:
			sp--
			cond := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16))
			if cond.IsTruthy() {
				ip = int(uint16(inst))
			} else {
				ip++
			}
			continue
		case OP_JUMP_IF_TRUE_OR_POP, OP_JUMP_IF_FALSE_OR_POP:
			cond := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			if cond.IsTruthy() == (op == OP_JUMP_IF_TRUE_OR_POP) {
				ip = int(uint16(inst))
			} else {
				sp--
				ip++
			}
			continue

		case OP_JUMP, OP_POP_JUMP:
			if op == OP_POP_JUMP {
				// Exact OP_POP_TOP semantics for the discarded statement
				// value; the fused word already carries the jump target in Bx,
				// and ip++ lands on the trailer so the shared OP_JUMP body
				// below runs its backward-jump tick/safepoint checks with the
				// original ip.
				sp--
				if vm.hasTrackedViews {
					vm.opReclaimPopTop(*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)))
				}
				ip++
				goto opJumpBody
			}
		opJumpBody:
			target := int(uint16(inst))
			if target <= ip {
				st.periodicTick++
				if (st.periodicTick&0xFF) == 0 ||
					atomic.LoadInt32(&st.curCO.IsTier2Optimized) == 0 ||
					atomic.LoadInt32(&st.curCO.StreamGen) != st.cache.streamGen ||
					vm.signalsPending() {
					ip, sp, ctl = vm.opJumpSlow(st, target, ip, sp)
					break
				}
			}
			ip = target
			continue
		case OP_CALL:
			ip, sp, ctl = vm.opCallSlow(st, inst, ip, sp)
		case OP_CALL_PY_EXACT_ARGS:
			argc := int(uint8(inst >> 16))
			newBase := sp - argc
			retSP := newBase - 1
			target := *(*val.Value)(unsafe.Add(stackPtr, uintptr(retSP)*16))
			entry := &st.cache.ic[ip]
			if target == entry.CachedVal && !vm.hasTrackedViews {
				fn := target.AsFunction()
				cc := entry.CalleeCache
				if cc != nil && cc.owner == vm && cc.co != nil &&
					fn.Code.HeaderPtr() == &cc.co.Header &&
					len(fn.Defaults) == 0 && fn.KwDefaults == nil &&
					atomic.LoadInt32(&cc.co.StreamGen) == cc.streamGen {
					callee := cc.co
					st.periodicTick++
					if (st.periodicTick&0xFF) != 0 &&
						st.frameIdx+2 <= len(vm.frames) &&
						newBase+max(256, callee.NumLocals+64) <= len(st.stack) {
						pushFn = fn
						pushCache = cc
						// Negative bitwise-complement encodes retSP = newBase - 1 (popping callable slot).
						pushTotalArgs = ^argc
						goto pushFrame
					}
				}
			}
			ip, sp, ctl = vm.opCallSlow(st, inst, ip, sp)
		case OP_CALL_LEN:
			if *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) == vm.builtinLen {
				arg := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
				var n int
				lenHit := true
				switch {
				case arg.IsList() && arg.AsList().Header.Type == val.ListType:
					n = len(arg.AsList().Items)
				case arg.IsTuple() && arg.AsTuple().Header.Type == val.TupleType:
					n = len(arg.AsTuple().Items)
				case arg.IsDict() && arg.AsDict().Header.Type == val.DictType:
					n = arg.AsDict().Len()
				case val.IsInlineStrASCII(arg):
					n = int(arg.RawNum() & 0xFF)
				case arg.IsInlineStr() || (arg.IsString() && arg.AsStringObj().Header.Type == val.StrType):
					n = wtf8StringLen(arg.AsString())
				default:
					lenHit = false
				}
				if lenHit {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(int64(n))
					sp--
					ip++
					continue
				}
			}
			ip, sp, ctl = vm.opCallLenSlow(st, inst, ip, sp)
		case OP_CALL_ISINSTANCE:
			target := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-3)*16))
			if target == vm.builtinIsInstance {
				cls := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
				if cls.IsType() {
					tp := cls.AsType()
					meta := tp.Header.Type
					if meta == nil || meta == val.TypeType {
						oh := (*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)).HeaderPtr()
						if oh != nil && (oh.Type == tp || (oh.Type == nil && ((oh.Kind == val.KindInlineStr && tp == val.StrType) || (oh.Kind == val.KindInt64 && tp == val.IntType)))) {
							*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-3)*16)) = val.BoolVal(true)
							sp -= 2
							ip++
							continue
						}
					}
				} else if cls.IsTuple() {
					entry := &st.cache.ic[ip]
					if entry.Kind == ICKindIsinstanceTuple && entry.CachedVal.HeaderPtr() == cls.HeaderPtr() {
						if oh := (*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)).HeaderPtr(); oh != nil && oh.Type != nil && entry.ExpectedTypeVer == oh.Type.Version() {
							*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-3)*16)) = val.BoolVal(entry.SlotIndex != 0)
							sp -= 2
							ip++
							continue
						}
					}
				}
			}
			ip, sp, ctl = vm.opCallIsInstanceSlow(st, inst, ip, sp)
		case OP_CALL_HASATTR:
			if int(uint8(inst>>16)) == 2 && !vm.hasTrackedViews && !val.MultiThreadedFlag.Load() {
				haNewBase := sp - 2
				haRetSP := haNewBase - 1
				if *(*val.Value)(unsafe.Add(stackPtr, uintptr(haRetSP)*16)) == vm.builtinHasattr {
					haObj := *(*val.Value)(unsafe.Add(stackPtr, uintptr(haNewBase)*16))
					haName := *(*val.Value)(unsafe.Add(stackPtr, uintptr(haNewBase+1)*16))
					if haInst := haObj.AsInstanceChecked(); haInst != nil && haInst.Shape != nil {
						if haTp := haInst.Header.Type; haTp != nil {
							if uint(ip) < uint(len(st.cache.attrQueryPIC)) {
								haPIC := &st.cache.attrQueryPIC[ip]
								haVer := haTp.Version()
								haSID := haInst.Shape.ID
								haE := &haPIC[0]
								if haE.Kind == attrQueryNone || haE.TypeVer != haVer || haE.ShapeID != haSID || haE.Name != haName {
									haE = &haPIC[1]
									if haE.Kind == attrQueryNone || haE.TypeVer != haVer || haE.ShapeID != haSID || haE.Name != haName {
										haE = nil
									}
								}
								if haE != nil {
									if haE.SlotIndex == attrQueryMissingSlot {
										*(*val.Value)(unsafe.Add(stackPtr, uintptr(haRetSP)*16)) = val.BoolVal(false)
										sp = haRetSP + 1
										ip++
										continue
									}
									if haE.SlotIndex >= 0 && (haE.Kind != attrQuerySlot || (uint(haE.SlotIndex) < uint(len(haInst.Slots)) && !haInst.Slots[haE.SlotIndex].IsUnbound())) {
										*(*val.Value)(unsafe.Add(stackPtr, uintptr(haRetSP)*16)) = val.BoolVal(true)
										sp = haRetSP + 1
										ip++
										continue
									}
								}
							}
						}
					}
				}
			}
			ip, sp, ctl = vm.opCallHasattr(st, inst, ip, sp)
		case OP_CALL_GETATTR:
			ip, sp, ctl = vm.opCallGetattr(st, inst, ip, sp)
		case OP_CALL_BUILTIN_FAST:
			argc := int(uint8(inst >> 16))
			newBase := sp - argc
			retSP := newBase - 1
			target := *(*val.Value)(unsafe.Add(stackPtr, uintptr(retSP)*16))
			if target == vm.builtinRange && argc == 1 {
				arg0 := *(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase)*16))
				if arg0.IsInt64() {
					stop := arg0.AsInt64()
					if stop >= 0 && stop <= 0x7FFFFFFF {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(retSP)*16)) = val.RangeVal(0, int32(stop))
						sp = retSP + 1
						ip++
						continue
					}
				}
			}
			ip, sp, ctl = vm.opCallBuiltinFast(st, inst, ip, sp)
		case OP_CALL_METHOD_DESCR_FAST, OP_CALL_FAST_ATTR_DESCR:
			isFastAttr := op == OP_CALL_FAST_ATTR_DESCR
			var argc, newBase int
			var receiver val.Value
			canRun := !vm.hasTrackedViews
			if isFastAttr {
				argc = int(uint8(inst))
				canRun = canRun && argc <= 2 && sp < len(st.stack)
				newBase = sp - argc
				receiver = *(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst>>16))*16))
			} else {
				argc = int(uint8(inst >> 16))
				newBase = sp - argc - 1
				receiver = *(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase)*16))
			}
			entry := &st.cache.ic[ip]
			if canRun && entry.Kind == ICKindMethodDescr && entry.NativeFn != nil {
				matched := false
				if entry.ExpectedShapeID == 0 {
					if hdr := receiver.HeaderPtr(); hdr != nil &&
						hdr.Kind != val.KindInstance && hdr.Kind != val.KindSuper && hdr.Kind != val.KindModule && hdr.Kind != val.KindType {
						tp := hdr.Type
						if tp == nil && hdr.Kind == val.KindInlineStr {
							tp = val.StrType
						}
						if tp != nil && tp.Version() == entry.ExpectedTypeVer {
							matched = true
						}
					}
				} else if instObj := receiver.AsInstanceChecked(); instObj != nil && instObj.Shape != nil &&
					instObj.Shape.ID == entry.ExpectedShapeID && instObj.Header.Type.Version() == entry.ExpectedTypeVer {
					matched = true
				}
				if matched && (argc != 1 || (entry.CachedVal != val.StrJoinBuiltin && entry.CachedVal != val.ListExtendBuiltin) ||
					!(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)).IsGenerator()) {
					if isFastAttr {
						switch argc {
						case 2:
							*(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase+2)*16)) = *(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase+1)*16))
							*(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase+1)*16)) = *(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase)*16))
						case 1:
							*(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase+1)*16)) = *(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase)*16))
						}
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase)*16)) = receiver
						sp++
					}
					st.ip = ip
					vm.frames[st.frameIdx].ip = ip
					vm.execCtx.SP = sp
					res := entry.NativeFn(&vm.execCtx, entry.CachedVal, unsafe.Slice((*val.Value)(unsafe.Add(stackPtr, uintptr(newBase)*16)), argc+1), nil)
					if !vm.execCtx.HasException() &&
						unsafe.Pointer(unsafe.SliceData(vm.execCtx.Stack)) == stackPtr &&
						(!st.stackIsVM || unsafe.Pointer(unsafe.SliceData(vm.stack)) == stackPtr) {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase)*16)) = res
						sp = newBase + 1
						if isFastAttr {
							ip += 2
						} else {
							ip++
						}
						continue
					}
					ip, sp, ctl = vm.finishMethodDescrFast(st, ip, sp, newBase, res)
					break
				}
			}
			if isFastAttr {
				ip, sp, ctl = vm.dispatchColdOpcode(st, op, inst, ip, sp)
			} else {
				ip, sp, ctl = vm.opCallMethodDescrFast(st, inst, ip, sp)
			}
		case OP_CALL_BOUND_NATIVE:
			ip, sp, ctl = vm.opCallBoundNative(st, inst, ip, sp)
		case OP_CALL_TYPE_INIT:
			argc := int(uint8(inst >> 16))
			initBase := sp - argc - 1
			target := *(*val.Value)(unsafe.Add(stackPtr, uintptr(initBase)*16))
			entry := &st.cache.ic[ip]
			if !vm.hasTrackedViews && target == entry.CachedVal && entry.SlotIndex == 0 {
				tp := target.AsType()
				meta := tp.Header.Type
				if tp.Version() == entry.ExpectedTypeVer && (meta == nil || meta == val.TypeType) && entry.ExpectedAuxVer == 0 {
					cc := entry.CalleeCache
					if cc == nil {
						if argc == 0 && !tp.HasInit() {
							instObj := val.NewInstanceOfType(tp)
							stackPtr = unsafe.Pointer(unsafe.SliceData(st.stack))
							*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = instObj
							ip++
							continue
						}
					} else if initFn := tp.DunderInitVal(); initFn.IsFunction() {
						fn := initFn.AsFunction()
						if cc.owner == vm && cc.co != nil &&
							fn.Code.HeaderPtr() == &cc.co.Header &&
							len(fn.Defaults) == 0 && fn.KwDefaults == nil &&
							atomic.LoadInt32(&cc.co.StreamGen) == cc.streamGen {
							callee := cc.co
							totalArgs := argc + 1
							if totalArgs == callee.NumParams && callee.KWOnlyArgCount == 0 &&
								(callee.Flags&(CO_VARARGS|CO_VARKEYWORDS)) == 0 && !callee.HasCellVars {
								st.periodicTick++
								if (st.periodicTick&0xFF) != 0 &&
									st.frameIdx+2 <= len(vm.frames) &&
									initBase+max(256, callee.NumLocals+64) <= len(st.stack) {
									pushFn = fn
									pushCache = cc
									pushTotalArgs = totalArgs | 0x40000000
									goto pushFrame
								}
							}
						}
					}
				}
			}
			ip, sp, ctl = vm.opCallTypeInit(st, inst, ip, sp)
		case OP_CALL_METHOD_PIC:
			argc := int(uint8(inst >> 16))
			newBase := sp - argc - 1
			receiver := *(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase)*16))
			totalArgs := argc + 1
			if !vm.hasTrackedViews && receiver.IsInstance() && uint(ip) < uint(len(st.cache.methodPIC)) {
				instObj := receiver.AsInstance()
				instShape := instObj.Shape
				instType := instObj.Header.Type
				pic := &st.cache.methodPIC[ip]
				var targetFn *val.PyFunction
				if instShape != nil {
					instID := instShape.ID
					instVer := instType.Version()
					if e := &pic[0]; e.Shape != nil && e.Shape.ID == instID && instVer == e.TypeVersion && e.TargetFn != nil {
						targetFn = e.TargetFn
					} else if e := &pic[1]; e.Shape != nil && e.Shape.ID == instID && instVer == e.TypeVersion && e.TargetFn != nil {
						targetFn = e.TargetFn
					}
				}
				if targetFn != nil {
					callee := AsCodeObject(targetFn.Code)
					if !callee.IsGenerator && !callee.IsCoroutine &&
						callee.SimplePositionalOnly && totalArgs == callee.PositionalParamCount &&
						len(callee.CellVars) == 0 && (len(callee.FreeVars) == 0 || targetFn.Closure != nil) &&
						st.frameIdx+2 <= len(vm.frames) &&
						newBase+max(256, callee.NumLocals+64) <= len(st.stack) &&
						(len(callee.ExceptionTable) > 0 || atomic.LoadInt32(&callee.IsTier2Optimized) != 0) {
						pc := st.cache
						if callee != st.curCO {
							pc = (*VMCodeCache)(atomic.LoadPointer(&callee.primary))
						}
						if pc != nil && pc.owner == vm && atomic.LoadInt32(&callee.StreamGen) == pc.streamGen {
							pushFn = targetFn
							pushCache = pc
							pushTotalArgs = totalArgs
							goto pushFrame
						}
					}
				}
			}
			ip, sp, ctl = vm.opCallMethodPICSlow(st, inst, ip, sp)
		case OP_RETURN, OP_RETURN_CONST, OP_RETURN_FAST:
			var retVal val.Value
			switch op {
			case OP_RETURN_CONST:
				retVal = *(*val.Value)(unsafe.Add(constsPtr, uintptr(uint16(inst))*16))
				ip++
			case OP_RETURN_FAST:
				retVal = *(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst))*16))
				ip++
			default:
				sp--
				retVal = *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16))
			}
			if sp > st.base+st.curCO.EffectiveLocals {
				vm.releaseDeadEphemeralIters(st.stack[st.base+st.curCO.EffectiveLocals : sp])
			}
			if retVal.IsString() || retVal.Kind() == val.KindMemoryView {
				vm.prepareReturnValue(retVal)
			}
			if st.frameIdx > st.startFrameIdx && st.frameIdx != st.genFrameIdx && (vm.frames[st.frameIdx].flags&frameFlagHasShadow) == 0 {
				caller := &vm.frames[st.frameIdx-1]
				if (caller.flags&frameFlagSlowReturn) == 0 && !st.curCO.VarKWSafe &&
					st.cells == nil && st.curLocals.IsNone() &&
					len(vm.excStack) <= int(caller.excStackLen) && caller.cache != nil {
					if (caller.flags & frameFlagInit) != 0 {
						if !retVal.IsNone() {
							goto returnSlow
						}
						retVal = caller.initInstance
						caller.flags &^= frameFlagInit
						caller.initInstance = val.Value{}
					}
					st.frameIdx--
					if (caller.flags & frameFlagSameGlobals) == 0 {
						st.globals = caller.globals
					}
					if caller.cache == st.cache {
						ip = caller.ip
						st.base = caller.baseOffset
						locals = unsafe.Add(stackPtr, uintptr(st.base)*16)
						vm.activeBaseOffset = st.base
						vm.activeFrameIdx = st.frameIdx
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(caller.retSP)*16)) = retVal
						sp = caller.retSP + 1
						continue
					}
					cc := caller.cache
					co := cc.co
					consts := co.Consts
					if cc.inlineConsts != nil {
						consts = cc.inlineConsts
					}
					st.curCO = co
					codePtr = cc.codePtr
					st.codePtr = codePtr
					st.codeLen = cc.codeLen
					st.consts = consts
					constsPtr = unsafe.Pointer(unsafe.SliceData(consts))
					ip = caller.ip
					st.base = caller.baseOffset
					locals = unsafe.Add(stackPtr, uintptr(st.base)*16)
					vm.activeCO = co
					vm.activeBaseOffset = st.base
					vm.activeFrameIdx = st.frameIdx
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(caller.retSP)*16)) = retVal
					sp = caller.retSP + 1
					st.cache = cc
					continue
				}
			}
		returnSlow:
			ip, sp, ctl = vm.opReturnSlow(st, ip, sp, retVal)
		case OP_LOAD_FAST_ATTR:
			if instObj := (*val.Value)(unsafe.Add(locals, uintptr(uint8(inst>>16))*16)).AsInstanceChecked(); instObj != nil {
				instShape := instObj.Shape
				instType := instObj.Header.Type
				if instShape != nil && instType != nil && (instType.Flags&val.FlagCustomGetAttribute) == 0 && !val.MultiThreadedFlag.Load() {
					typeVer := instType.Version()
					if uint(ip+1) < uint(len(st.cache.attrPIC)) {
						pic := &st.cache.attrPIC[ip+1]
						if pic[0].Shape == instShape && pic[0].TypeVer == uint32(typeVer) {
							slotIdx := pic[0].SlotIndex
							if uint(slotIdx) < uint(len(instObj.Slots)) {
								v := instObj.Slots[slotIdx]
								if !v.IsUnbound() {
									*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = v
									sp++
									ip += 2
									continue
								}
							}
						}
					}
					if uint(ip+1) < uint(len(st.cache.ic)) {
						entry := &st.cache.ic[ip+1]
						if entry.Kind == ICKindProperty && entry.ExpectedTypeVer == typeVer {
							*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = val.ObjectVal(&instObj.Header)
							sp++
							ip++
							if Opcode(*(*uint32)(unsafe.Add(codePtr, uintptr(ip)*4))>>24) != OP_NOP {
								continue
							}
							goto loadAttrProp
						}
					}
				}
			}
			ip, sp, ctl = vm.opFastAttrSlow(st, inst, ip, sp)

		case OP_LOAD_ATTR:
			obj := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			var attrRes val.Value
			instObj := obj.AsInstanceChecked()
			switch {
			case instObj != nil:
				instShape := instObj.Shape
				instType := instObj.Header.Type
				if instShape != nil && instType != nil && (instType.Flags&val.FlagCustomGetAttribute) == 0 && !val.MultiThreadedFlag.Load() {
					typeVer := instType.Version()
					entry := &st.cache.ic[ip]
					if entry.ExpectedTypeVer == typeVer {
						switch entry.Kind {
						case ICKindSlotMember:
							slotIdx := entry.SlotIndex
							if uint(slotIdx) < uint(len(instObj.Slots)) {
								v := instObj.Slots[slotIdx]
								if !v.IsUnbound() {
									recordICSlowHit(ICKindSlotMember)
									attrRes = v
									goto loadAttrHit
								}
							}
						case ICKindProperty:
							goto loadAttrProp
						case ICKindClassAttr:
							if instShape.ID == entry.ExpectedShapeID {
								recordICSlowHit(ICKindClassAttr)
								attrRes = entry.CachedVal
								goto loadAttrHit
							}
						}
					}
					if uint(ip) < uint(len(st.cache.attrPIC)) {
						pic := &st.cache.attrPIC[ip]
						for k := range 4 {
							if pic[k].Shape == instShape && pic[k].TypeVer == uint32(typeVer) {
								slotIdx := pic[k].SlotIndex
								if uint(slotIdx) < uint(len(instObj.Slots)) {
									v := instObj.Slots[slotIdx]
									if !v.IsUnbound() {
										attrRes = v
										goto loadAttrHit
									}
								}
							}
						}
					}
					if instShape.ID == entry.ExpectedShapeID && typeVer == entry.ExpectedTypeVer && entry.Kind == ICKindInstanceSlot {
						slotIdx := entry.SlotIndex
						if uint(slotIdx) < uint(len(instObj.Slots)) {
							v := instObj.Slots[slotIdx]
							if !v.IsUnbound() {
								attrRes = v
								goto loadAttrHit
							}
						}
					}
				}
			case obj.IsTuple():
				tp := obj.HeaderPtr().Type
				if tp != nil && (tp.Flags&val.FlagCustomGetAttribute) == 0 && !val.MultiThreadedFlag.Load() {
					entry := &st.cache.ic[ip]
					if entry.ExpectedTypeVer == tp.Version() {
						switch entry.Kind {
						case ICKindTupleGetter:
							t := obj.AsTuple()
							if uint(entry.SlotIndex) < uint(len(t.Items)) {
								recordICSlowHit(ICKindTupleGetter)
								attrRes = t.Items[entry.SlotIndex]
								goto loadAttrHit
							}
						case ICKindProperty:
							goto loadAttrProp
						}
					}
				}
			case obj.IsType():
				cls := obj.AsType()
				meta := cls.Header.Type
				if meta == nil {
					meta = val.TypeType
				}
				entry := &st.cache.ic[ip]
				if entry.Kind == ICKindTypeAttr && entry.SlotIndex == 0 && entry.ExpectedTypeVer == cls.Version() && entry.ExpectedAuxVer == meta.Version() {
					recordICSlowHit(ICKindTypeAttr)
					attrRes = entry.CachedVal
					goto loadAttrHit
				}
			case obj.IsModule() && obj.AsModule().Header.Type == val.ModuleType:
				mod := obj.AsModule()
				entry := &st.cache.ic[ip]
				if entry.Kind == ICKindModuleAttr && entry.ExpectedTypeVer == atomic.LoadUint64(&mod.Dict.VersionTag) {
					attrRes = entry.CachedVal
					goto loadAttrHit
				}
			}
			ip, sp, ctl = vm.opLoadAttrSlow(st, inst, ip, sp)
			break
		loadAttrHit:
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = attrRes
			ip++
			continue
		case OP_STORE_ATTR:
			v := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
			obj := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			vhdr := v.HeaderPtr()
			if (vhdr == nil || ((vhdr.Flags&val.FlagEphemeralAll) == 0 && vhdr.Kind != val.KindMemoryView && (vhdr.Kind != val.KindString || (*val.PyString)(unsafe.Pointer(vhdr)).Buf == nil))) && !val.MultiThreadedFlag.Load() {
				if instObj := obj.AsInstanceChecked(); instObj != nil {
					instShape := instObj.Shape
					instType := instObj.Header.Type
					if instShape != nil && instType != nil && (instType.Flags&val.FlagCustomSetAttr) == 0 {
						typeVer := instType.Version()
						if uint(ip) < uint(len(st.cache.attrPIC)) {
							pic := &st.cache.attrPIC[ip]
							if pic[0].Shape == instShape && pic[0].TypeVer == uint32(typeVer) {
								slotIdx := pic[0].SlotIndex
								if uint(slotIdx) < uint(len(instObj.Slots)) {
									instObj.SetSlotOwned(int(slotIdx), v)
									sp -= 2
									ip++
									continue
								}
							}
						}
						if uint(ip) < uint(len(st.cache.transitionIC)) {
							tc := &st.cache.transitionIC[ip]
							if tc.OldShape == instShape && tc.TypeVer == typeVer && tc.NewShape != nil {
								slotIdx := int(tc.SlotIdx)
								if slotIdx == len(instObj.Slots) && slotIdx < cap(instObj.Slots) {
									instObj.Slots = instObj.Slots[:slotIdx+1]
									instObj.SetSlotOwned(slotIdx, v)
									instObj.Shape = tc.NewShape
									sp -= 2
									ip++
									continue
								}
							}
						}
					}
				}
			}
			ip, sp, ctl = vm.dispatchColdOpcode(st, op, inst, ip, sp)
		case OP_POP_TOP:
			sp--
			if vm.hasTrackedViews {
				vm.opReclaimPopTop(*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)))
			}
			ip++
			continue

		case OP_LOAD_DEREF:
			bx := int(uint16(inst))
			activePtrs := vm.activeCellPtrs
			if uint(bx) < uint(len(activePtrs)) && activePtrs[bx] != nil {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = activePtrs[bx].Value
			} else {
				cell := (*val.PyCell)(unsafe.Pointer(st.cells[bx].HeaderPtr()))
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = cell.Value
			}
			sp++
			ip++
			continue

		case OP_GET_ITER:
			top := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			if k := top.Kind(); k == val.KindList || k == val.KindTuple {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = vm.acquireForIter(top)
				ip++
				continue
			}
			ip, sp, ctl = vm.opGetIterSlow(st, ip, sp)
		case OP_FOR_ITER:
			jumpTarget := int(uint16(inst))
			it := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			if it.IsRange() {
				cur := it.RangeStart()
				stop := it.RangeStop()
				if cur < stop {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = val.RangeVal(cur+1, stop)
					instNext := *(*uint32)(unsafe.Add(codePtr, uintptr(ip+1)*4))
					if DecodeOpcode(instNext) == OP_STORE_FAST {
						reg := DecodeArgBx(instNext)
						if reg < 256 {
							*(*val.Value)(unsafe.Add(locals, uintptr(uint8(reg))*16)) = val.Int64Val(int64(cur))
						} else {
							*(*val.Value)(unsafe.Add(stackPtr, uintptr(st.base+int(reg))*16)) = val.Int64Val(int64(cur))
						}
						ip += 2
						continue
					}
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = val.Int64Val(int64(cur))
					sp++
					ip++
					continue
				}
				sp--
				ip = jumpTarget
				continue
			}
			if it.IsIter() {
				pyIter := it.AsIter()
				if pyIter.Kind == val.IterKindList {
					items := pyIter.Obj.AsList().Items
					if uint(pyIter.Idx) < uint(len(items)) {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = items[pyIter.Idx]
						pyIter.Idx++
						sp++
						ip++
						continue
					}
					vm.releaseForIter(pyIter)
					sp--
					ip = jumpTarget
					continue
				}
				if pyIter.Kind == val.IterKindTuple {
					items := pyIter.Obj.AsTuple().Items
					if uint(pyIter.Idx) < uint(len(items)) {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = items[pyIter.Idx]
						pyIter.Idx++
						sp++
						ip++
						continue
					}
					vm.releaseForIter(pyIter)
					sp--
					ip = jumpTarget
					continue
				}
			}
			ip, sp, ctl = vm.opForIterSlow(st, inst, ip, sp)
		case OP_FOR_ITER_RANGE:
			ip, sp, ctl = vm.coldForIterRangeArm(st, inst, ip, sp)
		case OP_UNPACK_SEQUENCE:
			count := int(uint16(inst))
			if (count == 2 || count == 3) && sp+18 <= len(st.stack) {
				seq := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
				var itemsPtr unsafe.Pointer
				var itemsLen int
				if seq.IsTuple() {
					t := seq.AsTuple()
					if (t.Header.Flags & val.FlagEphemeralTuple) == 0 {
						itemsPtr = unsafe.Pointer(unsafe.SliceData(t.Items))
						itemsLen = len(t.Items)
					}
				} else if seq.IsList() {
					l := seq.AsList()
					itemsPtr = unsafe.Pointer(unsafe.SliceData(l.Items))
					itemsLen = len(l.Items)
				}
				if itemsLen == count {
					baseSP := sp - 1
					if count == 2 {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(baseSP)*16)) = *(*val.Value)(unsafe.Add(itemsPtr, 16))
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(baseSP+1)*16)) = *(*val.Value)(itemsPtr)
					} else {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(baseSP)*16)) = *(*val.Value)(unsafe.Add(itemsPtr, 32))
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(baseSP+1)*16)) = *(*val.Value)(unsafe.Add(itemsPtr, 16))
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(baseSP+2)*16)) = *(*val.Value)(itemsPtr)
					}
					sp = baseSP + count
					ip++
					continue
				}
			}
			ip, sp, ctl = vm.opUnpackSequence(st, inst, ip, sp)
		case OP_UNPACK_2_FAST:
			ip, sp, ctl = vm.coldUnpack2FastArm(st, op, inst, ip, sp)
		case OP_COMPARE_LT, OP_COMPARE_OP:
			cmpOp := uint8(inst >> 16)
			if op == OP_COMPARE_LT {
				cmpOp = CMP_LT
			}
			b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
			var cmpRes bool
			if a.IsInt64() && b.IsInt64() && cmpOp <= CMP_GTE {
				ai, bi := a.AsInt64(), b.AsInt64()
				switch cmpOp {
				case CMP_EQ:
					cmpRes = ai == bi
				case CMP_NEQ:
					cmpRes = ai != bi
				case CMP_LT:
					cmpRes = ai < bi
				case CMP_LTE:
					cmpRes = ai <= bi
				case CMP_GT:
					cmpRes = ai > bi
				case CMP_GTE:
					cmpRes = ai >= bi
				}
				goto cmpBoolHit
			}
			if op == OP_COMPARE_LT {
				ip, sp, ctl = vm.dispatchColdOpcode(st, OP_COMPARE_LT, inst, ip, sp)
				break
			}
			if cmpOp == CMP_IS {
				cmpRes = a == b
				goto cmpBoolHit
			}
			if cmpOp == CMP_IS_NOT {
				cmpRes = a != b
				goto cmpBoolHit
			}
			if (cmpOp == CMP_EQ || cmpOp == CMP_NEQ) &&
				(a.IsInlineStr() || (a.IsString() && a.AsStringObj().Header.Type == val.StrType)) &&
				(b.IsInlineStr() || (b.IsString() && b.AsStringObj().Header.Type == val.StrType)) {
				cmpRes = val.StringEquals(a, b) == (cmpOp == CMP_EQ)
				goto cmpBoolHit
			}
			ip, sp, ctl = vm.opCompareSlow(st, inst, ip, sp)
			break
		cmpBoolHit:
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.BoolVal(cmpRes)
			sp--
			ip++
			continue
		case OP_COMPARE_JUMP_IF_FALSE:
			cmpOp := uint8(inst >> 16)
			b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
			var cmpRes bool
			switch {
			case cmpOp == CMP_IS:
				cmpRes = a == b
			case cmpOp == CMP_IS_NOT:
				cmpRes = a != b
			case a.IsInt64() && b.IsInt64() && cmpOp <= CMP_GTE:
				ai, bi := a.AsInt64(), b.AsInt64()
				switch cmpOp {
				case CMP_EQ:
					cmpRes = ai == bi
				case CMP_NEQ:
					cmpRes = ai != bi
				case CMP_LT:
					cmpRes = ai < bi
				case CMP_LTE:
					cmpRes = ai <= bi
				case CMP_GT:
					cmpRes = ai > bi
				case CMP_GTE:
					cmpRes = ai >= bi
				}
			case (cmpOp == CMP_EQ || cmpOp == CMP_NEQ) && a.IsInlineStr() && b.IsInlineStr():
				cmpRes = (a == b) == (cmpOp == CMP_EQ)
			default:
				ip, sp, ctl = vm.opCompareJumpSlow(st, op, inst, ip, sp)
				goto doneCmpJump
			}
			sp -= 2
			if !cmpRes {
				ip = int(uint16(inst))
			} else {
				ip += 2
			}
			continue
		doneCmpJump:
			break
		case OP_CMP_CONST_JUMP_IF_FALSE, OP_CMP_CONST_JUMP_IF_TRUE:
			cmpOp := uint8(inst >> 16)
			a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			b := *(*val.Value)(unsafe.Add(constsPtr, uintptr(uint8(inst>>8))*16))
			var cmpRes bool
			switch {
			case cmpOp == CMP_IS:
				cmpRes = a == b
			case cmpOp == CMP_IS_NOT:
				cmpRes = a != b
			case a.IsInt64() && b.IsInt64() && cmpOp <= CMP_GTE:
				ai, bi := a.AsInt64(), b.AsInt64()
				switch cmpOp {
				case CMP_EQ:
					cmpRes = ai == bi
				case CMP_NEQ:
					cmpRes = ai != bi
				case CMP_LT:
					cmpRes = ai < bi
				case CMP_LTE:
					cmpRes = ai <= bi
				case CMP_GT:
					cmpRes = ai > bi
				case CMP_GTE:
					cmpRes = ai >= bi
				}
			case (cmpOp == CMP_EQ || cmpOp == CMP_NEQ) && a.IsInlineStr() && b.IsInlineStr():
				cmpRes = (a == b) == (cmpOp == CMP_EQ)
			default:
				ip, sp, ctl = vm.opCmpConstJumpSlow(st, op, inst, ip, sp)
				goto doneCmpConstJump
			}
			sp--
			if cmpRes == (op == OP_CMP_CONST_JUMP_IF_TRUE) {
				ip += int(uint8(inst))
			} else {
				ip += 3
			}
			continue
		doneCmpConstJump:
			break
		case OP_NOP:
			ip, sp, ctl = vm.coldNopArm(st, inst, ip, sp)

		case OP_GUARD_INLINE_METHOD, OP_GUARD_INLINE_FUNC:
			ip, sp, ctl = vm.coldGuardInlineArm(st, op, inst, ip, sp)
		case OP_INLINE_RETURN:
			ip, sp, ctl = vm.coldInlineReturnArm(st, inst, ip, sp)

		default:
			ip, sp, ctl = vm.dispatchColdOpcode(st, op, inst, ip, sp)
		}
	handleCtl:
		switch ctl {
		case ctlNext:
			continue
		case ctlRaise:
			st.sp = sp
			ip, sp, ctl = vm.unwind(st, ip)
			if ctl == ctlExit {
				return st.result
			}
		case ctlExit:
			return st.result
		}
		stackPtr = unsafe.Pointer(unsafe.SliceData(st.stack))
		constsPtr = unsafe.Pointer(unsafe.SliceData(st.consts))
		codePtr = st.codePtr
		locals = unsafe.Add(stackPtr, uintptr(st.base)*16)
		continue
	loadAttrProp:
		{
			entry := &st.cache.ic[ip]
			fget := entry.CachedVal
			if fget.IsFunction() && !vm.hasTrackedViews {
				fn := fget.AsFunction()
				cc := entry.CalleeCache
				if cc != nil && cc.owner == vm && cc.co != nil &&
					fn.Code.HeaderPtr() == &cc.co.Header &&
					cc.co.SimplePositionalOnly && cc.co.NumParams == 1 &&
					len(fn.Defaults) == 0 && fn.KwDefaults == nil &&
					len(cc.co.CellVars) == 0 &&
					atomic.LoadInt32(&cc.co.StreamGen) == cc.streamGen {
					callee := cc.co
					newBase := sp - 1
					st.periodicTick++
					if (st.periodicTick&0xFF) != 0 &&
						st.frameIdx+2 <= len(vm.frames) &&
						newBase+max(256, callee.NumLocals+64) <= len(st.stack) {
						recordLoadAttrInlinePropHit()
						pushFn = fn
						pushCache = cc
						pushTotalArgs = 1
						goto pushFrame
					}
				}
			}
		}
		ip, sp, ctl = vm.opLoadAttrSlow(st, inst, ip, sp)
		goto handleCtl
	pushFrame:
		ip, sp = vm.pushFrameFast(st, pushFn, pushCache, sp, pushTotalArgs, ip)
		stackPtr = unsafe.Pointer(unsafe.SliceData(st.stack))
		constsPtr = unsafe.Pointer(unsafe.SliceData(st.consts))
		codePtr = st.codePtr
		locals = unsafe.Add(stackPtr, uintptr(st.base)*16)
	}
}

//go:noinline
func (vm *VM) maybeOptimizeFast(callee *CodeObject, cc *VMCodeCache) {
	maybeOptimizeCodeObject(vm, callee, cc)
}

//go:noinline
func (vm *VM) saveFrameAux(st *loopState, frameIdx int) {
	aux := vm.frameAuxAt(frameIdx)
	aux.cells = st.cells
	aux.cellPtrs = st.cellPtrs
	aux.locals = st.curLocals
	if !st.curLocals.IsNone() {
		st.curLocals = val.NoneVal()
	}
}

//go:noinline
func (vm *VM) switchCalleeCells(st *loopState, callee *CodeObject, fn *val.PyFunction) {
	if callee.DirectCaptureCount > 0 {
		copy(st.stack[st.base+callee.DirectCaptureBase:], fn.Closure[:callee.DirectCaptureCount])
		st.cells = nil
		st.cellPtrs = nil
		vm.activeCells = nil
		vm.activeCellPtrs = nil
		return
	}
	if !callee.HasCells {
		st.cells = nil
		st.cellPtrs = nil
		vm.activeCells = nil
		vm.activeCellPtrs = nil
		return
	}
	st.cells = fn.Closure
	st.cellPtrs = fn.CellPtrs
	vm.activeCells = st.cells
	vm.activeCellPtrs = st.cellPtrs
}

//go:noinline
func (vm *VM) pushFrameFast(
	st *loopState,
	pushFn *val.PyFunction,
	pushCache *VMCodeCache,
	sp, encodedTotalArgs, ip int,
) (int, int) {
	pushCallee := pushCache.co
	pushTotalArgs := encodedTotalArgs
	popCallable := 0
	isTypeInit := false
	if pushTotalArgs < 0 {
		pushTotalArgs = ^pushTotalArgs
		popCallable = 1
	} else if (pushTotalArgs & 0x40000000) != 0 {
		pushTotalArgs &^= 0x40000000
		isTypeInit = true
	}
	pushNewBase := sp - pushTotalArgs
	pushRetSP := pushNewBase - popCallable
	frameIdx := st.frameIdx
	saved := &vm.frames[frameIdx]
	if pushCache.tier2Done == 0 && !isTypeInit && (saved.flags&frameFlagCmp) == 0 {
		vm.maybeOptimizeFast(pushCallee, pushCache)
	}
	flags := saved.flags & (frameFlagCmp | frameFlagHasShadow)
	if st.stackIsVM {
		flags |= frameFlagStackIsVM
	}
	if isTypeInit {
		instObj := val.NewInstanceOfType(st.stack[pushNewBase].AsType())
		st.stack[pushNewBase] = instObj
		saved.initInstance = instObj
		flags |= frameFlagInit
	}
	if saved.cache != st.cache {
		saved.cache = st.cache
	}
	saved.ip = ip + 1
	saved.baseOffset = st.base
	saved.retSP = pushRetSP
	saved.excStackLen = int32(len(vm.excStack))
	if st.cells != nil || st.cellPtrs != nil || !st.curLocals.IsNone() {
		vm.saveFrameAux(st, frameIdx)
		flags |= frameFlagHasAux
	}
	if pushFn.Globals == nil || pushFn.Globals == st.globals {
		flags |= frameFlagSameGlobals
	} else {
		saved.globals = st.globals
		st.globals = pushFn.Globals
	}
	saved.flags = flags

	nextFrame := frameIdx + 1
	st.frameIdx = nextFrame
	if nextFrame > vm.maxFrameIdx {
		vm.maxFrameIdx = nextFrame
	}
	if st.stackIsVM {
		if hw := pushNewBase + pushCallee.FrameStackNeed; hw > vm.maxSP {
			vm.maxSP = hw
		}
	}
	consts := pushCallee.Consts
	if pushCache.inlineConsts != nil {
		consts = pushCache.inlineConsts
	}
	st.curCO = pushCallee
	st.cache = pushCache
	st.codePtr = pushCache.codePtr
	st.codeLen = pushCache.codeLen
	st.consts = consts
	st.base = pushNewBase
	vm.activeCO = pushCallee
	vm.activeBaseOffset = pushNewBase
	vm.activeFrameIdx = nextFrame
	if pushCallee.HasCells || st.cells != nil || st.cellPtrs != nil {
		vm.switchCalleeCells(st, pushCallee, pushFn)
	}
	return pushCallee.EntryIP, pushNewBase + max(pushCallee.NumLocals, pushTotalArgs)
}

func isCallableConst(v val.Value) bool {
	k := v.Kind()
	return k == val.KindCode || k == val.KindFunction || k == val.KindBuiltinFunc
}

//go:noinline
func (vm *VM) loadMethodSlow(obj, attrName val.Value, ip, sp, frameIdx int, curIC []ICSlot, curMethodPIC [][4]val.MethodPICEntry) (val.Value, val.Value) {
	attrName = val.InternValue(attrName)

	if obj.IsModule() {
		mod := obj.AsModule()
		if obj.Type() == val.ModuleType {
			if fnVal, ok := mod.Dict.Get(attrName); ok && !fnVal.IsLazyImport() {
				return val.UnboundVal(), fnVal
			}
		}
		vm.execCtx.SP = sp
		vm.activeFrameIdx = frameIdx
		res := val.GetAttrCtx(&vm.execCtx, obj, attrName)
		return val.UnboundVal(), res
	}

	if obj.IsSuper() {
		vm.execCtx.SP = sp
		vm.activeFrameIdx = frameIdx
		return val.LoadMethodNoBind(&vm.execCtx, obj, attrName)
	}

	if obj.IsInstance() {
		instObj := obj.AsInstance()
		instType := instObj.Header.Type

		if instType.Flags&val.FlagCustomGetAttribute != 0 || !instType.UsesDefaultObjectGetAttr() {
			vm.execCtx.SP = sp
			vm.activeFrameIdx = frameIdx
			return val.LoadMethodNoBind(&vm.execCtx, obj, attrName)
		}

		descr, _, foundInClass := instType.LookupMRO(attrName)
		if foundInClass {
			descrType := descr.Type()
			if descr.IsDataDescriptor() || (descrType.Slots.TpDescrGet != nil && descrType.Slots.TpDescrSet != nil) {
				vm.execCtx.SP = sp
				vm.activeFrameIdx = frameIdx
				res := descrType.Slots.TpDescrGet(&vm.execCtx, descr, obj, instType)
				return val.UnboundVal(), res
			}
		}

		if instObj.Shape != nil {
			if slotIdx, ok := instObj.Shape.Lookup(attrName); ok {
				slotVal, okSlot := instObj.GetSlot(slotIdx)
				if okSlot && !slotVal.IsUnbound() {
					curIC[ip] = ICSlot{
						ExpectedShapeID: instObj.Shape.ID,
						Kind:            ICKindInstanceSlot,
						SlotIndex:       int32(slotIdx),
						ExpectedTypeVer: instType.Version(),
					}
					return val.UnboundVal(), slotVal
				}
			}
		}

		if foundInClass {
			if descr.IsBuiltinFunc() && descr.AsBuiltinFunc().NoBind {
				return val.UnboundVal(), descr
			}
			if descr.IsFunction() || descr.IsBuiltinFunc() || descr.Kind() == val.KindCode {
				pic := &curMethodPIC[ip]
				var targetFn *val.PyFunction
				var nativeFn val.VectorcallFunc
				if descr.IsFunction() {
					targetFn = descr.AsFunction()
				} else if descr.IsBuiltinFunc() {
					nativeFn = descr.AsBuiltinFunc().Fn
				}
				newEntry := val.MethodPICEntry{
					Shape:       instObj.Shape,
					TypeVersion: instType.Version(),
					TargetFn:    targetFn,
					NativeFn:    nativeFn,
					TargetVal:   descr,
				}
				inserted := false
				for k := range 4 {
					if pic[k].Shape == nil || pic[k].Shape == instObj.Shape {
						pic[k] = newEntry
						inserted = true
						break
					}
				}
				if !inserted {
					pic[0] = pic[1]
					pic[1] = pic[2]
					pic[2] = pic[3]
					pic[3] = newEntry
				}
				curIC[ip] = ICSlot{
					ExpectedShapeID: instObj.Shape.ID,
					Kind:            ICKindClassMethod,
					ExpectedTypeVer: instType.Version(),
					CachedVal:       descr,
				}
				return obj, descr
			}
			if descr.Kind() == val.KindStaticMethod {
				return val.UnboundVal(), descr.AsStaticMethod().Callable
			}
			if descr.Kind() == val.KindClassMethod {
				return val.TypeVal(instType), descr.AsClassMethod().Callable
			}
			if descrGet := descr.Type().Slots.TpDescrGet; descrGet != nil {
				vm.execCtx.SP = sp
				vm.activeFrameIdx = frameIdx
				res := descrGet(&vm.execCtx, descr, obj, instType)
				return val.UnboundVal(), res
			}
			return val.UnboundVal(), descr
		}

		vm.execCtx.SP = sp
		vm.activeFrameIdx = frameIdx
		return val.LoadMethodNoBind(&vm.execCtx, obj, attrName)
	}

	if obj.IsType() {
		vm.execCtx.SP = sp
		vm.activeFrameIdx = frameIdx
		return val.LoadMethodNoBind(&vm.execCtx, obj, attrName)
	}

	// Primitive or built-in heap type method lookup.
	tp := obj.Type()
	if descr, _, ok := tp.LookupMRO(attrName); ok {
		if descr.IsBuiltinFunc() && descr.AsBuiltinFunc().NoBind {
			return val.UnboundVal(), descr
		}
		if descr.IsFunction() || descr.IsBuiltinFunc() || descr.Kind() == val.KindCode {
			return obj, descr
		}
		if descr.Kind() == val.KindStaticMethod {
			return val.UnboundVal(), descr.AsStaticMethod().Callable
		}
		if descr.Kind() == val.KindClassMethod {
			return val.TypeVal(tp), descr.AsClassMethod().Callable
		}
		if descrGet := descr.Type().Slots.TpDescrGet; descrGet != nil {
			vm.execCtx.SP = sp
			vm.activeFrameIdx = frameIdx
			res := descrGet(&vm.execCtx, descr, obj, tp)
			return val.UnboundVal(), res
		}
		return val.UnboundVal(), descr
	}

	vm.execCtx.Raise(val.NewLazyAttributeErrorCtx(&vm.execCtx, tp, attrName))
	return val.UnboundVal(), val.NoneVal()
}

func (vm *VM) callMethodPICSlow(receiver, attrName val.Value, ip, newBase, argc, frameIdx int, curMethodPIC [][4]val.MethodPICEntry) val.Value {
	attrName = val.InternValue(attrName)
	totalArgs := argc + 1

	if receiver.IsType() || receiver.IsSuper() || receiver.IsModule() {
		vm.execCtx.SP = newBase + totalArgs
		vm.activeFrameIdx = frameIdx
		rec, fn := val.LoadMethodNoBind(&vm.execCtx, receiver, attrName)
		if vm.execCtx.HasException() {
			return val.NoneVal()
		}
		if !rec.IsUnbound() {
			vm.execCtx.Stack[newBase] = rec
			return vm.callFromHook(&vm.execCtx, fn, newBase, totalArgs, nil)
		}
		return vm.callFromHook(&vm.execCtx, fn, newBase+1, argc, nil)
	}

	recType := receiver.Type()
	if receiver.IsInstance() {
		instObj := receiver.AsInstance()
		if instType := instObj.Header.Type; instType.Flags&val.FlagCustomGetAttribute != 0 {
			vm.execCtx.SP = newBase + totalArgs
			vm.activeFrameIdx = frameIdx
			rec, fn := val.LoadMethodNoBind(&vm.execCtx, receiver, attrName)
			if vm.execCtx.HasException() {
				return val.NoneVal()
			}
			if !rec.IsUnbound() {
				vm.execCtx.Stack[newBase] = rec
				return vm.callFromHook(&vm.execCtx, fn, newBase, totalArgs, nil)
			}
			return vm.callFromHook(&vm.execCtx, fn, newBase+1, argc, nil)
		}
		if instObj.Shape != nil {
			if slotIdx, ok := instObj.Shape.Lookup(attrName); ok {
				callable, okSlot := instObj.GetSlot(slotIdx)
				if okSlot && !callable.IsUnbound() {
					vm.execCtx.SP = newBase + totalArgs
					vm.activeFrameIdx = frameIdx
					return vm.callFromHook(&vm.execCtx, callable, newBase+1, argc, nil)
				}
			}
		}
	}

	if recType != nil {
		descr, _, foundInClass := recType.LookupMRO(attrName)
		if foundInClass {
			if descr.IsFunction() || (descr.IsBuiltinFunc() && !descr.AsBuiltinFunc().NoBind) {
				if receiver.IsInstance() {
					instObj := receiver.AsInstance()
					pic := &curMethodPIC[ip]
					var targetFn *val.PyFunction
					var nativeFn val.VectorcallFunc
					if descr.IsFunction() {
						targetFn = descr.AsFunction()
					} else if descr.IsBuiltinFunc() {
						nativeFn = descr.AsBuiltinFunc().Fn
					}
					newEntry := val.MethodPICEntry{
						Shape:       instObj.Shape,
						TypeVersion: recType.Version(),
						TargetFn:    targetFn,
						NativeFn:    nativeFn,
						TargetVal:   descr,
					}
					inserted := false
					for k := range 4 {
						if pic[k].Shape == nil || pic[k].Shape == instObj.Shape {
							pic[k] = newEntry
							inserted = true
							break
						}
					}
					if !inserted {
						pic[0] = pic[1]
						pic[1] = pic[2]
						pic[2] = pic[3]
						pic[3] = newEntry
					}
				}

				if descr.IsBuiltinFunc() {
					vm.execCtx.SP = newBase + totalArgs
					vm.activeFrameIdx = frameIdx
					return descr.AsBuiltinFunc().Fn(&vm.execCtx, descr, vm.execCtx.Stack[newBase:newBase+totalArgs], nil)
				}
				if descr.IsFunction() {
					vm.execCtx.SP = newBase + totalArgs
					vm.activeFrameIdx = frameIdx
					return vm.callFromHook(&vm.execCtx, descr, newBase, totalArgs, nil)
				}
			}
		}
	}

	vm.execCtx.SP = newBase + totalArgs
	vm.activeFrameIdx = frameIdx
	rec, fn := val.LoadMethodNoBind(&vm.execCtx, receiver, attrName)
	if vm.execCtx.HasException() {
		return val.NoneVal()
	}
	if !rec.IsUnbound() {
		vm.execCtx.Stack[newBase] = rec
		return vm.callFromHook(&vm.execCtx, fn, newBase, totalArgs, nil)
	}
	return vm.callFromHook(&vm.execCtx, fn, newBase+1, argc, nil)
}

func insertAttrPIC(pic *[4]AttrPICEntry, shape *val.Shape, slotIdx int, typeVer uint64) {
	entry := AttrPICEntry{
		Shape:     shape,
		SlotIndex: int32(slotIdx),
		TypeVer:   uint32(typeVer),
	}
	for k := range 4 {
		if pic[k].Shape == nil || pic[k].Shape == shape {
			pic[k] = entry
			return
		}
	}
	pic[0] = pic[1]
	pic[1] = pic[2]
	pic[2] = pic[3]
	pic[3] = entry
}

//go:noinline
func (vm *VM) loadAttrInstanceSlow(instObj *val.PyInstance, obj, attrName val.Value, ip, sp, frameIdx int, curIC []ICSlot, curAttrPIC [][4]AttrPICEntry) val.Value {
	attrName = val.InternValue(attrName)
	instType := instObj.Header.Type
	typeVer := instType.Version()

	descr, _, foundInClass := instType.LookupMRO(attrName)
	if foundInClass {
		if descr.IsMemberDescr() {
			md := descr.AsMemberDescr()
			if md.SlotIndex >= 0 && md.SlotIndex < len(instObj.Slots) {
				curIC[ip] = ICSlot{
					Kind:            ICKindSlotMember,
					ExpectedTypeVer: typeVer,
					SlotIndex:       int32(md.SlotIndex),
				}
				v, okSlot := instObj.GetSlot(md.SlotIndex)
				if okSlot && !v.IsUnbound() {
					return v
				}
			}
			vm.execCtx.SP = sp
			vm.activeFrameIdx = frameIdx
			v := descr.Type().Slots.TpDescrGet(&vm.execCtx, descr, obj, instType)
			return vm.fallbackToGetAttr(instType, obj, attrName, v)
		}
		if descr.IsProperty() && descr.Type() == val.PropertyType {
			prop := descr.AsProperty()
			if prop.FGet.IsFunction() {
				var curCache *VMCodeCache
				if vm.activeState != nil && vm.activeState.frameIdx == frameIdx {
					curCache = vm.activeState.cache
				} else if frameIdx >= 0 && frameIdx < len(vm.frames) {
					curCache = vm.frames[frameIdx].cache
				}
				if v, collapsed := collapsePropertySlot(curCache, curIC, curAttrPIC, ip, prop.FGet.AsFunction(), instObj); collapsed {
					return v
				}
			}
			if prop.FGet.IsFunction() || prop.FGet.IsBuiltinFunc() {
				curIC[ip] = ICSlot{
					Kind:            ICKindProperty,
					ExpectedTypeVer: typeVer,
					CachedVal:       prop.FGet,
					CalleeCache:     vm.cacheForPropertyFGet(prop.FGet),
				}
				vm.execCtx.SP = sp
				vm.activeFrameIdx = frameIdx
				if prop.FGet.IsBuiltinFunc() {
					return prop.FGet.AsBuiltinFunc().Fn(&vm.execCtx, prop.FGet, vm.execCtx.Stack[sp-1:sp], nil)
				}
				if descrGet := descr.Type().Slots.TpDescrGet; descrGet != nil {
					return descrGet(&vm.execCtx, descr, obj, instType)
				}
				return val.GetAttrCtx(&vm.execCtx, obj, attrName)
			}
		}
		descrType := descr.Type()
		if descr.IsDataDescriptor() || (descrType.Slots.TpDescrGet != nil && descrType.Slots.TpDescrSet != nil) {
			kind := ICKindDataDescriptor
			if descrType != nil && descrType.Name == "struct_field_descriptor" {
				kind = ICKindNativeDescr
			}
			curIC[ip] = ICSlot{
				Kind:            kind,
				ExpectedTypeVer: typeVer,
				CachedVal:       descr,
			}
			vm.execCtx.SP = sp
			vm.activeFrameIdx = frameIdx
			if descrType.Slots.TpDescrGet != nil {
				v := descrType.Slots.TpDescrGet(&vm.execCtx, descr, obj, instType)
				return vm.fallbackToGetAttr(instType, obj, attrName, v)
			}
			return descr
		}
	}

	if slotIdx, ok := instObj.Shape.Lookup(attrName); ok {
		insertAttrPIC(&curAttrPIC[ip], instObj.Shape, slotIdx, typeVer)
		curIC[ip] = ICSlot{
			ExpectedShapeID: instObj.Shape.ID,
			Kind:            ICKindInstanceSlot,
			SlotIndex:       int32(slotIdx),
			ExpectedTypeVer: typeVer,
		}
		v, _ := instObj.GetSlot(slotIdx)
		if !v.IsUnbound() {
			return v
		}
		if !foundInClass {
			vm.execCtx.Raise(val.NewLazyAttributeErrorCtx(&vm.execCtx, instType, attrName))
			return val.NoneVal()
		}
	}

	if foundInClass {
		descrType := descr.Type()
		if descr.IsFunction() || (descr.IsBuiltinFunc() && !descr.AsBuiltinFunc().NoBind) {
			curIC[ip] = ICSlot{
				ExpectedShapeID: instObj.Shape.ID,
				Kind:            ICKindClassFunc,
				ExpectedTypeVer: typeVer,
				CachedVal:       descr,
			}
			return val.NewBoundMethodVal(obj, descr)
		}
		if descr.Kind() == val.KindStaticMethod {
			smVal := descr.AsStaticMethod().Callable
			curIC[ip] = ICSlot{
				ExpectedShapeID: instObj.Shape.ID,
				Kind:            ICKindClassAttr,
				ExpectedTypeVer: typeVer,
				CachedVal:       smVal,
			}
			return smVal
		}
		if descrType.Slots.TpDescrGet == nil || (descr.IsBuiltinFunc() && descr.AsBuiltinFunc().NoBind) {
			curIC[ip] = ICSlot{
				ExpectedShapeID: instObj.Shape.ID,
				Kind:            ICKindClassAttr,
				ExpectedTypeVer: typeVer,
				CachedVal:       descr,
			}
			return descr
		}
		vm.execCtx.SP = sp
		vm.activeFrameIdx = frameIdx
		return descrType.Slots.TpDescrGet(&vm.execCtx, descr, obj, instType)
	}

	if !instType.HasCustomGetAttrOrGetAttribute() &&
		instType.UsesDefaultObjectGetAttr() &&
		attrName != nameDunderDict && attrName != nameAnnotations &&
		attrName != nameDunderDoc && attrName != nameClass {
		curIC[ip] = ICSlot{
			Kind:            ICKindAttrMiss,
			ExpectedTypeVer: typeVer,
			ExpectedShapeID: instObj.Shape.ID,
			CachedVal:       attrName,
		}
		vm.execCtx.Raise(val.NewLazyAttributeErrorCtx(&vm.execCtx, instType, attrName))
		return val.NoneVal()
	}

	vm.execCtx.SP = sp
	vm.activeFrameIdx = frameIdx
	return val.GetAttrCtx(&vm.execCtx, obj, attrName)
}

//go:noinline
func (vm *VM) storeAttrInstanceSlow(instObj *val.PyInstance, obj, attrName, v val.Value, ip, sp, frameIdx int, cache *VMCodeCache) {
	curIC := cache.ic
	curAttrPIC := cache.ensureAttrPIC()
	attrName = val.InternValue(attrName)
	instType := instObj.Header.Type
	typeVer := instType.Version()

	if attrName == nameDunderDict && instType.Flags&val.FlagForbidDynamicAttrs == 0 {
		val.ReplaceInstanceDict(&vm.execCtx, instObj, v)
		return
	}
	if attrName == nameClass {
		val.AssignInstanceClass(obj, v)
		return
	}

	if descr, _, foundInClass := instType.LookupMRO(attrName); foundInClass {
		if descr.IsMemberDescr() {
			md := descr.AsMemberDescr()
			if md.SlotIndex >= 0 && md.SlotIndex < len(instObj.Slots) && instObj.SetSlot(md.SlotIndex, v) {
				if instObj.Shape != nil && (instType.Flags&val.FlagCustomSetAttr) == 0 {
					insertAttrPIC(&curAttrPIC[ip], instObj.Shape, md.SlotIndex, typeVer)
				}
				curIC[ip] = ICSlot{
					Kind:            ICKindSlotMember,
					ExpectedTypeVer: typeVer,
					SlotIndex:       int32(md.SlotIndex),
				}
				return
			}
		}
		if descr.IsProperty() && descr.Type() == val.PropertyType {
			prop := descr.AsProperty()
			if prop.FSet.IsFunction() || prop.FSet.IsBuiltinFunc() {
				curIC[ip] = ICSlot{
					Kind:            ICKindPropertySet,
					ExpectedTypeVer: typeVer,
					CachedVal:       prop.FSet,
				}
			}
		}
		descrType := descr.Type()
		if descrType.Slots.TpDescrSet != nil {
			if !descr.IsProperty() || descr.Type() != val.PropertyType || descr.AsProperty().FSet.IsNone() || descr.AsProperty().FSet.IsUnbound() {
				kind := ICKindDataDescriptor
				if descrType.Name == "struct_field_descriptor" {
					kind = ICKindNativeDescr
				}
				curIC[ip] = ICSlot{
					Kind:            kind,
					ExpectedTypeVer: typeVer,
					CachedVal:       descr,
				}
			}
			vm.execCtx.SP = sp
			vm.activeFrameIdx = frameIdx
			descrType.Slots.TpDescrSet(&vm.execCtx, descr, obj, v)
			return
		}
	}

	if instType.Flags&val.FlagForbidDynamicAttrs != 0 {
		vm.execCtx.Raise(val.NewAttributeError("'" + instType.Name + "' object has no attribute '" + attrName.AsString() + "'"))
		return
	}

	if slotIdx, ok := instObj.Shape.Lookup(attrName); ok {
		instObj.SetSlot(slotIdx, v)
		insertAttrPIC(&curAttrPIC[ip], instObj.Shape, slotIdx, typeVer)
		curIC[ip] = ICSlot{
			ExpectedShapeID: instObj.Shape.ID,
			Kind:            ICKindInstanceSlot,
			SlotIndex:       int32(slotIdx),
			ExpectedTypeVer: typeVer,
		}
		return
	}

	oldShape := instObj.Shape
	slotIdx := instObj.SetAttr(attrName, v)
	newShape := instObj.Shape
	insertAttrPIC(&curAttrPIC[ip], newShape, slotIdx, typeVer)
	if oldShape != nil && newShape != nil && newShape != oldShape {
		transIC := cache.ensureTransitionIC()
		transIC[ip] = TransitionICEntry{
			OldShape: oldShape,
			NewShape: newShape,
			TypeVer:  typeVer,
			SlotIdx:  int32(slotIdx),
		}
		curIC[ip] = ICSlot{
			ExpectedShapeID: oldShape.ID,
			Kind:            ICKindInstanceTransition,
			SlotIndex:       int32(slotIdx),
			ExpectedTypeVer: typeVer,
		}
		return
	}
	curIC[ip] = ICSlot{
		ExpectedShapeID: newShape.ID,
		Kind:            ICKindInstanceSlot,
		SlotIndex:       int32(slotIdx),
		ExpectedTypeVer: typeVer,
	}
}

// panicToPyException converts a recovered Go panic payload into a Python exception Value,
// while re-panicking genuine Go runtime errors (nil dereference, bounds out of range, etc.).
func panicToPyException(r any) val.Value {
	if re, ok := r.(runtime.Error); ok {
		panic(re)
	}
	if v, ok := r.(val.Value); ok {
		return v
	}
	if err, ok := r.(error); ok {
		if info, ok := errors.AsType[*val.ImportErrorInfo](err); ok {
			return val.NewImportErrorWithInfo(info)
		}
	}
	var msg string
	switch x := r.(type) {
	case string:
		msg = x
	case error:
		msg = x.Error()
	default:
		msg = fmt.Sprint(r)
	}
	clean := strings.TrimSpace(msg)
loopClean:
	for {
		switch {
		case strings.HasPrefix(clean, "vm: "):
			clean = strings.TrimSpace(clean[4:])
		case strings.HasPrefix(clean, "val: "):
			clean = strings.TrimSpace(clean[5:])
		default:
			break loopClean
		}
	}

	type excPrefix struct {
		prefix string
		cls    *val.PyType
	}
	prefixes := [...]excPrefix{
		{"ModuleNotFoundError:", val.ModuleNotFoundErrorType},
		{"ImportError:", val.ImportErrorType},
		{"AttributeError:", val.AttributeErrorType},
		{"TypeError:", val.TypeErrorType},
		{"ValueError:", val.ValueErrorType},
		{"KeyError:", val.KeyErrorType},
		{"IndexError:", val.IndexErrorType},
		{"UnboundLocalError:", val.UnboundLocalErrorType},
		{"NameError:", val.NameErrorType},
		{"ZeroDivisionError:", val.ZeroDivisionErrorType},
		{"OverflowError:", val.OverflowErrorType},
		{"NotImplementedError:", val.NotImplementedErrorType},
		{"RecursionError:", val.RecursionErrorType},
		{"AssertionError:", val.AssertionErrorType},
		{"FileNotFoundError:", val.FileNotFoundErrorType},
		{"PermissionError:", val.PermissionErrorType},
		{"FileExistsError:", val.FileExistsErrorType},
		{"IsADirectoryError:", val.IsADirectoryErrorType},
		{"NotADirectoryError:", val.NotADirectoryErrorType},
		{"TimeoutError:", val.TimeoutErrorType},
		{"OSError:", val.OSErrorType},
		{"IndentationError:", val.IndentationErrorType},
		{"TabError:", val.TabErrorType},
		{"SyntaxError:", val.SyntaxErrorType},
		{"EOFError:", val.EOFErrorType},
		{"LookupError:", val.LookupErrorType},
		{"ArithmeticError:", val.ArithmeticErrorType},
		{"BufferError:", val.BufferErrorType},
		{"ReferenceError:", val.ReferenceErrorType},
		{"MemoryError:", val.MemoryErrorType},
		{"SystemError:", val.SystemErrorType},
		{"RuntimeError:", val.RuntimeErrorType},
	}
	for _, p := range prefixes {
		if strings.HasPrefix(clean, p.prefix) {
			detail := strings.TrimSpace(clean[len(p.prefix):])
			return val.NewException(p.cls, detail)
		}
	}
	if clean == "StopIteration" || strings.HasPrefix(clean, "StopIteration:") {
		detail := strings.TrimSpace(strings.TrimPrefix(clean, "StopIteration:"))
		if detail == "" {
			return val.NewStopIteration(val.NoneVal())
		}
		return val.NewStopIteration(val.InternString(detail))
	}
	return val.NewRuntimeError(clean)
}

func (vm *VM) dictGetSafe(d *val.PyDict, key val.Value) (val.Value, bool) {
	return d.Get(key)
}

func (vm *VM) dictSetSafe(d *val.PyDict, key, v val.Value) {
	d.Set(key, v)
}

func (vm *VM) getItemSafe(obj, key val.Value) val.Value {
	return val.GetItemCtx(&vm.execCtx, obj, key)
}

func (vm *VM) setItemSafe(obj, key, v val.Value) {
	val.SetItemCtx(&vm.execCtx, obj, key, v)
}

func (vm *VM) instantiateGeneratorSafe(co *CodeObject, callable val.Value, defaults []val.Value, kwDefaults *val.PyDict, callerStack []val.Value, argBase int, nargs int, kwnames []val.Value, globals *val.PyDict, ephemeral bool) (res val.Value, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if re, isRT := r.(runtime.Error); isRT {
				panic(re)
			}
			vm.execCtx.Raise(panicToPyException(r))
			res = val.NoneVal()
			ok = false
		}
	}()
	res = vm.instantiateGenerator(co, callable, defaults, kwDefaults, callerStack, argBase, nargs, kwnames, globals, ephemeral)
	return res, !vm.execCtx.HasException()
}

func (vm *VM) instantiateCoroutineSafe(co *CodeObject, callable val.Value, defaults []val.Value, kwDefaults *val.PyDict, callerStack []val.Value, argBase int, nargs int, kwnames []val.Value, globals *val.PyDict, ephemeral bool) (res val.Value, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if re, isRT := r.(runtime.Error); isRT {
				panic(re)
			}
			vm.execCtx.Raise(panicToPyException(r))
			res = val.NoneVal()
			ok = false
		}
	}()
	res = vm.instantiateCoroutine(co, callable, defaults, kwDefaults, callerStack, argBase, nargs, kwnames, globals, ephemeral)
	return res, !vm.execCtx.HasException()
}

func (vm *VM) bindFunctionArgsSafe(co *CodeObject, defaults []val.Value, kwDefaults *val.PyDict, stack []val.Value, argBase int, nargs int, kwnames []val.Value) (int, bool) {
	return vm.bindFunctionArgsSafeWithCache(co, defaults, kwDefaults, stack, argBase, nargs, kwnames, nil, -1)
}

func (vm *VM) bindFunctionArgsSafeWithCache(co *CodeObject, defaults []val.Value, kwDefaults *val.PyDict, stack []val.Value, argBase int, nargs int, kwnames []val.Value, callerCache *VMCodeCache, callerIP int) (nextSP int, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if re, isRT := r.(runtime.Error); isRT {
				panic(re)
			}
			vm.execCtx.Raise(panicToPyException(r))
			ok = false
		}
	}()
	nextSP = vm.bindFunctionArgsWithCache(co, defaults, kwDefaults, stack, argBase, nargs, kwnames, callerCache, callerIP)
	return nextSP, !vm.execCtx.HasException()
}

func (vm *VM) invokeBuiltinSafe(fn val.VectorcallFunc, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	return fn(&vm.execCtx, callable, args, kwnames)
}

func (vm *VM) callFromHookSafe(callable val.Value, argBase int, nargs int, kwnames []val.Value) val.Value {
	return vm.callFromHook(&vm.execCtx, callable, argBase, nargs, kwnames)
}

func (vm *VM) loadMethodSlowSafe(obj, attrName val.Value, ip, sp, frameIdx int, curIC []ICSlot, curMethodPIC [][4]val.MethodPICEntry) (val.Value, val.Value) {
	return vm.loadMethodSlow(obj, attrName, ip, sp, frameIdx, curIC, curMethodPIC)
}

func (vm *VM) callMethodPICSlowSafe(receiver, attrName val.Value, ip, newBase, argc, frameIdx int, curMethodPIC [][4]val.MethodPICEntry) val.Value {
	return vm.callMethodPICSlow(receiver, attrName, ip, newBase, argc, frameIdx, curMethodPIC)
}

func (vm *VM) getAttrSafe(obj, attrName val.Value) val.Value {
	v, ok := val.LookupAttrOptional(&vm.execCtx, obj, attrName)
	if !ok && !vm.execCtx.HasException() {
		vm.execCtx.Raise(val.NewLazyAttributeErrorCtx(&vm.execCtx, obj.Type(), val.InternValue(attrName)))
		return val.NoneVal()
	}
	return v
}

func (vm *VM) descrGetSafe(descr, obj val.Value, owner *val.PyType) val.Value {
	if descr.Type() == nil || descr.Type().Slots.TpDescrGet == nil {
		return descr
	}
	return descr.Type().Slots.TpDescrGet(&vm.execCtx, descr, obj, owner)
}

func (vm *VM) loadAttrInstanceSlowSafe(instObj *val.PyInstance, obj, attrName val.Value, ip, sp, frameIdx int, curIC []ICSlot, curAttrPIC [][4]AttrPICEntry) val.Value {
	return vm.loadAttrInstanceSlow(instObj, obj, attrName, ip, sp, frameIdx, curIC, curAttrPIC)
}

func (vm *VM) fallbackToGetAttr(instType *val.PyType, obj, attrName, res val.Value) val.Value {
	if !vm.execCtx.HasException() {
		return res
	}
	getAttrFn := instType.DunderGetAttrVal()
	if getAttrFn.HeaderPtr() == nil || !val.IsInstance(vm.execCtx.ActiveException, val.AttributeErrorType) {
		return res
	}
	exc := vm.execCtx.ActiveException
	vm.execCtx.ClearException()
	val.ReleaseLazyAttributeErrorCtx(&vm.execCtx, exc)
	return vm.execCtx.Invoke2(getAttrFn, obj, attrName)
}

func (vm *VM) setAttrSafe(obj, attrName, v val.Value) {
	val.SetAttrCtx(&vm.execCtx, obj, attrName, v)
}

func (vm *VM) descrSetSafe(descr, obj, v val.Value) {
	if descr.Type() != nil && descr.Type().Slots.TpDescrSet != nil {
		descr.Type().Slots.TpDescrSet(&vm.execCtx, descr, obj, v)
	}
}

func (vm *VM) storeAttrInstanceSlowSafe(instObj *val.PyInstance, obj, attrName, v val.Value, ip, sp, frameIdx int, cache *VMCodeCache) {
	vm.storeAttrInstanceSlow(instObj, obj, attrName, v, ip, sp, frameIdx, cache)
}

func (vm *VM) getIterSafe(obj val.Value) val.Value {
	tp := obj.Type()
	if tpIter := tp.Slots.TpIter; tpIter != nil {
		return tpIter(&vm.execCtx, obj)
	}
	return newIterCheckedCtx(&vm.execCtx, obj)
}

// newIterCheckedCtx builds an iterator for obj and signals TypeError via ctx
// when obj supports no iteration protocol (PEP 234).
func newIterCheckedCtx(ctx *val.ExecContext, obj val.Value) val.Value {
	tp := obj.Type()
	it := val.NewIterVal(obj)
	if it.IsIter() && it.AsIter().Kind == val.IterKindInvalid {
		if seq := val.NewSeqIter(ctx, obj); seq.IsIter() {
			return seq
		}
		if tp.Slots.TpIterNext == nil && tp.Slots.SqItem == nil {
			if _, _, ok := tp.LookupMRO(nameNext); !ok {
				if _, _, ok := tp.LookupMRO(nameGetitem); !ok {
					return val.RaiseTypeError(ctx, "'"+tp.Name+"' object is not iterable")
				}
			}
		}
	}
	return it
}

func (vm *VM) iterNextSafe(tpIterNext func(*val.ExecContext, val.Value) (val.Value, val.IterStatus), it val.Value) (val.Value, val.IterStatus) {
	return tpIterNext(&vm.execCtx, it)
}

func (vm *VM) buildClassSafe(classBody, nameVal val.Value, origBases []val.Value, kwdsVal val.Value, globals *val.PyDict) val.Value {
	return vm.buildClass(classBody, nameVal, origBases, kwdsVal, globals)
}

func (vm *VM) extractIterableSafe(seq val.Value) []val.Value {
	return val.ExtractIterableItems(&vm.execCtx, seq)
}

func (vm *VM) formatValueSafe(v val.Value, spec string, conversion uint8) val.Value {
	ctx := &vm.execCtx
	switch conversion {
	case 'r':
		v = val.NewStringVal(vm.pyReprCtx(ctx, v))
	case 's':
		v = val.NewStringVal(vm.pyStrCtx(ctx, v))
	case 'a':
		v = val.NewStringVal(vm.pyASCIICtx(ctx, v))
	}
	return val.NewStringVal(val.PyFormat(ctx, v, spec))
}

func (vm *VM) compareOpSafe(a, b val.Value, cmpOp uint8) val.Value {
	return val.RichCompare(&vm.execCtx, a, b, cmpOp)
}

func (vm *VM) delAttrSafe(obj, attrName val.Value) {
	val.DelAttrCtx(&vm.execCtx, obj, attrName)
}

func (vm *VM) delSubscrSafe(obj, key val.Value) {
	if obj.IsDict() && obj.Type() == val.DictType {
		if !obj.AsDict().Delete(key) {
			vm.execCtx.Raise(val.NewKeyError(key))
		}
		return
	}
	if obj.IsList() && obj.Type() == val.ListType {
		lst := obj.AsList()
		if key.IsInt64() {
			n := len(lst.Items)
			idx := int(key.AsInt64())
			if idx < 0 {
				idx += n
			}
			if idx < 0 || idx >= n {
				vm.execCtx.Raise(val.NewIndexError("list assignment index out of range"))
				return
			}
			copy(lst.Items[idx:], lst.Items[idx+1:])
			lst.Items[n-1] = val.NoneVal()
			lst.Items = lst.Items[:n-1]
			val.ArenaSyncListFromGo(obj)
			return
		}
		if key.IsSlice() {
			sl := key.AsSlice()
			start, stop, step, sliceLen, err := val.NormalizeSliceIndicesCtx(&vm.execCtx, sl.Start, sl.Stop, sl.Step, len(lst.Items))
			if err != nil {
				vm.execCtx.Raise(panicToPyException(err))
				return
			}
			if sliceLen == 0 {
				return
			}
			if step == 1 {
				copy(lst.Items[start:], lst.Items[stop:])
				newLen := len(lst.Items) - sliceLen
				for i := newLen; i < len(lst.Items); i++ {
					lst.Items[i] = val.NoneVal()
				}
				lst.Items = lst.Items[:newLen]
				val.ArenaSyncListFromGo(obj)
				return
			}
			delSet := make(map[int]bool, sliceLen)
			cur := start
			for range sliceLen {
				delSet[cur] = true
				cur += step
			}
			dst := 0
			for i, item := range lst.Items {
				if !delSet[i] {
					lst.Items[dst] = item
					dst++
				}
			}
			for i := dst; i < len(lst.Items); i++ {
				lst.Items[i] = val.NoneVal()
			}
			lst.Items = lst.Items[:dst]
			val.ArenaSyncListFromGo(obj)
			return
		}
		vm.execCtx.Raise(val.NewTypeError("list indices must be integers or slices, not " + key.Type().Name))
		return
	}
	if obj.IsByteArray() && obj.Type() == val.ByteArrayType {
		ba := obj.AsByteArray()
		if key.IsInt64() {
			n := len(ba.Data)
			idx := int(key.AsInt64())
			if idx < 0 {
				idx += n
			}
			if idx < 0 || idx >= n {
				vm.execCtx.Raise(val.NewIndexError("bytearray index out of range"))
				return
			}
			ba.Data = append(ba.Data[:idx], ba.Data[idx+1:]...)
			return
		}
	}
	if delFn, _, ok := obj.Type().LookupMRO(nameDelitem); ok {
		vm.execCtx.Invoke2(delFn, obj, key)
		return
	}
	vm.execCtx.Raise(val.NewTypeError("'" + obj.Type().Name + "' object does not support item deletion"))
}

func (vm *VM) unpackMapIntoSafe(resDict *val.PyDict, mapping val.Value) {
	if mapping.IsDict() {
		d := mapping.AsDict()
		if !d.IsShared() && d.Live == nil && !val.MultiThreadedFlag.Load() {
			if d.IsSplit() {
				sk := d.SplitKeys()
				sv := d.SplitValues()
				for i := range sk.Count {
					resDict.Set(sk.Keys[i], sv[i])
				}
				return
			}
			for i := range d.Entries {
				e := &d.Entries[i]
				if e.Active {
					resDict.Set(e.Key, e.Value)
				}
			}
			return
		}
		for _, item := range d.Items() {
			resDict.Set(item.Key, item.Value)
		}
		return
	}
	if mapping.IsMappingProxy() {
		mp := mapping.AsMappingProxy()
		if !mp.Mapping.IsNone() && mp.Mapping.HeaderPtr() != nil {
			vm.unpackMapIntoSafe(resDict, mp.Mapping)
		}
		return
	}
	keysMeth, ok := vmGetAttrSafe(&vm.execCtx, mapping, "keys")
	if !ok {
		vm.execCtx.Raise(val.NewTypeError("'" + mapping.Type().Name + "' object is not a mapping"))
		return
	}
	keysIter := vm.execCtx.Invoke0(keysMeth)
	if vm.execCtx.HasException() {
		return
	}
	keys := val.ExtractIterableItems(&vm.execCtx, keysIter)
	if vm.execCtx.HasException() {
		return
	}
	for _, k := range keys {
		v := val.GetItemCtx(&vm.execCtx, mapping, k)
		if vm.execCtx.HasException() {
			return
		}
		resDict.Set(k, v)
	}
}

func (vm *VM) callFunctionExSafe(callable, argsVal, kwDictVal val.Value, hasKW bool) (res val.Value) {
	defer func() {
		if r := recover(); r != nil {
			if re, isRT := r.(runtime.Error); isRT {
				panic(re)
			}
			vm.execCtx.Raise(panicToPyException(r))
			res = val.NoneVal()
		}
	}()
	var posArgs []val.Value
	switch {
	case argsVal.IsTuple():
		posArgs = argsVal.AsTuple().Items
	case argsVal.IsList():
		posArgs = argsVal.AsList().Items
	default:
		posArgs = val.ExtractIterableItems(&vm.execCtx, argsVal)
		if vm.execCtx.HasException() {
			return val.NoneVal()
		}
	}

	if !hasKW || kwDictVal.IsNone() || kwDictVal.HeaderPtr() == nil {
		return vm.Vectorcall(callable, posArgs, nil)
	}

	var argsBuf [16]val.Value
	var argsSlice []val.Value
	var kwnames []val.Value

	if kwDictVal.IsMappingProxy() {
		kwDictVal = kwDictVal.AsMappingProxy().Mapping
	}

	if kwDictVal.IsDict() {
		d := kwDictVal.AsDict()
		kwLen := d.Len()
		if kwLen == 0 {
			return vm.Vectorcall(callable, posArgs, nil)
		}
		total := len(posArgs) + kwLen
		if total <= len(argsBuf) {
			argsSlice = argsBuf[:len(posArgs)]
			copy(argsSlice, posArgs)
		} else {
			argsSlice = make([]val.Value, len(posArgs), total)
			copy(argsSlice, posArgs)
		}
		kwnames = make([]val.Value, 0, kwLen)
		if d.Live == nil && !d.IsShared() && !val.MultiThreadedFlag.Load() {
			if d.IsSplit() {
				sk := d.SplitKeys()
				sv := d.SplitValues()
				for i := range sk.Count {
					k := sk.Keys[i]
					if !k.IsAnyString() {
						vm.execCtx.Raise(val.NewTypeError("keywords must be strings"))
						return val.NoneVal()
					}
					kwnames = append(kwnames, val.InternValue(k))
					argsSlice = append(argsSlice, sv[i])
				}
			} else {
				for i := range d.Entries {
					e := &d.Entries[i]
					if !e.Active {
						continue
					}
					if !e.Key.IsAnyString() {
						vm.execCtx.Raise(val.NewTypeError("keywords must be strings"))
						return val.NoneVal()
					}
					kwnames = append(kwnames, val.InternValue(e.Key))
					argsSlice = append(argsSlice, e.Value)
				}
			}
		} else {
			for _, item := range d.Items() {
				if !item.Key.IsAnyString() {
					vm.execCtx.Raise(val.NewTypeError("keywords must be strings"))
					return val.NoneVal()
				}
				kwnames = append(kwnames, val.InternValue(item.Key))
				argsSlice = append(argsSlice, item.Value)
			}
		}
	} else {
		keysMeth, ok := vmGetAttrSafe(&vm.execCtx, kwDictVal, "keys")
		if !ok {
			vm.execCtx.Raise(val.NewTypeError("argument after ** must be a mapping, not " + kwDictVal.Type().Name))
			return val.NoneVal()
		}
		keysIter := vm.execCtx.Invoke0(keysMeth)
		if vm.execCtx.HasException() {
			return val.NoneVal()
		}
		keys := val.ExtractIterableItems(&vm.execCtx, keysIter)
		if vm.execCtx.HasException() {
			return val.NoneVal()
		}
		total := len(posArgs) + len(keys)
		if total <= len(argsBuf) {
			argsSlice = argsBuf[:len(posArgs)]
			copy(argsSlice, posArgs)
		} else {
			argsSlice = make([]val.Value, len(posArgs), total)
			copy(argsSlice, posArgs)
		}
		kwnames = make([]val.Value, 0, len(keys))
		for _, k := range keys {
			v := val.GetItemCtx(&vm.execCtx, kwDictVal, k)
			if vm.execCtx.HasException() {
				return val.NoneVal()
			}
			if !k.IsAnyString() {
				vm.execCtx.Raise(val.NewTypeError("keywords must be strings"))
				return val.NoneVal()
			}
			kwnames = append(kwnames, val.InternValue(k))
			argsSlice = append(argsSlice, v)
		}
	}

	return vm.Vectorcall(callable, argsSlice, kwnames)
}

func opcodeOf(inst uint32) Opcode { return Opcode(inst >> 24) }

// mappingGetOptional looks name up in mapping, treating a KeyError as a miss.
// Any other exception is left pending on the execution context.
//
//go:noinline
func (vm *VM) mappingGetOptional(mapping, name val.Value) (val.Value, bool) {
	if mapping.IsNone() || mapping.HeaderPtr() == nil {
		return val.NoneVal(), false
	}
	if mapping.Type() == val.DictType {
		return mapping.AsDict().Get(name)
	}
	res := vm.getItemSafe(mapping, name)
	if vm.execCtx.HasException() {
		exc := vm.execCtx.ActiveException
		if exc.HeaderPtr() != nil && val.IsSubclass(exc.Type(), val.KeyErrorType) {
			vm.execCtx.ClearException()
		}
		return val.NoneVal(), false
	}
	return res, true
}

// globalOrBuiltin resolves name like OP_LOAD_GLOBAL: the globals mapping
// (honouring a dict subclass's __missing__), then builtins.
//
//go:noinline
func (vm *VM) globalOrBuiltin(globals *val.PyDict, name val.Value) (val.Value, bool) {
	if globals != nil {
		if v, ok := globals.Get(name); ok {
			return v, true
		}
		if t := globals.Header.Type; t != val.DictType && t != nil {
			if _, _, has := t.LookupMRO(val.DunderMissing); has {
				res := vm.getItemSafe(val.ObjectVal(&globals.Header), name)
				if vm.execCtx.HasException() {
					return val.NoneVal(), false
				}
				return res, true
			}
		}
	}
	if vm.builtins != nil {
		if v, ok := vm.builtins.Get(name); ok {
			return v, true
		}
	}
	return val.NoneVal(), false
}

// instanceAttrDict returns the attribute dict of a function object, or nil.
func instanceAttrDict(v val.Value) *val.PyDict {
	if v.IsFunction() {
		return v.AsFunction().Dict
	}
	return nil
}
