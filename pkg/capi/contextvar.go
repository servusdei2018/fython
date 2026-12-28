package capi

import (
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

var contextVarMissingSentinel = val.NewStringVal("\x00fython-contextvar-missing")

func contextVarInvoke(ctx *val.ExecContext, callable val.Value, args []val.Value, names []val.Value) (result val.Value, ok bool) {
	result = val.NoneVal()
	defer func() {
		if recovered := recover(); recovered != nil {
			if exc, yes := recovered.(val.Value); yes {
				SetError(exc)
			} else {
				pyErrSetString(val.RuntimeErrorType, "context variable call failed")
			}
			result = val.NoneVal()
			ok = false
		}
	}()
	if ctx == nil {
		pyErrSetString(val.RuntimeErrorType, "context variable call requires an execution context")
		return result, false
	}
	if ctx.HasException() {
		return result, false
	}
	result = ctx.Call(callable, args, names)
	if ctx.HasException() {
		return val.NoneVal(), false
	}
	return result, true
}

func contextVarCall(ctx *val.ExecContext, receiver val.Value, method string, args ...val.Value) (result val.Value, ok bool) {
	result = val.NoneVal()
	defer func() {
		if recovered := recover(); recovered != nil {
			if exc, yes := recovered.(val.Value); yes {
				SetError(exc)
			} else {
				pyErrSetString(val.RuntimeErrorType, "context variable attribute lookup failed")
			}
			result = val.NoneVal()
			ok = false
		}
	}()
	if ctx == nil {
		pyErrSetString(val.RuntimeErrorType, "context variable call requires an execution context")
		return result, false
	}
	if ctx.HasException() {
		return result, false
	}
	callable := val.GetAttrCtx(ctx, receiver, val.InternString(method))
	return contextVarInvoke(ctx, callable, args, nil)
}

func contextVarLookupError() bool {
	exc := ErrOccurred()
	if exc.IsType() {
		return val.IsSubclass(exc.AsType(), val.LookupErrorType)
	}
	return exc.Type() != nil && val.IsSubclass(exc.Type(), val.LookupErrorType)
}

// PyContextVar_New creates a context variable through _contextvars.ContextVar.
// A NULL default is passed as an omitted argument.
func PyContextVar_New(name unsafe.Pointer, defaultValue unsafe.Pointer) unsafe.Pointer {
	if name == nil {
		pyErrSetTypeError("PyContextVar_New called with NULL name")
		return nil
	}
	ctx := CurrentContext()
	if ctx == nil {
		pyErrSetString(val.RuntimeErrorType, "PyContextVar_New requires an execution context")
		return nil
	}
	moduleName := val.ArenaToStub(val.NewStringVal("_contextvars"))
	moduleStub := PyImport_Import(moduleName)
	_Py_DecRef(moduleName)
	if moduleStub == nil {
		return nil
	}
	defer _Py_DecRef(moduleStub)

	constructor := val.GetAttrCtx(ctx, val.ArenaFromStub(moduleStub), val.InternString("ContextVar"))
	if ctx.HasException() {
		return nil
	}
	args := []val.Value{val.NewStringVal(GoString(name))}
	var names []val.Value
	if defaultValue != nil {
		args = append(args, val.ArenaFromStub(defaultValue))
		names = []val.Value{val.InternString("default")}
	}
	result, ok := contextVarInvoke(ctx, constructor, args, names)
	if !ok || result.HeaderPtr() == nil {
		return nil
	}
	return val.ArenaToStub(result)
}

// PyContextVar_Get stores the current value in value. Without an explicit
// default, an unset variable leaves value NULL; a stored None is returned normally.
func PyContextVar_Get(varObj unsafe.Pointer, defaultValue unsafe.Pointer, value unsafe.Pointer) int32 {
	if varObj == nil {
		pyErrSetTypeError("PyContextVar_Get called with NULL variable")
		return -1
	}
	var out *unsafe.Pointer
	if value != nil {
		out = (*unsafe.Pointer)(value)
		*out = nil
	}
	ctx := CurrentContext()
	if ctx == nil {
		pyErrSetString(val.RuntimeErrorType, "PyContextVar_Get requires an execution context")
		return -1
	}
	receiver := val.ArenaFromStub(varObj)
	if defaultValue != nil {
		// An explicit default is used only when the variable has no stored value.
		result, ok := contextVarCall(ctx, receiver, "get", val.ArenaFromStub(defaultValue))
		if !ok {
			return -1
		}
		result = val.UnwrapContextValue(result)
		if out != nil {
			*out = val.ArenaToStub(result)
		}
		return 0
	}
	result, ok := contextVarCall(ctx, receiver, "get", contextVarMissingSentinel)
	if !ok {
		return -1
	}
	if result != contextVarMissingSentinel {
		result = val.UnwrapContextValue(result)
		if out != nil {
			*out = val.ArenaToStub(result)
		}
		return 0
	}
	result, ok = contextVarCall(ctx, receiver, "get")
	if !ok {
		if contextVarLookupError() {
			PyErr_Clear()
			return 0
		}
		return -1
	}
	result = val.UnwrapContextValue(result)
	if out != nil {
		*out = val.ArenaToStub(result)
	}
	return 0
}

// PyContextVar_Set sets the variable and returns a new reference to the token.
func PyContextVar_Set(varObj unsafe.Pointer, value unsafe.Pointer) unsafe.Pointer {
	if varObj == nil || value == nil {
		pyErrSetTypeError("PyContextVar_Set called with NULL argument")
		return nil
	}
	ctx := CurrentContext()
	if ctx == nil {
		pyErrSetString(val.RuntimeErrorType, "PyContextVar_Set requires an execution context")
		return nil
	}
	result, ok := contextVarCall(ctx, val.ArenaFromStub(varObj), "set", val.ArenaFromStub(value))
	if !ok {
		return nil
	}
	return val.ArenaToStub(result)
}
