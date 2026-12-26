package capi

import (
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// PyContext_CopyCurrent returns a shallow copy of the current context object.
func PyContext_CopyCurrent() unsafe.Pointer {
	ctx := CurrentContext()
	if val.ContextBridgeHooks.CopyCurrent == nil {
		pyErrSetString(val.RuntimeErrorType, "context bridge not initialized")
		return nil
	}
	res := val.ContextBridgeHooks.CopyCurrent(ctx)
	if ctx != nil && ctx.HasException() {
		return nil
	}
	if res.IsNone() || res.HeaderPtr() == nil {
		pyErrSetString(val.RuntimeErrorType, "PyContext_CopyCurrent returned invalid context")
		return nil
	}
	return val.ArenaToStub(res)
}

// PyContext_Enter enters ctxObj as the active context, enforcing CPython 3.15
// already-entered and type invariants.
func PyContext_Enter(ctxPtr unsafe.Pointer) int32 {
	if ctxPtr == nil {
		pyErrSetString(val.TypeErrorType, "PyContext_Enter called with NULL")
		return -1
	}
	ctx := CurrentContext()
	if val.ContextBridgeHooks.Enter == nil {
		pyErrSetString(val.RuntimeErrorType, "context bridge not initialized")
		return -1
	}
	v := val.ArenaFromStub(ctxPtr)
	if err := val.ContextBridgeHooks.Enter(ctx, v); err != nil {
		if ctx != nil && !ctx.HasException() {
			pyErrSetString(val.RuntimeErrorType, err.Error())
		}
		return -1
	}
	if ctx != nil && ctx.HasException() {
		return -1
	}
	return 0
}

// PyContext_Exit exits ctxObj, enforcing CPython 3.15 nesting order invariants.
func PyContext_Exit(ctxPtr unsafe.Pointer) int32 {
	if ctxPtr == nil {
		pyErrSetString(val.TypeErrorType, "PyContext_Exit called with NULL")
		return -1
	}
	ctx := CurrentContext()
	if val.ContextBridgeHooks.Exit == nil {
		pyErrSetString(val.RuntimeErrorType, "context bridge not initialized")
		return -1
	}
	v := val.ArenaFromStub(ctxPtr)
	if err := val.ContextBridgeHooks.Exit(ctx, v); err != nil {
		if ctx != nil && !ctx.HasException() {
			pyErrSetString(val.RuntimeErrorType, err.Error())
		}
		return -1
	}
	if ctx != nil && ctx.HasException() {
		return -1
	}
	return 0
}
