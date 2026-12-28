package vm

import (
	"os"
	"sync/atomic"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func isNativeAttrCacheableType(tp *val.PyType) bool {
	return tp == val.StrType || tp == val.ListType || tp == val.DictType ||
		tp == val.SetType || tp == val.FrozenSetType || tp == val.BytesType || tp == val.ByteArrayType ||
		tp == val.IntType || tp == val.BigIntType || tp == val.FloatType ||
		tp == val.BoolType || tp == val.NoneType || tp == val.RangeType ||
		(PatternType != nil && tp == PatternType) ||
		(MatchType != nil && tp == MatchType)
}

func isSyntheticAttrName(name val.Value) bool {
	return name == nameDunderDict || name == nameAnnotations || name == nameDunderDoc || name == nameClass
}

// isValidActiveInstructionStart reports whether ip in cache.active begins an
// executable instruction rather than a fused-instruction trailer word.
func isValidActiveInstructionStart(active []uint32, ip int) bool {
	if ip < 0 || ip >= len(active) {
		return false
	}
	if DecodeOpcode(active[ip]) == OP_NOP {
		return false
	}
	if ip > 0 {
		switch DecodeOpcode(active[ip-1]) {
		case OP_FAST_LOOP_CMP_LT_CONST_JUMP,
			OP_FAST_SUB_LOCAL_ADD_DEREF_TO_LOCAL,
			OP_FAST_CMP_EQ_LOCAL_DEREF_JUMP_IF_FALSE,
			OP_FAST_JUMP_IF_DEREF_LIST_SUBSCR_TRUE,
			OP_FAST_STORE_DEREF_LIST_LOCAL_CONST:
			return false
		}
	}
	return true
}

// resolveAttrErrHandler checks whether faultIP is covered by a same-frame
// AttributeError handler in st.curCO that can be entered without full unwind.
func (vm *VM) resolveAttrErrHandler(st *loopState, faultIP int) *attrErrHandlerCache {
	co := st.curCO
	if co == nil || len(co.ExceptionTable) == 0 || st.cache == nil ||
		vm.hasTrackedViews || val.MultiThreadedFlag.Load() {
		return nil
	}
	var globalsVer uint64
	if st.globals != nil {
		globalsVer = atomic.LoadUint64(&st.globals.VersionTag)
	}
	var builtinsVer uint64
	if vm.builtins != nil {
		builtinsVer = atomic.LoadUint64(&vm.builtins.VersionTag)
	}
	entry := st.cache.attrErrHandlers.get(faultIP)
	if entry != nil && entry.kind != attrErrUnknown &&
		entry.streamGen == st.cache.streamGen &&
		entry.globals == st.globals &&
		entry.globalsVer == globalsVer &&
		entry.builtinsVer == builtinsVer {
		if entry.kind == attrErrUnsupported {
			return nil
		}
		return entry
	}
	entry = st.cache.attrErrHandlers.ensure(faultIP)
	if entry == nil {
		return nil
	}
	*entry = attrErrHandlerCache{
		globals:     st.globals,
		globalsVer:  globalsVer,
		builtinsVer: builtinsVer,
		streamGen:   st.cache.streamGen,
		kind:        attrErrUnsupported,
	}
	if st.cache.findInlineSite(faultIP) != nil {
		return nil
	}
	var matched *ExceptionEntry
	minSpan := int(^uint(0) >> 1)
	for i := range len(co.ExceptionTable) {
		e := &co.ExceptionTable[i]
		if faultIP >= e.StartIP && faultIP < e.EndIP {
			span := e.EndIP - e.StartIP
			if span < minSpan {
				minSpan = span
				matched = e
			}
		}
	}
	if matched == nil || matched.PushLasti {
		return nil
	}
	code := co.Code
	active := st.cache.active
	if len(active) == 0 {
		active = code
	}
	tip := matched.TargetIP
	if tip < 0 || tip >= len(code) {
		return nil
	}
	var afterPushIP int
	op0 := DecodeOpcode(code[tip])
	switch {
	case op0 == OP_PUSH_EXC_INFO:
		afterPushIP = tip + 1
	case op0 == OP_DUP_TOP && tip+4 < len(code) &&
		DecodeOpcode(code[tip+1]) == OP_LOAD_GLOBAL &&
		DecodeOpcode(code[tip+2]) == OP_CHECK_EXC_MATCH &&
		DecodeOpcode(code[tip+3]) == OP_JUMP_IF_FALSE &&
		DecodeOpcode(code[tip+4]) == OP_PUSH_EXC_INFO:
		nameIdx := int(DecodeArgBx(code[tip+1]))
		if nameIdx < 0 || nameIdx >= len(co.Consts) {
			return nil
		}
		excName := co.Consts[nameIdx]
		if !excName.IsAnyString() {
			return nil
		}
		var excVal val.Value
		var found bool
		if st.globals != nil {
			excVal, found = st.globals.Get(excName)
		}
		if !found && vm.builtins != nil {
			excVal, found = vm.builtins.Get(excName)
		}
		if !found || !excVal.IsType() {
			return nil
		}
		excType := excVal.AsType()
		if excType != val.AttributeErrorType && excType != val.ExceptionType && excType != val.BaseExceptionType {
			return nil
		}
		afterPushIP = tip + 5
	default:
		return nil
	}
	if afterPushIP >= len(code) || afterPushIP >= len(active) {
		return nil
	}
	afterPushOp := DecodeOpcode(code[afterPushIP])
	if afterPushOp == OP_POP_TOP {
		bodyIP := afterPushIP + 1
		if bodyIP < len(code) && DecodeOpcode(code[bodyIP]) == OP_POP_EXCEPT {
			resumeIP := bodyIP + 1
			if resumeIP < len(code) && DecodeOpcode(code[resumeIP]) == OP_JUMP {
				resumeIP = int(DecodeArgBx(code[resumeIP]))
			}
			if !isValidActiveInstructionStart(active, resumeIP) {
				return nil
			}
			entry.kind = attrErrEmptyBody
			entry.resumeIP = resumeIP
			entry.targetStackDepth = matched.TargetStackDepth
			return entry
		}
		if DecodeOpcode(active[afterPushIP]) == OP_POP_TOP && isValidActiveInstructionStart(active, bodyIP) {
			entry.kind = attrErrNonEmpty
			entry.resumeIP = bodyIP
			entry.targetStackDepth = matched.TargetStackDepth
			entry.pushExcOnStack = false
			entry.bindExc = false
			return entry
		}
		if isValidActiveInstructionStart(active, afterPushIP) {
			entry.kind = attrErrNonEmpty
			entry.resumeIP = afterPushIP
			entry.targetStackDepth = matched.TargetStackDepth
			entry.pushExcOnStack = true
			entry.bindExc = false
			return entry
		}
		return nil
	}
	if afterPushOp == OP_DUP_TOP && isValidActiveInstructionStart(active, afterPushIP) {
		entry.kind = attrErrNonEmpty
		entry.resumeIP = afterPushIP
		entry.targetStackDepth = matched.TargetStackDepth
		entry.pushExcOnStack = true
		entry.bindExc = true
		return entry
	}
	return nil
}

// handleAttrMissFast transfers directly to a cached same-frame AttributeError
// handler when eligible, avoiding full unwind (and exception allocation for
// empty `except AttributeError: pass` handlers).
func (vm *VM) handleAttrMissFast(st *loopState, faultIP, sp int, tp *val.PyType, attrName val.Value) (int, int, loopCtl) {
	if h := vm.resolveAttrErrHandler(st, faultIP); h != nil {
		targetSP := st.base + st.curCO.NumLocals + h.targetStackDepth
		if sp > targetSP {
			clear(st.stack[targetSP:sp])
		}
		if h.kind == attrErrEmptyBody {
			return h.resumeIP, targetSP, ctlNext
		}
		if vm.deferredTBExc.HeaderPtr() != nil {
			vm.materializeDeferredTB(vm.deferredTBExc)
		}
		exc := val.NewLazyAttributeErrorCtx(&vm.execCtx, tp, attrName)
		vm.excNeedsCallerTB = false
		vm.deferredTBExc = exc
		vm.deferredTBBound = h.bindExc
		clear(vm.deferredTBs)
		vm.deferredTBs = append(vm.deferredTBs[:0], deferredTBEntry{
			co:      st.curCO,
			ip:      faultIP,
			globals: st.globals,
			cells:   st.cells,
		})
		vm.excStack = append(vm.excStack, vm.lastException)
		vm.lastException = exc
		if h.pushExcOnStack {
			st.stack[targetSP] = exc
			return h.resumeIP, targetSP + 1, ctlNext
		}
		return h.resumeIP, targetSP, ctlNext
	}
	st.raiseExc = val.NewLazyAttributeErrorCtx(&vm.execCtx, tp, attrName)
	return faultIP, sp, ctlRaise
}

// dispatchPropertyGet executes a cached @property getter directly in the VM loop
// for simple Python functions, or via a zero-alloc stack-slice call for builtins.
func (vm *VM) dispatchPropertyGet(st *loopState, fget val.Value, cc *VMCodeCache, stack []val.Value, ip, sp int) (int, int, loopCtl) {
	if fget.IsFunction() && sp > 0 {
		if fn := fget.AsFunction(); fn != nil {
			if v, collapsed := vm.tryCollapsePropertyToAttrPIC(st, ip, fn, stack[sp-1]); collapsed {
				stack[sp-1] = v
				return ip + 1, sp, ctlNext
			}
			vm.tryInlineProperty(st, ip, fn, stack[sp-1])
		}
	}
	if fget.IsBuiltinFunc() {
		st.ip = ip
		vm.execCtx.SP = sp
		res := fget.AsBuiltinFunc().Fn(&vm.execCtx, fget, stack[sp-1:sp], nil)
		stack = st.syncStackFromExecCtx(vm, stack)
		if vm.execCtx.HasException() {
			exc := vm.execCtx.ActiveException
			vm.execCtx.ClearException()
			st.raiseExc = exc
			return ip, sp, ctlRaise
		}
		stack[sp-1] = res
		return ip + 1, sp, ctlReload
	}
	if fget.IsFunction() {
		fgetFn := fget.AsFunction()
		callee := AsCodeObject(fgetFn.Code)
		if !callee.IsGenerator && !callee.IsCoroutine && !callee.IsAsyncGenerator {
			newBase := sp - 1
			retSP := sp - 1
			minCap := max(newBase+256, newBase+callee.NumLocals+64)
			if minCap > len(stack) {
				stack = vm.growStack(st, stack, minCap)
			}
			var nextSP int
			if callee.NumParams == 1 && len(fgetFn.Defaults) == 0 && fgetFn.KwDefaults == nil && callee.KWOnlyArgCount == 0 && (callee.Flags&(CO_VARARGS|CO_VARKEYWORDS)) == 0 && len(callee.CellVars) == 0 {
				nextSP = newBase + max(callee.NumLocals, 1)
			} else {
				st.ip = ip
				var okBind bool
				nextSP, okBind = vm.bindFunctionArgsSafe(callee, fgetFn.Defaults, fgetFn.KwDefaults, stack, newBase, 1, nil)
				if !okBind {
					exc := vm.execCtx.ActiveException
					vm.execCtx.ClearException()
					st.raiseExc = exc
					return ip, sp, ctlRaise
				}
			}
			return vm.pushCalleeFrame(st, callee, fgetFn, cc, newBase, retSP, nextSP, ip+1)
		}
	}
	st.ip = ip
	vm.execCtx.SP = sp
	res := vm.callFromHookSafe(fget, sp-1, 1, nil)
	stack = st.syncStackFromExecCtx(vm, stack)
	if vm.execCtx.HasException() {
		exc := vm.execCtx.ActiveException
		vm.execCtx.ClearException()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	stack[sp-1] = res
	return ip + 1, sp, ctlReload
}

func (vm *VM) cacheForPropertyFGet(fget val.Value) *VMCodeCache {
	if !fget.IsFunction() {
		return nil
	}
	callee := AsCodeObject(fget.AsFunction().Code)
	if callee == nil || callee.IsGenerator || callee.IsCoroutine || callee.IsAsyncGenerator {
		return nil
	}
	cc := vm.cacheFor(callee)
	if atomic.LoadInt32(&callee.IsTier2Optimized) == 0 {
		maybeOptimizeCodeObject(vm, callee, cc)
	}
	_, _ = vm.loadWindow(callee, cc)
	return cc
}

func resolveCachedTypeReflectionAttr(cls, meta *val.PyType, attrName val.Value) (val.Value, bool) {
	switch attrName {
	case nameClass:
		return val.TypeVal(meta), true
	case nameDunderName:
		return val.InternString(cls.Name), true
	case nameQualname:
		if cls.Dict != nil {
			if qn, ok := cls.Dict.Get(nameQualname); ok {
				return qn, true
			}
		}
		if cls.QualName != "" {
			return val.InternString(cls.QualName), true
		}
		return val.InternString(cls.Name), true
	case nameTypeParams:
		if cls.Dict != nil {
			if tp, ok := cls.Dict.Get(nameTypeParams); ok {
				return tp, true
			}
		}
		return val.EmptyTupleVal(), true
	case nameModule:
		if cls.Dict != nil {
			if modVal, ok := cls.Dict.Get(nameModule); ok {
				return modVal, true
			}
		}
		return nameBuiltins, true
	case nameBases:
		basesItems := make([]val.Value, len(cls.Bases))
		for i, b := range cls.Bases {
			basesItems[i] = val.TypeVal(b)
		}
		return val.NewTupleFromSlice(basesItems), true
	case nameMRO:
		mroItems := make([]val.Value, len(cls.MRO))
		for i, m := range cls.MRO {
			mroItems[i] = val.TypeVal(m)
		}
		return val.NewTupleFromSlice(mroItems), true
	}
	return val.Value{}, false
}

//go:noinline
func (vm *VM) opLoadAttrSlow(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	recordLoadAttrSlow()
	stack := st.stack
	consts := st.consts
	obj := stack[sp-1]
	entry := &st.cache.ic[ip]
	var attrRes val.Value

	switch {
	case obj.IsInstance():
		recordLoadAttrSlowRecv(icRecvInstance)
		instObj := obj.AsInstance()
		instType := instObj.Header.Type
		if instObj.Shape != nil && instType != nil {
			if instType.Flags&val.FlagCustomGetAttribute != 0 {
				recordLoadAttrSlowCold(icRecvInstance, obj, consts[uint16(inst)])
				st.ip = ip
				vm.execCtx.SP = sp
				attrRes = vm.getAttrSafe(obj, consts[uint16(inst)])
				goto loadAttrDone
			}
			instShape := instObj.Shape
			typeVer := instType.Version()
			isMT := val.MultiThreadedFlag.Load()
			if isMT && uint(ip) < uint(len(st.cache.attrPIC)) {
				pic := &st.cache.attrPIC[ip]
				typeVer32 := uint32(typeVer)
				for k := range 4 {
					if pic[k].Shape == instShape && pic[k].TypeVer == typeVer32 {
						if v, okSlot := instObj.GetSlot(int(pic[k].SlotIndex)); okSlot && !v.IsUnbound() {
							recordAttrPICHit()
							stack[sp-1] = v
							return ip + 1, sp, ctlNext
						}
					}
				}
			}
			if entry.ExpectedTypeVer == typeVer {
				switch entry.Kind {
				case ICKindSlotMember:
					slotIdx := int(entry.SlotIndex)
					if !isMT {
						if uint(slotIdx) < uint(len(instObj.Slots)) {
							if v := instObj.Slots[slotIdx]; !v.IsUnbound() {
								recordICSlowHit(ICKindSlotMember)
								stack[sp-1] = v
								return ip + 1, sp, ctlNext
							}
						}
					} else if v, okSlot := instObj.GetSlot(slotIdx); okSlot && !v.IsUnbound() {
						recordICSlowHit(ICKindSlotMember)
						stack[sp-1] = v
						return ip + 1, sp, ctlNext
					}
				case ICKindProperty:
					recordICSlowHit(ICKindProperty)
					return vm.dispatchPropertyGet(st, entry.CachedVal, entry.CalleeCache, stack, ip, sp)
				case ICKindNativeDescr:
					descr := entry.CachedVal
					descrType := descr.Type()
					if descrType != nil && descrType.Slots.TpDescrGet != nil {
						recordICSlowHit(ICKindNativeDescr)
						attrRes = descrType.Slots.TpDescrGet(&vm.execCtx, descr, obj, instType)
						if vm.execCtx.HasException() {
							attrRes = vm.fallbackToGetAttr(instType, obj, val.InternValue(consts[uint16(inst)]), attrRes)
							if vm.execCtx.HasException() {
								goto loadAttrCheckExc
							}
						}
						stack[sp-1] = attrRes
						return ip + 1, sp, ctlNext
					}
				case ICKindDataDescriptor:
					recordICSlowHit(ICKindDataDescriptor)
					st.ip = ip
					vm.execCtx.SP = sp
					attrRes = vm.descrGetSafe(entry.CachedVal, obj, instType)
					goto loadAttrDone
				case ICKindInstanceSlot:
					if instShape.ID == entry.ExpectedShapeID {
						if v, okSlot := instObj.GetSlot(int(entry.SlotIndex)); okSlot && !v.IsUnbound() {
							recordICSlowHit(ICKindInstanceSlot)
							stack[sp-1] = v
							return ip + 1, sp, ctlNext
						}
					}
				case ICKindClassAttr:
					if instShape.ID == entry.ExpectedShapeID {
						recordICSlowHit(ICKindClassAttr)
						stack[sp-1] = entry.CachedVal
						return ip + 1, sp, ctlNext
					}
				case ICKindClassFunc:
					if instShape.ID == entry.ExpectedShapeID {
						recordICSlowHit(ICKindClassFunc)
						stack[sp-1] = val.NewBoundMethodVal(obj, entry.CachedVal)
						return ip + 1, sp, ctlNext
					}
				case ICKindAttrMiss:
					if instShape.ID == entry.ExpectedShapeID {
						recordICSlowHit(ICKindAttrMiss)
						return vm.handleAttrMissFast(st, ip, sp, instType, entry.CachedVal)
					}
				}
			}
			recordLoadAttrSlowCold(icRecvInstance, obj, consts[uint16(inst)])
			st.ip = ip
			vm.execCtx.SP = sp
			attrRes = vm.loadAttrInstanceSlowSafe(instObj, obj, consts[uint16(inst)], ip, sp, st.frameIdx, st.cache.ic, st.cache.ensureAttrPIC())
			goto loadAttrDone
		}
		recordLoadAttrSlowCold(icRecvInstance, obj, consts[uint16(inst)])
		st.ip = ip
		vm.execCtx.SP = sp
		attrRes = vm.getAttrSafe(obj, consts[uint16(inst)])

	case obj.IsTuple():
		recordLoadAttrSlowRecv(icRecvTuple)
		tp := obj.HeaderPtr().Type
		if tp == nil {
			tp = val.TupleType
		}
		if tp.Flags&val.FlagCustomGetAttribute == 0 {
			typeVer := tp.Version()
			if entry.ExpectedTypeVer == typeVer {
				switch entry.Kind {
				case ICKindTupleGetter:
					t := obj.AsTuple()
					if uint(entry.SlotIndex) < uint(len(t.Items)) {
						recordICSlowHit(ICKindTupleGetter)
						stack[sp-1] = t.Items[entry.SlotIndex]
						return ip + 1, sp, ctlNext
					}
				case ICKindProperty:
					recordICSlowHit(ICKindProperty)
					return vm.dispatchPropertyGet(st, entry.CachedVal, entry.CalleeCache, stack, ip, sp)
				case ICKindClassAttr:
					if obj.AsTuple().Attrs == nil {
						recordICSlowHit(ICKindClassAttr)
						stack[sp-1] = entry.CachedVal
						return ip + 1, sp, ctlNext
					}
				case ICKindClassFunc:
					if obj.AsTuple().Attrs == nil {
						recordICSlowHit(ICKindClassFunc)
						stack[sp-1] = val.NewBoundMethodVal(obj, entry.CachedVal)
						return ip + 1, sp, ctlNext
					}
				case ICKindAttrMiss:
					if entry.ExpectedShapeID == 0 && obj.AsTuple().Attrs == nil {
						recordICSlowHit(ICKindAttrMiss)
						return vm.handleAttrMissFast(st, ip, sp, tp, entry.CachedVal)
					}
				}
			}
			attrName := val.InternValue(consts[uint16(inst)])
			if descr, _, found := tp.LookupMRO(attrName); found {
				switch {
				case TupleGetterType != nil && descr.HeaderPtr() != nil && descr.HeaderPtr().Type == TupleGetterType:
					tg := (*pyTupleGetter)(unsafe.Pointer(descr.HeaderPtr()))
					t := obj.AsTuple()
					if tg.Index >= 0 && tg.Index < len(t.Items) {
						*entry = ICSlot{
							Kind:            ICKindTupleGetter,
							ExpectedTypeVer: typeVer,
							SlotIndex:       int32(tg.Index),
						}
						stack[sp-1] = t.Items[tg.Index]
						return ip + 1, sp, ctlNext
					}
				case descr.IsProperty() && descr.Type() == val.PropertyType:
					prop := descr.AsProperty()
					if prop.FGet.IsFunction() || prop.FGet.IsBuiltinFunc() {
						*entry = ICSlot{
							Kind:            ICKindProperty,
							ExpectedTypeVer: typeVer,
							CachedVal:       prop.FGet,
							CalleeCache:     vm.cacheForPropertyFGet(prop.FGet),
						}
						return vm.dispatchPropertyGet(st, prop.FGet, entry.CalleeCache, stack, ip, sp)
					}
				case obj.AsTuple().Attrs == nil && !descr.IsDataDescriptor():
					descrType := descr.Type()
					if descr.IsFunction() || (descr.IsBuiltinFunc() && !descr.AsBuiltinFunc().NoBind) {
						*entry = ICSlot{
							Kind:            ICKindClassFunc,
							ExpectedTypeVer: typeVer,
							CachedVal:       descr,
						}
						stack[sp-1] = val.NewBoundMethodVal(obj, descr)
						return ip + 1, sp, ctlNext
					}
					if descr.Kind() == val.KindStaticMethod {
						smVal := descr.AsStaticMethod().Callable
						*entry = ICSlot{
							Kind:            ICKindClassAttr,
							ExpectedTypeVer: typeVer,
							CachedVal:       smVal,
						}
						stack[sp-1] = smVal
						return ip + 1, sp, ctlNext
					}
					if descrType.Slots.TpDescrGet == nil || (descr.IsBuiltinFunc() && descr.AsBuiltinFunc().NoBind) {
						*entry = ICSlot{
							Kind:            ICKindClassAttr,
							ExpectedTypeVer: typeVer,
							CachedVal:       descr,
						}
						stack[sp-1] = descr
						return ip + 1, sp, ctlNext
					}
				}
			} else if tp == val.TupleType && obj.AsTuple().Attrs == nil &&
				!tp.HasCustomGetAttrOrGetAttribute() && !isSyntheticAttrName(attrName) {
				*entry = ICSlot{
					Kind:            ICKindAttrMiss,
					ExpectedTypeVer: typeVer,
					ExpectedShapeID: 0,
					CachedVal:       attrName,
				}
				return vm.handleAttrMissFast(st, ip, sp, tp, attrName)
			}
		}
		recordLoadAttrSlowCold(icRecvTuple, obj, consts[uint16(inst)])
		st.ip = ip
		vm.execCtx.SP = sp
		attrRes = vm.getAttrSafe(obj, consts[uint16(inst)])

	case obj.IsType():
		recordLoadAttrSlowRecv(icRecvType)
		cls := obj.AsType()
		meta := cls.Header.Type
		if meta == nil {
			meta = val.TypeType
		}
		clsVer := cls.Version()
		metaVer := meta.Version()
		if entry.Kind == ICKindTypeAttr && entry.ExpectedTypeVer == clsVer && entry.ExpectedAuxVer == metaVer {
			recordICSlowHit(ICKindTypeAttr)
			if entry.SlotIndex == 1 {
				stack[sp-1] = val.NewBoundMethodVal(obj, entry.CachedVal)
			} else {
				stack[sp-1] = entry.CachedVal
			}
			return ip + 1, sp, ctlNext
		}
		attrName := val.InternValue(consts[uint16(inst)])
		if meta.Flags&val.FlagCustomGetAttribute == 0 {
			metaDescr, _, metaFound := meta.LookupMRO(attrName)
			metaHasDataDescr := false
			if metaFound {
				mt := metaDescr.Type()
				if metaDescr.IsDataDescriptor() || (mt.Slots.TpDescrGet != nil && mt.Slots.TpDescrSet != nil) {
					metaHasDataDescr = true
				}
			}
			if !metaHasDataDescr {
				if attrName == nameDunderDoc {
					docVal := val.NoneVal()
					cacheable := true
					if cls.Dict != nil {
						if dVal, ok := cls.Dict.Get(attrName); ok {
							if dVal.Type().Slots.TpDescrGet != nil {
								cacheable = false
							} else {
								docVal = dVal
							}
						}
					}
					if cacheable {
						*entry = ICSlot{
							Kind:            ICKindTypeAttr,
							ExpectedTypeVer: clsVer,
							ExpectedAuxVer:  metaVer,
							CachedVal:       docVal,
						}
						stack[sp-1] = docVal
						return ip + 1, sp, ctlNext
					}
				} else if descr, _, ok := cls.LookupMRO(attrName); ok {
					dt := descr.Type()
					switch {
					case dt.Slots.TpDescrGet == nil || descr.IsFunction() || descr.IsBuiltinFunc():
						*entry = ICSlot{
							Kind:            ICKindTypeAttr,
							ExpectedTypeVer: clsVer,
							ExpectedAuxVer:  metaVer,
							CachedVal:       descr,
						}
						stack[sp-1] = descr
						return ip + 1, sp, ctlNext
					case descr.Kind() == val.KindStaticMethod:
						smVal := descr.AsStaticMethod().Callable
						*entry = ICSlot{
							Kind:            ICKindTypeAttr,
							ExpectedTypeVer: clsVer,
							ExpectedAuxVer:  metaVer,
							CachedVal:       smVal,
						}
						stack[sp-1] = smVal
						return ip + 1, sp, ctlNext
					case descr.Kind() == val.KindClassMethod:
						cmVal := descr.AsClassMethod().Callable
						*entry = ICSlot{
							Kind:            ICKindTypeAttr,
							ExpectedTypeVer: clsVer,
							ExpectedAuxVer:  metaVer,
							SlotIndex:       1,
							CachedVal:       cmVal,
						}
						stack[sp-1] = val.NewBoundMethodVal(obj, cmVal)
						return ip + 1, sp, ctlNext
					}
				} else if !metaFound {
					if reflVal, okRefl := resolveCachedTypeReflectionAttr(cls, meta, attrName); okRefl {
						*entry = ICSlot{
							Kind:            ICKindTypeAttr,
							ExpectedTypeVer: clsVer,
							ExpectedAuxVer:  metaVer,
							CachedVal:       reflVal,
						}
						stack[sp-1] = reflVal
						return ip + 1, sp, ctlNext
					}
				}
			}
		}
		recordLoadAttrSlowCold(icRecvType, obj, attrName)
		st.ip = ip
		vm.execCtx.SP = sp
		attrRes = vm.getAttrSafe(obj, attrName)

	case obj.IsSuper():
		recordLoadAttrSlowRecv(icRecvSuper)
		sup := obj.AsSuper()
		var selfType *val.PyType
		var isClassSuper bool
		if sup.Self.IsType() && val.IsSubclass(sup.Self.AsType(), sup.ThisClass) {
			selfType = sup.Self.AsType()
			isClassSuper = true
		} else {
			selfType = sup.Self.Type()
		}
		typeVer := selfType.Version()
		thisVer := sup.ThisClass.Version()
		if entry.Kind == ICKindSuperMethod && entry.ExpectedTypeVer == typeVer && entry.ExpectedAuxVer == thisVer {
			recordICSlowHit(ICKindSuperMethod)
			selfVal := sup.Self
			vm.releaseSuper(sup)
			if entry.SlotIndex == 1 {
				stack[sp-1] = val.NewBoundMethodVal(selfVal, entry.CachedVal)
			} else {
				stack[sp-1] = entry.CachedVal
			}
			return ip + 1, sp, ctlNext
		}
		attrName := val.InternValue(consts[uint16(inst)])
		if descr, _, ok := selfType.LookupMROAfter(sup.ThisClass, attrName); ok {
			switch {
			case descr.IsFunction() || (descr.IsBuiltinFunc() && !descr.AsBuiltinFunc().NoBind):
				bind := int32(1)
				res := descr
				selfVal := sup.Self
				if isClassSuper {
					bind = 0
				} else {
					res = val.NewBoundMethodVal(selfVal, descr)
				}
				*entry = ICSlot{
					Kind:            ICKindSuperMethod,
					ExpectedTypeVer: typeVer,
					ExpectedAuxVer:  thisVer,
					SlotIndex:       bind,
					CachedVal:       descr,
				}
				vm.releaseSuper(sup)
				stack[sp-1] = res
				return ip + 1, sp, ctlNext
			case descr.Kind() == val.KindStaticMethod:
				smVal := descr.AsStaticMethod().Callable
				*entry = ICSlot{
					Kind:            ICKindSuperMethod,
					ExpectedTypeVer: typeVer,
					ExpectedAuxVer:  thisVer,
					SlotIndex:       0,
					CachedVal:       smVal,
				}
				vm.releaseSuper(sup)
				stack[sp-1] = smVal
				return ip + 1, sp, ctlNext
			case descr.Type().Slots.TpDescrGet == nil || (descr.IsBuiltinFunc() && descr.AsBuiltinFunc().NoBind):
				*entry = ICSlot{
					Kind:            ICKindSuperMethod,
					ExpectedTypeVer: typeVer,
					ExpectedAuxVer:  thisVer,
					SlotIndex:       0,
					CachedVal:       descr,
				}
				vm.releaseSuper(sup)
				stack[sp-1] = descr
				return ip + 1, sp, ctlNext
			}
		}
		recordLoadAttrSlowCold(icRecvSuper, obj, attrName)
		st.ip = ip
		vm.execCtx.SP = sp
		attrRes = vm.getAttrSafe(obj, attrName)
		vm.releaseSuper(sup)

	case obj.IsModule() && obj.Type() == val.ModuleType:
		recordLoadAttrSlowRecv(icRecvModule)
		mod := obj.AsModule()
		modVer := atomic.LoadUint64(&mod.Dict.VersionTag)
		attrName := val.InternValue(consts[uint16(inst)])
		if v, slot, okMod := mod.Dict.GetWithSlotHint(attrName, int(entry.SlotIndex)); okMod && !v.IsLazyImport() {
			*entry = ICSlot{
				Kind:            ICKindModuleAttr,
				ExpectedTypeVer: modVer,
				CachedVal:       v,
				SlotIndex:       int32(slot),
			}
			stack[sp-1] = v
			return ip + 1, sp, ctlNext
		}
		recordLoadAttrSlowCold(icRecvModule, obj, attrName)
		st.ip = ip
		vm.execCtx.SP = sp
		attrRes = vm.getAttrSafe(obj, attrName)

	case obj.Kind() == val.KindBoundMethod:
		recordLoadAttrSlowRecv(icRecvOther)
		attrName := val.InternValue(consts[uint16(inst)])
		if bm := obj.AsBoundMethod(); bm.Func.IsFunction() && !attrName.StringStartsWithTwoBytes('_', '_') {
			if fn := bm.Func.AsFunction(); fn.Dict != nil {
				if v, ok := fn.Dict.Get(attrName); ok {
					stack[sp-1] = v
					return ip + 1, sp, ctlNext
				}
			}
		}
		recordLoadAttrSlowCold(icRecvOther, obj, attrName)
		st.ip = ip
		vm.execCtx.SP = sp
		attrRes = vm.getAttrSafe(obj, attrName)

	default:
		recordLoadAttrSlowRecv(icRecvOther)
		tp := obj.Type()
		if isNativeAttrCacheableType(tp) && tp.Flags&val.FlagCustomGetAttribute == 0 {
			typeVer := tp.Version()
			if entry.ExpectedTypeVer == typeVer {
				switch entry.Kind {
				case ICKindClassFunc:
					recordICSlowHit(ICKindClassFunc)
					stack[sp-1] = val.NewBoundMethodVal(obj, entry.CachedVal)
					return ip + 1, sp, ctlNext
				case ICKindClassAttr:
					recordICSlowHit(ICKindClassAttr)
					stack[sp-1] = entry.CachedVal
					return ip + 1, sp, ctlNext
				case ICKindNativeDescr:
					descr := entry.CachedVal
					descrType := descr.Type()
					if descrType != nil && descrType.Slots.TpDescrGet != nil {
						recordICSlowHit(ICKindNativeDescr)
						attrRes = descrType.Slots.TpDescrGet(&vm.execCtx, descr, obj, tp)
						if vm.execCtx.HasException() {
							goto loadAttrCheckExc
						}
						stack[sp-1] = attrRes
						return ip + 1, sp, ctlNext
					}
				case ICKindAttrMiss:
					if entry.ExpectedShapeID == 0 {
						recordICSlowHit(ICKindAttrMiss)
						return vm.handleAttrMissFast(st, ip, sp, tp, entry.CachedVal)
					}
				}
			}
			attrName := val.InternValue(consts[uint16(inst)])
			if descr, _, ok := tp.LookupMRO(attrName); ok {
				switch {
				case descr.IsFunction() || (descr.IsBuiltinFunc() && !descr.AsBuiltinFunc().NoBind):
					*entry = ICSlot{
						Kind:            ICKindClassFunc,
						ExpectedTypeVer: typeVer,
						CachedVal:       descr,
					}
					stack[sp-1] = val.NewBoundMethodVal(obj, descr)
					return ip + 1, sp, ctlNext
				case descr.Kind() == val.KindStaticMethod:
					smVal := descr.AsStaticMethod().Callable
					*entry = ICSlot{
						Kind:            ICKindClassAttr,
						ExpectedTypeVer: typeVer,
						CachedVal:       smVal,
					}
					stack[sp-1] = smVal
					return ip + 1, sp, ctlNext
				case (!descr.IsProperty() || descr.Type() != val.PropertyType) && descr.Type() != nil && descr.Type().Slots.TpDescrGet != nil:
					*entry = ICSlot{
						Kind:            ICKindNativeDescr,
						ExpectedTypeVer: typeVer,
						CachedVal:       descr,
					}
					attrRes = descr.Type().Slots.TpDescrGet(&vm.execCtx, descr, obj, tp)
					if vm.execCtx.HasException() {
						goto loadAttrCheckExc
					}
					stack[sp-1] = attrRes
					return ip + 1, sp, ctlNext
				case descr.Type() != nil && (descr.Type().Slots.TpDescrGet == nil || (descr.IsBuiltinFunc() && descr.AsBuiltinFunc().NoBind)):
					*entry = ICSlot{
						Kind:            ICKindClassAttr,
						ExpectedTypeVer: typeVer,
						CachedVal:       descr,
					}
					stack[sp-1] = descr
					return ip + 1, sp, ctlNext
				}
			} else if !tp.HasCustomGetAttrOrGetAttribute() && tp.UsesDefaultObjectGetAttr() && !isSyntheticAttrName(attrName) {
				*entry = ICSlot{
					Kind:            ICKindAttrMiss,
					ExpectedTypeVer: typeVer,
					ExpectedShapeID: 0,
					CachedVal:       attrName,
				}
				return vm.handleAttrMissFast(st, ip, sp, tp, attrName)
			}
		}
		recordLoadAttrSlowCold(icRecvOther, obj, consts[uint16(inst)])
		st.ip = ip
		vm.execCtx.SP = sp
		attrRes = vm.getAttrSafe(obj, consts[uint16(inst)])
	}

loadAttrDone:
	stack = st.syncStackFromExecCtx(vm, stack)
loadAttrCheckExc:
	if vm.execCtx.HasException() {
		exc := vm.execCtx.ActiveException
		vm.execCtx.ClearException()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	stack[sp-1] = attrRes
	return ip + 1, sp, ctlReload
}

//go:noinline
func (vm *VM) opStoreAttrSlow(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	recordStoreAttrSlow()
	stack := st.stack
	consts := st.consts
	v := stack[sp-2]
	obj := stack[sp-1]
	if instObj, instType, ok := vm.prepareStoreAttr(obj, v); ok {
		if instType.Flags&val.FlagCustomSetAttr != 0 {
			st.ip = ip
			vm.execCtx.SP = sp
			vm.setAttrSafe(obj, consts[uint16(inst)], v)
		} else {
			instShape := instObj.Shape
			typeVer := instType.Version()
			typeVer32 := uint32(typeVer)
			isMT := val.MultiThreadedFlag.Load()
			if uint(ip) < uint(len(st.cache.attrPIC)) {
				pic := &st.cache.attrPIC[ip]
				for k := range 4 {
					if pic[k].Shape == instShape && pic[k].TypeVer == typeVer32 {
						slotIdx := int(pic[k].SlotIndex)
						if !isMT {
							if uint(slotIdx) < uint(len(instObj.Slots)) {
								instObj.SetSlotOwned(slotIdx, v)
								recordAttrPICHit()
								return ip + 1, sp - 2, ctlNext
							}
						} else if instObj.SetSlot(slotIdx, v) {
							recordAttrPICHit()
							return ip + 1, sp - 2, ctlNext
						}
					}
				}
			}
			entry := &st.cache.ic[ip]
			if entry.ExpectedTypeVer == typeVer {
				switch entry.Kind {
				case ICKindSlotMember:
					slotIdx := int(entry.SlotIndex)
					if !isMT {
						if uint(slotIdx) < uint(len(instObj.Slots)) {
							instObj.SetSlotOwned(slotIdx, v)
							recordICSlowHit(ICKindSlotMember)
							return ip + 1, sp - 2, ctlNext
						}
					} else if instObj.SetSlot(slotIdx, v) {
						recordICSlowHit(ICKindSlotMember)
						return ip + 1, sp - 2, ctlNext
					}
				case ICKindPropertySet:
					fset := entry.CachedVal
					recordICSlowHit(ICKindPropertySet)
					st.ip = ip
					vm.execCtx.SP = sp
					stack[sp-2] = obj
					stack[sp-1] = v
					if fset.IsBuiltinFunc() {
						fset.AsBuiltinFunc().Fn(&vm.execCtx, fset, stack[sp-2:sp], nil)
					} else {
						vm.callFromHookSafe(fset, sp-2, 2, nil)
					}
					goto storeAttrDone
				case ICKindNativeDescr:
					descr := entry.CachedVal
					descrType := descr.Type()
					if descrType != nil && descrType.Slots.TpDescrSet != nil {
						recordICSlowHit(ICKindNativeDescr)
						descrType.Slots.TpDescrSet(&vm.execCtx, descr, obj, v)
						if vm.execCtx.HasException() {
							goto storeAttrCheckExc
						}
						return ip + 1, sp - 2, ctlNext
					}
				case ICKindDataDescriptor:
					recordICSlowHit(ICKindDataDescriptor)
					st.ip = ip
					vm.execCtx.SP = sp
					vm.descrSetSafe(entry.CachedVal, obj, v)
					goto storeAttrDone
				case ICKindInstanceSlot:
					if instShape.ID == entry.ExpectedShapeID {
						slotIdx := int(entry.SlotIndex)
						if !isMT {
							if uint(slotIdx) < uint(len(instObj.Slots)) {
								instObj.SetSlotOwned(slotIdx, v)
								recordICSlowHit(ICKindInstanceSlot)
								return ip + 1, sp - 2, ctlNext
							}
						} else if instObj.SetSlot(slotIdx, v) {
							recordICSlowHit(ICKindInstanceSlot)
							return ip + 1, sp - 2, ctlNext
						}
					}
				case ICKindInstanceTransition:
					if instShape.ID == entry.ExpectedShapeID && uint(ip) < uint(len(st.cache.transitionIC)) {
						tc := &st.cache.transitionIC[ip]
						if tc.OldShape == instShape && tc.TypeVer == typeVer && tc.NewShape != nil {
							slotIdx := int(tc.SlotIdx)
							if !isMT && instObj.ExtendBootstrapSlot(slotIdx, v) {
								instObj.Shape = tc.NewShape
							} else {
								instObj.ApplyShapeTransition(tc.NewShape, slotIdx, v)
							}
							recordICSlowHit(ICKindInstanceTransition)
							return ip + 1, sp - 2, ctlNext
						}
					}
				}
			}
			st.ip = ip
			vm.execCtx.SP = sp
			vm.storeAttrInstanceSlowSafe(instObj, obj, consts[uint16(inst)], v, ip, sp, st.frameIdx, st.cache)
		}
	} else {
		st.ip = ip
		vm.execCtx.SP = sp
		vm.setAttrSafe(obj, consts[uint16(inst)], v)
	}
storeAttrDone:
	st.syncStackFromExecCtx(vm, stack)
storeAttrCheckExc:
	if vm.execCtx.HasException() {
		exc := vm.execCtx.ActiveException
		vm.execCtx.ClearException()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	return ip + 1, sp - 2, ctlReload
}

//go:noinline
func (vm *VM) opLoadMethodSlow(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	recordLoadMethodSlow()
	stack := st.stack
	ctl := ctlNext
	if sp+1 >= len(stack) {
		stack = vm.growStack(st, stack, sp+256)
		ctl = ctlReload
	}
	consts := st.consts
	obj := stack[sp-1]
	entry := &st.cache.ic[ip]

	switch {
	case obj.IsInstance():
		instObj := obj.AsInstance()
		instShape := instObj.Shape
		instType := instObj.Header.Type
		if instShape != nil && instType != nil && instType.UsesDefaultObjectGetAttr() &&
			entry.Kind == ICKindInstanceSlot &&
			instShape.ID == entry.ExpectedShapeID && instType.Version() == entry.ExpectedTypeVer {
			if v, ok := instObj.GetSlot(int(entry.SlotIndex)); ok && !v.IsUnbound() {
				recordICSlowHit(ICKindInstanceSlot)
				stack[sp-1] = val.UnboundVal()
				stack[sp] = v
				return ip + 1, sp + 1, ctl
			}
		}

	case obj.IsSuper():
		sup := obj.AsSuper()
		var selfType *val.PyType
		var isClassSuper bool
		if sup.Self.IsType() && val.IsSubclass(sup.Self.AsType(), sup.ThisClass) {
			selfType = sup.Self.AsType()
			isClassSuper = true
		} else {
			selfType = sup.Self.Type()
		}
		typeVer := selfType.Version()
		thisVer := sup.ThisClass.Version()
		if entry.Kind == ICKindSuperMethod && entry.ExpectedTypeVer == typeVer && entry.ExpectedAuxVer == thisVer {
			recordICSlowHit(ICKindSuperMethod)
			selfVal := sup.Self
			vm.releaseSuper(sup)
			if entry.SlotIndex == 1 {
				stack[sp-1] = selfVal
			} else {
				stack[sp-1] = val.UnboundVal()
			}
			stack[sp] = entry.CachedVal
			return ip + 1, sp + 1, ctl
		}
		attrName := val.InternValue(consts[uint16(inst)])
		if descr, _, ok := selfType.LookupMROAfter(sup.ThisClass, attrName); ok {
			switch {
			case descr.IsFunction() || (descr.IsBuiltinFunc() && !descr.AsBuiltinFunc().NoBind):
				bind := int32(1)
				rec := sup.Self
				if isClassSuper {
					bind = 0
					rec = val.UnboundVal()
				}
				*entry = ICSlot{
					Kind:            ICKindSuperMethod,
					ExpectedTypeVer: typeVer,
					ExpectedAuxVer:  thisVer,
					SlotIndex:       bind,
					CachedVal:       descr,
				}
				vm.releaseSuper(sup)
				stack[sp-1] = rec
				stack[sp] = descr
				return ip + 1, sp + 1, ctl
			case descr.Kind() == val.KindStaticMethod:
				smVal := descr.AsStaticMethod().Callable
				*entry = ICSlot{
					Kind:            ICKindSuperMethod,
					ExpectedTypeVer: typeVer,
					ExpectedAuxVer:  thisVer,
					SlotIndex:       0,
					CachedVal:       smVal,
				}
				vm.releaseSuper(sup)
				stack[sp-1] = val.UnboundVal()
				stack[sp] = smVal
				return ip + 1, sp + 1, ctl
			}
		}

	case obj.IsType():
		cls := obj.AsType()
		meta := cls.Header.Type
		if meta == nil {
			meta = val.TypeType
		}
		clsVer := cls.Version()
		metaVer := meta.Version()
		if entry.Kind == ICKindTypeAttr && entry.ExpectedTypeVer == clsVer && entry.ExpectedAuxVer == metaVer {
			recordICSlowHit(ICKindTypeAttr)
			if entry.SlotIndex == 1 {
				stack[sp-1] = obj
			} else {
				stack[sp-1] = val.UnboundVal()
			}
			stack[sp] = entry.CachedVal
			return ip + 1, sp + 1, ctl
		}
		attrName := val.InternValue(consts[uint16(inst)])
		if meta.Flags&val.FlagCustomGetAttribute == 0 && attrName != nameDunderDoc {
			metaHasDataDescr := false
			if mDescr, _, mOK := meta.LookupMRO(attrName); mOK {
				mt := mDescr.Type()
				if mDescr.IsDataDescriptor() || (mt.Slots.TpDescrGet != nil && mt.Slots.TpDescrSet != nil) {
					metaHasDataDescr = true
				}
			}
			if !metaHasDataDescr {
				if descr, _, ok := cls.LookupMRO(attrName); ok {
					switch {
					case descr.IsFunction() || descr.IsBuiltinFunc():
						*entry = ICSlot{
							Kind:            ICKindTypeAttr,
							ExpectedTypeVer: clsVer,
							ExpectedAuxVer:  metaVer,
							SlotIndex:       0,
							CachedVal:       descr,
						}
						stack[sp-1] = val.UnboundVal()
						stack[sp] = descr
						return ip + 1, sp + 1, ctl
					case descr.Kind() == val.KindStaticMethod:
						smVal := descr.AsStaticMethod().Callable
						*entry = ICSlot{
							Kind:            ICKindTypeAttr,
							ExpectedTypeVer: clsVer,
							ExpectedAuxVer:  metaVer,
							SlotIndex:       0,
							CachedVal:       smVal,
						}
						stack[sp-1] = val.UnboundVal()
						stack[sp] = smVal
						return ip + 1, sp + 1, ctl
					case descr.Kind() == val.KindClassMethod:
						cmVal := descr.AsClassMethod().Callable
						*entry = ICSlot{
							Kind:            ICKindTypeAttr,
							ExpectedTypeVer: clsVer,
							ExpectedAuxVer:  metaVer,
							SlotIndex:       1,
							CachedVal:       cmVal,
						}
						stack[sp-1] = obj
						stack[sp] = cmVal
						return ip + 1, sp + 1, ctl
					}
				}
			}
		}

	case obj.IsModule() && obj.Type() == val.ModuleType:
		mod := obj.AsModule()
		modVer := atomic.LoadUint64(&mod.Dict.VersionTag)
		attrName := val.InternValue(consts[uint16(inst)])
		if v, slot, ok := mod.Dict.GetWithSlotHint(attrName, int(entry.SlotIndex)); ok && !v.IsLazyImport() {
			*entry = ICSlot{
				Kind:            ICKindModuleAttr,
				ExpectedTypeVer: modVer,
				CachedVal:       v,
				SlotIndex:       int32(slot),
			}
			stack[sp-1] = val.UnboundVal()
			stack[sp] = v
			return ip + 1, sp + 1, ctl
		}

	case !obj.IsSuper() && !obj.IsModule() && !obj.IsType():
		tp := obj.Type()
		if isNativeAttrCacheableType(tp) && tp.Flags&val.FlagCustomGetAttribute == 0 {
			typeVer := tp.Version()
			if entry.Kind == ICKindMethodDescr && entry.ExpectedShapeID == 0 && entry.ExpectedTypeVer == typeVer {
				recordICSlowHit(ICKindMethodDescr)
				if entry.SlotIndex == 0 {
					stack[sp-1] = val.UnboundVal()
				}
				stack[sp] = entry.CachedVal
				return ip + 1, sp + 1, ctl
			}
			attrName := val.InternValue(consts[uint16(inst)])
			if descr, _, ok := tp.LookupMRO(attrName); ok {
				switch {
				case descr.IsBuiltinFunc() && descr.AsBuiltinFunc().NoBind:
					*entry = ICSlot{
						Kind:            ICKindMethodDescr,
						ExpectedTypeVer: typeVer,
						CachedVal:       descr,
						NativeFn:        descr.AsBuiltinFunc().Fn,
						SlotIndex:       0,
					}
					stack[sp-1] = val.UnboundVal()
					stack[sp] = descr
					return ip + 1, sp + 1, ctl
				case descr.IsFunction() || descr.IsBuiltinFunc() || descr.Kind() == val.KindCode:
					var nativeFn val.VectorcallFunc
					if descr.IsBuiltinFunc() {
						nativeFn = descr.AsBuiltinFunc().Fn
					}
					*entry = ICSlot{
						Kind:            ICKindMethodDescr,
						ExpectedTypeVer: typeVer,
						CachedVal:       descr,
						NativeFn:        nativeFn,
						SlotIndex:       1,
					}
					stack[sp] = descr
					return ip + 1, sp + 1, ctl
				case descr.Kind() == val.KindStaticMethod:
					smVal := descr.AsStaticMethod().Callable
					*entry = ICSlot{
						Kind:            ICKindMethodDescr,
						ExpectedTypeVer: typeVer,
						CachedVal:       smVal,
						SlotIndex:       0,
					}
					stack[sp-1] = val.UnboundVal()
					stack[sp] = smVal
					return ip + 1, sp + 1, ctl
				}
			}
		}
	}

	st.ip = ip
	vm.execCtx.SP = sp
	var methodPIC [][4]val.MethodPICEntry
	if obj.IsInstance() {
		methodPIC = st.cache.ensureMethodPIC()
	}
	rec, meth := vm.loadMethodSlowSafe(obj, consts[uint16(inst)], ip, sp, st.frameIdx, st.cache.ic, methodPIC)
	stack = st.syncStackFromExecCtx(vm, stack)
	if vm.execCtx.HasException() {
		exc := vm.execCtx.ActiveException
		vm.execCtx.ClearException()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	stack[sp-1] = rec
	stack[sp] = meth
	return ip + 1, sp + 1, ctlReload
}

//go:noinline
func (vm *VM) opLoadGlobalSlow(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	nameVal := st.consts[uint16(inst)]
	if st.globals.Header.Type != val.DictType && st.globals.Header.Type != nil {
		if v, ok := st.globals.Get(nameVal); ok {
			stack[sp] = v
			return ip + 1, sp + 1, ctlNext
		}
		if _, _, has := st.globals.Header.Type.LookupMRO(val.DunderMissing); has {
			st.ip = ip
			vm.execCtx.SP = sp
			res := vm.getItemSafe(val.ObjectVal(&st.globals.Header), nameVal)
			stack = st.syncStackFromVM(vm, stack)
			if vm.execCtx.HasException() {
				exc := vm.execCtx.ActiveException
				vm.execCtx.ClearException()
				st.raiseExc = exc
				return ip, sp, ctlRaise
			}
			stack[sp] = res
			return ip + 1, sp + 1, ctlReload
		}
		if v, ok := vm.builtins.Get(nameVal); ok {
			stack[sp] = v
			return ip + 1, sp + 1, ctlNext
		}
		st.raiseExc = val.NewNameError("name '" + nameVal.AsString() + "' is not defined")
		return ip, sp, ctlRaise
	}
	globVer := atomic.LoadUint64(&st.globals.VersionTag)
	entry := &st.cache.ic[ip]
	if v, slot, ok := st.globals.GetWithSlotHint(nameVal, int(entry.SlotIndex)); ok {
		if v.HeaderPtr() == nil && os.Getenv("FYTHON_DEBUG_GLOBALNONE") != "" {
			println("global-none-cached", nameVal.AsString(), "co", st.curCO.Name)
		}
		if v.IsLazyImport() {
			st.stack = stack
			st.ip = ip
			vm.execCtx.SP = sp
			resolved, err := vm.resolveLazyImport(nil, nameVal, v)
			stack = st.syncStackFromExecCtx(vm, stack)
			if err != nil {
				panic("ImportError: " + err.Error())
			}
			st.globals.Set(nameVal, resolved)
			v = resolved
		}
		*entry = ICSlot{
			Kind:            ICKindGlobal,
			ExpectedTypeVer: globVer,
			CachedVal:       v,
			SlotIndex:       int32(slot),
		}
		stack[sp] = v
		return ip + 1, sp + 1, ctlNext
	}
	if v, ok := vm.builtins.Get(nameVal); ok {
		*entry = ICSlot{
			Kind:            ICKindBuiltin,
			ExpectedTypeVer: globVer,
			ExpectedAuxVer:  atomic.LoadUint64(&vm.builtins.VersionTag),
			CachedVal:       v,
		}
		stack[sp] = v
		return ip + 1, sp + 1, ctlNext
	}
	st.raiseExc = val.NewNameError("name '" + nameVal.AsString() + "' is not defined")
	return ip, sp, ctlRaise
}
