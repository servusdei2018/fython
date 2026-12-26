//go:build cvm && cgo

package cvm

/*
#include "cvm_cgo_helpers.h"
*/
import "C"

import (
	"sync"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

var (
	cvmCoroAwaiterOnce sync.Once
	cvmCoroAwaiterType *val.PyType
)

type cvmCoroAwaiter struct {
	inst         val.PyInstance
	vm           *VM
	stack        *C.CvmValue
	n            C.uint32_t
	cap          uint32
	pendingCvm   val.Value // Future/Task awaited directly by the CVM stack
	pendingCvmOn bool
	goAwait      val.Value // Go awaitable currently being stepped
	goAwaitOn    bool
	goWait       val.Value // future yielded by goAwait to the scheduler
	goWaitOn     bool
	done         bool
	started      bool
	executing    bool
	pendingThrow val.Value
	hasThrow     bool
	pendingSend  val.Value
	hasSend      bool
}

func initCvmCoroAwaiterType() {
	cvmCoroAwaiterOnce.Do(func() {
		cvmCoroAwaiterType = val.MustNewType("_CvmCoroutineAwaiter", []*val.PyType{val.ObjectType}, nil)
		cvmCoroAwaiterType.Dict.Set(val.InternString("__await__"), val.NewBuiltinFuncVal("__await__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__await__() takes at least 1 argument"))
				return val.NoneVal()
			}
			return args[0]
		}))
		cvmCoroAwaiterType.Slots.TpIterNext = func(ctx *val.ExecContext, o val.Value) (val.Value, val.IterStatus) {
			a := (*cvmCoroAwaiter)(val.AsPointer(o))
			return a.step(ctx)
		}
		cvmCoroAwaiterType.Dict.Set(val.InternString("send"), val.NewBuiltinFuncVal("send", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "send() takes exactly one argument"))
				return val.NoneVal()
			}
			a := (*cvmCoroAwaiter)(val.AsPointer(args[0]))
			if !args[1].IsNone() {
				a.pendingSend = args[1]
				a.hasSend = true
			}
			v, status := a.step(ctx)
			if status == val.IterExhausted && (ctx == nil || !ctx.HasException()) {
				ctx.Raise(val.NewStopIteration(v))
				return val.NoneVal()
			}
			return v
		}))
		cvmCoroAwaiterType.Dict.Set(val.InternString("throw"), val.NewBuiltinFuncVal("throw", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "throw() takes at least 1 argument"))
				return val.NoneVal()
			}
			a := (*cvmCoroAwaiter)(val.AsPointer(args[0]))
			a.pendingThrow = args[1]
			a.hasThrow = true
			v, status := a.step(ctx)
			if status == val.IterExhausted && (ctx == nil || !ctx.HasException()) {
				ctx.Raise(val.NewStopIteration(v))
				return val.NoneVal()
			}
			return v
		}))
		cvmCoroAwaiterType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				a := (*cvmCoroAwaiter)(val.AsPointer(args[0]))
				a.done = true
				a.cleanup()
			}
			return val.NoneVal()
		}))
		cvmCoroAwaiterType.Dict.Set(val.InternString("cr_state"), val.NewPropertyVal(val.NewBuiltinFuncVal("_CvmCoroutineAwaiter.cr_state", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				a := (*cvmCoroAwaiter)(val.AsPointer(args[0]))
				if a.done {
					return val.NewStringVal("CORO_CLOSED")
				}
				if a.executing {
					return val.NewStringVal("CORO_RUNNING")
				}
				if !a.started {
					return val.NewStringVal("CORO_CREATED")
				}
			}
			return val.NewStringVal("CORO_SUSPENDED")
		}), val.Value{}, val.Value{}))
		cvmCoroAwaiterType.Dict.Set(val.InternString("cr_running"), val.NewPropertyVal(val.NewBuiltinFuncVal("_CvmCoroutineAwaiter.cr_running", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				a := (*cvmCoroAwaiter)(val.AsPointer(args[0]))
				return val.BoolVal(a.executing)
			}
			return val.BoolVal(false)
		}), val.Value{}, val.Value{}))
		cvmCoroAwaiterType.Dict.Set(val.InternString("__qualname__"), val.InternString("coroutine"))
		cvmCoroAwaiterType.InvalidateVersion()
		vm.AsyncAwaitableCancelHook = func(aw val.Value, exc val.Value) bool {
			if aw.Type() != cvmCoroAwaiterType {
				return false
			}
			a := (*cvmCoroAwaiter)(val.AsPointer(aw))
			a.pendingThrow = exc
			a.hasThrow = true
			return true
		}
	})
}

func (v *VM) wrapCvmCoroutine(cv C.CvmValue) val.Value {
	initCvmCoroAwaiterType()
	capN := uint32(256)
	ptr := (*C.CvmValue)(C.malloc(C.size_t(uintptr(capN) * unsafe.Sizeof(C.CvmValue(0)))))
	if ptr == nil {
		panic("cvm: out of memory allocating coroutine stack")
	}
	items := unsafe.Slice(ptr, capN)
	unbound := C.cvm_val_unbound()
	for i := range items {
		items[i] = unbound
	}
	C.cvm_incref(cv)
	items[0] = cv
	a := &cvmCoroAwaiter{
		inst: val.PyInstance{
			Header: val.ObjectHeader{Kind: val.KindInstance, Type: cvmCoroAwaiterType},
			Shape:  cvmCoroAwaiterType.RootShape,
		},
		vm:    v,
		stack: ptr,
		n:     1,
		cap:   capN,
	}
	return val.ObjectVal(&a.inst.Header)
}

func (a *cvmCoroAwaiter) cleanup() {
	if a.stack == nil {
		return
	}
	if a.n > 0 {
		items := unsafe.Slice(a.stack, a.n)
		for i := range items {
			if items[i] != C.cvm_val_unbound() {
				C.cvm_decref(a.vm.cvm, items[i])
				items[i] = C.cvm_val_unbound()
			}
		}
		a.n = 0
	}
	C.free(unsafe.Pointer(a.stack))
	a.stack = nil
}

func (a *cvmCoroAwaiter) growStack() {
	newCap := a.cap * 2
	if newCap == 0 {
		newCap = 256
	}
	ptr := (*C.CvmValue)(C.malloc(C.size_t(uintptr(newCap) * unsafe.Sizeof(C.CvmValue(0)))))
	if ptr == nil {
		panic("cvm: out of memory growing coroutine stack")
	}
	newItems := unsafe.Slice(ptr, newCap)
	oldItems := unsafe.Slice(a.stack, a.n)
	unbound := C.cvm_val_unbound()
	for i := range newItems {
		newItems[i] = unbound
	}
	copy(newItems, oldItems)
	C.free(unsafe.Pointer(a.stack))
	a.stack = ptr
	a.cap = newCap
}

func (a *cvmCoroAwaiter) fail(ctx *val.ExecContext, exc val.Value) (val.Value, val.IterStatus) {
	if exc.IsNone() || exc.HeaderPtr() == nil {
		exc = val.NewException(val.RuntimeErrorType, "coroutine failed")
	}
	a.done = true
	a.cleanup()
	ctx.Raise(exc)
	return val.NoneVal(), val.IterError
}

func (a *cvmCoroAwaiter) step(ctx *val.ExecContext) (val.Value, val.IterStatus) {
	if a.done {
		return val.NoneVal(), val.IterExhausted
	}

	// Incoming state: either a directly-awaited Future/Task completed, a Go
	// awaitable yielded a Future/Task that completed, or this is the first
	// step / a manual requeue.
	sendVal := C.cvm_val_none()
	throwVal := C.cvm_val_unbound()
	isThrow := C.int(0)
	haveCvmInput := false

	if a.hasThrow {
		throwVal = a.vm.goValToCvm(a.pendingThrow, "", "")
		isThrow = 1
		a.pendingThrow = val.Value{}
		a.hasThrow = false
		a.pendingCvmOn = false
		a.pendingCvm = val.Value{}
		a.goWaitOn = false
		a.goWait = val.Value{}
		a.goAwaitOn = false
		a.goAwait = val.Value{}
		haveCvmInput = true
	} else if a.hasSend {
		sendVal = a.vm.goValToCvm(a.pendingSend, "", "")
		a.pendingSend = val.Value{}
		a.hasSend = false
		a.pendingCvmOn = false
		a.pendingCvm = val.Value{}
		a.goWaitOn = false
		a.goWait = val.Value{}
		a.goAwaitOn = false
		a.goAwait = val.Value{}
		haveCvmInput = true
	} else if a.pendingCvmOn {
		futVal := a.pendingCvm
		a.pendingCvm = val.Value{}
		a.pendingCvmOn = false
		var fut *val.PyFuture
		if futVal.IsTask() {
			fut = &futVal.AsTask().Future
		} else {
			fut = futVal.AsFuture()
		}
		res, exc := fut.Result()
		if !exc.IsNone() && exc.HeaderPtr() != nil {
			throwVal = a.vm.goValToCvm(exc, "", "")
			isThrow = 1
		} else {
			sendVal = a.vm.goValToCvm(res, "", "")
		}
		haveCvmInput = true
	} else if a.goAwaitOn {
		a.goWait = val.Value{}
		a.goWaitOn = false
	} else {
		haveCvmInput = true
	}

	releaseInput := func() {
		C.cvm_decref(a.vm.cvm, sendVal)
		C.cvm_decref(a.vm.cvm, throwVal)
		sendVal = C.cvm_val_none()
		throwVal = C.cvm_val_unbound()
		isThrow = 0
	}

	for {
		if haveCvmInput {
			var out C.CvmValue
			var et [64]C.char
			var em [256]C.char
			a.started = true
			a.executing = true
			st := C.cvm_coro_step_stack(a.vm.cvm, a.stack, &a.n, C.uint32_t(a.cap),
				sendVal, isThrow, throwVal, &out,
				(*C.char)(unsafe.Pointer(&et[0])), C.uint32_t(len(et)),
				(*C.char)(unsafe.Pointer(&em[0])), C.uint32_t(len(em)))
			a.executing = false
			releaseInput()
			haveCvmInput = false
			switch st {
			case 1: // done
				rv := a.vm.cvmValToGoVal(out, nil)
				C.cvm_decref(a.vm.cvm, out)
				a.done = true
				a.cleanup()
				return rv, val.IterExhausted
			case 2: // uncaught exception
				if C.cvm_val_kind_go(out) == C.CVM_OBJ_GO_PROXY {
					exc := a.vm.cvmValToGoVal(out, nil)
					C.cvm_decref(a.vm.cvm, out)
					if exc.HeaderPtr() != nil && exc.Type() != nil && val.IsSubclass(exc.Type(), val.BaseExceptionType) {
						return a.fail(ctx, exc)
					}
					exc = val.NewException(goExcTypeByName(C.GoString(&et[0])), C.GoString(&em[0]))
					return a.fail(ctx, exc)
				}
				exc := a.vm.cvmExcToGoExc(out, C.GoString(&et[0]), C.GoString(&em[0]))
				C.cvm_decref(a.vm.cvm, out)
				return a.fail(ctx, exc)
			case 3: // stack full; out is the yielded child coroutine
				if uint32(a.n) >= a.cap {
					a.growStack()
				}
				items := unsafe.Slice(a.stack, a.cap)
				items[a.n] = out
				a.n++
				sendVal = C.cvm_val_none()
				throwVal = C.cvm_val_unbound()
				isThrow = 0
				haveCvmInput = true
				continue
			case 0: // blocked on a Go awaitable (out is a Go proxy)
				gv := a.vm.cvmValToGoVal(out, nil)
				C.cvm_decref(a.vm.cvm, out)
				if gv.IsFuture() || gv.IsTask() {
					var fut *val.PyFuture
					if gv.IsTask() {
						fut = &gv.AsTask().Future
					} else {
						fut = gv.AsFuture()
					}
					if fut.IsDone() {
						res, exc := fut.Result()
						if !exc.IsNone() && exc.HeaderPtr() != nil {
							throwVal = a.vm.goValToCvm(exc, "", "")
							isThrow = 1
						} else {
							sendVal = a.vm.goValToCvm(res, "", "")
						}
						haveCvmInput = true
						continue
					}
					a.pendingCvm = gv
					a.pendingCvmOn = true
					return gv, val.IterYielded
				}
				if gv.HeaderPtr() != nil && gv.Type() != nil && gv.Type().Slots.TpIterNext != nil {
					a.goAwait = gv
					a.goAwaitOn = true
					break
				}
				return a.fail(ctx, val.NewException(val.TypeErrorType, "object is not awaitable"))
			default: // unexpected yield
				C.cvm_decref(a.vm.cvm, out)
				return a.fail(ctx, val.NewException(val.TypeErrorType, "object is not awaitable"))
			}
		}

		if a.goAwaitOn {
			gv := a.goAwait
			nextVal, status := gv.Type().Slots.TpIterNext(ctx, gv)
			switch status {
			case val.IterExhausted:
				a.goAwait = val.Value{}
				a.goAwaitOn = false
				sendVal = a.vm.goValToCvm(nextVal, "", "")
				throwVal = C.cvm_val_unbound()
				isThrow = 0
				haveCvmInput = true
				continue
			case val.IterError:
				exc := ctx.ActiveException
				ctx.ClearException()
				a.goAwait = val.Value{}
				a.goAwaitOn = false
				if exc.IsNone() || exc.HeaderPtr() == nil {
					return a.fail(ctx, val.NewException(val.RuntimeErrorType, "awaitable failed"))
				}
				sendVal = C.cvm_val_none()
				throwVal = a.vm.goValToCvm(exc, "", "")
				isThrow = 1
				haveCvmInput = true
				continue
			case val.IterYielded:
				if nextVal.IsFuture() || nextVal.IsTask() {
					var fut *val.PyFuture
					if nextVal.IsTask() {
						fut = &nextVal.AsTask().Future
					} else {
						fut = nextVal.AsFuture()
					}
					if fut.IsDone() {
						continue
					}
					a.goWait = nextVal
					a.goWaitOn = true
					return nextVal, val.IterYielded
				}
				return nextVal, val.IterYielded
			default:
				exc := ctx.ActiveException
				ctx.ClearException()
				a.goAwait = val.Value{}
				a.goAwaitOn = false
				return a.fail(ctx, exc)
			}
		}

		// Neither CVM input nor a Go awaitable pending: shouldn't happen.
		return a.fail(ctx, val.NewException(val.RuntimeErrorType, "coroutine driver stalled"))
	}
}

func goExcTypeByName(name string) *val.PyType {
	switch name {
	case "TypeError":
		return val.TypeErrorType
	case "ValueError":
		return val.ValueErrorType
	case "KeyError":
		return val.KeyErrorType
	case "IndexError":
		return val.IndexErrorType
	case "AttributeError":
		return val.AttributeErrorType
	case "RuntimeError":
		return val.RuntimeErrorType
	case "ZeroDivisionError":
		return val.ZeroDivisionErrorType
	case "StopIteration":
		return val.StopIterationType
	case "StopAsyncIteration":
		return val.StopAsyncIterationType
	case "GeneratorExit":
		return val.GeneratorExitType
	case "OverflowError":
		return val.OverflowErrorType
	case "NameError":
		return val.NameErrorType
	case "NotImplementedError":
		return val.NotImplementedErrorType
	case "AssertionError":
		return val.AssertionErrorType
	case "OSError":
		return val.OSErrorType
	case "ImportError":
		return val.ImportErrorType
	case "ModuleNotFoundError":
		return val.ModuleNotFoundErrorType
	case "CancelledError":
		if vm.CancelledErrorType != nil {
			return vm.CancelledErrorType
		}
	case "InvalidStateError":
		if vm.InvalidStateErrorType != nil {
			return vm.InvalidStateErrorType
		}
	case "TimeoutError":
		return val.TimeoutErrorType
	case "KeyboardInterrupt":
		return val.KeyboardInterruptType
	case "SystemExit":
		return val.SystemExitType
	case "BaseExceptionGroup":
		return val.BaseExceptionGroupType
	case "ExceptionGroup":
		return val.ExceptionGroupType
	}
	return val.ExceptionType
}
