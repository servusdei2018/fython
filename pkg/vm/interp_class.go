package vm

import (
	"strconv"

	"github.com/servusdei2018/fython/pkg/val"
)

//go:noinline
func (vm *VM) opLoadLocals(st *loopState, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	stack[sp] = st.curLocals
	sp++
	ip++
	return ip, sp, ctlNext
}

//go:noinline
func (vm *VM) opLoadClosure(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	bx := int(uint16(inst))
	switch {
	case bx < len(st.cellPtrs) && st.cellPtrs[bx] != nil:
		stack[sp] = val.ObjectVal(&st.cellPtrs[bx].Header)
	case bx < len(st.cells):
		stack[sp] = st.cells[bx]
	default:
		// A closure reference outside the frame's cell table. Treat it as an
		// empty/unbound cell instead of indexing past the slice: the eventual
		// name lookup then raises a Python-level NameError rather than crashing
		// the whole process with a Go bounds panic.
		stack[sp] = val.UnboundVal()
	}
	sp++
	ip++
	return ip, sp, ctlNext
}

//go:noinline
func (vm *VM) opMakeFunction(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	flags := uint8(inst >> 16)
	sp--
	codeVal := stack[sp]
	var closureSlice []val.Value
	isDirectCapture := (flags & 0x10) != 0
	if (flags & 0x01) != 0 {
		nClos := int(uint16(inst))
		sp -= nClos
		closureSlice = stack[sp : sp+nClos]
	} else if isDirectCapture {
		nDirect := int(uint16(inst))
		sp -= nDirect
		closureSlice = stack[sp : sp+nDirect]
		for i := range nDirect {
			v := closureSlice[i]
			val.ClearEphemeral(v)
			val.DetachStringBuf(v)
			if vm.hasTrackedViews {
				markViewEscaped(v)
			}
		}
	}
	var kwdefaultsDict *val.PyDict
	if (flags & 0x08) != 0 {
		sp--
		kwdefVal := stack[sp]
		if kwdefVal.IsDict() {
			kwdefaultsDict = kwdefVal.AsDict()
		}
	}
	var defaultsSlice []val.Value
	if (flags & 0x02) != 0 {
		sp--
		defVal := stack[sp]
		defaultsSlice = defVal.AsTuple().Items
	}
	var annotateVal val.Value
	if (flags & 0x04) != 0 {
		sp--
		annotateVal = stack[sp]
	}
	callee := AsCodeObject(codeVal)
	var fnVal val.Value
	if isDirectCapture {
		fnVal = val.NewFunctionValWithDirectCaptures(callee.Name, codeVal, defaultsSlice, closureSlice, st.globals)
	} else {
		fnVal = val.NewFunctionValWithCellPtrs(callee.Name, codeVal, defaultsSlice, closureSlice, st.globals)
	}
	fn := fnVal.AsFunction()
	fn.KwDefaults = kwdefaultsDict
	if (flags & 0x04) != 0 {
		if fn.Dict == nil {
			fn.Dict = val.NewDictVal(4).AsDict()
		}
		fn.Dict.Set(nameAnnotate, annotateVal)
	}
	stack[sp] = fnVal
	sp++
	ip++
	return ip, sp, ctlNext
}

//go:noinline
func (vm *VM) opBuildClass(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	argA := uint8(inst >> 16)
	var kwdsVal val.Value
	var basesVal val.Value
	var nameVal val.Value
	var classBody val.Value

	if argA == 1 {
		kwdsVal = stack[sp-1]
		basesVal = stack[sp-2]
		nameVal = stack[sp-3]
		classBody = stack[sp-4]
		sp -= 4
	} else {
		kwdsVal = val.NoneVal()
		basesVal = stack[sp-1]
		nameVal = stack[sp-2]
		classBody = stack[sp-3]
		sp -= 3
	}

	var origBases []val.Value
	switch {
	case basesVal.IsTuple():
		origBases = basesVal.AsTuple().Items
	case basesVal.IsList():
		origBases = basesVal.AsList().Items
	case !basesVal.IsNone():
		origBases = []val.Value{basesVal}
	}

	st.stack = stack
	st.ip = ip
	vm.execCtx.SP = sp

	newClsVal := vm.buildClassSafe(classBody, nameVal, origBases, kwdsVal, st.globals)
	stack = st.syncStackFromExecCtx(vm, stack)
	if vm.execCtx.HasException() {
		exc := vm.execCtx.ActiveException
		vm.execCtx.ClearException()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	stack[sp] = newClsVal
	sp++
	ip++
	return ip, sp, ctlReload
}

//go:noinline
func (vm *VM) opMatchSequence(st *loopState, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	subject := stack[sp-1]
	stack[sp] = val.BoolVal(vm.isMatchSequence(subject))
	sp++
	ip++
	return ip, sp, ctlNext
}

//go:noinline
func (vm *VM) opMatchMapping(st *loopState, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	subject := stack[sp-1]
	stack[sp] = val.BoolVal(vm.isMatchMapping(subject))
	sp++
	ip++
	return ip, sp, ctlNext
}

//go:noinline
func (vm *VM) opMatchKeys(st *loopState, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	keysTuple := stack[sp-1]
	subject := stack[sp-2]
	sp--
	if keysTuple.IsTuple() {
		keys := keysTuple.AsTuple().Items
		if subject.IsDict() {
			d := subject.AsDict()
			var vals []val.Value
			allFound := true
			for _, k := range keys {
				if v, ok := d.Get(k); ok {
					vals = append(vals, v)
				} else {
					allFound = false
					break
				}
			}
			if allFound {
				stack[sp-1] = val.NewTupleVal(vals...)
				stack[sp] = val.BoolVal(true)
				sp++
			} else {
				stack[sp-1] = val.NoneVal()
				stack[sp] = val.BoolVal(false)
				sp++
			}
			ip++
			return ip, sp, ctlNext
		}
		if vm.isMatchMapping(subject) {
			st.stack = stack
			st.ip = ip
			vm.execCtx.SP = sp
			vals := make([]val.Value, 0, len(keys))
			ok := true
			for _, k := range keys {
				v := val.GetItemCtx(&vm.execCtx, subject, k)
				if vm.execCtx.HasException() {
					if val.IsInstance(vm.execCtx.ActiveException, val.KeyErrorType) ||
						val.IsInstance(vm.execCtx.ActiveException, val.AttributeErrorType) {
						vm.execCtx.ClearException()
						ok = false
						break
					}
					exc := vm.execCtx.ActiveException
					vm.execCtx.ClearException()
					st.syncStackFromExecCtx(vm, stack)
					st.raiseExc = exc
					return ip, sp, ctlRaise
				}
				vals = append(vals, v)
			}
			stack = st.syncStackFromExecCtx(vm, stack)
			if ok {
				stack[sp-1] = val.NewTupleVal(vals...)
				stack[sp] = val.BoolVal(true)
				sp++
			} else {
				stack[sp-1] = val.NoneVal()
				stack[sp] = val.BoolVal(false)
				sp++
			}
			ip++
			return ip, sp, ctlReload
		}
	}
	stack[sp-1] = val.NoneVal()
	stack[sp] = val.BoolVal(false)
	sp++
	ip++
	return ip, sp, ctlNext
}

//go:noinline
func (vm *VM) opMatchClass(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	nargs := int(uint8(inst >> 16))
	kwTuple := stack[sp-1]
	clsType := stack[sp-2]
	subject := stack[sp-3]
	sp -= 2
	if !clsType.IsType() {
		st.stack = stack
		st.ip = ip
		vm.execCtx.SP = sp
		vm.execCtx.Raise(val.NewException(val.TypeErrorType, "class pattern must refer to a class"))
		st.syncStackFromExecCtx(vm, stack)
		exc := vm.execCtx.ActiveException
		vm.execCtx.ClearException()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	cls := clsType.AsType()
	if !val.IsSubclass(subject.Type(), cls) {
		stack[sp-1] = val.NoneVal()
		stack[sp] = val.BoolVal(false)
		sp++
		ip++
		return ip, sp, ctlNext
	}
	// Builtin self-matching classes: single positional sub-pattern matches the subject itself.
	if vm.isSelfMatchClass(cls) {
		if nargs > 1 {
			st.stack = stack
			st.ip = ip
			vm.execCtx.SP = sp
			vm.execCtx.Raise(val.NewException(val.TypeErrorType, cls.Name+"() accepts 1 positional sub-pattern ("+strconv.Itoa(nargs)+" given)"))
			st.syncStackFromExecCtx(vm, stack)
			exc := vm.execCtx.ActiveException
			vm.execCtx.ClearException()
			st.raiseExc = exc
			return ip, sp, ctlRaise
		}
		var vals []val.Value
		ok := true
		if nargs == 1 {
			vals = append(vals, subject)
		}
		if ok && kwTuple.IsTuple() {
			st.stack = stack
			st.ip = ip
			vm.execCtx.SP = sp
			for _, kw := range kwTuple.AsTuple().Items {
				v, found := val.LookupAttrOptional(&vm.execCtx, subject, kw)
				if vm.execCtx.HasException() {
					if val.IsInstance(vm.execCtx.ActiveException, val.AttributeErrorType) {
						vm.execCtx.ClearException()
						found = false
					} else {
						exc := vm.execCtx.ActiveException
						vm.execCtx.ClearException()
						st.syncStackFromExecCtx(vm, stack)
						st.raiseExc = exc
						return ip, sp, ctlRaise
					}
				}
				if found {
					vals = append(vals, v)
				} else {
					ok = false
					break
				}
			}
			stack = st.syncStackFromExecCtx(vm, stack)
		}
		if ok {
			stack[sp-1] = val.NewTupleVal(vals...)
			stack[sp] = val.BoolVal(true)
			sp++
		} else {
			stack[sp-1] = val.NoneVal()
			stack[sp] = val.BoolVal(false)
			sp++
		}
		ip++
		return ip, sp, ctlReload
	}
	var vals []val.Value
	ok := true
	if nargs > 0 {
		var maItems []val.Value
		if ma, _, found := cls.LookupMRO(nameMatchArgs); found && ma.IsTuple() {
			maItems = ma.AsTuple().Items
		}
		if len(maItems) < nargs {
			want := strconv.Itoa(len(maItems))
			patWord := "sub-patterns"
			if len(maItems) == 1 {
				patWord = "sub-pattern"
			}
			st.stack = stack
			st.ip = ip
			vm.execCtx.SP = sp
			vm.execCtx.Raise(val.NewException(val.TypeErrorType, cls.Name+"() accepts "+want+" positional "+patWord+" ("+strconv.Itoa(nargs)+" given)"))
			st.syncStackFromExecCtx(vm, stack)
			exc := vm.execCtx.ActiveException
			vm.execCtx.ClearException()
			st.raiseExc = exc
			return ip, sp, ctlRaise
		}
		st.stack = stack
		st.ip = ip
		vm.execCtx.SP = sp
		for i := range nargs {
			attrName := maItems[i]
			v, found := val.LookupAttrOptional(&vm.execCtx, subject, attrName)
			if vm.execCtx.HasException() {
				if val.IsInstance(vm.execCtx.ActiveException, val.AttributeErrorType) {
					vm.execCtx.ClearException()
					found = false
				} else {
					exc := vm.execCtx.ActiveException
					vm.execCtx.ClearException()
					st.syncStackFromExecCtx(vm, stack)
					st.raiseExc = exc
					return ip, sp, ctlRaise
				}
			}
			if found {
				vals = append(vals, v)
			} else {
				ok = false
				break
			}
		}
		stack = st.syncStackFromExecCtx(vm, stack)
	}
	if ok && kwTuple.IsTuple() {
		st.stack = stack
		st.ip = ip
		vm.execCtx.SP = sp
		for _, kw := range kwTuple.AsTuple().Items {
			v, found := val.LookupAttrOptional(&vm.execCtx, subject, kw)
			if vm.execCtx.HasException() {
				if val.IsInstance(vm.execCtx.ActiveException, val.AttributeErrorType) {
					vm.execCtx.ClearException()
					found = false
				} else {
					exc := vm.execCtx.ActiveException
					vm.execCtx.ClearException()
					st.syncStackFromExecCtx(vm, stack)
					st.raiseExc = exc
					return ip, sp, ctlRaise
				}
			}
			if found {
				vals = append(vals, v)
			} else {
				ok = false
				break
			}
		}
		stack = st.syncStackFromExecCtx(vm, stack)
	}
	if ok {
		stack[sp-1] = val.NewTupleVal(vals...)
		stack[sp] = val.BoolVal(true)
		sp++
	} else {
		stack[sp-1] = val.NoneVal()
		stack[sp] = val.BoolVal(false)
		sp++
	}
	ip++
	return ip, sp, ctlReload
}

func (vm *VM) isSelfMatchClass(cls *val.PyType) bool {
	if cls == nil {
		return false
	}
	for _, bt := range []*val.PyType{val.BoolType, val.ByteArrayType, val.BytesType, val.DictType, val.FloatType, val.FrozenSetType, val.IntType, val.ListType, val.SetType, val.StrType, val.TupleType} {
		if cls == bt || val.IsSubclass(cls, bt) {
			// Only when __match_args__ is not overridden in the subclass chain.
			if _, _, found := cls.LookupMRO(nameMatchArgs); found {
				return false
			}
			return true
		}
	}
	return false
}

func (vm *VM) isMatchMapping(subject val.Value) bool {
	if subject.IsDict() {
		return true
	}
	tp := subject.Type()
	if tp == nil {
		return false
	}
	return vm.abcIsInstance(subject, "Mapping")
}

func (vm *VM) isMatchSequence(subject val.Value) bool {
	tp := subject.Type()
	if tp == nil {
		return false
	}
	if tp == val.StrType || tp == val.BytesType || tp == val.ByteArrayType {
		return false
	}
	if val.IsSubclass(tp, val.StrType) || val.IsSubclass(tp, val.BytesType) || val.IsSubclass(tp, val.ByteArrayType) {
		return false
	}
	if subject.IsDict() {
		return false
	}
	if subject.IsList() || subject.IsTuple() || subject.IsRange() || subject.IsHeapRange() || subject.IsMemoryView() {
		return true
	}
	if tp == DequeType || (arrayType != nil && tp == arrayType) {
		return true
	}
	if vm.isMatchMapping(subject) {
		return false
	}
	return vm.abcIsInstance(subject, "Sequence")
}

func (vm *VM) abcIsInstance(subject val.Value, abcName string) bool {
	sub := subject.Type()
	if sub == nil {
		return false
	}
	var candidates []*val.PyType
	abcMu.RLock()
	for cls := range abcData {
		if cls.Name == abcName {
			candidates = append(candidates, cls)
		}
	}
	abcMu.RUnlock()
	ctx := &vm.execCtx
	for _, cls := range candidates {
		if abcSubclassCheck(ctx, cls, sub) {
			if ctx.HasException() {
				ctx.ClearException()
				continue
			}
			return true
		}
		if ctx.HasException() {
			ctx.ClearException()
		}
		// Direct MRO name fallback (covers inheritance when registry scan misses).
		for _, base := range sub.MRO {
			if base != nil && base.Name == abcName {
				return true
			}
		}
	}
	// __class__ spoofing support (mirrors checkIsInstance).
	if subject.IsInstance() {
		if spoofed, ok := subject.AsInstance().GetAttr(nameClass); ok && spoofed.IsType() {
			spoofedTp := spoofed.AsType()
			for _, cls := range candidates {
				if val.IsSubclass(spoofedTp, cls) {
					return true
				}
			}
		}
	}
	return false
}
