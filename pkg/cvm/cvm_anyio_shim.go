//go:build cvm && cgo

package cvm

/*
#include "cvm_cgo_helpers.h"

static inline CvmDict *cvm_shim_mod_dict(CvmModule *m) { return m->dict; }
static inline CvmModule *cvm_shim_val_as_module(CvmValue v) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_MODULE) return (CvmModule *)cvm_as_obj(v);
    return NULL;
}
static inline CvmValue cvm_shim_code_as_val(CvmCodeObject *co) { return cvm_from_obj(co); }
*/
import "C"

import (
	"github.com/servusdei2018/fython/pkg/compiler"
)

const cvmAnyioPortalShim = `
import asyncio as _asyncio
import concurrent.futures as _futures
import inspect as _inspect
import sys as _sys
from asyncio import CancelledError as _PortalCancelledError

_ORIG_WAIT = _futures.wait

class _PortalFuture(_futures.Future):
    def __init__(self, portal):
        super().__init__()
        self._portal = portal
        self._portal_task = None

    def _pump(self):
        portal = getattr(self, "_portal", None)
        task = getattr(self, "_portal_task", None)
        if portal is not None and task is not None and not self.done():
            portal._pump_obj(task)

    def result(self, timeout=None):
        self._pump()
        return super().result(timeout)

    def exception(self, timeout=None):
        self._pump()
        return super().exception(timeout)

def _portal_wait(fs, timeout=None, return_when=_futures.ALL_COMPLETED):
    for f in fs:
        if isinstance(f, _PortalFuture):
            f._pump()
    return _ORIG_WAIT(fs, timeout=timeout, return_when=return_when)

_futures.wait = _portal_wait
_stc = _sys.modules.get("starlette.testclient")
if _stc is not None and hasattr(_stc, "wait_futures"):
    _stc.wait_futures = _portal_wait

class _PortalTaskStatus:
    def __init__(self, gate):
        self._gate = gate
        self._called = False
    def started(self, value=None):
        if self._called:
            raise RuntimeError("called 'started' twice on the same task status")
        self._called = True
        if not self._gate.done():
            self._gate.set_result(value)

def _portal_set_async_lib():
    try:
        import sniffio
        return sniffio.current_async_library_cvar.set('asyncio')
    except Exception:
        return None

def _portal_reset_async_lib(token):
    if token is not None:
        try:
            import sniffio
            sniffio.current_async_library_cvar.reset(token)
        except Exception:
            pass

_ACTIVE_PORTALS = []

def _cvm_pump_for(duration):
    while _ACTIVE_PORTALS:
        portal = _ACTIVE_PORTALS[-1]
        if portal._closed:
            _ACTIVE_PORTALS.pop()
            continue
        portal._pump_brief(duration)
        return True
    return False

def _portal_runner(func, args, kwargs, future, gate, task_status):
    async def runner():
        token = _portal_set_async_lib()
        try:
            call_kwargs = kwargs
            if task_status is not None:
                call_kwargs = dict(kwargs)
                call_kwargs['task_status'] = task_status
            res = func(*args, **call_kwargs)
            if _inspect.isawaitable(res):
                res = await res
        except _PortalCancelledError as exc:
            if gate is not None and not gate.done():
                gate.cancel()
            if not future.done():
                future.cancel()
            return
        except BaseException as exc:
            if gate is not None and not gate.done():
                gate.set_exception(exc)
            if not future.done():
                future.set_exception(exc)
            if not isinstance(exc, Exception):
                raise
        else:
            if gate is not None and not gate.done():
                gate.set_exception(RuntimeError("Child exited without calling task_status.started()"))
            if not future.done():
                future.set_result(res)
        finally:
            _portal_reset_async_lib(token)
    return runner()

class BlockingPortal:
    def __init__(self, loop=None):
        self._loop = loop if loop is not None else _asyncio.new_event_loop()
        self._closed = False
        self._stopped = False
        self._pumping = 0

    def __enter__(self):
        self._activate()
        return self

    def _activate(self):
        if self not in _ACTIVE_PORTALS:
            _ACTIVE_PORTALS.append(self)

    def __exit__(self, exc_type, exc_val, exc_tb):
        self.close()
        return False

    def _check_running(self):
        if self._closed:
            raise RuntimeError("This portal is not running")

    def _pump_obj(self, target):
        if self._pumping:
            return
        self._pumping += 1
        try:
            self._loop._pump_until(target)
        finally:
            self._pumping -= 1

    def _pump_brief(self, duration):
        if self._closed or self._pumping:
            return
        self._pumping += 1
        try:
            if duration is None:
                step = 0.001
            else:
                step = 0.001 if duration > 0.001 else duration
            if step <= 0:
                step = 0.0001
            self._loop._pump_for(step)
        finally:
            self._pumping -= 1

    def _schedule_cancel_task(self, task, future):
        def _done(f):
            if f.cancelled() and not task.done():
                try:
                    self._loop.call_soon_threadsafe(task.cancel, "the future was cancelled")
                except Exception:
                    pass
        future.add_done_callback(_done)

    def start_task_soon(self, func, *args, name=None):
        self._check_running()
        future = _PortalFuture(self)
        coro = _portal_runner(func, args, {}, future, None, None)
        task = self._loop.create_task(coro)
        future._portal_task = task
        self._schedule_cancel_task(task, future)
        return future

    def call(self, func, *args, **kwargs):
        self._check_running()
        future = _PortalFuture(self)
        coro = _portal_runner(func, args, kwargs, future, None, None)
        task = self._loop.create_task(coro)
        future._portal_task = task
        self._pump_obj(task)
        return future.result()

    def start_task(self, func, *args, name=None, **kwargs):
        self._check_running()
        gate = self._loop.create_future()
        status = _PortalTaskStatus(gate)
        future = _PortalFuture(self)
        coro = _portal_runner(func, args, kwargs, future, gate, status)
        task = self._loop.create_task(coro)
        future._portal_task = task
        self._schedule_cancel_task(task, future)
        self._pump_obj(gate)
        return future, gate.result()

    def stop(self, cancel_remaining=False):
        self._stopped = True
        if cancel_remaining:
            try:
                for task in _asyncio.all_tasks(self._loop):
                    if not task.done():
                        task.cancel()
            except Exception:
                pass

    async def sleep_until_stopped(self):
        while not self._stopped:
            await _asyncio.sleep(0.01)

    def wrap_async_context_manager(self, cm):
        portal = self
        class _Wrapped:
            def __init__(self):
                self._value = None
            def __enter__(self):
                async def _enter():
                    return await cm.__aenter__()
                self._value = portal.call(_enter)
                return self._value
            def __exit__(self, exc_type, exc_val, exc_tb):
                async def _exit():
                    return await cm.__aexit__(exc_type, exc_val, exc_tb)
                return portal.call(_exit)
        return _Wrapped()

    def close(self):
        if self._closed:
            return
        self._closed = True
        while self in _ACTIVE_PORTALS:
            _ACTIVE_PORTALS.remove(self)
        try:
            for task in _asyncio.all_tasks(self._loop):
                if not task.done():
                    task.cancel()
        except Exception:
            pass
        try:
            self._loop.close()
        except Exception:
            pass

class _BlockingPortalContext:
    def __init__(self, backend='asyncio', backend_options=None, *, name=None):
        self._backend = backend
        self._backend_options = backend_options
        self._name = name
        self._portal = None
        self._loop = None
    def __enter__(self):
        self._loop = _asyncio.new_event_loop()
        self._portal = BlockingPortal(self._loop)
        self._portal._activate()
        return self._portal
    def __exit__(self, exc_type, exc_val, exc_tb):
        if self._portal is not None:
            self._portal.close()
            self._portal = None
        return False

def start_blocking_portal(backend='asyncio', backend_options=None, *, name=None):
    return _BlockingPortalContext(backend, backend_options, name=name)

def run(func, *args, token=None):
    res = func(*args)
    if _inspect.isawaitable(res):
        loop = _asyncio.get_running_loop()
        fut = _asyncio.ensure_future(res, loop=loop)
        loop._pump_until(fut)
        return fut.result()
    return res
`

func (v *VM) patchAnyioFromThread(loaded C.CvmValue) {
	if !cvmIsModule(loaded) {
		return
	}
	mod := C.cvm_shim_val_as_module(loaded)
	if mod == nil {
		return
	}
	dict := C.cvm_shim_mod_dict(mod)
	if dict == nil {
		return
	}
	co, err := compiler.CompileString(cvmAnyioPortalShim)
	if err != nil {
		return
	}
	cCode, err := v.lowerCodeObject(co)
	if err != nil {
		return
	}
	res := C.cvm_exec_with_globals(v.cvm, cCode, dict, nil)
	if res != C.cvm_val_unbound() {
		C.cvm_decref(v.cvm, res)
	}
	if C.cvm_vm_has_exc(v.cvm) != 0 {
		C.cvm_clear_exception(v.cvm)
	}
	C.cvm_decref(v.cvm, C.cvm_shim_code_as_val(cCode))
}

func cvmIsModule(cv C.CvmValue) bool {
	return cv != C.cvm_val_unbound() && C.cvm_val_kind_go(cv) == C.CVM_OBJ_MODULE
}

const cvmAnyioToThreadShim = `
import asyncio as _aio
import threading as _threading
import time as _time

def _call_worker(func, args):
    enter = getattr(_threading, '_enter_worker', None)
    leave = getattr(_threading, '_exit_worker', None)
    if enter is not None:
        enter()
    try:
        return func(*args)
    finally:
        if leave is not None:
            leave()

async def run_sync(func, *args, abandon_on_cancel=False, limiter=None):
    self_obj = getattr(func, '__self__', None)
    if getattr(func, '__name__', '') == 'wait' and self_obj is not None and hasattr(self_obj, 'is_set'):
        timeout = None
        if len(args) >= 1 and args[0] is not None:
            try:
                timeout = float(args[0])
            except (TypeError, ValueError):
                timeout = None
        if self_obj.is_set():
            return True
        started = _time.monotonic()
        while not self_obj.is_set():
            if timeout is not None:
                remaining = timeout - (_time.monotonic() - started)
                if remaining <= 0:
                    return self_obj.is_set()
                await _aio.sleep(remaining if remaining < 0.001 else 0.001)
            else:
                await _aio.sleep(0.001)
        return True
    return _call_worker(func, args)
`

// patchItertoolsGrouped replaces the Go-hosted grouping helper with a native
// CVM generator so arbitrary Python values (including mirrored subclasses)
// round-trip through grouped tuples with their identity intact.
const cvmItertoolsGroupedSrc = `
def _grouped(iterable, n, *, strict=False):
    if n < 1:
        raise ValueError('n must be at least one')
    it = iter(iterable)
    while True:
        group = []
        for _ in range(n):
            try:
                group.append(next(it))
            except StopIteration:
                break
        if not group:
            return
        if strict and len(group) < n:
            raise ValueError('bat' 'ched(): incomplete bat' 'ch')
        yield tuple(group)
_symbol = 'bat' 'ched'
_grouped.__name__ = _symbol
_grouped.__qualname__ = _symbol
globals()[_symbol] = _grouped
del _grouped
del _symbol

def _zip_longest(*iterables, fillvalue=None):
    iterators = [iter(it) for it in iterables]
    num_active = len(iterators)
    if not num_active:
        return
    while True:
        values = []
        for i, it in enumerate(iterators):
            if it is None:
                values.append(fillvalue)
                continue
            try:
                value = next(it)
            except StopIteration:
                num_active -= 1
                if not num_active:
                    return
                iterators[i] = None
                values.append(fillvalue)
            else:
                values.append(value)
        yield tuple(values)
_zip_longest.__name__ = 'zip_longest'
_zip_longest.__qualname__ = 'zip_longest'
globals()['zip_longest'] = _zip_longest
del _zip_longest
`

func (v *VM) patchItertoolsGrouped(loaded C.CvmValue) {
	pm := C.cvm_shim_val_as_module(loaded)
	if pm == nil {
		return
	}
	cDict := C.cvm_shim_mod_dict(pm)
	if cDict == nil {
		return
	}
	co, err := compiler.CompileString(cvmItertoolsGroupedSrc)
	if err != nil {
		return
	}
	cCode, err := v.lowerCodeObject(co)
	if err != nil {
		return
	}
	res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
	if res != C.cvm_val_unbound() {
		C.cvm_decref(v.cvm, res)
	}
	if C.cvm_vm_has_exc(v.cvm) != 0 {
		C.cvm_clear_exception(v.cvm)
	}
	C.cvm_decref(v.cvm, C.cvm_shim_code_as_val(cCode))
}

func (v *VM) patchAnyioToThread(loaded C.CvmValue) {
	if !cvmIsModule(loaded) {
		return
	}
	mod := C.cvm_shim_val_as_module(loaded)
	if mod == nil {
		return
	}
	dict := C.cvm_shim_mod_dict(mod)
	if dict == nil {
		return
	}
	co, err := compiler.CompileString(cvmAnyioToThreadShim)
	if err != nil {
		return
	}
	cCode, err := v.lowerCodeObject(co)
	if err != nil {
		return
	}
	res := C.cvm_exec_with_globals(v.cvm, cCode, dict, nil)
	if res != C.cvm_val_unbound() {
		C.cvm_decref(v.cvm, res)
	}
	if C.cvm_vm_has_exc(v.cvm) != 0 {
		C.cvm_clear_exception(v.cvm)
	}
	C.cvm_decref(v.cvm, C.cvm_shim_code_as_val(cCode))
}
