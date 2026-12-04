package vm

import (
	"sync/atomic"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// tier2HotnessThreshold is the number of executions after which a code object
// is handed to the Tier-1 superinstruction optimizer.
const tier2HotnessThreshold = 8

// regCompileHotnessThreshold is the number of executions after which a Tier B
// code object is promoted to the 3-address register VM.
const regCompileHotnessThreshold = 16

// maybeCompileRegCode promotes co to RegCode once it crosses
// regCompileHotnessThreshold and installs OP_ENTER_REG on cache.
func maybeCompileRegCode(vm *VM, co *CodeObject, cache *VMCodeCache) {
	if co == nil || co == &vm.rootCO {
		return
	}
	if rc := co.regCode.Load(); rc != nil {
		if cache != nil {
			cache.installRegEntry(rc)
		}
		return
	}
	if cache != nil && cache.regEntryBlocked {
		// The entry guard already rejected this cache, so there is no point in
		// compiling a fresh RegCode just to have OP_ENTER_REG blocked again.
		return
	}
	if co.regState.Load() != 0 {
		return
	}
	if co.IsGenerator || co.IsCoroutine || co.IsAsyncGenerator || co.CanSuspend ||
		(co.Flags&(CO_GENERATOR|CO_COROUTINE|CO_ASYNC_GENERATOR)) != 0 {
		co.regState.Store(2)
		return
	}
	var count uint32
	if val.IsMultiThreaded() {
		count = uint32(atomic.LoadInt32(&co.Hotness))
	} else if cache != nil {
		count = cache.hotness
	}
	if count < regCompileHotnessThreshold {
		return
	}
	if !co.regState.CompareAndSwap(0, 1) {
		if rc := co.regCode.Load(); rc != nil && cache != nil {
			cache.installRegEntry(rc)
		}
		return
	}
	rc := compileRegCode(co)
	if rc == nil {
		co.regState.Store(2)
		return
	}
	co.regCode.Store(rc)
	if cache != nil {
		cache.installRegEntry(rc)
	}
}

func maybeOptimizeCodeObject(vm *VM, co *CodeObject, cache *VMCodeCache) {
	if co == nil {
		return
	}
	if rc := co.regCode.Load(); rc != nil {
		if cache != nil {
			cache.installRegEntry(rc)
			cache.tier2Done = 1
		}
		return
	}
	if val.IsMultiThreaded() {
		h := atomic.AddInt32(&co.Hotness, 1)
		if h >= tier2HotnessThreshold && atomic.LoadInt32(&co.IsTier2Optimized) == 0 {
			OptimizeCodeObject(co)
		}
		if h >= regCompileHotnessThreshold {
			maybeCompileRegCode(vm, co, cache)
			if cache != nil && co.regState.Load() != 0 {
				cache.tier2Done = 1
			}
		}
		return
	}
	if cache == nil {
		cache = vm.cacheFor(co)
	}
	cache.hotness++
	if cache.hotness >= tier2HotnessThreshold && atomic.LoadInt32(&co.IsTier2Optimized) == 0 {
		OptimizeCodeObject(co)
	}
	if cache.hotness >= regCompileHotnessThreshold {
		maybeCompileRegCode(vm, co, cache)
		if co.regState.Load() != 0 {
			cache.tier2Done = 1
		}
	}
}

// OptimizeCodeObject scans the instruction stream of co and fuses common 3- and 4-instruction
// idioms into single Macro-Opcodes that execute in a single switch dispatch with register-passed
// values. Jump targets and exception boundaries are protected from cross-boundary fusion.
//
// The fusion runs on a private copy of the instruction stream which is
// published with a single atomic store. A VM that is already executing the
// previous stream therefore never observes a half-rewritten instruction
// window.
func OptimizeCodeObject(co *CodeObject) {
	if co == nil {
		return
	}
	if co.stream == nil {
		// The code object was never prepared for sharing, so there is
		// nowhere to publish the fused instruction stream.
		return
	}
	if !atomic.CompareAndSwapInt32(&co.IsTier2Optimized, 0, 1) {
		return
	}
	if len(co.Code) < 2 {
		return
	}
	if co.EntryIP == 0 {
		co.computeEntryIP()
	}
	// The copy is made lazily: a code object without a fusible idiom is
	// published unchanged and costs no allocation at all.
	var code []uint32

	// Step 1: Build jump target and exception boundary map. A position is
	// marked whenever the second word of a pair must remain intact: a jump
	// landing on a fused OP_NOP trailer would silently drop the first half of
	// the pair, exception-range edges must keep their original instruction,
	// frame entry (co.EntryIP) is re-executed by callers of every kind, and
	// yield/await resume points are re-entered through saved IPs that the
	// unwind path probes by decoding the surrounding words.
	isJumpTarget := make([]bool, len(co.Code)+1)
	if co.EntryIP >= 0 && co.EntryIP < len(isJumpTarget) {
		isJumpTarget[co.EntryIP] = true
	}
	for i := range co.Code {
		inst := co.Code[i]
		op := DecodeOpcode(inst)
		switch op {
		case OP_JUMP, OP_JUMP_IF_FALSE, OP_JUMP_IF_TRUE, OP_JUMP_IF_FALSE_OR_POP, OP_JUMP_IF_TRUE_OR_POP,
			OP_FOR_ITER, OP_FOR_ITER_GEN, OP_FOR_ITER_RANGE, OP_COMPARE_JUMP_IF_FALSE:
			target := int(DecodeArgBx(inst))
			if target >= 0 && target < len(isJumpTarget) {
				isJumpTarget[target] = true
			}
		case OP_YIELD_VALUE, OP_YIELD_FROM, OP_GET_AWAITABLE, OP_AWAIT, OP_GET_AITER, OP_GET_ANEXT:
			// The instruction after a suspension point is its resume IP.
			if i+1 < len(isJumpTarget) {
				isJumpTarget[i+1] = true
			}
		}
	}
	for _, e := range co.ExceptionTable {
		if e.TargetIP >= 0 && e.TargetIP < len(isJumpTarget) {
			isJumpTarget[e.TargetIP] = true
		}
		if e.StartIP >= 0 && e.StartIP < len(isJumpTarget) {
			isJumpTarget[e.StartIP] = true
		}
		if e.EndIP >= 0 && e.EndIP < len(isJumpTarget) {
			isJumpTarget[e.EndIP] = true
		}
	}

	// Step 2: Ahead-of-time call-site quickening for common builtin calls
	// (len(x), isinstance(x, T), hasattr(x, k), getattr(x, k[, d])) before
	// superinstruction fusion so surrounding loads can still fuse cleanly.
	view := co.Code
	for i := co.EntryIP; i+2 < len(view); i++ {
		w0 := view[i]
		if DecodeOpcode(w0) != OP_LOAD_GLOBAL {
			continue
		}
		nameIdx := int(DecodeArgBx(w0))
		if nameIdx >= len(co.Consts) {
			continue
		}
		gName := co.Consts[nameIdx]
		switch gName {
		case nameLen:
			if !isJumpTarget[i+1] && !isJumpTarget[i+2] {
				op1 := DecodeOpcode(view[i+1])
				w2 := view[i+2]
				if isSimpleLoadOp(op1) && DecodeOpcode(w2) == OP_CALL &&
					DecodeArgA(w2) == 1 && DecodeArgBx(w2) == CallFromStack {
					code = fusionCopy(co, code)
					code[i+2] = ReplaceOpcode(w2, OP_CALL_LEN)
					view = code
				}
			}
		case nameIsInstance, nameHasattr, nameGetattr:
			if i+3 < len(view) && !isJumpTarget[i+1] && !isJumpTarget[i+2] && !isJumpTarget[i+3] {
				op1 := DecodeOpcode(view[i+1])
				op2 := DecodeOpcode(view[i+2])
				if isSimpleLoadOp(op1) && isSimpleLoadOp(op2) {
					w3 := view[i+3]
					if DecodeOpcode(w3) == OP_CALL && DecodeArgA(w3) == 2 && DecodeArgBx(w3) == CallFromStack {
						var qOp Opcode
						switch gName {
						case nameIsInstance:
							qOp = OP_CALL_ISINSTANCE
						case nameHasattr:
							qOp = OP_CALL_HASATTR
						default:
							qOp = OP_CALL_GETATTR
						}
						code = fusionCopy(co, code)
						code[i+3] = ReplaceOpcode(w3, qOp)
						view = code
					} else if gName == nameGetattr && i+4 < len(view) && !isJumpTarget[i+4] {
						op3 := DecodeOpcode(view[i+3])
						w4 := view[i+4]
						if isSimpleLoadOp(op3) && DecodeOpcode(w4) == OP_CALL &&
							DecodeArgA(w4) == 3 && DecodeArgBx(w4) == CallFromStack {
							code = fusionCopy(co, code)
							code[i+4] = ReplaceOpcode(w4, OP_CALL_GETATTR)
							view = code
						}
					}
				}
			}
		}
	}

	// Step 2b: Unbox method calls with keyword or *args/**kwargs arguments.
	// Rewrites pure (LOAD_ATTR | LOAD_FAST_ATTR+NOP) + args + (CALL_KW | CALL_FUNCTION_EX)
	// spans into LOAD_METHOD + args + (CALL_METHOD_KW | CALL_METHOD_EX) so method
	// calls with kwargs or unpacking avoid PyBoundMethod allocations.
	for i := co.EntryIP; i < len(view); i++ {
		w0 := view[i]
		op0 := DecodeOpcode(w0)
		var loadIP int
		var attrIdx uint16
		var fastReg uint8
		var isFastAttr bool
		switch op0 {
		case OP_LOAD_ATTR:
			loadIP = i
			attrIdx = DecodeArgBx(w0)
		case OP_LOAD_FAST_ATTR:
			if i+1 >= len(view) || DecodeOpcode(view[i+1]) != OP_NOP || isJumpTarget[i+1] {
				continue
			}
			loadIP = i + 1
			fastReg = DecodeArgA(w0)
			attrIdx = DecodeArgBx(w0)
			isFastAttr = true
		default:
			continue
		}
		stackDelta := 0
		for k := loadIP + 1; k < len(view); k++ {
			if isJumpTarget[k] {
				break
			}
			wk := view[k]
			opk := DecodeOpcode(wk)
			if opk == OP_CALL_KW {
				if stackDelta == int(DecodeArgA(wk)) {
					code = fusionCopy(co, code)
					if isFastAttr {
						code[i] = Encode(OP_LOAD_FAST, 0, uint16(fastReg))
						code[i+1] = Encode(OP_LOAD_METHOD, 0, attrIdx)
					} else {
						code[i] = Encode(OP_LOAD_METHOD, 0, attrIdx)
					}
					code[k] = ReplaceOpcode(wk, OP_CALL_METHOD_KW)
					view = code
				}
				break
			}
			if opk == OP_CALL_FUNCTION_EX {
				hasKW := int(DecodeArgA(wk) & 0x01)
				if stackDelta == 1+hasKW {
					code = fusionCopy(co, code)
					if isFastAttr {
						code[i] = Encode(OP_LOAD_FAST, 0, uint16(fastReg))
						code[i+1] = Encode(OP_LOAD_METHOD, 0, attrIdx)
					} else {
						code[i] = Encode(OP_LOAD_METHOD, 0, attrIdx)
					}
					code[k] = ReplaceOpcode(wk, OP_CALL_METHOD_EX)
					view = code
				}
				break
			}
			nextDelta, ok := pureMethodArgStackDelta(co, view, k, loadIP, stackDelta)
			if !ok {
				break
			}
			stackDelta = nextDelta
		}
	}

	// Step 3: Linear scan and pattern fusion. Only emit superinstructions whose
	// handlers live directly in VM.runLoopWithGlobals, plus DEREF-list/cell
	// fusions whose constituent ops (OP_STORE_SUBSCR / OP_STORE_DEREF) are
	// already cold and avoid multiple dispatchColdOpcode exits on closure loops.
	src := co.Code
	if code != nil {
		src = code
	}
	for i := co.EntryIP; i < len(src); {
		// Skip past both words of already-fused 2-word compile-time instructions
		// so we never mis-fuse across their trailing OP_NOP slot.
		switch DecodeOpcode(src[i]) {
		case OP_LOAD_FAST_ATTR, OP_RETURN_CONST, OP_RETURN_FAST, OP_LOAD_FAST_2,
			OP_STORE_LOAD_FAST, OP_COMPARE_JUMP_IF_FALSE:
			if i+1 < len(src) && DecodeOpcode(src[i+1]) == OP_NOP {
				i += 2
				continue
			}
		}
		if i+5 < len(src) && !isJumpTarget[i+1] && !isJumpTarget[i+2] && !isJumpTarget[i+3] && !isJumpTarget[i+4] && !isJumpTarget[i+5] {
			w0, w1, w2, w3, w4, w5 := src[i], src[i+1], src[i+2], src[i+3], src[i+4], src[i+5]
			op0, op1, op2, op3, op4, op5 := DecodeOpcode(w0), DecodeOpcode(w1), DecodeOpcode(w2), DecodeOpcode(w3), DecodeOpcode(w4), DecodeOpcode(w5)

			// Pattern 14: OP_FAST_SUB_LOCAL_ADD_DEREF_TO_LOCAL
			if op0 == OP_LOAD_FAST && op1 == OP_LOAD_FAST &&
				(op2 == OP_BINARY_SUB || op2 == OP_BINARY_SUB_INT) &&
				DecodeArgA(w2) == 0 &&
				op3 == OP_LOAD_DEREF &&
				(op4 == OP_BINARY_ADD || op4 == OP_BINARY_ADD_INT) &&
				op5 == OP_STORE_FAST {

				srcA := DecodeArgBx(w0)
				srcB := DecodeArgBx(w1)
				cellIdx := DecodeArgBx(w3)
				dst := DecodeArgBx(w5)

				if srcA < 256 && srcB < 256 && dst < 256 {
					code = fusionCopy(co, code)
					code[i] = EncodeABC(OP_FAST_SUB_LOCAL_ADD_DEREF_TO_LOCAL, uint8(dst), uint8(srcA), uint8(srcB))
					code[i+1] = Encode(OP_LOAD_DEREF, 0, cellIdx)
					code[i+2] = Encode(OP_NOP, 0, 0)
					code[i+3] = Encode(OP_NOP, 0, 0)
					code[i+4] = Encode(OP_NOP, 0, 0)
					code[i+5] = Encode(OP_NOP, 0, 0)
					i += 6
					continue
				}
			}
		}

		if i+3 < len(src) && !isJumpTarget[i+1] && !isJumpTarget[i+2] && !isJumpTarget[i+3] {
			w0, w1, w2, w3 := src[i], src[i+1], src[i+2], src[i+3]
			op0, op1, op2, op3 := DecodeOpcode(w0), DecodeOpcode(w1), DecodeOpcode(w2), DecodeOpcode(w3)

			// Pattern 6B: OP_LOAD_FAST + OP_LOAD_DEREF + OP_COMPARE_OP (CMP_EQ) + OP_JUMP_IF_FALSE
			if op0 == OP_LOAD_FAST && op1 == OP_LOAD_DEREF &&
				op2 == OP_COMPARE_OP && DecodeArgA(w2) == CMP_EQ &&
				op3 == OP_JUMP_IF_FALSE {
				srcA := DecodeArgBx(w0)
				cellIdx := DecodeArgBx(w1)
				exitTarget := DecodeArgBx(w3)
				if srcA < 256 {
					code = fusionCopy(co, code)
					code[i] = Encode(OP_FAST_CMP_EQ_LOCAL_DEREF_JUMP_IF_FALSE, uint8(srcA), exitTarget)
					code[i+1] = Encode(OP_LOAD_DEREF, 0, cellIdx)
					code[i+2] = Encode(OP_NOP, 0, 0)
					code[i+3] = Encode(OP_NOP, 0, 0)
					i += 4
					continue
				}
			}

			// Pattern 4: OP_LOAD_DEREF + OP_LOAD_CONST + (OP_BINARY_ADD | OP_BINARY_ADD_INT) + OP_STORE_DEREF (const == 1)
			if op0 == OP_LOAD_DEREF && op1 == OP_LOAD_CONST &&
				(op2 == OP_BINARY_ADD || op2 == OP_BINARY_ADD_INT) &&
				op3 == OP_STORE_DEREF &&
				DecodeArgBx(w0) == DecodeArgBx(w3) {
				cellIdx := DecodeArgBx(w0)
				constIdx := DecodeArgBx(w1)
				if int(constIdx) < len(co.Consts) && co.Consts[constIdx].IsInt64() && co.Consts[constIdx].AsInt64() == 1 {
					code = fusionCopy(co, code)
					code[i] = Encode(OP_INC_DEREF_INT, 0, cellIdx)
					code[i+1] = Encode(OP_NOP, 0, 0)
					code[i+2] = Encode(OP_NOP, 0, 0)
					code[i+3] = Encode(OP_NOP, 0, 0)
					i += 4
					continue
				}
			}

			// Pattern 7: OP_LOAD_DEREF + OP_LOAD_FAST + OP_BINARY_SUBSCR + OP_STORE_FAST
			if op0 == OP_LOAD_DEREF && op1 == OP_LOAD_FAST &&
				op2 == OP_BINARY_SUBSCR &&
				op3 == OP_STORE_FAST {
				cellIdx := DecodeArgBx(w0)
				idxReg := DecodeArgBx(w1)
				dstReg := DecodeArgBx(w3)
				if cellIdx < 256 && idxReg < 256 && dstReg < 256 {
					code = fusionCopy(co, code)
					code[i] = EncodeABC(OP_FAST_SUBSCR_DEREF_LIST_LOCAL, uint8(dstReg), uint8(cellIdx), uint8(idxReg))
					code[i+1] = Encode(OP_NOP, 0, 0)
					code[i+2] = Encode(OP_NOP, 0, 0)
					code[i+3] = Encode(OP_NOP, 0, 0)
					i += 4
					continue
				}
			}

			// Pattern 7A: OP_LOAD_DEREF + OP_LOAD_FAST + OP_BINARY_SUBSCR + OP_JUMP_IF_TRUE
			if op0 == OP_LOAD_DEREF && op1 == OP_LOAD_FAST &&
				op2 == OP_BINARY_SUBSCR &&
				op3 == OP_JUMP_IF_TRUE {
				cellIdx := DecodeArgBx(w0)
				idxReg := DecodeArgBx(w1)
				exitTarget := DecodeArgBx(w3)
				if cellIdx < 256 {
					code = fusionCopy(co, code)
					code[i] = Encode(OP_FAST_JUMP_IF_DEREF_LIST_SUBSCR_TRUE, uint8(cellIdx), exitTarget)
					code[i+1] = Encode(OP_LOAD_FAST, 0, idxReg)
					code[i+2] = Encode(OP_NOP, 0, 0)
					code[i+3] = Encode(OP_NOP, 0, 0)
					i += 4
					continue
				}
			}

			// Pattern 7C: OP_LOAD_CONST + OP_LOAD_DEREF + OP_LOAD_FAST + OP_STORE_SUBSCR
			if op0 == OP_LOAD_CONST && op1 == OP_LOAD_DEREF &&
				op2 == OP_LOAD_FAST && op3 == OP_STORE_SUBSCR {
				constIdx := DecodeArgBx(w0)
				cellIdx := DecodeArgBx(w1)
				idxReg := DecodeArgBx(w2)
				if cellIdx < 256 {
					code = fusionCopy(co, code)
					code[i] = Encode(OP_FAST_STORE_DEREF_LIST_LOCAL_CONST, uint8(cellIdx), idxReg)
					code[i+1] = Encode(OP_LOAD_CONST, 0, constIdx)
					code[i+2] = Encode(OP_NOP, 0, 0)
					code[i+3] = Encode(OP_NOP, 0, 0)
					i += 4
					continue
				}
			}

			// Fused receiver load + 2 pure arg loads + OP_CALL_METHOD_PIC(2) -> w1, w2, OP_CALL_FAST_ATTR_DESCR, OP_NOP.
			if op0 == OP_LOAD_FAST && (op1 == OP_LOAD_FAST || op1 == OP_LOAD_CONST) &&
				(op2 == OP_LOAD_FAST || op2 == OP_LOAD_CONST) && op3 == OP_CALL_METHOD_PIC &&
				DecodeArgA(w3) == 2 {
				reg := DecodeArgBx(w0)
				methodIdx := DecodeArgBx(w3)
				if reg < 256 && methodIdx < 256 && isFastAttrDescrEligibleAt(co, int(methodIdx), src, i+4) {
					code = fusionCopy(co, code)
					code[i] = w1
					code[i+1] = w2
					code[i+2] = EncodeABC(OP_CALL_FAST_ATTR_DESCR, uint8(reg), uint8(methodIdx), 2)
					code[i+3] = Encode(OP_NOP, 0, 0)
					i += 4
					continue
				}
			}
		}

		if i+2 < len(src) && !isJumpTarget[i+1] && !isJumpTarget[i+2] {
			w0, w1, w2 := src[i], src[i+1], src[i+2]
			op0, op1, op2 := DecodeOpcode(w0), DecodeOpcode(w1), DecodeOpcode(w2)

			// Pattern 17: OP_LOAD_CONST + (OP_COMPARE_OP | OP_COMPARE_LT) + (OP_JUMP_IF_FALSE | OP_JUMP_IF_TRUE)
			if op0 == OP_LOAD_CONST && (op1 == OP_COMPARE_OP || op1 == OP_COMPARE_LT) &&
				(op2 == OP_JUMP_IF_FALSE || op2 == OP_JUMP_IF_TRUE) {
				constIdx := DecodeArgBx(w0)
				target := int(DecodeArgBx(w2))
				rel := target - i
				cmpOp := CMP_LT
				if op1 == OP_COMPARE_OP {
					cmpOp = DecodeArgA(w1)
				}
				if constIdx < 256 && int(constIdx) < len(co.Consts) && rel > 0 && rel < 256 &&
					isFusableCompareConst(cmpOp, co.Consts[constIdx]) {
					fusedOp := OP_CMP_CONST_JUMP_IF_FALSE
					if op2 == OP_JUMP_IF_TRUE {
						fusedOp = OP_CMP_CONST_JUMP_IF_TRUE
					}
					code = fusionCopy(co, code)
					code[i] = EncodeABC(fusedOp, cmpOp, uint8(constIdx), uint8(rel))
					code[i+1] = Encode(OP_NOP, 0, 0)
					code[i+2] = Encode(OP_NOP, 0, 0)
					i += 3
					continue
				}
			}

			// Pattern 30: OP_UNPACK_SEQUENCE(2) + 2 * OP_STORE_FAST -> OP_UNPACK_2_FAST
			if op0 == OP_UNPACK_SEQUENCE && DecodeArgBx(w0) == 2 &&
				op1 == OP_STORE_FAST && op2 == OP_STORE_FAST {
				r0, r1 := DecodeArgBx(w1), DecodeArgBx(w2)
				if r0 < 256 && r1 < 256 {
					code = fusionCopy(co, code)
					code[i] = EncodeABC(OP_UNPACK_2_FAST, uint8(r0), uint8(r1), 0)
					code[i+1] = Encode(OP_NOP, 0, 0)
					code[i+2] = Encode(OP_NOP, 0, 0)
					i += 3
					continue
				}
			}

			// Fused receiver load + 1 pure arg load + OP_CALL_METHOD_PIC(1) -> w1, OP_CALL_FAST_ATTR_DESCR, OP_NOP.
			if op0 == OP_LOAD_FAST && (op1 == OP_LOAD_FAST || op1 == OP_LOAD_CONST) &&
				op2 == OP_CALL_METHOD_PIC && DecodeArgA(w2) == 1 {
				reg := DecodeArgBx(w0)
				methodIdx := DecodeArgBx(w2)
				if reg < 256 && methodIdx < 256 && isFastAttrDescrEligibleAt(co, int(methodIdx), src, i+3) {
					code = fusionCopy(co, code)
					code[i] = w1
					code[i+1] = EncodeABC(OP_CALL_FAST_ATTR_DESCR, uint8(reg), uint8(methodIdx), 1)
					code[i+2] = Encode(OP_NOP, 0, 0)
					i += 3
					continue
				}
			}
		}

		if i+1 < len(src) && !isJumpTarget[i+1] {
			w0, w1 := src[i], src[i+1]
			op0, op1 := DecodeOpcode(w0), DecodeOpcode(w1)

			// Pattern 15: OP_LOAD_FAST + OP_LOAD_ATTR -> OP_LOAD_FAST_ATTR
			if op0 == OP_LOAD_FAST && op1 == OP_LOAD_ATTR {
				reg := DecodeArgBx(w0)
				attrIdx := DecodeArgBx(w1)
				if reg < 256 {
					code = fusionCopy(co, code)
					code[i] = Encode(OP_LOAD_FAST_ATTR, uint8(reg), attrIdx)
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 20: OP_LOAD_CONST + OP_POP_TOP -> OP_JUMP (i+2)
			if op0 == OP_LOAD_CONST && op1 == OP_POP_TOP && i+2 < 65536 {
				constIdx := int(DecodeArgBx(w0))
				if constIdx < len(co.Consts) && co.Consts[constIdx].Kind() != val.KindMemoryView {
					code = fusionCopy(co, code)
					code[i] = Encode(OP_JUMP, 0, uint16(i+2))
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 21: (OP_COMPARE_OP | OP_COMPARE_LT) + OP_JUMP_IF_FALSE -> OP_COMPARE_JUMP_IF_FALSE
			// Keep CMP_IN / CMP_NOT_IN unfused so OP_COMPARE_OP's in-loop Dict/Set fast paths stay active.
			// Keep OP_JUMP_IF_TRUE unfused because OP_COMPARE_JUMP_IF_TRUE is cold.
			if (op0 == OP_COMPARE_OP || op0 == OP_COMPARE_LT) && op1 == OP_JUMP_IF_FALSE {
				cmpOp := CMP_LT
				if op0 == OP_COMPARE_OP {
					cmpOp = DecodeArgA(w0)
				}
				if cmpOp != CMP_IN && cmpOp != CMP_NOT_IN {
					target := DecodeArgBx(w1)
					code = fusionCopy(co, code)
					code[i] = Encode(OP_COMPARE_JUMP_IF_FALSE, cmpOp, target)
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 22: OP_LOAD_CONST + OP_RETURN -> OP_RETURN_CONST
			if op0 == OP_LOAD_CONST && op1 == OP_RETURN {
				code = fusionCopy(co, code)
				code[i] = Encode(OP_RETURN_CONST, 0, DecodeArgBx(w0))
				code[i+1] = Encode(OP_NOP, 0, 0)
				i += 2
				continue
			}

			// Pattern 23: OP_LOAD_FAST + OP_RETURN -> OP_RETURN_FAST
			if op0 == OP_LOAD_FAST && op1 == OP_RETURN {
				reg := DecodeArgBx(w0)
				if reg < 256 {
					code = fusionCopy(co, code)
					code[i] = Encode(OP_RETURN_FAST, 0, reg)
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 24: OP_LOAD_GLOBAL + OP_LOAD_FAST -> OP_LOAD_GLOBAL_FAST
			if op0 == OP_LOAD_GLOBAL && op1 == OP_LOAD_FAST {
				gIdx := DecodeArgBx(w0)
				reg := DecodeArgBx(w1)
				if gIdx < 256 && reg < 256 {
					code = fusionCopy(co, code)
					code[i] = EncodeABC(OP_LOAD_GLOBAL_FAST, 0, uint8(gIdx), uint8(reg))
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 25: OP_LOAD_FAST + OP_LOAD_CONST -> OP_LOAD_FAST_CONST.
			// Decline when the constant opens a foldable membership window, so
			// pattern 17 can fold LOAD_CONST + COMPARE_OP(in/not in) +
			// JUMP_IF_* instead: that leaves the local load plus one fused word
			// (2 executed) versus this pair plus COMPARE_OP plus JUMP_IF_* (3).
			if op0 == OP_LOAD_FAST && op1 == OP_LOAD_CONST {
				reg := DecodeArgBx(w0)
				if reg < 256 && !membershipCompareFusableAt(co, src, isJumpTarget, i+1) {
					code = fusionCopy(co, code)
					code[i] = Encode(OP_LOAD_FAST_CONST, uint8(reg), DecodeArgBx(w1))
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 26: OP_LOAD_FAST + OP_LOAD_FAST -> OP_LOAD_FAST_2
			if op0 == OP_LOAD_FAST && op1 == OP_LOAD_FAST {
				r1 := DecodeArgBx(w0)
				r2 := DecodeArgBx(w1)
				if r1 < 256 && r2 < 256 {
					code = fusionCopy(co, code)
					code[i] = EncodeABC(OP_LOAD_FAST_2, 0, uint8(r1), uint8(r2))
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 27: OP_STORE_FAST + OP_LOAD_FAST -> OP_STORE_LOAD_FAST
			if op0 == OP_STORE_FAST && op1 == OP_LOAD_FAST {
				dst := DecodeArgBx(w0)
				srcReg := DecodeArgBx(w1)
				if dst < 256 && srcReg < 256 {
					code = fusionCopy(co, code)
					code[i] = EncodeABC(OP_STORE_LOAD_FAST, 0, uint8(dst), uint8(srcReg))
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 28: OP_POP_TOP + OP_LOAD_FAST -> OP_POP_LOAD_FAST
			if op0 == OP_POP_TOP && op1 == OP_LOAD_FAST {
				code = fusionCopy(co, code)
				code[i] = Encode(OP_POP_LOAD_FAST, 0, DecodeArgBx(w1))
				code[i+1] = Encode(OP_NOP, 0, 0)
				i += 2
				continue
			}

			// Pattern 31: OP_LOAD_CONST + OP_LOAD_CONST -> OP_LOAD_CONST_2.
			// Both const indices are packed into the 8-bit ArgB/ArgC fields.
			if op0 == OP_LOAD_CONST && op1 == OP_LOAD_CONST {
				c0, c1 := DecodeArgBx(w0), DecodeArgBx(w1)
				if c0 < 256 && c1 < 256 {
					code = fusionCopy(co, code)
					code[i] = EncodeABC(OP_LOAD_CONST_2, 0, uint8(c0), uint8(c1))
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 32: OP_LOAD_CONST + OP_LOAD_FAST -> OP_LOAD_CONST_FAST
			// (the constant pool index occupies the full Bx field, mirroring
			// OP_LOAD_FAST_CONST with the operand order swapped).
			if op0 == OP_LOAD_CONST && op1 == OP_LOAD_FAST {
				reg := DecodeArgBx(w1)
				if reg < 256 {
					code = fusionCopy(co, code)
					code[i] = Encode(OP_LOAD_CONST_FAST, uint8(reg), DecodeArgBx(w0))
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 33: OP_LOAD_CONST + OP_BINARY_SUBSCR -> OP_LOAD_CONST_SUBSCR.
			// The subscript keeps its IC slot: the trailer word sits exactly at
			// the original OP_BINARY_SUBSCR IP and the handler pre-advances ip
			// onto it before sharing the subscript body, so fault IP, tb_lineno
			// and the per-IP getitem cache all observe the original position.
			if op0 == OP_LOAD_CONST && op1 == OP_BINARY_SUBSCR {
				code = fusionCopy(co, code)
				code[i] = Encode(OP_LOAD_CONST_SUBSCR, 0, DecodeArgBx(w0))
				code[i+1] = Encode(OP_NOP, 0, 0)
				i += 2
				continue
			}

			// Pattern 34: OP_STORE_FAST + OP_LOAD_GLOBAL -> OP_STORE_FAST_LOAD_GLOBAL
			// (ArgB carries the name index and ArgC the local slot, matching
			// OP_LOAD_GLOBAL_FAST's layout so one deopt/inline field map covers
			// both).
			if op0 == OP_STORE_FAST && op1 == OP_LOAD_GLOBAL {
				dst, gIdx := DecodeArgBx(w0), DecodeArgBx(w1)
				if dst < 256 && gIdx < 256 {
					code = fusionCopy(co, code)
					code[i] = EncodeABC(OP_STORE_FAST_LOAD_GLOBAL, 0, uint8(gIdx), uint8(dst))
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 35: OP_LOAD_FAST + OP_LOAD_GLOBAL -> OP_LOAD_FAST_LOAD_GLOBAL
			if op0 == OP_LOAD_FAST && op1 == OP_LOAD_GLOBAL {
				reg, gIdx := DecodeArgBx(w0), DecodeArgBx(w1)
				if reg < 256 && gIdx < 256 {
					code = fusionCopy(co, code)
					code[i] = EncodeABC(OP_LOAD_FAST_LOAD_GLOBAL, 0, uint8(gIdx), uint8(reg))
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

			// Pattern 36: OP_POP_TOP + OP_JUMP -> OP_POP_JUMP (the fused word
			// carries the absolute Bx target, so the shared OP_JUMP body needs
			// no reconstruction).
			if op0 == OP_POP_TOP && op1 == OP_JUMP {
				code = fusionCopy(co, code)
				code[i] = Encode(OP_POP_JUMP, 0, DecodeArgBx(w1))
				code[i+1] = Encode(OP_NOP, 0, 0)
				i += 2
				continue
			}

			// Fused receiver load + OP_CALL_METHOD_PIC(0) -> OP_CALL_FAST_ATTR_DESCR, OP_NOP.
			if op0 == OP_LOAD_FAST && op1 == OP_CALL_METHOD_PIC && DecodeArgA(w1) == 0 {
				reg := DecodeArgBx(w0)
				methodIdx := DecodeArgBx(w1)
				if reg < 256 && methodIdx < 256 && isFastAttrDescrEligibleAt(co, int(methodIdx), src, i+2) {
					code = fusionCopy(co, code)
					code[i] = EncodeABC(OP_CALL_FAST_ATTR_DESCR, uint8(reg), uint8(methodIdx), 0)
					code[i+1] = Encode(OP_NOP, 0, 0)
					i += 2
					continue
				}
			}

		}

		i++
	}

	if code != nil {
		// Publish the fused instruction stream atomically: every VM picks it up
		// the next time it reloads the active slice.
		co.publish(code)
	}
}

func isPrimitiveCompareConst(v val.Value) bool {
	return v.IsNone() || v.IsBool() || v.IsInt64() || v.IsFloat64() ||
		v.IsInlineStr() || (v.IsString() && v.AsStringObj().Header.Type == val.StrType)
}

// isFusableCompareConst reports whether the constant operand of a
// LOAD_CONST + COMPARE_OP/LT + JUMP_IF_* window may be folded into
// OP_CMP_CONST_JUMP_IF_FALSE/TRUE.
//
// Arithmetic, identity and equality compares fold only primitive constants,
// which the fused dispatch arm evaluates inline. Membership (in / not in) folds
// any constant container instead: the fused arm has no inline membership fast
// path, so it routes straight through opCmpConstJumpSlow -> opCompareSlow, the
// same generic compare the unfused sequence reaches, raising at the original
// compare IP (ip+1). Eliding the container's OP_LOAD_CONST is therefore a pure
// dispatch saving that cannot change semantics or fault attribution.
func isFusableCompareConst(cmpOp uint8, v val.Value) bool {
	if cmpOp == CMP_IN || cmpOp == CMP_NOT_IN {
		return isMembershipConst(v)
	}
	return isPrimitiveCompareConst(v)
}

// membershipCompareFusableAt reports whether the LOAD_CONST at j opens the
// exact window pattern 17 folds for a membership test: LOAD_CONST +
// COMPARE_OP(in/not in) + JUMP_IF_* where the container constant is embeddable
// and the relative jump fits. Pattern 25 consults this so a membership constant
// is left loose for pattern 17 instead of being consumed by OP_LOAD_FAST_CONST,
// which would spend one more dispatch on the compare and the jump.
func membershipCompareFusableAt(co *CodeObject, src []uint32, isJumpTarget []bool, j int) bool {
	if j+2 >= len(src) || isJumpTarget[j+1] || isJumpTarget[j+2] {
		return false
	}
	if DecodeOpcode(src[j]) != OP_LOAD_CONST {
		return false
	}
	w1 := src[j+1]
	if DecodeOpcode(w1) != OP_COMPARE_OP {
		return false
	}
	cmpOp := DecodeArgA(w1)
	if cmpOp != CMP_IN && cmpOp != CMP_NOT_IN {
		return false
	}
	switch DecodeOpcode(src[j+2]) {
	case OP_JUMP_IF_FALSE, OP_JUMP_IF_TRUE:
	default:
		return false
	}
	constIdx := DecodeArgBx(src[j])
	if constIdx >= 256 || int(constIdx) >= len(co.Consts) {
		return false
	}
	rel := int(DecodeArgBx(src[j+2])) - j
	if rel <= 0 || rel >= 256 {
		return false
	}
	return isFusableCompareConst(cmpOp, co.Consts[constIdx])
}

// isMembershipConst reports whether v is a constant container that can be
// embedded as the right operand of a folded `a in v` / `a not in v`: a tuple,
// list, set or frozenset built from a literal, a dict tested for keys, or a
// string/bytes tested for a substring. The predicate only admits the shapes the
// compiler hoists as constants; correctness does not depend on the element
// types because membership runs through the generic compare path.
func isMembershipConst(v val.Value) bool {
	return v.IsTuple() || v.IsList() || v.IsSet() || v.IsFrozenSet() || v.IsDict() ||
		v.IsBytes() || v.IsAnyString()
}

func isSimpleLoadOp(op Opcode) bool {
	return op == OP_LOAD_FAST || op == OP_LOAD_CONST || op == OP_LOAD_DEREF || op == OP_LOAD_GLOBAL
}

func isSafeConstMapKey(v val.Value) bool {
	return v.IsInlineStr() ||
		(v.IsString() && v.AsStringObj().Header.Type == val.StrType) ||
		v.IsInt64() || v.IsBool() || v.IsNone() ||
		(v.IsBytes() && v.HeaderPtr().Type == val.BytesType)
}

func isPureConstKeyMapAt(co *CodeObject, view []uint32, k, loadIP int) bool {
	if k <= loadIP+1 {
		return false
	}
	prev := view[k-1]
	if DecodeOpcode(prev) != OP_LOAD_CONST {
		return false
	}
	constIdx := int(DecodeArgBx(prev))
	if constIdx < 0 || constIdx >= len(co.Consts) {
		return false
	}
	keysVal := co.Consts[constIdx]
	if !keysVal.IsTuple() {
		return false
	}
	for _, item := range keysVal.AsTuple().Items {
		if !isSafeConstMapKey(item) {
			return false
		}
	}
	return true
}

// pureMethodArgStackDelta validates that view[k] is a strictly pure,
// non-reentrant argument-preparation opcode inside a LOAD_ATTR..CALL_KW/EX
// span and returns the updated stack depth relative to the method slot.
func pureMethodArgStackDelta(co *CodeObject, view []uint32, k, loadIP, stackDelta int) (int, bool) {
	wk := view[k]
	switch DecodeOpcode(wk) {
	case OP_NOP:
		return stackDelta, true
	case OP_LOAD_FAST, OP_LOAD_CONST, OP_LOAD_GLOBAL, OP_LOAD_DEREF, OP_LOAD_CLOSURE:
		return stackDelta + 1, true
	case OP_LOAD_FAST_2, OP_LOAD_GLOBAL_FAST, OP_LOAD_FAST_CONST, OP_LOAD_CONST_2, OP_LOAD_CONST_FAST, OP_LOAD_FAST_LOAD_GLOBAL:
		return stackDelta + 2, true
	case OP_BUILD_TUPLE, OP_BUILD_LIST:
		count := int(DecodeArgBx(wk))
		if stackDelta < count {
			return 0, false
		}
		return stackDelta - count + 1, true
	case OP_BUILD_CONST_KEY_MAP:
		count := int(DecodeArgBx(wk))
		if stackDelta < count+1 || !isPureConstKeyMapAt(co, view, k, loadIP) {
			return 0, false
		}
		return stackDelta - count, true
	default:
		return 0, false
	}
}

// isFastAttrDescrEligibleAt checks isFastAttrDescrEligible and also keeps
// regex match/search/fullmatch calls unfused when the next instruction qualifies
// for matchBoolOnly or matchEphemeral (so OP_CALL_METHOD_DESCR can elide or
// recycle pyMatch allocations), while escaping matches stay on the fast path.
func isFastAttrDescrEligibleAt(co *CodeObject, methodIdx int, src []uint32, nextIP int) bool {
	if !isFastAttrDescrEligible(co, methodIdx) {
		return false
	}
	name := co.Consts[methodIdx].AsString()
	if (name == "match" || name == "search" || name == "fullmatch") && nextIP < len(src) {
		nextInst := src[nextIP]
		switch DecodeOpcode(nextInst) {
		case OP_JUMP_IF_FALSE, OP_JUMP_IF_TRUE, OP_UNARY_NOT, OP_POP_TOP:
			return false
		case OP_CMP_CONST_JUMP_IF_FALSE, OP_CMP_CONST_JUMP_IF_TRUE:
			cmpOp := DecodeArgA(nextInst)
			cIdx := int(uint8(nextInst >> 8))
			if (cmpOp == CMP_IS || cmpOp == CMP_IS_NOT) && cIdx < len(co.Consts) && co.Consts[cIdx].IsNone() {
				return false
			}
		case OP_STORE_FAST:
			if co.isMatchLocalSafe(int(DecodeArgBx(nextInst))) {
				return false
			}
		case OP_STORE_LOAD_FAST:
			if co.isMatchLocalSafe(int(uint8(nextInst >> 8))) {
				return false
			}
		}
	}
	return true
}

// isFastAttrDescrEligible reports whether a method name constant is a hot
// native descriptor method suitable for OP_CALL_FAST_ATTR_DESCR fusion.
// Python methods stay on OP_CALL_METHOD_PIC so in-loop method PIC and
// tryInlineMethod remain active, and stream-I/O names stay unfused to
// preserve opForIterRangeWriteLoop.
func isFastAttrDescrEligible(co *CodeObject, methodIdx int) bool {
	if methodIdx < 0 || methodIdx >= len(co.Consts) {
		return false
	}
	name := co.Consts[methodIdx]
	if !name.IsAnyString() {
		return false
	}
	switch name.AsString() {
	case "startswith", "endswith", "split", "rsplit", "strip", "lstrip", "rstrip",
		"lower", "upper", "replace", "join", "find", "rfind", "count", "encode", "decode",
		"append", "extend", "pop", "copy", "clear", "insert",
		"get", "keys", "values", "items", "update", "setdefault",
		"add", "discard",
		"group", "groups", "start", "end", "span", "match", "search", "sub":
		return true
	}
	return false
}

// fusionCopy returns a private copy of the instruction stream of co, so that
// the fusion can be applied without touching the published stream.
func fusionCopy(co *CodeObject, code []uint32) []uint32 {
	if code != nil {
		return code
	}
	c := make([]uint32, len(co.Code))
	copy(c, co.Code)
	return c
}

// deoptimizeAt publishes an unfused copy of the instruction stream of co so
// that the generic opcodes take over at ip.
//
// The published instruction stream is never modified in place: a private copy
// is patched and then published atomically, so no VM ever observes a
// half-rewritten instruction window. The patched stream is returned so that
// the calling VM can continue with it.
func deoptimizeAt(co *CodeObject, ip int, patch func([]uint32)) (unsafe.Pointer, int) {
	if co == nil {
		return nil, 0
	}
	base := co.Active()
	if len(base) == 0 {
		return unsafe.Pointer(unsafe.SliceData(base)), 0
	}
	newCode := make([]uint32, len(base))
	copy(newCode, base)
	patch(newCode)
	co.publish(newCode)
	return unsafe.Pointer(unsafe.SliceData(newCode)), len(newCode)
}

// DeoptimizeFastAdd restores the original 4 instructions for OP_FAST_ADD_INT_LOCAL_TO_LOCAL.
//
// The code slice it patches must be a private copy: the published instruction
// stream is never modified in place.
func DeoptimizeFastAdd(code []uint32, ip int, dst, srcA, srcB uint8) {
	code[ip] = Encode(OP_LOAD_FAST, 0, uint16(srcA))
	code[ip+1] = Encode(OP_LOAD_FAST, 0, uint16(srcB))
	code[ip+2] = Encode(OP_BINARY_ADD, 0, 0)
	code[ip+3] = Encode(OP_STORE_FAST, 0, uint16(dst))
}

// DeoptimizeFastInc restores the original 4 instructions for OP_FAST_INC_INT_LOCAL_CONST.
func DeoptimizeFastInc(code []uint32, ip int, reg uint8, constIdx uint16) {
	code[ip] = Encode(OP_LOAD_FAST, 0, uint16(reg))
	code[ip+1] = Encode(OP_LOAD_CONST, 0, constIdx)
	code[ip+2] = Encode(OP_BINARY_ADD, 0, 0)
	code[ip+3] = Encode(OP_STORE_FAST, 0, uint16(reg))
}

// DeoptimizeFastLoop restores the original 4 instructions for OP_FAST_LOOP_CMP_LT_CONST_JUMP.
func DeoptimizeFastLoop(code []uint32, ip int, reg uint8, constIdx uint16, exitTarget uint16) {
	code[ip] = Encode(OP_LOAD_FAST, 0, uint16(reg))
	code[ip+1] = Encode(OP_LOAD_CONST, 0, constIdx)
	code[ip+2] = Encode(OP_COMPARE_LT, 0, 0)
	code[ip+3] = Encode(OP_JUMP_IF_FALSE, 0, exitTarget)
}

// DeoptimizeFastSub restores original instructions for OP_FAST_SUB_INT_LOCAL_TO_LOCAL.
func DeoptimizeFastSub(code []uint32, ip int, dst, srcA, srcB uint8) {
	code[ip] = Encode(OP_LOAD_FAST, 0, uint16(srcA))
	code[ip+1] = Encode(OP_LOAD_FAST, 0, uint16(srcB))
	code[ip+2] = Encode(OP_BINARY_SUB, 0, 0)
	code[ip+3] = Encode(OP_STORE_FAST, 0, uint16(dst))
}

// DeoptimizeFastCmpEq restores original instructions for OP_FAST_CMP_EQ_JUMP_IF_FALSE.
func DeoptimizeFastCmpEq(code []uint32, ip int, srcA, srcB uint8, exitTarget uint16) {
	code[ip] = Encode(OP_LOAD_FAST, 0, uint16(srcA))
	code[ip+1] = Encode(OP_LOAD_FAST, 0, uint16(srcB))
	code[ip+2] = Encode(OP_COMPARE_OP, CMP_EQ, 0)
	code[ip+3] = Encode(OP_JUMP_IF_FALSE, 0, exitTarget)
}

// DeoptimizeFastSubscr restores original instructions for OP_FAST_SUBSCR_DEREF_LIST_LOCAL.
func DeoptimizeFastSubscr(code []uint32, ip int, dst, cellIdx, idxReg uint8) {
	code[ip] = Encode(OP_LOAD_DEREF, 0, uint16(cellIdx))
	code[ip+1] = Encode(OP_LOAD_FAST, 0, uint16(idxReg))
	code[ip+2] = Encode(OP_BINARY_SUBSCR, 0, 0)
	code[ip+3] = Encode(OP_STORE_FAST, 0, uint16(dst))
}

// DeoptimizeFastNeg restores original instructions for OP_FAST_NEG_INT_LOCAL.
func DeoptimizeFastNeg(code []uint32, ip int, reg uint8) {
	code[ip] = Encode(OP_LOAD_FAST, 0, uint16(reg))
	code[ip+1] = Encode(OP_UNARY_NEGATIVE, 0, 0)
	code[ip+2] = Encode(OP_STORE_FAST, 0, uint16(reg))
}
