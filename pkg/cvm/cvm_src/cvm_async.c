//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdlib.h>
#include <string.h>

CvmGenerator *cvm_coro_new(CvmVM *vm, CvmFunc *fn, const CvmValue *bound_locals,
                           CvmValue *cells, uint16_t num_cells, bool is_async_gen) {
    CvmGenerator *g = cvm_gen_new(vm, fn, bound_locals, cells, num_cells);
    g->hdr.kind = is_async_gen ? (uint8_t)CVM_OBJ_ASYNC_GEN : (uint8_t)CVM_OBJ_COROUTINE;
    return g;
}

static CvmValue coro_m_send(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_COROUTINE) {
        cvm_set_exception(vm, "TypeError", "coroutine.send() expects 1 argument");
        return CVM_UNBOUND;
    }
    bool exhausted = false;
    CvmValue r = cvm_gen_send(vm, (CvmGenerator *)cvm_as_obj(args[0]), args[1], &exhausted);
    if (exhausted && !vm->exc_pending) {
        CvmValue rv;
        if (cvm_gen_take_return((CvmGenerator *)cvm_as_obj(args[0]), &rv)) {
            cvm_raise_stop_iteration(vm, rv);
            cvm_decref(vm, rv);
        } else {
            cvm_raise_stop_iteration(vm, CVM_NONE);
        }
        return CVM_UNBOUND;
    }
    return r;
}

static CvmValue coro_m_throw(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_COROUTINE) {
        cvm_set_exception(vm, "TypeError", "coroutine.throw() expects at least 1 argument");
        return CVM_UNBOUND;
    }
    bool exhausted = false;
    CvmValue r = cvm_gen_throw(vm, (CvmGenerator *)cvm_as_obj(args[0]), args[1], &exhausted);
    if (exhausted && !vm->exc_pending) {
        CvmValue rv;
        if (cvm_gen_take_return((CvmGenerator *)cvm_as_obj(args[0]), &rv)) {
            cvm_raise_stop_iteration(vm, rv);
            cvm_decref(vm, rv);
        } else {
            cvm_raise_stop_iteration(vm, CVM_NONE);
        }
        return CVM_UNBOUND;
    }
    return r;
}

static CvmValue coro_m_close(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_COROUTINE) {
        cvm_set_exception(vm, "TypeError", "coroutine.close() expects no arguments");
        return CVM_UNBOUND;
    }
    if (!cvm_gen_close(vm, (CvmGenerator *)cvm_as_obj(args[0]))) {
        return CVM_UNBOUND;
    }
    return CVM_NONE;
}

/* Fast C-native coroutine driver: runs CVM-to-CVM coroutine chains with 0 CGO crossings.
 * If a coroutine yields a Go awaitable (Future/Task), delegates that single awaitable
 * to the Go event loop via proxy. */
CvmValue cvm_coro_run_sync(CvmVM *vm, CvmGenerator *coro) {
    CvmValue send_val = CVM_NONE;
    for (;;) {
        bool coro_exhausted = false;
        CvmValue yielded = cvm_gen_resume_dispatch(vm, coro, send_val, false, CVM_NONE, &coro_exhausted);
        cvm_decref(vm, send_val);
        send_val = CVM_NONE;
        if (coro_exhausted) {
            /* Zero-StopIteration channel: coroutine return value direct. */
            CvmValue rv;
            if (cvm_gen_take_return(coro, &rv)) return rv;
            return CVM_NONE;
        }

        if (vm->exc_pending) {
            if (vm->exc_val != CVM_UNBOUND && cvm_is_obj(vm->exc_val) &&
                cvm_as_obj(vm->exc_val)->kind == CVM_OBJ_EXC) {
                CvmException *exc = (CvmException *)cvm_as_obj(vm->exc_val);
                if (exc->exc_type != NULL &&
                    cvm_type_is_subclass(exc->exc_type, vm->type_stop_iteration)) {
                    CvmValue ret = exc->stop_val;
                    if (ret == CVM_UNBOUND) ret = CVM_NONE;
                    cvm_incref(ret);
                    cvm_clear_exception(vm);
                    return ret;
                }
            }
            return CVM_UNBOUND;
        }
        if (yielded == CVM_UNBOUND) {
            return CVM_NONE;
        }
        /* If a Go awaitable (e.g., Future/Task) was yielded, resolve it via Go asyncio loop. */
        if (cvm_is_obj(yielded) && cvm_as_obj(yielded)->kind == CVM_OBJ_GO_PROXY) {
            CvmValue k_res = cvm_string_new(vm, "result", 6);
            CvmValue res_fn = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(yielded), k_res);
            cvm_decref(vm, k_res);
            if (res_fn != CVM_UNBOUND) {
                CvmValue r = cvm_call_value(vm, res_fn, NULL, 0, NULL);
                cvm_decref(vm, res_fn);
                cvm_decref(vm, yielded);
                if (vm->exc_pending) return CVM_UNBOUND;
                send_val = r;
                continue;
            }
            cvm_clear_exception(vm);
        }
        send_val = yielded;
    }
}

static void reg_async_meth(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, tp);
    cvm_dict_set(vm, tp->dict, nv, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, nv);
}

void cvm_async_register_methods(CvmVM *vm) {
    reg_async_meth(vm, vm->type_coroutine, "send", coro_m_send);
    reg_async_meth(vm, vm->type_coroutine, "throw", coro_m_throw);
    reg_async_meth(vm, vm->type_coroutine, "close", coro_m_close);
}
