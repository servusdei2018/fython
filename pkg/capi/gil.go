package capi

import (
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// Virtual GIL — cooperative C-extension mutex.
// Pure-Python goroutines remain lock-free; the lock is taken only when
// entering a C extension function (no GIL overhead on the hot path).
var (
	capiMu     sync.Mutex
	gilOwner   *val.ExecContext
	gilDepth   int
	activeCtx  atomic.Pointer[val.ExecContext]
	gilEnabled atomic.Bool
)

func EnableGIL()       { gilEnabled.Store(true) }
func GILEnabled() bool { return gilEnabled.Load() }

// NativeChargeHook charges native-boundary step costs without importing vm.
var NativeChargeHook func(ctx *val.ExecContext)

// ChargeNative charges one native callback against the ambient VM limits.
func ChargeNative(ctx *val.ExecContext) {
	if ctx == nil {
		ctx = CurrentContext()
	}
	if NativeChargeHook != nil {
		NativeChargeHook(ctx)
	}
}

// AcquireGIL binds ctx as the active C dispatch context and holds the mutex.
// Returns a release function. Re-entrant for the same ExecContext without
// paying for runtime.Stack() unwinding.
func AcquireGIL(ctx *val.ExecContext) func() {
	prev, outer := enterGIL(ctx)
	return func() { leaveGIL(prev, outer) }
}

// enterGIL acquires the virtual GIL without allocating a release closure.
// Callers must pair every enterGIL with leaveGIL using the returned values.
func enterGIL(ctx *val.ExecContext) (*val.ExecContext, bool) {
	capiMu.Lock()
	if ctx != nil && gilOwner == ctx {
		gilDepth++
		capiMu.Unlock()
		prev := activeCtx.Load()
		if prev != ctx {
			activeCtx.Store(ctx)
		}
		return prev, false
	}
	gilOwner = ctx
	gilDepth = 1
	capiMu.Unlock()
	val.GetDefaultArena().BeginCScope()
	prev := activeCtx.Load()
	activeCtx.Store(ctx)
	return prev, true
}

func leaveGIL(prev *val.ExecContext, outer bool) {
	capiMu.Lock()
	gilDepth--
	endScope := false
	if gilDepth <= 0 {
		gilDepth = 0
		gilOwner = nil
		activeCtx.Store(prev)
		endScope = outer
	}
	capiMu.Unlock()
	if endScope {
		val.GetDefaultArena().EndCScope()
	}
}

// CurrentContext returns the ctx bound by the current GIL holder.
// Because the GIL serializes all C-API activity, a single global suffices.
func CurrentContext() *val.ExecContext {
	if p := activeCtx.Load(); p != nil {
		return p
	}
	return nil
}

// SetError stores exc on the current context (PyErr_*). Raising on the
// ExecContext also fires val.ExceptionSyncHook, which mirrors the exception
// into the shim's dummy PyThreadState (see BindToShim).
func SetError(exc val.Value) {
	if ctx := CurrentContext(); ctx != nil {
		ctx.Raise(exc)
	}
}

var getTstateExcFn func() unsafe.Pointer

// syncErrorFromTstate reconciles Go's ActiveException when Cython 3.x catches
// and clears tstate->current_exception inline without calling PyErr_Clear().
func syncErrorFromTstate() {
	ctx := CurrentContext()
	if ctx == nil || !ctx.HasException() || getTstateExcFn == nil {
		return
	}
	if getTstateExcFn() == nil {
		ctx.ClearException()
	}
}

// pullErrorFromTstate populates Go's ActiveException when a C extension sets
// tstate->current_exception directly and returns NULL / -1 without calling
// PyErr_Set*.
func pullErrorFromTstate(ctx *val.ExecContext) {
	if getTstateExcFn == nil {
		return
	}
	if ctx != nil && ctx.HasException() {
		return
	}
	if te := getTstateExcFn(); te != nil {
		SetError(val.ArenaFromStub(te))
	}
}

// ClearError clears the current context error indicator.
func ClearError() {
	if ctx := CurrentContext(); ctx != nil {
		ctx.ClearException()
	}
}

// HasError reports whether an error is set on the current context.
func HasError() bool {
	if ctx := CurrentContext(); ctx != nil {
		if !ctx.HasException() {
			return false
		}
		if getTstateExcFn != nil && getTstateExcFn() == nil {
			ctx.ClearException()
			return false
		}
		return true
	}
	return false
}

// ErrOccurred returns the current exception value or None.
func ErrOccurred() val.Value {
	if ctx := CurrentContext(); ctx != nil && ctx.HasException() {
		return ctx.ActiveException
	}
	return val.NoneVal()
}

// TryWithGIL executes fn while holding the GIL with ctx bound.
func TryWithGIL(ctx *val.ExecContext, fn func()) {
	release := AcquireGIL(ctx)
	defer release()
	fn()
}

// CheckContextFn re-validates cancellation after a C-API transition.
var CheckContextFn func(ctx *val.ExecContext)

// CheckLimitsContext invokes the VM post-transition cancellation check.
func CheckLimitsContext(ctx *val.ExecContext) {
	if ctx == nil {
		ctx = CurrentContext()
	}
	if CheckContextFn != nil {
		CheckContextFn(ctx)
	}
}
