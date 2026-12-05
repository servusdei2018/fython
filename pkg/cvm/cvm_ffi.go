//go:build cvm && cgo

package cvm

/*
#cgo CFLAGS: -std=c23 -O3 -Wall -Wextra -Werror

#include <stdlib.h>
#include "cvm_vm.h"

extern int cvmInvokeGoHandle(uint64_t vm_id, uint64_t handle_id,
                             CvmValue *args, uint32_t argc, CvmValue *out_res);

static inline int cvm_go_invoke_bridge(uint64_t vm_id, uint64_t handle_id,
                                       const CvmValue *args, uint32_t argc, CvmValue *out_res) {
    return cvmInvokeGoHandle(vm_id, handle_id, (CvmValue *)args, argc, out_res);
}

static inline CvmGoInvokeFn cvm_go_invoke_fn_ptr(void) {
    return cvm_go_invoke_bridge;
}

static inline CvmValue cvm_val_none(void)      { return CVM_NONE; }
static inline CvmValue cvm_val_false(void)     { return CVM_FALSE; }
static inline CvmValue cvm_val_true(void)      { return CVM_TRUE; }

static inline int cvm_val_kind_go(CvmValue v) {
    if (cvm_is_smi(v))  return 100;
    if (cvm_is_sstr(v)) return 101;
    if (cvm_is_imm(v)) {
        if (v == CVM_NONE)     return 102;
        if (v == CVM_FALSE)    return 103;
        if (v == CVM_TRUE)     return 104;
        if (v == CVM_NOT_IMPL) return 105;
        if (v == CVM_ELLIPSIS) return 106;
        return 107;
    }
    return (int)cvm_as_obj(v)->kind;
}

static inline double cvm_float_val(CvmValue v) {
    return ((const CvmFloat *)cvm_as_obj(v))->val;
}

static inline uint32_t cvm_str_extract(CvmValue v, char *buf, uint32_t cap) {
    if (cvm_is_sstr(v)) {
        char tmp[7];
        cvm_sstr_bytes(v, tmp);
        uint32_t n = cvm_sstr_len(v);
        if (n > cap) n = cap;
        if (n > 0) memcpy(buf, tmp, n);
        return n;
    }
    const CvmString *ps = (const CvmString *)cvm_as_obj(v);
    uint32_t n = ps->len;
    if (n > cap) n = cap;
    if (n > 0) memcpy(buf, ps->data, n);
    return ps->len;
}

static inline uint32_t cvm_tuple_len(CvmValue v) {
    return (uint32_t)cvm_as_obj(v)->aux;
}

static inline CvmValue cvm_tuple_item(CvmValue v, uint32_t idx) {
    return ((const CvmTuple *)cvm_as_obj(v))->items[idx];
}

static inline uint32_t cvm_list_len(CvmValue v) {
    return ((const CvmList *)cvm_as_obj(v))->len;
}

static inline CvmValue cvm_list_item(CvmValue v, uint32_t idx) {
    return ((const CvmList *)cvm_as_obj(v))->items[idx];
}

static inline uint32_t cvm_dict_cap(CvmValue v) {
    return cvm_dict_nentries((const CvmDict *)cvm_as_obj(v));
}

static inline int cvm_dict_entry_at(CvmValue v, uint32_t idx, CvmValue *out_k, CvmValue *out_v) {
    return cvm_dict_entry_at_idx((const CvmDict *)cvm_as_obj(v), idx, out_k, out_v) ? 1 : 0;
}

static inline int cvm_bigint_extract_i64(CvmValue v, int64_t *out) {
    return cvm_bigint_to_i64((const CvmBigInt *)cvm_as_obj(v), out) ? 1 : 0;
}

static inline uint32_t cvm_bigint_limbs_len(CvmValue v) {
    return ((const CvmBigInt *)cvm_as_obj(v))->len;
}

static inline uint32_t cvm_bigint_limb_at(CvmValue v, uint32_t idx) {
    return ((const CvmBigInt *)cvm_as_obj(v))->limbs[idx];
}

static inline int cvm_bigint_is_neg(CvmValue v) {
    return ((const CvmBigInt *)cvm_as_obj(v))->hdr.aux != 0 ? 1 : 0;
}

static inline CvmValue cvm_arg_at(const CvmValue *args, uint32_t idx) {
    return args[idx];
}

static inline void cvm_set_global_c(CvmVM *vm, const char *name, uint32_t name_len, CvmValue val) {
    CvmValue k = cvm_string_new(vm, name, name_len);
    cvm_dict_set(vm, vm->globals, k, val);
    cvm_decref(vm, k);
}

static inline void cvm_set_builtin_c(CvmVM *vm, const char *name, uint32_t name_len, CvmValue val) {
    CvmValue k = cvm_string_new(vm, name, name_len);
    cvm_dict_set(vm, vm->builtins, k, val);
    cvm_decref(vm, k);
}

static inline CvmValue cvm_get_global_c(CvmVM *vm, const char *name, uint32_t name_len, int *found) {
    CvmValue k = cvm_string_new(vm, name, name_len);
    CvmValue out = CVM_UNBOUND;
    *found = cvm_dict_get(vm->globals, k, &out) ? 1 : 0;
    if (*found) {
        cvm_incref(out);
    }
    cvm_decref(vm, k);
    return out;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"math/big"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/vm"
)

// Available reports whether the C23 VM backend is compiled into this binary.
const Available = true

// GoCallable is a Go function exposed to C bytecode via CVM_OBJ_GO_PROXY.
type GoCallable func(v *VM, args []any) (any, error)

type goHandleSlot struct {
	gen  uint32
	live bool
	fn   GoCallable
	next int32
}

type cleanupArg struct {
	vm  *VM
	val C.CvmValue
}

// Handle owns a single C refcount on an exported CvmValue.
type Handle struct {
	vm       *VM
	val      C.CvmValue
	cleanup  runtime.Cleanup
	released atomic.Bool
}

// VM wraps an isolated C23 CvmVM instance and its Go-side handle table.
type VM struct {
	cvm  *C.CvmVM
	vmID uint64

	handleMu  sync.Mutex
	handles   []goHandleSlot
	freeHead  int32
	liveGoCnt int

	pendingMu       sync.Mutex
	pendingDecref   []C.CvmValue
	closed          bool
	lastLiveObjects uint64
}

var (
	vmRegMu sync.RWMutex
	vmReg   = make(map[uint64]*VM)
	nextVM  atomic.Uint64
)

// NewVM allocates and initializes a new C23 VM instance.
func NewVM() *VM {
	id := nextVM.Add(1)
	raw := (*C.CvmVM)(C.malloc(C.size_t(unsafe.Sizeof(C.CvmVM{}))))
	C.cvm_vm_init(raw, C.uint64_t(id), C.cvm_go_invoke_fn_ptr())

	v := &VM{
		cvm:      raw,
		vmID:     id,
		freeHead: -1,
	}

	vmRegMu.Lock()
	vmReg[id] = v
	vmRegMu.Unlock()
	return v
}

// Close releases all pending handles, collects cycles, destroys the C slab, and frees VM memory.
func (v *VM) Close() {
	if v == nil {
		return
	}

	v.pendingMu.Lock()
	if v.closed {
		v.pendingMu.Unlock()
		return
	}
	v.closed = true
	pending := v.pendingDecref
	v.pendingDecref = nil
	v.pendingMu.Unlock()

	for _, cv := range pending {
		C.cvm_decref(v.cvm, cv)
	}

	vmRegMu.Lock()
	delete(vmReg, v.vmID)
	vmRegMu.Unlock()

	C.cvm_vm_destroy(v.cvm)
	v.lastLiveObjects = uint64(C.cvm_live_objects(v.cvm))
	v.drainDeadGoHandles()

	C.free(unsafe.Pointer(v.cvm))
	v.cvm = nil
}

func enqueueDecref(arg cleanupArg) {
	v := arg.vm
	v.pendingMu.Lock()
	if !v.closed {
		v.pendingDecref = append(v.pendingDecref, arg.val)
	}
	v.pendingMu.Unlock()
}

func (v *VM) drainPendingDecrefs() {
	if v.cvm == nil {
		return
	}
	v.pendingMu.Lock()
	if len(v.pendingDecref) == 0 {
		v.pendingMu.Unlock()
		return
	}
	pending := v.pendingDecref
	v.pendingDecref = nil
	v.pendingMu.Unlock()

	for _, cv := range pending {
		C.cvm_decref(v.cvm, cv)
	}
}

func (v *VM) wrapOwnedHandle(cv C.CvmValue) *Handle {
	h := &Handle{
		vm:  v,
		val: cv,
	}
	h.cleanup = runtime.AddCleanup(h, enqueueDecref, cleanupArg{vm: v, val: cv})
	return h
}

// Release schedules the owned C reference to be decremented safely on the VM's owning goroutine.
func (h *Handle) Release() {
	if h == nil || !h.released.CompareAndSwap(false, true) {
		return
	}
	h.cleanup.Stop()
	enqueueDecref(cleanupArg{vm: h.vm, val: h.val})
}

// ToGo converts the handle's CvmValue to a Go value (int64, float64, bool, string, []any, map[any]any, nil).
func (h *Handle) ToGo() any {
	if h == nil || h.released.Load() {
		return nil
	}
	return cvmValToGo(h.val)
}

func (v *VM) allocGoHandle(fn GoCallable) uint64 {
	v.handleMu.Lock()
	defer v.handleMu.Unlock()

	var idx int32
	if v.freeHead >= 0 {
		idx = v.freeHead
		v.freeHead = v.handles[idx].next
		v.handles[idx].gen++
		if v.handles[idx].gen == 0 {
			v.handles[idx].gen = 1
		}
		v.handles[idx].live = true
		v.handles[idx].fn = fn
		v.handles[idx].next = -1
	} else {
		idx = int32(len(v.handles))
		v.handles = append(v.handles, goHandleSlot{
			gen:  1,
			live: true,
			fn:   fn,
			next: -1,
		})
	}
	v.liveGoCnt++
	return (uint64(v.handles[idx].gen) << 32) | uint64(uint32(idx))
}

func (v *VM) lookupGoHandle(handleID uint64) (GoCallable, bool) {
	idx := uint32(handleID)
	gen := uint32(handleID >> 32)
	v.handleMu.Lock()
	defer v.handleMu.Unlock()
	if int(idx) >= len(v.handles) {
		return nil, false
	}
	slot := &v.handles[idx]
	if !slot.live || slot.gen != gen {
		return nil, false
	}
	return slot.fn, true
}

func (v *VM) releaseGoHandle(handleID uint64) {
	idx := uint32(handleID)
	gen := uint32(handleID >> 32)
	v.handleMu.Lock()
	defer v.handleMu.Unlock()
	if int(idx) >= len(v.handles) {
		return
	}
	slot := &v.handles[idx]
	if !slot.live || slot.gen != gen {
		return
	}
	slot.live = false
	slot.fn = nil
	slot.next = v.freeHead
	v.freeHead = int32(idx)
	v.liveGoCnt--
}

func (v *VM) drainDeadGoHandles() {
	if v.cvm == nil {
		return
	}
	var buf [64]C.uint64_t
	for {
		n := C.cvm_drain_dead_go_handles(v.cvm, &buf[0], 64)
		if n == 0 {
			return
		}
		for i := range n {
			v.releaseGoHandle(uint64(buf[i]))
		}
	}
}

// LiveGoHandles returns the number of active Go handles in the FFI table.
func (v *VM) LiveGoHandles() int {
	v.drainPendingDecrefs()
	v.drainDeadGoHandles()
	v.handleMu.Lock()
	defer v.handleMu.Unlock()
	return v.liveGoCnt
}

// RegisterBuiltin registers a Go callable in the VM's builtins dict via CVM_OBJ_GO_PROXY.
func (v *VM) RegisterBuiltin(name string, fn GoCallable) {
	v.drainPendingDecrefs()
	hid := v.allocGoHandle(fn)
	proxy := C.cvm_go_proxy_new(v.cvm, C.uint64_t(hid), 0)
	cname := C.CString(name)
	C.cvm_set_builtin_c(v.cvm, cname, C.uint32_t(len(name)), proxy)
	C.free(unsafe.Pointer(cname))
	C.cvm_decref(v.cvm, proxy)
}

// SetGlobal stores a Go value into the VM's globals dict.
func (v *VM) SetGlobal(name string, val any) error {
	v.drainPendingDecrefs()
	cv, err := v.goToCvmVal(val)
	if err != nil {
		return err
	}
	cname := C.CString(name)
	C.cvm_set_global_c(v.cvm, cname, C.uint32_t(len(name)), cv)
	C.free(unsafe.Pointer(cname))
	C.cvm_decref(v.cvm, cv)
	return nil
}

// GetGlobal retrieves a global variable as an owned Handle.
func (v *VM) GetGlobal(name string) (*Handle, bool) {
	v.drainPendingDecrefs()
	cname := C.CString(name)
	var found C.int
	cv := C.cvm_get_global_c(v.cvm, cname, C.uint32_t(len(name)), &found)
	C.free(unsafe.Pointer(cname))
	if found == 0 {
		return nil, false
	}
	return v.wrapOwnedHandle(cv), true
}

// GCCollect runs a full 3-generation cycle collection and drains dead Go handles.
func (v *VM) GCCollect() uint64 {
	v.drainPendingDecrefs()
	collected := uint64(C.cvm_gc_collect(v.cvm))
	v.drainDeadGoHandles()
	return collected
}

// LiveObjects returns the exact live heap object count tracked by the C slab allocator.
func (v *VM) LiveObjects() uint64 {
	if v == nil {
		return 0
	}
	if v.cvm == nil {
		return v.lastLiveObjects
	}
	v.drainPendingDecrefs()
	return uint64(C.cvm_live_objects(v.cvm))
}

// Exec lowers a compiled *vm.CodeObject and executes it in the C23 VM.
func (v *VM) Exec(co *vm.CodeObject) (*Handle, error) {
	v.drainPendingDecrefs()
	cCode, err := v.lowerCodeObject(co)
	if err != nil {
		return nil, err
	}
	res := C.cvm_exec(v.cvm, cCode)
	C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(cCode)))
	v.drainDeadGoHandles()

	if bool(v.cvm.exc_pending) {
		excType := C.GoString(&v.cvm.exc_type[0])
		excMsg := C.GoString(&v.cvm.exc_msg[0])
		C.cvm_clear_exception(v.cvm)
		return nil, fmt.Errorf("%s: %s", excType, excMsg)
	}
	return v.wrapOwnedHandle(res), nil
}

//export cvmInvokeGoHandle
func cvmInvokeGoHandle(vmID C.uint64_t, handleID C.uint64_t, args *C.CvmValue, argc C.uint32_t, outRes *C.CvmValue) C.int {
	vmRegMu.RLock()
	v := vmReg[uint64(vmID)]
	vmRegMu.RUnlock()
	if v == nil {
		return -1
	}

	fn, ok := v.lookupGoHandle(uint64(handleID))
	if !ok {
		setCvmException(v.cvm, "RuntimeError", "stale or invalid Go handle")
		return -1
	}

	goArgs := make([]any, uint32(argc))
	for i := range uint32(argc) {
		goArgs[i] = cvmValToGo(C.cvm_arg_at(args, C.uint32_t(i)))
	}

	res, err := fn(v, goArgs)
	if err != nil {
		excType, excMsg := splitGoErr(err)
		setCvmException(v.cvm, excType, excMsg)
		return -1
	}

	cv, err := v.goToCvmVal(res)
	if err != nil {
		setCvmException(v.cvm, "TypeError", err.Error())
		return -1
	}
	*outRes = cv
	return 0
}

func setCvmException(cvm *C.CvmVM, excType, msg string) {
	ct := C.CString(excType)
	cm := C.CString(msg)
	C.cvm_set_exception(cvm, ct, cm)
	C.free(unsafe.Pointer(ct))
	C.free(unsafe.Pointer(cm))
}

func splitGoErr(err error) (string, string) {
	s := err.Error()
	if idx := strings.Index(s, ": "); idx > 0 {
		return s[:idx], s[idx+2:]
	}
	return "RuntimeError", s
}

func (v *VM) goToCvmVal(x any) (C.CvmValue, error) {
	switch val := x.(type) {
	case nil:
		return C.cvm_val_none(), nil
	case bool:
		if val {
			return C.cvm_val_true(), nil
		}
		return C.cvm_val_false(), nil
	case int:
		return C.cvm_int_from_i64(v.cvm, C.int64_t(val)), nil
	case int64:
		return C.cvm_int_from_i64(v.cvm, C.int64_t(val)), nil
	case float64:
		return C.cvm_float_new(v.cvm, C.double(val)), nil
	case string:
		return v.newCvmString(val), nil
	default:
		return 0, fmt.Errorf("unsupported Go value type %T", x)
	}
}

func (v *VM) newCvmString(s string) C.CvmValue {
	if len(s) == 0 {
		return C.cvm_string_new(v.cvm, nil, 0)
	}
	cs := C.CString(s)
	cv := C.cvm_string_new(v.cvm, cs, C.uint32_t(len(s)))
	C.free(unsafe.Pointer(cs))
	return cv
}

func cvmValToGo(cv C.CvmValue) any {
	switch int(C.cvm_val_kind_go(cv)) {
	case 100: // SMI
		var out C.int64_t
		C.cvm_val_as_i64(cv, &out)
		return int64(out)
	case 101: // inline short string
		var buf [7]C.char
		n := C.cvm_str_extract(cv, &buf[0], 7)
		return C.GoStringN(&buf[0], C.int(n))
	case 102:
		return nil
	case 103:
		return false
	case 104:
		return true
	case int(C.CVM_OBJ_INT64):
		var out C.int64_t
		C.cvm_val_as_i64(cv, &out)
		return int64(out)
	case int(C.CVM_OBJ_BIGINT):
		var out C.int64_t
		if C.cvm_bigint_extract_i64(cv, &out) != 0 {
			return int64(out)
		}
		n := uint32(C.cvm_bigint_limbs_len(cv))
		res := new(big.Int)
		tmp := new(big.Int)
		for i := int(n) - 1; i >= 0; i-- {
			res.Lsh(res, 32)
			tmp.SetUint64(uint64(C.cvm_bigint_limb_at(cv, C.uint32_t(i))))
			res.Or(res, tmp)
		}
		if C.cvm_bigint_is_neg(cv) != 0 {
			res.Neg(res)
		}
		return res
	case int(C.CVM_OBJ_FLOAT):
		return float64(C.cvm_float_val(cv))
	case int(C.CVM_OBJ_STRING):
		need := C.cvm_str_extract(cv, nil, 0)
		if need == 0 {
			return ""
		}
		buf := make([]byte, need)
		C.cvm_str_extract(cv, (*C.char)(unsafe.Pointer(&buf[0])), need)
		return string(buf)
	case int(C.CVM_OBJ_TUPLE):
		n := uint32(C.cvm_tuple_len(cv))
		res := make([]any, n)
		for i := range n {
			res[i] = cvmValToGo(C.cvm_tuple_item(cv, C.uint32_t(i)))
		}
		return res
	case int(C.CVM_OBJ_LIST):
		n := uint32(C.cvm_list_len(cv))
		res := make([]any, n)
		for i := range n {
			res[i] = cvmValToGo(C.cvm_list_item(cv, C.uint32_t(i)))
		}
		return res
	case int(C.CVM_OBJ_DICT):
		capN := uint32(C.cvm_dict_cap(cv))
		res := make(map[any]any)
		for i := range capN {
			var ck, cv2 C.CvmValue
			if C.cvm_dict_entry_at(cv, C.uint32_t(i), &ck, &cv2) != 0 {
				res[cvmValToGo(ck)] = cvmValToGo(cv2)
			}
		}
		return res
	default:
		return errors.New("opaque cvm object")
	}
}
