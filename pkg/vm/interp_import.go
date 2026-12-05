package vm

import (
	"github.com/servusdei2018/fython/pkg/val"
)

// isIPInExceptionTable reports whether the Tier-1 bytecode instruction at ip
// falls within any static exception handler range of co (e.g. inside a try block).
func isIPInExceptionTable(co *CodeObject, ip int) bool {
	if co == nil {
		return false
	}
	for _, e := range co.ExceptionTable {
		if ip >= e.StartIP && ip < e.EndIP {
			return true
		}
	}
	return false
}

func isNextOpImportStar(co *CodeObject, ip int) bool {
	if co == nil || ip+1 >= len(co.Code) {
		return false
	}
	return Opcode(co.Code[ip+1]>>24) == OP_IMPORT_STAR
}

//go:noinline
func (vm *VM) opImportName(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	bx := uint16(inst)
	nameVal := st.consts[bx]
	argA := uint8(inst >> 16)
	level := int(argA & 0x7F)
	returnLeaf := (argA & 0x80) != 0

	co := vm.activeCO
	if vm.lazyImportsMode == "all" && co != nil && co.Name == "<module>" &&
		!isIPInExceptionTable(co, ip) && !isNextOpImportStar(co, ip) &&
		nameVal.AsString() != "__future__" {
		pkgName := ""
		if st.globals != nil {
			if v, ok := st.globals.Get(namePackage); ok && v.IsAnyString() {
				pkgName = v.AsString()
			} else if v, ok := st.globals.Get(nameDunderName); ok && v.IsAnyString() {
				pkgName = v.AsString()
			}
		}
		stack[sp] = val.NewLazyImportValWithLeaf(nameVal.AsString(), "", level, pkgName, returnLeaf)
		sp++
		ip++
		return ip, sp, ctlReload
	}

	st.stack = stack
	st.ip = ip
	vm.execCtx.SP = sp
	modVal, err := vm.ImportModule(nameVal.AsString(), level, returnLeaf, st.globals)
	stack = st.syncStackFromExecCtx(vm, stack)
	if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
		exc := vm.unhandledException
		vm.unhandledException = val.NoneVal()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	if vm.execCtx.HasException() {
		exc := vm.execCtx.ActiveException
		vm.execCtx.ClearException()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	if err != nil {
		exc := panicToPyException(err)
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	stack[sp] = modVal
	sp++
	ip++
	return ip, sp, ctlReload
}

//go:noinline
func (vm *VM) opImportFrom(st *loopState, inst uint32, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	bx := uint16(inst)
	symVal := st.consts[bx]
	modVal := stack[sp-1]

	if modVal.IsLazyImport() {
		li := modVal.AsLazyImport()
		stack[sp] = val.NewLazyImportVal(li.Module, symVal.AsString(), li.Level, li.Package)
		sp++
		ip++
		return ip, sp, ctlReload
	}

	st.stack = stack
	st.ip = ip
	vm.execCtx.SP = sp
	v, err := vm.ImportFrom(modVal, symVal.AsString(), st.globals)
	stack = st.syncStackFromExecCtx(vm, stack)
	if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
		exc := vm.unhandledException
		vm.unhandledException = val.NoneVal()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	if vm.execCtx.HasException() {
		exc := vm.execCtx.ActiveException
		vm.execCtx.ClearException()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	if err != nil {
		exc := panicToPyException(err)
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	stack[sp] = v
	sp++
	ip++
	return ip, sp, ctlReload
}

//go:noinline
func (vm *VM) opImportStar(st *loopState, ip, sp int) (int, int, loopCtl) {
	stack := st.stack
	sp--
	modVal := stack[sp]
	if modVal.IsLazyImport() {
		resolved, err := vm.resolveLazyImport(nil, val.InternString(""), modVal)
		if err != nil {
			st.raiseExc = panicToPyException(err)
			return ip, sp, ctlRaise
		}
		modVal = resolved
	}
	st.stack = stack
	st.ip = ip
	vm.execCtx.SP = sp
	err := vm.ImportStar(modVal, st.globals)
	st.syncStackFromExecCtx(vm, stack)
	if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
		exc := vm.unhandledException
		vm.unhandledException = val.NoneVal()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	if vm.execCtx.HasException() {
		exc := vm.execCtx.ActiveException
		vm.execCtx.ClearException()
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	if err != nil {
		exc := panicToPyException(err)
		st.raiseExc = exc
		return ip, sp, ctlRaise
	}
	ip++
	return ip, sp, ctlReload
}
