package vm

import (
	"sync/atomic"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// Outlined cold arms of runLoopWithGlobals' dispatch switch. Each helper
// keeps the exact semantics of its former inlined case body; the cases that
// could move the frame base (OP_INLINE_RETURN, OP_GUARD_INLINE_METHOD/FUNC)
// return ctlReload so the loop refreshes its frame-local pointers before the
// next dispatch, while the rest return ctlNext. Outlining keeps the hot
// path shallow so the per-dispatch prologue fits in fewer instructions.

// coldNopArm is the former OP_NOP case (ip++); it is the payload of fused
// instruction trailers and is never on the hot trace.
//
//go:noinline
func (vm *VM) coldNopArm(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	return ip + 1, sp, ctlNext
}

// coldInlineReturnArm is the former OP_INLINE_RETURN case: restoring the
// inlined caller's frame in one pass, including the frame-local pointers.
//
//go:noinline
func (vm *VM) coldInlineReturnArm(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	stackPtr := unsafe.Pointer(unsafe.SliceData(st.stack))
	a := uint8(inst >> 16)
	rv := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
	locals := unsafe.Add(stackPtr, uintptr(st.base)*16)
	ob := int((*val.Value)(unsafe.Add(locals, uintptr(a&0x7F)*16)).AsInt64())
	rsp := st.base - int(a>>7)
	*(*val.Value)(unsafe.Add(stackPtr, uintptr(rsp)*16)) = rv
	st.base = ob
	vm.activeBaseOffset = ob
	sp = rsp + 1
	return int(uint16(inst)), sp, ctlReload
}

// coldGuardInlineArm is the former OP_GUARD_INLINE_METHOD/OP_GUARD_INLINE_FUNC
// case. On a hit it folds the argument frame into the inlined callee's frame
// and reloads the loop pointers; on a miss it restores the native instruction
// and falls through to the shared slow path.
//
//go:noinline
func (vm *VM) coldGuardInlineArm(st *loopState, op Opcode, inst uint32, ip, sp int) (int, int, loopCtl) {
	stackPtr := unsafe.Pointer(unsafe.SliceData(st.stack))
	if uint(ip) < uint(len(st.cache.inlineExpect)) {
		exp := &st.cache.inlineExpect[ip]
		nb := sp - int(exp.TotalArgs)
		hit := false
		if op == OP_GUARD_INLINE_FUNC {
			hit = *(*val.Value)(unsafe.Add(stackPtr, uintptr(nb-1)*16)) == exp.Fn
		} else if oh := *(**val.ObjectHeader)(unsafe.Add(stackPtr, uintptr(nb)*16+8)); !exp.Dunder && oh != nil && oh.Kind == val.KindInstance {
			in := (*val.PyInstance)(unsafe.Pointer(oh))
			hit = in.Shape != nil && in.Shape.ID == exp.ShapeID && oh.Type != nil && oh.Type.Version() == exp.TypeVer
		}
		nsp := nb + int(exp.SavedSlot) + 1
		if hit && nsp+256 <= len(st.stack) && (!st.stackIsVM || nsp+256 <= vm.maxSP) &&
			unsafe.SliceData(st.consts) == unsafe.SliceData(st.cache.inlineConsts) {
			for i := nb + int(exp.ZeroFrom); i < nsp-1; i++ {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(i)*16)) = val.NoneVal()
			}
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(nsp-1)*16)) = val.Int64Val(int64(st.base))
			st.base = nb
			vm.activeBaseOffset = nb
			sp = nsp
			ip = int(uint16(inst))
			return ip, sp, ctlReload
		}
	}
	return vm.opGuardInline(st, op, inst, ip, sp)
}

// coldForIterRangeArm is the former OP_FOR_ITER_RANGE case for range
// iterators with a non-zero start. On the fast path it lifts the iterator
// start once and advances by one; otherwise it dispatches cold or folds the
// iterator exhaustion into a backward jump.
//
//go:noinline
func (vm *VM) coldForIterRangeArm(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	targetReg := uint8(inst >> 16)
	jumpTarget := int(uint16(inst))
	stackPtr := unsafe.Pointer(unsafe.SliceData(st.stack))
	locals := unsafe.Add(stackPtr, uintptr(st.base)*16)
	it := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
	if it.IsRange() {
		cur := it.RangeStart()
		stop := it.RangeStop()
		if cur < stop {
			if cur == 0 {
				return vm.dispatchColdOpcode(st, OP_FOR_ITER_RANGE, inst, ip, sp)
			}
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = val.RangeVal(cur+1, stop)
			*(*val.Value)(unsafe.Add(locals, uintptr(targetReg)*16)) = val.Int64Val(int64(cur))
			return ip + 1, sp, ctlNext
		}
	}
	return jumpTarget, sp - 1, ctlNext
}

// coldUnpack2FastArm is the former OP_UNPACK_2_FAST case for a length-2
// tuple/list. On the fast path it stores the two elements into their local
// slots in one pass; otherwise it falls through to the shared slow path.
//
//go:noinline
func (vm *VM) coldUnpack2FastArm(st *loopState, op Opcode, inst uint32, ip, sp int) (int, int, loopCtl) {
	if vm.hasTrackedViews {
		return vm.opUnpackStoreFastSlow(st, op, inst, ip, sp)
	}
	stackPtr := unsafe.Pointer(unsafe.SliceData(st.stack))
	locals := unsafe.Add(stackPtr, uintptr(st.base)*16)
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
	if itemsLen == 2 {
		*(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst>>16))*16)) = *(*val.Value)(itemsPtr)
		*(*val.Value)(unsafe.Add(locals, uintptr(uint8(inst>>8))*16)) = *(*val.Value)(unsafe.Add(itemsPtr, 16))
		return ip + 3, sp - 1, ctlNext
	}
	return vm.opUnpackStoreFastSlow(st, op, inst, ip, sp)
}

// dispatchColdOpcode executes non-hot opcodes out of line so runLoopWithGlobals
// stays compact in instruction cache and register pressure.
//
//go:noinline
func (vm *VM) dispatchColdOpcode(st *loopState, op Opcode, inst uint32, ip, sp int) (int, int, loopCtl) {
	stackPtr := unsafe.Pointer(unsafe.SliceData(st.stack))
	locals := st.stack[st.base:]
	constsPtr := unsafe.Pointer(unsafe.SliceData(st.consts))
	codePtr := st.codePtr

	switch op {
	case OP_BINARY_ADD_INT:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			ai, bi := a.AsInt64(), b.AsInt64()
			sum := ai + bi
			if ((ai ^ sum) & (bi ^ sum)) >= 0 {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(sum)
				sp--
				ip++
				return ip, sp, ctlNext
			}
		}
		return vm.opBinarySlow(st, OP_BINARY_ADD_INT, ip, sp)
	case OP_BINARY_ADD_FLOAT:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsFloat64() && b.IsFloat64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Float64Val(a.AsFloat64() + b.AsFloat64())
			sp--
			ip++
			return ip, sp, ctlNext
		}
		return vm.opBinarySlow(st, OP_BINARY_ADD_FLOAT, ip, sp)
	case OP_BINARY_SUB_INT:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			ai, bi := a.AsInt64(), b.AsInt64()
			diff := ai - bi
			if ((ai ^ bi) & (ai ^ diff)) >= 0 {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(diff)
				sp--
				ip++
				return ip, sp, ctlNext
			}
		}
		return vm.opBinarySlow(st, OP_BINARY_SUB_INT, ip, sp)
	case OP_BINARY_MUL:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			ai, bi := a.AsInt64(), b.AsInt64()
			if int64(int32(ai)) == ai && int64(int32(bi)) == bi {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(ai * bi)
				sp--
				ip++
				return ip, sp, ctlNext
			}
		}
		return vm.opBinarySlow(st, OP_BINARY_MUL, ip, sp)
	case OP_STORE_SUBSCR:
		return vm.opStoreSubscr(st, ip, sp)
	case OP_COMPARE_LT:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.BoolVal(a.AsInt64() < b.AsInt64())
			sp--
			ip++
			return ip, sp, ctlNext
		}
		if a.IsTuple() && b.IsTuple() && a.HeaderPtr().Type == val.TupleType && b.HeaderPtr().Type == val.TupleType {
			st.ip = ip
			vm.execCtx.SP = sp
			res := val.CompareTuplesFast(&vm.execCtx, a, b, CMP_LT)
			if (a.HeaderPtr().Flags & val.FlagEphemeralTuple) != 0 {
				vm.releaseEphemeralTupleVal(a)
			}
			if (b.HeaderPtr().Flags & val.FlagEphemeralTuple) != 0 {
				vm.releaseEphemeralTupleVal(b)
			}
			if !vm.execCtx.HasException() && unsafe.Pointer(unsafe.SliceData(vm.execCtx.Stack)) == stackPtr &&
				(!st.stackIsVM || unsafe.Pointer(unsafe.SliceData(vm.stack)) == stackPtr) {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = res
				sp--
				ip++
				return ip, sp, ctlNext
			}
			return vm.finishCompareTupleSlow(st, ip, sp, res)
		}
		return vm.opCompareLtSlow(st, ip, sp)
	case OP_COMPARE_LT_INT:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.BoolVal(a.AsInt64() < b.AsInt64())
			sp--
			ip++
			return ip, sp, ctlNext
		}
		return vm.opCompareLtSlow(st, ip, sp)
	case OP_LOAD_METHOD:
		if sp+1 < len(st.stack) {
			obj := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			switch {
			case obj.IsInstance():
				instObj := obj.AsInstance()
				instShape := instObj.Shape
				instType := instObj.Header.Type
				if uint(ip) < uint(len(st.cache.methodPIC)) {
					pic := &st.cache.methodPIC[ip]
					for k := range 4 {
						if pic[k].Shape == instShape && instType.Version() == pic[k].TypeVersion {
							*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = pic[k].TargetVal
							sp++
							ip++
							return ip, sp, ctlNext
						}
					}
				}
				entry := st.cache.ic[ip]
				if instShape.ID == entry.ExpectedShapeID && instType.Version() == entry.ExpectedTypeVer && entry.Kind == ICKindClassMethod {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = entry.CachedVal
					sp++
					ip++
					return ip, sp, ctlNext
				}
			case obj.IsModule() && obj.AsModule().Header.Type == val.ModuleType:
				mod := obj.AsModule()
				entry := &st.cache.ic[ip]
				if entry.Kind == ICKindModuleAttr && entry.ExpectedTypeVer == atomic.LoadUint64(&mod.Dict.VersionTag) {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = val.UnboundVal()
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = entry.CachedVal
					sp++
					ip++
					return ip, sp, ctlNext
				}
			case !obj.IsSuper() && !obj.IsModule() && !obj.IsType():
				entry := &st.cache.ic[ip]
				if entry.Kind == ICKindMethodDescr && entry.ExpectedShapeID == 0 && obj.Type().Version() == entry.ExpectedTypeVer {
					if entry.SlotIndex == 0 {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = val.UnboundVal()
					}
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = entry.CachedVal
					sp++
					ip++
					return ip, sp, ctlNext
				}
			}
		}
		return vm.opLoadMethodSlow(st, inst, ip, sp)
	case OP_CALL_METHOD:
		return vm.opCallMethodSlow(st, inst, ip, sp)
	case OP_CALL_METHOD_DESCR:
		return vm.opCallMethodDescr(st, inst, ip, sp)
	case OP_COMPARE_JUMP_IF_TRUE:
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
			return vm.opCompareJumpSlow(st, op, inst, ip, sp)
		}
		sp -= 2
		if cmpRes {
			ip = int(uint16(inst))
		} else {
			ip += 2
		}
		return ip, sp, ctlNext
	case OP_JUMP_IF_TRUE:
		sp--
		cond := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16))
		var truthy bool
		if cond.IsInstance() {
			var raised bool
			truthy, raised = vm.evalInstanceTruthy(st, cond, ip, sp)
			if raised {
				return ip, sp, ctlRaise
			}
			if truthy {
				return int(uint16(inst)), sp, ctlReload
			}
			return ip + 1, sp, ctlReload
		}
		truthy = cond.IsTruthy()
		if truthy {
			return int(uint16(inst)), sp, ctlNext
		}
		return ip + 1, sp, ctlNext
	case OP_JUMP_IF_FALSE_OR_POP:
		cond := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		if cond.IsInstance() {
			truthy, raised := vm.evalInstanceTruthy(st, cond, ip, sp)
			if raised {
				return ip, sp, ctlRaise
			}
			if !truthy {
				return int(uint16(inst)), sp, ctlReload
			}
			return ip + 1, sp - 1, ctlReload
		}
		if !cond.IsTruthy() {
			return int(uint16(inst)), sp, ctlNext
		}
		return ip + 1, sp - 1, ctlNext
	case OP_JUMP_IF_TRUE_OR_POP:
		cond := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		if cond.IsInstance() {
			truthy, raised := vm.evalInstanceTruthy(st, cond, ip, sp)
			if raised {
				return ip, sp, ctlRaise
			}
			if truthy {
				return int(uint16(inst)), sp, ctlReload
			}
			return ip + 1, sp - 1, ctlReload
		}
		if cond.IsTruthy() {
			return int(uint16(inst)), sp, ctlNext
		}
		return ip + 1, sp - 1, ctlNext
	case OP_YIELD_VALUE:
		return vm.opYieldValue(st, ip, sp)
	case OP_SETUP_RANGE:
		count := int(uint16(inst))
		switch count {
		case 1:
			stopVal := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			if stopVal.IsInt64() {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = val.RangeVal(0, int32(stopVal.AsInt64()))
				return ip + 1, sp, ctlNext
			}
		case 2:
			stopVal := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
			startVal := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
			if startVal.IsInt64() && stopVal.IsInt64() {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.RangeVal(int32(startVal.AsInt64()), int32(stopVal.AsInt64()))
				return ip + 1, sp - 1, ctlNext
			}
		}
		return ip + 1, sp, ctlNext
	case OP_FOR_ITER_RANGE:
		targetReg := uint8(inst >> 16)
		jumpTarget := int(uint16(inst))
		it := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		if it.IsRange() {
			cur := it.RangeStart()
			stop := it.RangeStop()
			if cur < stop {
				if ip+5 < st.codeLen && DecodeOpcode(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+5)*4))) == OP_JUMP && int(DecodeArgBx(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+5)*4)))) == ip {
					op1 := DecodeOpcode(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+1)*4)))
					if op1 == OP_FAST_STREAM_WRITE_LOCAL_CONST ||
						(op1 == OP_LOAD_FAST && (DecodeOpcode(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+3)*4))) == OP_CALL_METHOD_PIC || DecodeOpcode(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+3)*4))) == OP_CALL_METHOD)) {
						return vm.opForIterRangeWriteLoop(st, inst, ip, sp)
					}
				}
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = val.RangeVal(cur+1, stop)
				locals[targetReg] = val.Int64Val(int64(cur))
				return ip + 1, sp, ctlNext
			}
		}
		return jumpTarget, sp - 1, ctlNext
	case OP_FAST_ADD_INT_LOCAL_TO_LOCAL:
		va := locals[uint8(inst>>8)]
		vb := locals[uint8(inst)]
		if va.IsInt64() && vb.IsInt64() {
			ai, bi := va.AsInt64(), vb.AsInt64()
			sum := ai + bi
			if ((ai ^ sum) & (bi ^ sum)) >= 0 {
				locals[uint8(inst>>16)] = val.Int64Val(sum)
				return ip + 4, sp, ctlNext
			}
		}
		vm.deoptInst(st, ip, inst)
		return ip, sp, ctlReload
	case OP_FAST_JUMP_IF_DEREF_LIST_SUBSCR_TRUE:
		cellIdx := uint8(inst >> 16)
		exitTarget := int(uint16(inst))
		localIdx := uint16(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+1)*4)))
		if int(cellIdx) < len(st.cellPtrs) && st.cellPtrs[cellIdx] != nil {
			cVal := st.cellPtrs[cellIdx].Value
			if cVal.IsList() && localIdx < 256 {
				kVal := locals[uint8(localIdx)]
				if kVal.IsInt64() {
					k := kVal.AsInt64()
					items := cVal.AsList().Items
					if uint64(k) < uint64(len(items)) {
						if items[k].AsBool() {
							return exitTarget, sp, ctlNext
						}
						return ip + 4, sp, ctlNext
					}
				}
			}
		}
		return vm.opFastJumpSubscrSlow(st, inst, ip, sp)
	case OP_FAST_STORE_DEREF_LIST_LOCAL_CONST:
		cellIdx := uint8(inst >> 16)
		localIdx := uint16(inst)
		constIdx := uint16(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+1)*4)))
		if int(cellIdx) < len(st.cellPtrs) && st.cellPtrs[cellIdx] != nil {
			cVal := st.cellPtrs[cellIdx].Value
			if cVal.IsList() && localIdx < 256 {
				kVal := locals[uint8(localIdx)]
				if kVal.IsInt64() {
					k := kVal.AsInt64()
					items := cVal.AsList().Items
					if uint64(k) < uint64(len(items)) && int(constIdx) < len(st.consts) {
						items[k] = *(*val.Value)(unsafe.Add(constsPtr, uintptr(constIdx)*16))
						return ip + 4, sp, ctlNext
					}
				}
			}
		}
		return vm.opFastStoreSubscrSlow(st, inst, ip, sp)
	case OP_FAST_SUB_LOCAL_ADD_DEREF_TO_LOCAL:
		cellIdx := uint16(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+1)*4)))
		if int(cellIdx) < len(st.cellPtrs) && st.cellPtrs[cellIdx] != nil {
			cVal := st.cellPtrs[cellIdx].Value
			vA := locals[uint8(inst>>8)]
			vB := locals[uint8(inst)]
			if vA.IsInt64() && vB.IsInt64() && cVal.IsInt64() {
				locals[uint8(inst>>16)] = val.Int64Val(vA.AsInt64() - vB.AsInt64() + cVal.AsInt64())
				return ip + 6, sp, ctlNext
			}
		}
		return vm.opFastSubAddDerefSlow(st, inst, ip, sp)
	case OP_POP_LOAD_FAST:
		bx := uint16(inst)
		if !vm.hasTrackedViews && bx < 256 {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = locals[uint8(bx)]
			ip += 2
			return ip, sp, ctlNext
		}
		return vm.opPopLoadFastSlow(st, inst, ip, sp)
	case OP_DUP_TOP:
		top := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		if top.IsString() || top.Kind() == val.KindMemoryView {
			vm.opDetachDupTop(top)
			top = *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		} else if hdr := top.HeaderPtr(); hdr != nil {
			if (hdr.Flags & val.FlagEphemeralAll) != 0 {
				hdr.Flags &^= val.FlagEphemeralAll
			}
			if hdr.Kind == val.KindInstance && hdr == vm.lastException.HeaderPtr() {
				hdr.Flags &^= val.FlagEphemeralAttrErr
			}
		}
		*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = top
		return ip + 1, sp + 1, ctlNext
	case OP_SUBSCR_FAST_FAST, OP_SUBSCR_FAST_CONST:
		obj := locals[uint8(inst>>8)]
		var key val.Value
		if op == OP_SUBSCR_FAST_CONST {
			key = *(*val.Value)(unsafe.Add(constsPtr, uintptr(uint8(inst))*16))
		} else {
			key = locals[uint8(inst)]
		}
		if obj.IsList() && key.IsInt64() && obj.AsList().Header.Type == val.ListType {
			items := obj.AsList().Items
			k := key.AsInt64()
			if uint64(k) < uint64(len(items)) {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = items[k]
				sp++
				ip += 3
				return ip, sp, ctlNext
			}
		} else if obj.IsDict() && obj.AsDict().Header.Type == val.DictType &&
			(key.IsInt64() || key.IsInlineStr() || (key.IsString() && key.AsStringObj().Header.Type == val.StrType)) {
			if v, ok := obj.AsDict().Get(key); ok {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = v
				sp++
				ip += 3
				return ip, sp, ctlNext
			}
		}
		return vm.opSubscrFastSlow(st, op, inst, ip, sp)
	case OP_LOAD_FAST_ATTR_MUL_SELF:
		reg := uint8(inst >> 16)
		obj := locals[reg]
		if instObj := obj.AsInstanceChecked(); instObj != nil {
			instShape := instObj.Shape
			instType := instObj.Header.Type
			if instShape != nil && instType != nil && (instType.Flags&val.FlagCustomGetAttribute) == 0 && !val.MultiThreadedFlag.Load() && uint(ip+1) < uint(len(st.cache.attrPIC)) {
				pic := &st.cache.attrPIC[ip+1]
				if pic[0].Shape == instShape && pic[0].TypeVer == uint32(instType.Version()) {
					slotIdx := pic[0].SlotIndex
					if uint(slotIdx) < uint(len(instObj.Slots)) {
						v := instObj.Slots[slotIdx]
						if v.IsInt64() {
							vi := v.AsInt64()
							if int64(int32(vi)) == vi {
								*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = val.Int64Val(vi * vi)
								sp++
								ip += 5
								return ip, sp, ctlNext
							}
						}
					}
				}
			}
		}
		return vm.opFastAttrSlow(st, inst, ip, sp)

	case OP_STORE_FAST_ATTR:
		reg := uint8(inst >> 16)
		obj := locals[reg]
		v := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		if !v.IsString() && v.Kind() != val.KindMemoryView && !val.MultiThreadedFlag.Load() {
			if instObj := obj.AsInstanceChecked(); instObj != nil {
				instShape := instObj.Shape
				instType := instObj.Header.Type
				if instShape != nil && instType != nil && (instType.Flags&val.FlagCustomSetAttr) == 0 {
					typeVer := instType.Version()
					if uint(ip+1) < uint(len(st.cache.attrPIC)) {
						pic := &st.cache.attrPIC[ip+1]
						typeVer32 := uint32(typeVer)
						for k := range 4 {
							if pic[k].Shape == instShape && pic[k].TypeVer == typeVer32 {
								slotIdx := pic[k].SlotIndex
								if uint(slotIdx) < uint(len(instObj.Slots)) {
									instObj.SetSlotOwned(int(slotIdx), v)
									sp--
									ip += 2
									return ip, sp, ctlNext
								}
							}
						}
					}
					if uint(ip+1) < uint(len(st.cache.ic)) {
						entry := &st.cache.ic[ip+1]
						if typeVer == entry.ExpectedTypeVer &&
							(entry.Kind == ICKindSlotMember || (entry.Kind == ICKindInstanceSlot && instShape.ID == entry.ExpectedShapeID)) {
							slotIdx := entry.SlotIndex
							if uint(slotIdx) < uint(len(instObj.Slots)) {
								instObj.SetSlotOwned(int(slotIdx), v)
								sp--
								ip += 2
								return ip, sp, ctlNext
							}
						}
					}
				}
			}
		}
		return vm.opFastAttrSlow(st, inst, ip, sp)

	case OP_PRINT_EXPR:
		return vm.opPrintExpr(st, ip, sp)
	case OP_LOAD_LOCALS:
		return vm.opLoadLocals(st, ip, sp)
	case OP_LOAD_FROM_DICT_OR_GLOBALS, OP_LOAD_FROM_DICT_OR_DEREF:
		return vm.opLoadFromDictOr(st, inst, ip, sp)
	case OP_STORE_GLOBAL:
		return vm.opStoreGlobal(st, inst, ip, sp)
	case OP_LOAD_NAME:
		return vm.opLoadName(st, inst, ip, sp)
	case OP_STORE_NAME:
		return vm.opStoreName(st, inst, ip, sp)
	case OP_STORE_DEREF:
		bx := int(uint16(inst))
		sp--
		valToStore := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16))
		val.ClearEphemeral(valToStore)
		if valToStore.IsString() {
			vm.opDetachStoreDeref(valToStore)
		}
		activePtrs := vm.activeCellPtrs
		if uint(bx) < uint(len(activePtrs)) && activePtrs[bx] != nil {
			activePtrs[bx].Value = valToStore
		} else {
			cell := (*val.PyCell)(unsafe.Pointer(st.cells[bx].HeaderPtr()))
			cell.Value = valToStore
		}
		ip++
		return ip, sp, ctlNext

	case OP_INC_DEREF_INT:
		bx := int(uint16(inst))
		var cell *val.PyCell
		activePtrs := vm.activeCellPtrs
		if uint(bx) < uint(len(activePtrs)) && activePtrs[bx] != nil {
			cell = activePtrs[bx]
		} else {
			cell = (*val.PyCell)(unsafe.Pointer(st.cells[bx].HeaderPtr()))
		}
		if cell.Value.IsInt64() {
			cell.Value = val.Int64Val(cell.Value.AsInt64() + 1)
			ip += 4
			return ip, sp, ctlNext
		}
		return vm.opIncDerefSlow(st, cell, ip, sp)

	case OP_LOAD_CLOSURE:
		return vm.opLoadClosure(st, inst, ip, sp)
	case OP_IMPORT_NAME:
		return vm.opImportName(st, inst, ip, sp)
	case OP_IMPORT_FROM:
		return vm.opImportFrom(st, inst, ip, sp)
	case OP_IMPORT_STAR:
		return vm.opImportStar(st, ip, sp)
	case OP_MAKE_FUNCTION:
		return vm.opMakeFunction(st, inst, ip, sp)
	case OP_FOR_ITER_GEN:
		return vm.opForIterGen(st, inst, ip, sp)
	case OP_LIST_APPEND:
		return vm.opListAppend(st, inst, ip, sp)
	case OP_MAP_ADD:
		return vm.opMapAdd(st, inst, ip, sp)
	case OP_BUILD_SLICE:
		return vm.opBuildSlice(st, inst, ip, sp)
	case OP_BUILD_CLASS:
		return vm.opBuildClass(st, inst, ip, sp)
	case OP_BINARY_TRUE_DIV:
		return vm.opBinarySlow(st, OP_BINARY_TRUE_DIV, ip, sp)
	case OP_BINARY_FLOOR_DIV:
		return vm.opBinarySlow(st, OP_BINARY_FLOOR_DIV, ip, sp)
	case OP_BINARY_MOD:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			ai, bi := a.AsInt64(), b.AsInt64()
			if bi != 0 {
				rem := ai % bi
				if rem != 0 && (rem < 0) != (bi < 0) {
					rem += bi
				}
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(rem)
				sp--
				ip++
				return ip, sp, ctlNext
			}
		}
		return vm.opBinarySlow(st, OP_BINARY_MOD, ip, sp)
	case OP_BINARY_POW:
		return vm.opBinarySlow(st, OP_BINARY_POW, ip, sp)
	case OP_UNARY_NEGATIVE:
		v := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		if v.IsInt64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = val.Int64Val(-v.AsInt64())
			ip++
			return ip, sp, ctlNext
		}
		if v.IsFloat64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = val.Float64Val(-v.AsFloat64())
			ip++
			return ip, sp, ctlNext
		}
		return vm.opUnarySlow(st, OP_UNARY_NEGATIVE, ip, sp)
	case OP_UNARY_POSITIVE:
		v := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		if v.IsInt64() || v.IsFloat64() || v.IsComplex() {
			ip++
			return ip, sp, ctlNext
		}
		return vm.opUnarySlow(st, OP_UNARY_POSITIVE, ip, sp)
	case OP_UNARY_NOT:
		v := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		if v.IsInstance() {
			truthy, raised := vm.evalInstanceTruthy(st, v, ip, sp)
			if raised {
				return ip, sp, ctlRaise
			}
			st.stack[sp-1] = val.BoolVal(!truthy)
			return ip + 1, sp, ctlReload
		}
		*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = val.BoolVal(!v.IsTruthy())
		ip++
		return ip, sp, ctlNext

	case OP_RAISE:
		return vm.opRaise(st, inst, ip, sp)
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
						for k := range 4 {
							if pic[k].Shape == instShape && pic[k].TypeVer == uint32(typeVer) {
								slotIdx := pic[k].SlotIndex
								if uint(slotIdx) < uint(len(instObj.Slots)) {
									instObj.SetSlotOwned(int(slotIdx), v)
									return ip + 1, sp - 2, ctlNext
								}
							}
						}
					}
					entry := &st.cache.ic[ip]
					if typeVer == entry.ExpectedTypeVer {
						if entry.Kind == ICKindSlotMember {
							slotIdx := entry.SlotIndex
							if uint(slotIdx) < uint(len(instObj.Slots)) {
								instObj.SetSlotOwned(int(slotIdx), v)
								return ip + 1, sp - 2, ctlNext
							}
						} else if instShape.ID == entry.ExpectedShapeID {
							if entry.Kind == ICKindInstanceSlot {
								slotIdx := entry.SlotIndex
								if uint(slotIdx) < uint(len(instObj.Slots)) {
									instObj.SetSlotOwned(int(slotIdx), v)
									return ip + 1, sp - 2, ctlNext
								}
							} else if entry.Kind == ICKindInstanceTransition && uint(ip) < uint(len(st.cache.transitionIC)) {
								tc := &st.cache.transitionIC[ip]
								if tc.OldShape == instShape && tc.NewShape != nil && instObj.ExtendBootstrapSlot(int(tc.SlotIdx), v) {
									instObj.Shape = tc.NewShape
									return ip + 1, sp - 2, ctlNext
								}
							}
						}
					}
				}
			}
		}
		return vm.opStoreAttrSlow(st, inst, ip, sp)
	case OP_COMPARE_DUNDER:
		cmpOp := uint8(inst >> 16)
		entry := &st.cache.ic[ip]
		bh := (*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)).HeaderPtr()
		ah := (*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)).HeaderPtr()
		if entry.Kind == ICKindCompareDunder && !vm.hasTrackedViews &&
			bh != nil && bh.Type != nil && bh.Type.Version() == entry.ExpectedAuxVer &&
			(entry.SlotIndex == 2 || (ah != nil && ah.Type != nil && ah.Type.Version() == entry.ExpectedTypeVer)) {
			fn := entry.CachedVal.AsFunction()
			cc := entry.CalleeCache
			if cc != nil && cc.owner == vm && cc.co != nil &&
				fn.Code.HeaderPtr() == &cc.co.Header &&
				len(fn.Defaults) == 0 && fn.KwDefaults == nil &&
				len(cc.co.CellVars) == 0 && (!cc.co.HasCells || fn.Closure != nil) &&
				atomic.LoadInt32(&cc.co.StreamGen) == cc.streamGen {
				callee := cc.co
				newBase := sp - 2
				st.periodicTick++
				if (st.periodicTick&0xFF) != 0 &&
					st.frameIdx+2 <= len(vm.frames) &&
					newBase+max(256, callee.NumLocals+64) <= len(st.stack) {
					a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase)*16))
					b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
					if entry.SlotIndex != 0 {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(newBase)*16)) = b
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = a
					}
					vm.tryInlineDunderFast(st, ip, entry, fn, callee, a, b, sp)
					saved := &vm.frames[st.frameIdx]
					aux := vm.frameAuxAt(st.frameIdx)
					aux.cmpLeft = a
					aux.cmpRight = b
					aux.cmpOp = cmpOp
					saved.flags |= frameFlagCmp
					nextIP, nextSP := vm.pushFrameFast(st, fn, cc, sp, 2, ip)
					return nextIP, nextSP, ctlReload
				}
			}
		}
		return vm.opCompareSlow(st, inst, ip, sp)
	case OP_YIELD_FROM:
		return vm.opYieldFrom(st, ip, sp)
	case OP_GET_AWAITABLE:
		return vm.opGetAwaitable(st, ip, sp)
	case OP_AWAIT:
		return vm.opAwait(st, ip, sp)
	case OP_GET_AITER:
		return vm.opGetAIter(st, ip, sp)
	case OP_GET_ANEXT:
		return vm.opGetANext(st, ip, sp)
	case OP_CHECK_EXC_MATCH:
		return vm.opCheckExcMatch(st, ip, sp)
	case OP_CLEANUP_EXC:
		return vm.opCleanupExc(st, ip, sp)
	case OP_PUSH_EXC_INFO:
		return vm.opPushExcInfo(st, ip, sp)
	case OP_POP_EXCEPT:
		return vm.opPopExcept(st, ip, sp)
	case OP_FAST_INC_INT_LOCAL_CONST:
		v := locals[uint8(inst>>16)]
		c := *(*val.Value)(unsafe.Add(constsPtr, uintptr(uint16(inst))*16))
		if v.IsInt64() && c.IsInt64() {
			vi, ci := v.AsInt64(), c.AsInt64()
			sum := vi + ci
			if ((vi ^ sum) & (ci ^ sum)) >= 0 {
				locals[uint8(inst>>16)] = val.Int64Val(sum)
				ip += 4
				return ip, sp, ctlNext
			}
		}
		vm.deoptInst(st, ip, inst)
		return ip, sp, ctlReload
	case OP_FAST_LOOP_CMP_LT_CONST_JUMP:
		reg := uint8(inst >> 16)
		exitTarget := uint16(inst)
		constIdx := uint16(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+1)*4)))
		v := locals[reg]
		c := *(*val.Value)(unsafe.Add(constsPtr, uintptr(constIdx)*16))
		if !v.IsInt64() || !c.IsInt64() {
			vm.deoptInst(st, ip, inst)
			return ip, sp, ctlReload
		}
		limit := c.AsInt64()
		cur := v.AsInt64()

		// Hot-Loop Register Optimizer:
		// If followed by OP_FAST_INC_INT_LOCAL_CONST (same reg) and back-edge OP_JUMP back to this instruction
		if ip+8 < st.codeLen {
			inst4 := *(*uint32)(unsafe.Add(codePtr, uintptr(ip+4)*4))
			inst8 := *(*uint32)(unsafe.Add(codePtr, uintptr(ip+8)*4))
			if DecodeOpcode(inst4) == OP_FAST_INC_INT_LOCAL_CONST &&
				DecodeArgA(inst4) == reg &&
				DecodeOpcode(inst8) == OP_JUMP &&
				int(DecodeArgBx(inst8)) == ip {

				stepConstIdx := DecodeArgBx(inst4)
				stepVal := *(*val.Value)(unsafe.Add(constsPtr, uintptr(stepConstIdx)*16))
				if stepVal.IsInt64() {
					step := stepVal.AsInt64()
					if step > 0 && cur < limit {
						for cur < limit {
							next := cur + step
							if next < cur {
								break
							}
							cur = next
						}
						locals[reg] = val.Int64Val(cur)
						if cur >= limit {
							ip = int(exitTarget)
							return ip, sp, ctlNext
						}
					}
				}
			}
		}

		if cur < limit {
			ip += 4
		} else {
			ip = int(exitTarget)
		}
		return ip, sp, ctlNext

	case OP_FAST_SUB_INT_LOCAL_TO_LOCAL:
		va := locals[uint8(inst>>8)]
		vb := locals[uint8(inst)]
		if va.IsInt64() && vb.IsInt64() {
			ai, bi := va.AsInt64(), vb.AsInt64()
			diff := ai - bi
			if ((ai ^ bi) & (ai ^ diff)) >= 0 {
				locals[uint8(inst>>16)] = val.Int64Val(diff)
				ip += 4
				return ip, sp, ctlNext
			}
		}
		vm.deoptInst(st, ip, inst)
		return ip, sp, ctlReload
	case OP_FAST_ADD_INT_LOCALS:
		va := locals[uint8(inst>>16)]
		vb := locals[uint8(inst)]
		if va.IsInt64() && vb.IsInt64() {
			ai, bi := va.AsInt64(), vb.AsInt64()
			sum := ai + bi
			if ((ai ^ sum) & (bi ^ sum)) >= 0 {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = val.Int64Val(sum)
				sp++
				ip += 3
				return ip, sp, ctlNext
			}
		}
		vm.deoptInst(st, ip, inst)
		return ip, sp, ctlReload
	case OP_FAST_SUB_INT_LOCALS:
		va := locals[uint8(inst>>16)]
		vb := locals[uint8(inst)]
		if va.IsInt64() && vb.IsInt64() {
			ai, bi := va.AsInt64(), vb.AsInt64()
			diff := ai - bi
			if ((ai ^ bi) & (ai ^ diff)) >= 0 {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = val.Int64Val(diff)
				sp++
				ip += 3
				return ip, sp, ctlNext
			}
		}
		vm.deoptInst(st, ip, inst)
		return ip, sp, ctlReload
	case OP_FAST_CMP_EQ_JUMP_IF_FALSE:
		srcA := uint8(inst >> 16)
		exitTarget := uint16(inst)
		srcB := uint8(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+1)*4)) >> 16)
		va := locals[srcA]
		vb := locals[srcB]
		if va.IsInt64() && vb.IsInt64() {
			if va.AsInt64() != vb.AsInt64() {
				ip = int(exitTarget)
				return ip, sp, ctlNext
			}
			ip += 4
			return ip, sp, ctlNext
		}
		vm.deoptInst(st, ip, inst)
		return ip, sp, ctlReload

	case OP_FAST_SUBSCR_DEREF_LIST_LOCAL:
		dstReg := uint8(inst >> 16)
		cellIdx := uint8(inst >> 8)
		idxReg := uint8(inst)
		var cell *val.PyCell
		if int(cellIdx) < len(st.cellPtrs) && st.cellPtrs[cellIdx] != nil {
			cell = st.cellPtrs[cellIdx]
		} else if int(cellIdx) < len(st.cells) {
			cell = (*val.PyCell)(unsafe.Pointer(st.cells[cellIdx].HeaderPtr()))
		}
		if cell != nil {
			cVal := cell.Value
			if cVal.IsList() {
				iv := locals[idxReg]
				if iv.IsInt64() {
					idx := iv.AsInt64()
					items := cVal.AsList().Items
					if idx >= 0 && idx < int64(len(items)) {
						locals[dstReg] = items[idx]
						ip += 4
						return ip, sp, ctlNext
					}
				}
			}
		}
		vm.deoptInst(st, ip, inst)
		return ip, sp, ctlReload

	case OP_FAST_NEG_INT_LOCAL:
		reg := uint8(inst >> 16)
		v := locals[reg]
		if v.IsInt64() {
			locals[reg] = val.Int64Val(-v.AsInt64())
			ip += 3
			return ip, sp, ctlNext
		}
		vm.deoptInst(st, ip, inst)
		return ip, sp, ctlReload

	case OP_FORMAT_VALUE:
		return vm.opFormatValue(st, inst, ip, sp)
	case OP_BUILD_STRING:
		return vm.opBuildString(st, inst, ip, sp)
	case OP_BUILD_TEMPLATE:
		return vm.opBuildTemplate(st, inst, ip, sp)
	case OP_MATCH_SEQUENCE:
		return vm.opMatchSequence(st, ip, sp)
	case OP_MATCH_MAPPING:
		return vm.opMatchMapping(st, ip, sp)
	case OP_MATCH_KEYS:
		return vm.opMatchKeys(st, ip, sp)
	case OP_MATCH_CLASS:
		return vm.opMatchClass(st, inst, ip, sp)
	case OP_UNPACK_EX:
		return vm.opUnpackEx(st, inst, ip, sp)
	case OP_BINARY_AND:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(a.AsInt64() & b.AsInt64())
			sp--
			ip++
			return ip, sp, ctlNext
		}
		return vm.opBinarySlow(st, OP_BINARY_AND, ip, sp)
	case OP_BINARY_OR:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(a.AsInt64() | b.AsInt64())
			sp--
			ip++
			return ip, sp, ctlNext
		}
		return vm.opBinarySlow(st, OP_BINARY_OR, ip, sp)
	case OP_BINARY_XOR:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(a.AsInt64() ^ b.AsInt64())
			sp--
			ip++
			return ip, sp, ctlNext
		}
		return vm.opBinarySlow(st, OP_BINARY_XOR, ip, sp)
	case OP_BINARY_LSHIFT:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			sh := b.AsInt64()
			if sh >= 0 && sh < 63 {
				va := a.AsInt64()
				res := va << uint(sh)
				if (res >> uint(sh)) == va {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(res)
					sp--
					ip++
					return ip, sp, ctlNext
				}
			}
		}
		return vm.opBinarySlow(st, OP_BINARY_LSHIFT, ip, sp)
	case OP_BINARY_RSHIFT:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			sh := b.AsInt64()
			if sh >= 0 {
				if sh >= 64 {
					if a.AsInt64() >= 0 {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(0)
					} else {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(-1)
					}
				} else {
					*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16)) = val.Int64Val(a.AsInt64() >> uint(sh))
				}
				sp--
				ip++
				return ip, sp, ctlNext
			}
		}
		return vm.opBinarySlow(st, OP_BINARY_RSHIFT, ip, sp)
	case OP_BINARY_MATMUL:
		return vm.opBinarySlow(st, OP_BINARY_MATMUL, ip, sp)
	case OP_UNARY_INVERT:
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		if a.IsInt64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16)) = val.Int64Val(^a.AsInt64())
			ip++
			return ip, sp, ctlNext
		}
		return vm.opUnarySlow(st, OP_UNARY_INVERT, ip, sp)
	case OP_FAST_AND_INT_LOCAL_TO_LOCAL:
		vA := locals[uint8(inst>>8)]
		vB := locals[uint8(inst)]
		if vA.IsInt64() && vB.IsInt64() {
			locals[uint8(inst>>16)] = val.Int64Val(vA.AsInt64() & vB.AsInt64())
			ip++
			return ip, sp, ctlNext
		}
		return vm.opFastBitSlow(st, OP_FAST_AND_INT_LOCAL_TO_LOCAL, inst, ip, sp)
	case OP_FAST_OR_INT_LOCAL_TO_LOCAL:
		vA := locals[uint8(inst>>8)]
		vB := locals[uint8(inst)]
		if vA.IsInt64() && vB.IsInt64() {
			locals[uint8(inst>>16)] = val.Int64Val(vA.AsInt64() | vB.AsInt64())
			ip++
			return ip, sp, ctlNext
		}
		return vm.opFastBitSlow(st, OP_FAST_OR_INT_LOCAL_TO_LOCAL, inst, ip, sp)
	case OP_FAST_XOR_INT_LOCAL_TO_LOCAL:
		vA := locals[uint8(inst>>8)]
		vB := locals[uint8(inst)]
		if vA.IsInt64() && vB.IsInt64() {
			locals[uint8(inst>>16)] = val.Int64Val(vA.AsInt64() ^ vB.AsInt64())
			ip++
			return ip, sp, ctlNext
		}
		return vm.opFastBitSlow(st, OP_FAST_XOR_INT_LOCAL_TO_LOCAL, inst, ip, sp)
	case OP_FAST_LSHIFT_INT_LOCAL_TO_LOCAL:
		vA := locals[uint8(inst>>8)]
		vB := locals[uint8(inst)]
		if vA.IsInt64() && vB.IsInt64() {
			sh := vB.AsInt64()
			if sh >= 0 && sh < 63 {
				locals[uint8(inst>>16)] = val.Int64Val(vA.AsInt64() << uint(sh))
				ip++
				return ip, sp, ctlNext
			}
		}
		return vm.opFastBitSlow(st, OP_FAST_LSHIFT_INT_LOCAL_TO_LOCAL, inst, ip, sp)
	case OP_FAST_RSHIFT_INT_LOCAL_TO_LOCAL:
		vA := locals[uint8(inst>>8)]
		vB := locals[uint8(inst)]
		if vA.IsInt64() && vB.IsInt64() {
			sh := vB.AsInt64()
			if sh >= 0 && sh < 64 {
				locals[uint8(inst>>16)] = val.Int64Val(vA.AsInt64() >> uint(sh))
				ip++
				return ip, sp, ctlNext
			}
		}
		return vm.opFastBitSlow(st, OP_FAST_RSHIFT_INT_LOCAL_TO_LOCAL, inst, ip, sp)
	case OP_FAST_AND_INT_LOCALS:
		vA := locals[uint8(inst>>16)]
		vB := locals[uint8(inst)]
		if vA.IsInt64() && vB.IsInt64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = val.Int64Val(vA.AsInt64() & vB.AsInt64())
			sp++
			ip++
			return ip, sp, ctlNext
		}
		return vm.opFastBitSlow(st, OP_FAST_AND_INT_LOCALS, inst, ip, sp)
	case OP_FAST_OR_INT_LOCALS:
		vA := locals[uint8(inst>>16)]
		vB := locals[uint8(inst)]
		if vA.IsInt64() && vB.IsInt64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = val.Int64Val(vA.AsInt64() | vB.AsInt64())
			sp++
			ip++
			return ip, sp, ctlNext
		}
		return vm.opFastBitSlow(st, OP_FAST_OR_INT_LOCALS, inst, ip, sp)
	case OP_FAST_XOR_INT_LOCALS:
		vA := locals[uint8(inst>>16)]
		vB := locals[uint8(inst)]
		if vA.IsInt64() && vB.IsInt64() {
			*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = val.Int64Val(vA.AsInt64() ^ vB.AsInt64())
			sp++
			ip++
			return ip, sp, ctlNext
		}
		return vm.opFastBitSlow(st, OP_FAST_XOR_INT_LOCALS, inst, ip, sp)
	case OP_FAST_LSHIFT_INT_LOCALS:
		vA := locals[uint8(inst>>16)]
		vB := locals[uint8(inst)]
		if vA.IsInt64() && vB.IsInt64() {
			sh := vB.AsInt64()
			if sh >= 0 && sh < 63 {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = val.Int64Val(vA.AsInt64() << uint(sh))
				sp++
				ip++
				return ip, sp, ctlNext
			}
		}
		return vm.opFastBitSlow(st, OP_FAST_LSHIFT_INT_LOCALS, inst, ip, sp)
	case OP_FAST_RSHIFT_INT_LOCALS:
		vA := locals[uint8(inst>>16)]
		vB := locals[uint8(inst)]
		if vA.IsInt64() && vB.IsInt64() {
			sh := vB.AsInt64()
			if sh >= 0 && sh < 64 {
				*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = val.Int64Val(vA.AsInt64() >> uint(sh))
				sp++
				ip++
				return ip, sp, ctlNext
			}
		}
		return vm.opFastBitSlow(st, OP_FAST_RSHIFT_INT_LOCALS, inst, ip, sp)
	case OP_FAST_SUBSCR_DEREF_LIST_LOCAL_PUSH:
		cellIdx := uint8(inst >> 16)
		localIdx := uint16(inst)
		if int(cellIdx) < len(st.cellPtrs) && st.cellPtrs[cellIdx] != nil {
			cVal := st.cellPtrs[cellIdx].Value
			if cVal.IsList() && localIdx < 256 {
				kVal := locals[uint8(localIdx)]
				if kVal.IsInt64() {
					k := kVal.AsInt64()
					items := cVal.AsList().Items
					if uint64(k) < uint64(len(items)) {
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = items[k]
						sp++
						ip++
						return ip, sp, ctlNext
					}
				}
			}
		}
		return vm.opFastSubscrPushSlow(st, inst, ip, sp)
	case OP_JUMP_IF_BITAND_ZERO:
		b := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-1)*16))
		a := *(*val.Value)(unsafe.Add(stackPtr, uintptr(sp-2)*16))
		if a.IsInt64() && b.IsInt64() {
			sp -= 2
			if (a.AsInt64() & b.AsInt64()) == 0 {
				ip = int(uint16(inst))
				return ip, sp, ctlNext
			}
			ip++
			return ip, sp, ctlNext
		}
		return vm.opFastBitSlow(st, OP_JUMP_IF_BITAND_ZERO, inst, ip, sp)
	case OP_FAST_STREAM_WRITE_LOCAL_CONST:
		return vm.opFastStreamWriteLocalConst(st, inst, ip, sp)
	case OP_FAST_CMP_EQ_LOCAL_DEREF_JUMP_IF_FALSE:
		localIdx := uint8(inst >> 16)
		exitTarget := int(uint16(inst))
		cellIdx := uint16(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+1)*4)))
		if int(cellIdx) < len(st.cellPtrs) && st.cellPtrs[cellIdx] != nil {
			cVal := st.cellPtrs[cellIdx].Value
			lVal := locals[localIdx]
			if lVal.IsInt64() && cVal.IsInt64() {
				if lVal.AsInt64() != cVal.AsInt64() {
					ip = exitTarget
					return ip, sp, ctlNext
				}
				ip += 4
				return ip, sp, ctlNext
			}
		}
		return vm.opFastCmpEqDerefSlow(st, inst, ip, sp)
	case OP_FAST_SELF_RECURSE_INC_LOCAL:
		localReg := uint8(inst >> 16)
		cellIdx := uint16(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+1)*4)))
		constIdx := uint16(*(*uint32)(unsafe.Add(codePtr, uintptr(ip+2)*4)))
		if int(cellIdx) < len(st.cellPtrs) && st.cellPtrs[cellIdx] != nil && st.frameIdx+2 <= len(vm.frames) && sp+256 <= len(st.stack) {
			fnVal := st.cellPtrs[cellIdx].Value
			if fnVal.IsFunction() {
				callee := AsCodeObject(fnVal.AsFunction().Code)
				argVal := locals[localReg]
				cVal := *(*val.Value)(unsafe.Add(constsPtr, uintptr(constIdx)*16))
				if callee == st.curCO && argVal.IsInt64() && cVal.IsInt64() {
					ai, ci := argVal.AsInt64(), cVal.AsInt64()
					sum := ai + ci
					if ((ai ^ sum) & (ci ^ sum)) >= 0 {
						frameIdx := st.frameIdx
						saved := &vm.frames[frameIdx]
						saved.cache = st.cache
						saved.ip = ip + 6
						saved.baseOffset = st.base
						saved.retSP = sp
						saved.excStackLen = int32(len(vm.excStack))
						saved.initInstance = val.Value{}
						flags := (saved.flags & frameFlagHasShadow) | frameFlagSameGlobals
						if st.stackIsVM {
							flags |= frameFlagStackIsVM
						}
						if st.cells != nil || st.cellPtrs != nil || !st.curLocals.IsNone() {
							vm.saveFrameAux(st, frameIdx)
							flags |= frameFlagHasAux
						}
						saved.flags = flags
						st.frameIdx++
						st.base = sp
						*(*val.Value)(unsafe.Add(stackPtr, uintptr(sp)*16)) = val.Int64Val(sum)
						sp += st.curCO.NumLocals
						vm.activeBaseOffset = st.base
						vm.activeFrameIdx = st.frameIdx
						ip = st.curCO.EntryIP
						return ip, sp, ctlReload
					}
				}
			}
		}
		return vm.opFastSelfRecurseSlow(st, inst, ip, sp)
	case OP_BUILD_SET:
		return vm.opBuildSet(st, inst, ip, sp)
	case OP_BUILD_LIST:
		return vm.opBuildList(st, inst, ip, sp)
	case OP_BUILD_MAP:
		return vm.opBuildMap(st, inst, ip, sp)
	case OP_BUILD_TUPLE:
		return vm.opBuildTuple(st, inst, ip, sp)
	case OP_BINARY_SLICE:
		return vm.opBinarySlice(st, ip, sp)
	case OP_CALL_KW:
		return vm.opCallKw(st, inst, ip, sp)
	case OP_CALL_METHOD_KW:
		return vm.opCallMethodKw(st, inst, ip, sp)
	case OP_CALL_FUNCTION_EX:
		return vm.opCallFunctionEx(st, inst, ip, sp)
	case OP_CALL_METHOD_EX:
		return vm.opCallMethodEx(st, inst, ip, sp)
	case OP_CALL_LEN:
		return vm.opCallLenSlow(st, inst, ip, sp)
	case OP_STORE_FAST_VIEW:
		return vm.opStoreFastView(st, inst, ip, sp)
	case OP_SET_ADD:
		return vm.opSetAdd(st, inst, ip, sp)
	case OP_DELETE_FAST:
		return vm.opDeleteFast(st, inst, ip, sp)
	case OP_DELETE_GLOBAL:
		return vm.opDeleteGlobal(st, inst, ip, sp)
	case OP_DELETE_NAME:
		return vm.opDeleteName(st, inst, ip, sp)
	case OP_DELETE_ATTR:
		return vm.opDeleteAttr(st, inst, ip, sp)
	case OP_DELETE_SUBSCR:
		return vm.opDeleteSubscr(st, ip, sp)
	case OP_CHECK_EXC_MATCH_STAR:
		return vm.opCheckExcMatchStar(st, ip, sp)
	case OP_BUILD_MAP_UNPACK:
		return vm.opBuildMapUnpack(st, inst, ip, sp)
	case OP_LIST_EXTEND:
		return vm.opListExtend(st, inst, ip, sp)
	case OP_LIST_TO_TUPLE:
		return vm.opListToTuple(st, ip, sp)
	case OP_LIST_TO_SET:
		return vm.opListToSet(st, ip, sp)
	case OP_GUARD_INLINE_METHOD, OP_GUARD_INLINE_FUNC:
		return vm.opGuardInline(st, op, inst, ip, sp)
	case OP_INLINE_RETURN:
		return vm.opInlineReturn(st, inst, ip, sp)
	case OP_BUILD_CONST_KEY_MAP:
		return vm.opBuildConstKeyMap(st, inst, ip, sp)
	case OP_COMPARE_FAST_FAST:
		return vm.opCompareFastFast(st, inst, ip, sp)
	case OP_CALL_FAST_ATTR_DESCR:
		return vm.opCallFastAttrDescr(st, inst, ip, sp)
	case OP_CALL_PY_DEFAULTS:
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
				len(fn.Defaults) > 0 && fn.KwDefaults == nil &&
				atomic.LoadInt32(&cc.co.StreamGen) == cc.streamGen {
				callee := cc.co
				if argc >= callee.PositionalParamCount-len(fn.Defaults) &&
					argc <= callee.PositionalParamCount {
					st.periodicTick++
					if (st.periodicTick&0xFF) != 0 &&
						st.frameIdx+2 <= len(vm.frames) &&
						newBase+max(256, callee.NumLocals+64) <= len(st.stack) {
						if argc < callee.PositionalParamCount {
							defStart := callee.PositionalParamCount - len(fn.Defaults)
							copy(st.stack[newBase+argc:newBase+callee.PositionalParamCount], fn.Defaults[argc-defStart:])
						}
						nextIP, nextSP := vm.pushFrameFast(st, fn, cc, sp, ^argc, ip)
						return nextIP, nextSP, ctlReload
					}
				}
			}
		}
		return vm.opCallPyDefaults(st, inst, ip, sp)
	case OP_CALL_INSTANCE_DUNDER:
		argc := int(uint8(inst >> 16))
		entry := &st.cache.ic[ip]
		if entry.Kind == ICKindInstanceCall && entry.SlotIndex == int32(argc+1) && !vm.hasTrackedViews {
			if oh := *(**val.ObjectHeader)(unsafe.Add(stackPtr, uintptr(sp-argc-1)*16+8)); oh != nil && oh.Kind == val.KindInstance {
				if (*val.PyInstance)(unsafe.Pointer(oh)).Shape != nil && (*val.PyInstance)(unsafe.Pointer(oh)).Shape.ID == entry.ExpectedShapeID {
					if oh.Type != nil && oh.Type.Version() == entry.ExpectedTypeVer {
						if cc := entry.CalleeCache; cc != nil && cc.co != nil && atomic.LoadInt32(&cc.co.StreamGen) == cc.streamGen {
							if st.frameIdx+2 <= len(vm.frames) && sp-argc-1+max(256, cc.co.NumLocals+64) <= len(st.stack) {
								vm.frames[st.frameIdx].ip = ip
								pushFn := (*val.PyFunction)(unsafe.Pointer(entry.CachedVal.HeaderPtr()))
								nextIP, nextSP := vm.pushFrameFast(st, pushFn, cc, sp, argc+1, ip)
								return nextIP, nextSP, ctlReload
							}
						}
					}
				}
			}
		}
		return vm.opCallInstanceDunderSlow(st, inst, ip, sp)
	case OP_UNPACK_3_FAST:
		return vm.opUnpackStoreFastSlow(st, op, inst, ip, sp)
	case OP_ENTER_REG:
		return vm.enterRegFromTier1(st, ip, sp)
	default:
		panic("vm: unknown opcode")
	}
}

//go:noinline
func (vm *VM) opCompareFastFast(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	cmpOp := uint8(inst >> 16)
	regA := int(uint8(inst >> 8))
	regB := int(uint8(inst))
	base := st.base
	if regA < 0 || regB < 0 || base+regA >= len(st.stack) || base+regB >= len(st.stack) {
		return vm.opCompareFastFastSlow(st, inst, ip, sp)
	}
	a := st.stack[base+regA]
	b := st.stack[base+regB]
	var res bool
	switch {
	case cmpOp == CMP_IS:
		res = a == b
	case cmpOp == CMP_IS_NOT:
		res = a != b
	case a.IsInt64() && b.IsInt64() && cmpOp <= CMP_GTE:
		ai, bi := a.AsInt64(), b.AsInt64()
		switch cmpOp {
		case CMP_EQ:
			res = ai == bi
		case CMP_NEQ:
			res = ai != bi
		case CMP_LT:
			res = ai < bi
		case CMP_LTE:
			res = ai <= bi
		case CMP_GT:
			res = ai > bi
		case CMP_GTE:
			res = ai >= bi
		}
	case (cmpOp == CMP_EQ || cmpOp == CMP_NEQ) &&
		(a.IsInlineStr() || (a.IsString() && a.AsStringObj().Header.Type == val.StrType)) &&
		(b.IsInlineStr() || (b.IsString() && b.AsStringObj().Header.Type == val.StrType)):
		res = val.StringEquals(a, b) == (cmpOp == CMP_EQ)
	default:
		return vm.opCompareFastFastSlow(st, inst, ip, sp)
	}
	if sp+1+16 > len(st.stack) {
		st.stack = vm.growStack(st, st.stack, sp+1+64)
	}
	st.stack[sp] = val.BoolVal(res)
	sp++
	return ip + 3, sp, ctlNext
}

//go:noinline
func (vm *VM) opCompareFastFastSlow(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	cmpOp := uint8(inst >> 16)
	regA := int(uint8(inst >> 8))
	regB := int(uint8(inst))
	a := st.stack[st.base+regA]
	b := st.stack[st.base+regB]
	if sp+2+16 > len(st.stack) {
		st.stack = vm.growStack(st, st.stack, sp+2+64)
	}
	st.stack[sp] = a
	st.stack[sp+1] = b
	sp += 2
	newIP, newSP, ctl := vm.opCompareSlow(st, Encode(OP_COMPARE_OP, cmpOp, 0), ip, sp)
	if ctl == ctlNext {
		return ip + 3, newSP, ctlNext
	}
	if ctl == ctlReload {
		st.codePtr = st.cache.codePtr
		return ip + 3, newSP, ctlReload
	}
	return newIP, newSP, ctl
}

//go:noinline
func (vm *VM) opCallFastAttrDescr(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	reg := int(uint8(inst >> 16))
	methodIdx := int(uint8(inst >> 8))
	argc := int(uint8(inst))
	if reg < 0 || reg >= 256 || methodIdx < 0 || methodIdx >= len(st.consts) || argc > 2 {
		return vm.opCallFastAttrDescrSlow(st, inst, ip, sp)
	}
	if st.base+reg >= len(st.stack) || sp < argc {
		return vm.opCallFastAttrDescrSlow(st, inst, ip, sp)
	}
	receiver := st.stack[st.base+reg]
	entry := &st.cache.ic[ip]
	if !vm.hasTrackedViews && entry.Kind == ICKindMethodDescr && entry.NativeFn != nil {
		matched := false
		if entry.ExpectedShapeID == 0 {
			if hdr := receiver.HeaderPtr(); hdr != nil &&
				hdr.Kind != val.KindInstance && hdr.Kind != val.KindSuper && hdr.Kind != val.KindModule && hdr.Kind != val.KindType {
				if tp := receiver.Type(); tp != nil && tp.Version() == entry.ExpectedTypeVer {
					matched = true
				} else if hdr.Kind == val.KindInlineStr && val.StrType != nil && val.StrType.Version() == entry.ExpectedTypeVer {
					matched = true
				}
			}
		} else if instObj := receiver.AsInstanceChecked(); instObj != nil && instObj.Shape != nil &&
			instObj.Shape.ID == entry.ExpectedShapeID && instObj.Header.Type.Version() == entry.ExpectedTypeVer {
			matched = true
		}
		if matched && (argc != 1 || (entry.CachedVal != val.StrJoinBuiltin && entry.CachedVal != val.ListExtendBuiltin) ||
			!st.stack[sp-1].IsGenerator()) {
			if sp+1+16 > len(st.stack) {
				st.stack = vm.growStack(st, st.stack, sp+1+64)
			}
			newBase := sp - argc
			switch argc {
			case 2:
				st.stack[newBase+2] = st.stack[newBase+1]
				st.stack[newBase+1] = st.stack[newBase]
			case 1:
				st.stack[newBase+1] = st.stack[newBase]
			}
			st.stack[newBase] = receiver
			sp++
			st.ip = ip
			vm.frames[st.frameIdx].ip = ip
			vm.execCtx.SP = sp
			res := entry.NativeFn(&vm.execCtx, entry.CachedVal, st.stack[newBase:newBase+argc+1], nil)
			st.stack = st.syncStackFromExecCtx(vm, st.stack)
			if !vm.execCtx.HasException() {
				st.stack[newBase] = res
				return ip + 2, newBase + 1, ctlReload
			}
			exc := vm.execCtx.ActiveException
			vm.execCtx.ClearException()
			st.raiseExc = exc
			return ip, sp, ctlRaise
		}
	}
	return vm.opCallFastAttrDescrSlow(st, inst, ip, sp)
}

//go:noinline
func (vm *VM) opCallFastAttrDescrSlow(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	reg := int(uint8(inst >> 16))
	methodIdx := int(uint8(inst >> 8))
	argc := int(uint8(inst))
	if sp+2+16 > len(st.stack) {
		st.stack = vm.growStack(st, st.stack, sp+2+64)
	}
	receiver := st.stack[st.base+reg]
	newBase := sp - argc
	for i := argc - 1; i >= 0; i-- {
		st.stack[newBase+i+1] = st.stack[newBase+i]
	}
	st.stack[newBase] = receiver
	sp++
	totalArgs := argc + 1

	// Try to populate ICKindMethodDescr directly for monomorphic native descriptors
	// (both non-instance builtins and shaped KindInstance receivers) without
	// overwriting OP_CALL_FAST_ATTR_DESCR in cache.active[ip].
	if !vm.hasTrackedViews && methodIdx < len(st.consts) {
		attrName := val.InternValue(st.consts[methodIdx])
		var descr val.Value
		var typeVer uint64
		var shapeID uint32
		resolved := false
		if instObj := receiver.AsInstanceChecked(); instObj != nil {
			instShape := instObj.Shape
			instType := instObj.Header.Type
			if instShape != nil && instShape.ID != 0 && instType != nil && (instType.Flags&val.FlagCustomGetAttribute) == 0 {
				if _, shadowed := instShape.Lookup(attrName); !shadowed {
					if d, _, ok := instType.LookupMRO(attrName); ok && d.IsBuiltinFunc() && !d.AsBuiltinFunc().NoBind {
						descr = d
						typeVer = instType.Version()
						shapeID = instShape.ID
						resolved = true
					}
				}
			}
		} else if hdr := receiver.HeaderPtr(); hdr != nil &&
			hdr.Kind != val.KindSuper && hdr.Kind != val.KindModule && hdr.Kind != val.KindType {
			tp := receiver.Type()
			if tp == nil && hdr.Kind == val.KindInlineStr {
				tp = val.StrType
			}
			if tp != nil && (tp.Flags&val.FlagCustomGetAttribute) == 0 {
				if d, _, ok := tp.LookupMRO(attrName); ok && d.IsBuiltinFunc() && !d.AsBuiltinFunc().NoBind {
					descr = d
					typeVer = tp.Version()
					shapeID = 0
					resolved = true
				}
			}
		}
		if resolved {
			nativeFn := descr.AsBuiltinFunc().Fn
			st.cache.ic[ip] = ICSlot{
				Kind:            ICKindMethodDescr,
				ExpectedTypeVer: typeVer,
				ExpectedShapeID: shapeID,
				CachedVal:       descr,
				NativeFn:        nativeFn,
			}
			if argc == 1 && receiver.IsGenerator() && descr == val.GenSendBuiltin {
				return vm.pushInlineGenerator(st, receiver.AsGenerator(), ip, sp, newBase, 0, genModeSend, val.Value{}, st.stack[newBase+1])
			}
			if argc == 1 && receiver.IsCoroutine() && descr == val.CoroSendBuiltin {
				return vm.pushInlineCoroutine(st, receiver.AsCoroutine(), ip, sp, newBase, genModeCoroSend, st.stack[newBase+1])
			}
			if argc == 1 && descr == val.StrJoinBuiltin && receiver.IsAnyString() && st.stack[newBase+1].IsGenerator() {
				return vm.pushStrJoinGenerator(st, receiver, st.stack[newBase+1].AsGenerator(), ip, sp, newBase)
			}
			if argc == 1 && descr == val.ListExtendBuiltin && receiver.IsList() && st.stack[newBase+1].IsGenerator() {
				return vm.pushListExtendGenerator(st, receiver.AsList(), st.stack[newBase+1].AsGenerator(), ip, sp, newBase)
			}
			origData := unsafe.SliceData(st.stack)
			st.ip = ip
			vm.frames[st.frameIdx].ip = ip
			vm.execCtx.SP = newBase + totalArgs
			res := vm.invokeBuiltinSafe(nativeFn, descr, st.stack[newBase:newBase+totalArgs], nil)
			st.stack = st.syncStackFromVM(vm, st.stack)
			if vm.execCtx.HasException() {
				exc := vm.execCtx.ActiveException
				vm.execCtx.ClearException()
				st.raiseExc = exc
				return ip, sp, ctlRaise
			}
			st.stack[newBase] = res
			if unsafe.SliceData(st.stack) == origData {
				return ip + 2, newBase + 1, ctlNext
			}
			return ip + 2, newBase + 1, ctlReload
		}
	}

	origCache := st.cache
	origActive := origCache.active[ip]
	callInst := Encode(OP_CALL_METHOD_PIC, uint8(argc), uint16(methodIdx))
	nip, nsp, nctl := vm.opCallMethodPICSlow(st, callInst, ip, sp)
	if ip < len(origCache.active) && origCache.active[ip] != origActive {
		origCache.active[ip] = origActive
		if st.cache == origCache {
			st.codePtr = origCache.codePtr
		}
	}
	return nip, nsp, nctl
}
