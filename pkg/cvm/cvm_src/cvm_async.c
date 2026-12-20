//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

CvmGenerator *cvm_coro_new(CvmVM *vm, CvmFunc *fn, const CvmValue *bound_locals,
                           CvmValue *cells, uint16_t num_cells, bool is_async_gen) {
    CvmGenerator *g = cvm_gen_new(vm, fn, bound_locals, cells, num_cells);
    g->hdr.kind = is_async_gen ? (uint8_t)CVM_OBJ_ASYNC_GEN : (uint8_t)CVM_OBJ_COROUTINE;
    return g;
}

CvmValue cvm_asyncgen_step_new(CvmVM *vm, CvmGenerator *gen, CvmValue send_val,
                               bool is_throw, CvmValue throw_exc, bool close_mode) {
    uint8_t cls = 0;
    size_t total = sizeof(CvmGCHead) + sizeof(CvmAsyncGenStep);
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmAsyncGenStep *st = (CvmAsyncGenStep *)cvm_gc_to_obj(gc);
    memset(st, 0, sizeof(*st));
    cvm_hdr_init(&st->hdr, CVM_OBJ_ASYNCGEN_STEP, 0, cls, 0);
    st->gen = gen;
    if (gen != NULL) cvm_incref(cvm_from_obj(gen));
    st->send_val = CVM_NONE;
    if (send_val != CVM_UNBOUND) {
        st->send_val = send_val;
        cvm_incref(send_val);
    }
    st->throw_exc = CVM_UNBOUND;
    if (throw_exc != CVM_UNBOUND) {
        st->throw_exc = throw_exc;
        cvm_incref(throw_exc);
    }
    st->is_throw = is_throw ? 1U : 0U;
    st->begun = 0;
    st->close_mode = close_mode ? 1U : 0U;
    cvm_gc_track(vm, &st->hdr);
    return cvm_from_obj(st);
}

void cvm_asyncgen_step_clear(CvmVM *vm, CvmAsyncGenStep *st) {
    CvmGenerator *gen = st->gen;
    st->gen = NULL;
    CvmValue sv = st->send_val;
    st->send_val = CVM_UNBOUND;
    CvmValue te = st->throw_exc;
    st->throw_exc = CVM_UNBOUND;
    if (gen != NULL) cvm_decref(vm, cvm_from_obj(gen));
    if (sv != CVM_UNBOUND) cvm_decref(vm, sv);
    if (te != CVM_UNBOUND) cvm_decref(vm, te);
}

static CvmValue coro_m_await(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_COROUTINE) {
        cvm_set_exception(vm, "TypeError", "__await__() takes no arguments");
        return CVM_UNBOUND;
    }
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue agen_m_aiter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_ASYNC_GEN) {
        cvm_set_exception(vm, "TypeError", "__aiter__() takes no arguments");
        return CVM_UNBOUND;
    }
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue agen_m_asend(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || argc > 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_ASYNC_GEN) {
        cvm_set_exception(vm, "TypeError", "asend() takes 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue sv = (argc >= 2) ? args[1] : CVM_NONE;
    return cvm_asyncgen_step_new(vm, (CvmGenerator *)cvm_as_obj(args[0]), sv, false, CVM_UNBOUND, false);
}

static CvmValue agen_m_anext(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_ASYNC_GEN) {
        cvm_set_exception(vm, "TypeError", "__anext__() takes no arguments");
        return CVM_UNBOUND;
    }
    return cvm_asyncgen_step_new(vm, (CvmGenerator *)cvm_as_obj(args[0]), CVM_NONE, false, CVM_UNBOUND, false);
}

static CvmValue agen_m_athrow(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || argc > 4 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_ASYNC_GEN) {
        cvm_set_exception(vm, "TypeError", "athrow() expected 1 to 3 arguments");
        return CVM_UNBOUND;
    }
    CvmValue exc_obj = args[1];
    bool owned = false;
    if (cvm_is_obj(exc_obj) && cvm_as_obj(exc_obj)->kind == CVM_OBJ_TYPE) {
        CvmType *tp = (CvmType *)cvm_as_obj(exc_obj);
        if (argc >= 3 && args[2] != CVM_NONE) {
            exc_obj = cvm_type_call(vm, tp, &args[2], 1, NULL);
        } else {
            exc_obj = cvm_type_call(vm, tp, NULL, 0, NULL);
        }
        if (exc_obj == CVM_UNBOUND) return CVM_UNBOUND;
        owned = true;
    }
    CvmValue st = cvm_asyncgen_step_new(vm, (CvmGenerator *)cvm_as_obj(args[0]), CVM_NONE, true, exc_obj, false);
    if (owned) cvm_decref(vm, exc_obj);
    return st;
}

static CvmValue agen_m_aclose(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_ASYNC_GEN) {
        cvm_set_exception(vm, "TypeError", "aclose() takes no arguments");
        return CVM_UNBOUND;
    }
    CvmException *gexit = cvm_exception_new(vm, vm->type_generator_exit, NULL);
    CvmValue st = cvm_asyncgen_step_new(vm, (CvmGenerator *)cvm_as_obj(args[0]), CVM_NONE,
                                        true, cvm_from_obj(gexit), true);
    cvm_decref(vm, cvm_from_obj(gexit));
    return st;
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

/* Step one or more awaiting coroutines on a driver-owned stack. The stack
 * entries are owned coroutine references; send_val/throw_exc are borrowed.
 * Return: 0 = blocked on a Go awaitable (out owned), 1 = done (out owned),
 *         2 = uncaught exception (out owned), 3 = stack full (out child owned),
 *         4 = unexpected non-coroutine/non-Go yield (out owned). */
static void set_step_err(CvmVM *vm, CvmValue *out, CvmValue exc,
                         char *err_type, uint32_t err_type_cap,
                         char *err_msg, uint32_t err_msg_cap) {
    if (err_type != NULL && err_type_cap > 0) {
        const char *src = vm->exc_type[0] ? vm->exc_type : "RuntimeError";
        size_t n = strlen(src);
        if (n >= err_type_cap) n = err_type_cap - 1;
        memcpy(err_type, src, n);
        err_type[n] = '\0';
    }
    if (err_msg != NULL && err_msg_cap > 0) {
        const char *src = vm->exc_msg;
        size_t n = strlen(src);
        if (n >= err_msg_cap) n = err_msg_cap - 1;
        memcpy(err_msg, src, n);
        err_msg[n] = '\0';
    }
    *out = exc;
    vm->exc_pending = false;
    vm->exc_type[0] = '\0';
    vm->exc_msg[0] = '\0';
}

static CvmValue make_cvm_exc_msg(CvmVM *vm, CvmType *tp, const char *msg) {
    CvmTuple *args = cvm_tuple_new(vm, msg != NULL && msg[0] ? 1U : 0U);
    if (msg != NULL && msg[0]) {
        args->items[0] = cvm_string_new(vm, msg, (uint32_t)strlen(msg));
    }
    CvmException *e = cvm_exception_new(vm, tp, args);
    cvm_decref(vm, cvm_from_obj(args));
    return cvm_from_obj(e);
}

int cvm_coro_step_stack(CvmVM *vm, CvmValue *stack, uint32_t *lenp, uint32_t cap,
                        CvmValue send_val, int is_throw, CvmValue throw_exc,
                        CvmValue *out, char *err_type, uint32_t err_type_cap,
                        char *err_msg, uint32_t err_msg_cap) {
    if (err_type != NULL && err_type_cap > 0) err_type[0] = '\0';
    if (err_msg != NULL && err_msg_cap > 0) err_msg[0] = '\0';
    uint32_t len = *lenp;
    if (len == 0) {
        *out = CVM_NONE;
        return 1;
    }
    CvmValue pending_send = send_val;
    bool pending_send_owned = false;
    CvmValue pending_throw = throw_exc;
    bool pending_throw_owned = false;
    bool use_throw = (is_throw != 0);

    while (len > 0) {
        CvmValue cur = stack[len - 1];
        bool cur_is_obj = cvm_is_obj(cur);
        uint8_t cur_kind = cur_is_obj ? cvm_as_obj(cur)->kind : 0;

        if (cur_kind == CVM_OBJ_ASYNCGEN_STEP) {
            CvmAsyncGenStep *st = (CvmAsyncGenStep *)cvm_as_obj(cur);
            CvmGenerator *gen = st->gen;
            bool first = (st->begun == 0);
            CvmValue s = first ? st->send_val : (use_throw ? CVM_NONE : pending_send);
            bool in_throw = first ? (st->is_throw != 0) : use_throw;
            CvmValue te = first ? st->throw_exc : (use_throw ? pending_throw : CVM_UNBOUND);

            if (first && st->close_mode) {
                if (gen == NULL || gen->state == CVM_GEN_CLOSED) {
                    st->begun = 1;
                    len--;
                    stack[len] = CVM_UNBOUND;
                    cvm_decref(vm, cur);
                    *lenp = len;
                    pending_send = CVM_NONE;
                    pending_send_owned = false;
                    if (len == 0) { *out = CVM_NONE; return 1; }
                    continue;
                }
                if (gen->state == CVM_GEN_CREATED) {
                    cvm_gen_close(vm, gen);
                    st->begun = 1;
                    len--;
                    stack[len] = CVM_UNBOUND;
                    cvm_decref(vm, cur);
                    *lenp = len;
                    pending_send = CVM_NONE;
                    pending_send_owned = false;
                    if (len == 0) { *out = CVM_NONE; return 1; }
                    continue;
                }
                if (gen->state == CVM_GEN_RUNNING) {
                    CvmValue exc = make_cvm_exc_msg(vm, vm->type_runtime_error, "async generator already running");
                    cvm_decref(vm, cur);
                    len--;
                    stack[len] = CVM_UNBOUND;
                    *lenp = len;
                    if (len == 0) { set_step_err(vm, out, exc, err_type, err_type_cap, err_msg, err_msg_cap); return 2; }
                    pending_throw = exc;
                    pending_throw_owned = true;
                    use_throw = true;
                    continue;
                }
                in_throw = true;
                te = st->throw_exc;
                s = CVM_NONE;
            }
            st->begun = 1;
            bool exhausted = false;
            CvmValue ret = cvm_gen_resume_dispatch(vm, gen, s, in_throw, in_throw ? te : CVM_NONE, &exhausted);
            if (pending_send_owned) {
                cvm_decref(vm, pending_send);
                pending_send = CVM_NONE;
                pending_send_owned = false;
            }
            if (pending_throw_owned) {
                cvm_decref(vm, pending_throw);
                pending_throw = CVM_UNBOUND;
                pending_throw_owned = false;
            }
            use_throw = false;

            if (vm->exc_pending) {
                bool close_ok = st->close_mode &&
                    (strcmp(vm->exc_type, "GeneratorExit") == 0 ||
                     strcmp(vm->exc_type, "StopAsyncIteration") == 0 ||
                     (vm->exc_val != CVM_UNBOUND &&
                      cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_generator_exit))));
                if (close_ok) {
                    cvm_clear_exception(vm);
                    exhausted = true;
                } else {
                    CvmValue exc = vm->exc_val;
                    if (exc == CVM_UNBOUND) {
                        CvmType *tp = cvm_exc_type_by_name(vm, vm->exc_type);
                        CvmException *e = cvm_exception_from_cstr(vm, tp, vm->exc_msg);
                        exc = cvm_from_obj(e);
                    } else {
                        vm->exc_val = CVM_UNBOUND;
                    }
                    len--;
                    stack[len] = CVM_UNBOUND;
                    cvm_decref(vm, cur);
                    *lenp = len;
                    if (len == 0) {
                        set_step_err(vm, out, exc, err_type, err_type_cap, err_msg, err_msg_cap);
                        return 2;
                    }
                    pending_throw = exc;
                    pending_throw_owned = true;
                    use_throw = true;
                    continue;
                }
            }

            if (exhausted) {
                CvmValue rv;
                if (cvm_gen_take_return(gen, &rv)) cvm_decref(vm, rv);
                if (st->close_mode) {
                    len--;
                    stack[len] = CVM_UNBOUND;
                    cvm_decref(vm, cur);
                    *lenp = len;
                    pending_send = CVM_NONE;
                    pending_send_owned = false;
                    if (len == 0) { *out = CVM_NONE; return 1; }
                    continue;
                }
                CvmException *se = cvm_exception_new(vm, vm->type_stop_async_iteration, NULL);
                CvmValue exc = cvm_from_obj(se);
                len--;
                stack[len] = CVM_UNBOUND;
                cvm_decref(vm, cur);
                *lenp = len;
                if (len == 0) {
                    if (err_type && err_type_cap) snprintf(err_type, err_type_cap, "StopAsyncIteration");
                    if (err_msg && err_msg_cap) err_msg[0] = '\0';
                    *out = exc;
                    return 2;
                }
                pending_throw = exc;
                pending_throw_owned = true;
                use_throw = true;
                continue;
            }

            if (gen->suspend_await) {
                if (ret == CVM_UNBOUND) {
                    CvmValue exc = make_cvm_exc_msg(vm, vm->type_runtime_error, "async generator await failed");
                    len--;
                    stack[len] = CVM_UNBOUND;
                    cvm_decref(vm, cur);
                    *lenp = len;
                    if (len == 0) { set_step_err(vm, out, exc, err_type, err_type_cap, err_msg, err_msg_cap); return 2; }
                    pending_throw = exc;
                    pending_throw_owned = true;
                    use_throw = true;
                    continue;
                }
                if (cvm_is_obj(ret)) {
                    uint8_t rk = cvm_as_obj(ret)->kind;
                    if (rk == CVM_OBJ_COROUTINE || rk == CVM_OBJ_ASYNCGEN_STEP) {
                        if (len >= cap) {
                            *lenp = len;
                            *out = ret;
                            return 3;
                        }
                        stack[len++] = ret;
                        *lenp = len;
                        pending_send = CVM_NONE;
                        pending_send_owned = false;
                        continue;
                    }
                    if (rk == CVM_OBJ_GO_PROXY) {
                        *lenp = len;
                        *out = ret;
                        return 0;
                    }
                }
                cvm_decref(vm, ret);
                CvmValue exc = make_cvm_exc_msg(vm, vm->type_type_error, "object is not awaitable");
                len--;
                stack[len] = CVM_UNBOUND;
                cvm_decref(vm, cur);
                *lenp = len;
                if (len == 0) { set_step_err(vm, out, exc, err_type, err_type_cap, err_msg, err_msg_cap); return 2; }
                pending_throw = exc;
                pending_throw_owned = true;
                use_throw = true;
                continue;
            }

            /* Normal yield from async generator: complete the step with value
             * (or raise RuntimeError during aclose if the generator yielded). */
            if (st->close_mode) {
                if (ret != CVM_UNBOUND) cvm_decref(vm, ret);
                CvmValue exc = make_cvm_exc_msg(vm, vm->type_runtime_error, "async generator ignored GeneratorExit");
                len--;
                stack[len] = CVM_UNBOUND;
                cvm_decref(vm, cur);
                *lenp = len;
                if (len == 0) { set_step_err(vm, out, exc, err_type, err_type_cap, err_msg, err_msg_cap); return 2; }
                pending_throw = exc;
                pending_throw_owned = true;
                use_throw = true;
                continue;
            }
            len--;
            stack[len] = CVM_UNBOUND;
            cvm_decref(vm, cur);
            *lenp = len;
            if (len == 0) {
                *out = ret;
                return 1;
            }
            pending_send = ret;
            pending_send_owned = (ret != CVM_UNBOUND);
            continue;
        }

        CvmGenerator *gen = (CvmGenerator *)cvm_as_obj(cur);
        CvmValue s = use_throw ? CVM_NONE : pending_send;
        CvmValue te = use_throw ? pending_throw : CVM_UNBOUND;
        CvmValue outv = CVM_UNBOUND;
        bool exhausted = false;
        CvmValue yielded = cvm_gen_resume_dispatch(vm, gen, s, use_throw,
                                                   use_throw ? te : CVM_NONE, &exhausted);
        if (pending_send_owned) {
            cvm_decref(vm, pending_send);
            pending_send = CVM_NONE;
            pending_send_owned = false;
        }
        if (pending_throw_owned) {
            cvm_decref(vm, pending_throw);
            pending_throw = CVM_UNBOUND;
            pending_throw_owned = false;
        }
        use_throw = false;

        if (vm->exc_pending) {
            CvmValue exc = vm->exc_val;
            if (exc == CVM_UNBOUND) {
                CvmType *tp = cvm_exc_type_by_name(vm, vm->exc_type);
                CvmException *e = cvm_exception_from_cstr(vm, tp, vm->exc_msg);
                exc = cvm_from_obj(e);
            } else {
                vm->exc_val = CVM_UNBOUND;
            }
            if (len == 1 && err_type != NULL) {
                if (err_type_cap > 0) {
                    size_t n = strlen(vm->exc_type);
                    if (n >= err_type_cap) n = err_type_cap - 1;
                    memcpy(err_type, vm->exc_type, n);
                    err_type[n] = '\0';
                }
                if (err_msg != NULL && err_msg_cap > 0) {
                    size_t n = strlen(vm->exc_msg);
                    if (n >= err_msg_cap) n = err_msg_cap - 1;
                    memcpy(err_msg, vm->exc_msg, n);
                    err_msg[n] = '\0';
                }
            }
            vm->exc_pending = false;
            vm->exc_type[0] = '\0';
            vm->exc_msg[0] = '\0';
            len--;
            stack[len] = CVM_UNBOUND;
            cvm_decref(vm, cur);
            *lenp = len;
            if (len == 0) {
                *out = exc;
                return 2;
            }
            pending_throw = exc;
            pending_throw_owned = true;
            use_throw = true;
            continue;
        }

        if (exhausted) {
            CvmValue rv = CVM_NONE;
            if (cvm_gen_take_return(gen, &rv)) {
                outv = rv;
            } else {
                outv = CVM_NONE;
            }
            len--;
            stack[len] = CVM_UNBOUND;
            cvm_decref(vm, cur);
            *lenp = len;
            if (len == 0) {
                *out = outv;
                return 1;
            }
            pending_send = outv;
            pending_send_owned = true;
            continue;
        }

        if (yielded == CVM_UNBOUND) {
            outv = CVM_NONE;
            len--;
            stack[len] = CVM_UNBOUND;
            cvm_decref(vm, cur);
            *lenp = len;
            if (len == 0) {
                *out = outv;
                return 1;
            }
            pending_send = outv;
            pending_send_owned = true;
            continue;
        }

        outv = yielded;
        if (cvm_is_obj(outv) &&
            (cvm_as_obj(outv)->kind == CVM_OBJ_COROUTINE ||
             cvm_as_obj(outv)->kind == CVM_OBJ_ASYNCGEN_STEP)) {
            if (len >= cap) {
                *lenp = len;
                *out = outv;
                return 3;
            }
            stack[len++] = outv;
            *lenp = len;
            pending_send = CVM_NONE;
            continue;
        }
        if (cvm_is_obj(outv) && cvm_as_obj(outv)->kind == CVM_OBJ_GO_PROXY) {
            *lenp = len;
            *out = outv;
            return 0;
        }
        *lenp = len;
        *out = outv;
        return 4;
    }
    *out = CVM_NONE;
    return 1;
}

/* Fast C-native coroutine driver for synchronous callers (asyncio.run fast
 * path). Nested CVM-coroutine awaits are handled on a local C stack; Go
 * awaitable yields are resolved through the proxy's result method. */
CvmValue cvm_coro_run_sync(CvmVM *vm, CvmGenerator *coro) {
    uint32_t cap = 256;
    CvmValue *stack = (CvmValue *)malloc((size_t)cap * sizeof(CvmValue));
    if (!stack) abort();
    for (uint32_t i = 0; i < cap; i++) stack[i] = CVM_UNBOUND;
    cvm_incref(cvm_from_obj(coro));
    stack[0] = cvm_from_obj(coro);
    uint32_t len = 1;
    CvmValue send_val = CVM_NONE;
    bool send_owned = false;
    for (;;) {
        CvmValue outv = CVM_UNBOUND;
        char et[64], em[256];
        int st = cvm_coro_step_stack(vm, stack, &len, cap, send_val, 0, CVM_UNBOUND,
                                     &outv, et, sizeof(et), em, sizeof(em));
        if (send_owned) {
            cvm_decref(vm, send_val);
            send_val = CVM_NONE;
            send_owned = false;
        }
        if (st == 1) {
            free(stack);
            return outv;
        }
        if (st == 2) {
            free(stack);
            vm->exc_pending = true;
            if (outv != CVM_UNBOUND) {
                vm->exc_val = outv;
            } else if (vm->exc_val == CVM_UNBOUND) {
                CvmType *tp = cvm_exc_type_by_name(vm, et[0] ? et : "RuntimeError");
                CvmException *e = cvm_exception_from_cstr(vm, tp, em);
                vm->exc_val = cvm_from_obj(e);
            }
            snprintf(vm->exc_type, sizeof(vm->exc_type), "%s", et[0] ? et : "RuntimeError");
            snprintf(vm->exc_msg, sizeof(vm->exc_msg), "%s", em);
            return CVM_UNBOUND;
        }
        if (st == 3) {
            uint32_t newcap = cap * 2;
            CvmValue *ns = (CvmValue *)realloc(stack, (size_t)newcap * sizeof(CvmValue));
            if (!ns) abort();
            stack = ns;
            for (uint32_t i = cap; i < newcap; i++) stack[i] = CVM_UNBOUND;
            cap = newcap;
            if (len >= cap) abort();
            stack[len++] = outv;
            send_val = CVM_NONE;
            send_owned = false;
            continue;
        }
        if (st == 0) {
            CvmValue k_res = cvm_string_new(vm, "result", 6);
            CvmValue res_fn = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(outv), k_res);
            cvm_decref(vm, k_res);
            cvm_decref(vm, outv);
            if (res_fn != CVM_UNBOUND) {
                CvmValue r = cvm_call_value(vm, res_fn, NULL, 0, NULL);
                cvm_decref(vm, res_fn);
                if (vm->exc_pending) {
                    free(stack);
                    return CVM_UNBOUND;
                }
                send_val = r;
                send_owned = true;
                continue;
            }
            cvm_clear_exception(vm);
            cvm_set_exception(vm, "TypeError", "object is not awaitable");
            free(stack);
            return CVM_UNBOUND;
        }
        /* Unexpected yielded object: surface as TypeError. */
        cvm_decref(vm, outv);
        cvm_set_exception(vm, "TypeError", "object is not awaitable");
        free(stack);
        return CVM_UNBOUND;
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
    reg_async_meth(vm, vm->type_coroutine, "__await__", coro_m_await);
    reg_async_meth(vm, vm->type_coroutine, "send", coro_m_send);
    reg_async_meth(vm, vm->type_coroutine, "throw", coro_m_throw);
    reg_async_meth(vm, vm->type_coroutine, "close", coro_m_close);
    if (vm->type_async_gen != NULL) {
        reg_async_meth(vm, vm->type_async_gen, "__aiter__", agen_m_aiter);
        reg_async_meth(vm, vm->type_async_gen, "__anext__", agen_m_anext);
        reg_async_meth(vm, vm->type_async_gen, "asend", agen_m_asend);
        reg_async_meth(vm, vm->type_async_gen, "athrow", agen_m_athrow);
        reg_async_meth(vm, vm->type_async_gen, "aclose", agen_m_aclose);
    }
}
