//go:build cvm && cgo

package cvm

/*
#cgo CFLAGS: -std=c23 -O3 -Wall -Wextra -Werror
#cgo LDFLAGS: -lm

#include "cvm_cgo_helpers.h"

extern void cvm_set_import_exception(CvmVM *vm, const char *exc_type, const char *msg,
                                     CvmValue name, CvmValue path);
extern int cvmInvokeGoHandle(uint64_t vm_id, uint64_t handle_id,
                             CvmValue *args, uint32_t argc, CvmValue *out_res);

static inline int cvm_go_invoke_bridge(uint64_t vm_id, uint64_t handle_id,
                                       const CvmValue *args, uint32_t argc, CvmValue *out_res) {
    return cvmInvokeGoHandle(vm_id, handle_id, (CvmValue *)args, argc, out_res);
}

static inline CvmGoInvokeFn cvm_go_invoke_fn_ptr(void) {
    return cvm_go_invoke_bridge;
}

static inline uint32_t cvm_test_refcnt(CvmValue v) {
    if (!cvm_is_obj(v)) return 0;
    return cvm_as_obj(v)->refcnt;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"math/big"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/capi"
	"github.com/servusdei2018/fython/pkg/unicodedata"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

// Available reports whether the C23 VM backend is compiled into this binary.
const Available = true

func cvmValKind(cv C.CvmValue) int      { return int(C.cvm_val_kind_go(cv)) }
func cvmValRefcnt(cv C.CvmValue) uint32 { return uint32(C.cvm_test_refcnt(cv)) }

// GoCallable is a Go function exposed to C bytecode via CVM_OBJ_GO_PROXY.
type GoCallable func(v *VM, args []any) (any, error)

type goHandleSlot struct {
	gen        uint32
	live       bool
	isVal      bool
	fn         GoCallable
	pyVal      val.Value
	nativeStub uintptr
	modName    string
	symName    string
	cacheKey   unsafe.Pointer
	next       int32
}

func cvmPtrAddr(p unsafe.Pointer) uintptr { return uintptr(p) }

func cvmAddrPtr(u uintptr) unsafe.Pointer {
	if u == 0 {
		return nil
	}
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

type cleanupArg struct {
	vm  *VM
	val C.CvmValue
}

// cvmCtxRefEntry records a CVM value referenced by a Go contextvars slot.
type cvmCtxRefEntry struct {
	val     C.CvmValue
	cleanup runtime.Cleanup
}

type cvmCtxCleanupArg struct {
	vm  *VM
	id  uintptr
	val C.CvmValue
}

var (
	cvmCtxRefTypeOnce sync.Once
	cvmCtxRefType     *val.PyType
)

func getCvmCtxRefType() *val.PyType {
	cvmCtxRefTypeOnce.Do(func() {
		t := val.MustNewType("_CvmContextValue", []*val.PyType{val.ObjectType}, nil)
		t.InvalidateVersion()
		cvmCtxRefType = t
	})
	return cvmCtxRefType
}

func init() {
	val.ContextValueUnwrapHook = func(pv val.Value) (val.Value, bool) {
		if cvmCtxRefType == nil || pv.HeaderPtr() == nil || pv.Type() != cvmCtxRefType {
			return val.Value{}, false
		}
		ref := (*cvmCtxRef)(unsafe.Pointer(pv.HeaderPtr()))
		if ref.vm == nil || ref.vm.cvm == nil {
			return val.Value{}, false
		}
		cv, ok := ref.vm.lookupCtxRef(pv)
		if !ok {
			return val.Value{}, false
		}
		return ref.vm.cvmValToGoVal(cv, nil), true
	}
}

// cvmCtxRef is a tiny Go-native wrapper whose address identifies a stored
// CvmValue in ctxRefs. It is never exposed to Python bytecode.
type cvmCtxRef struct {
	Header val.ObjectHeader
	vm     *VM
}

// Handle owns a single C refcount on an exported CvmValue.
type Handle struct {
	vm       *VM
	val      C.CvmValue
	cleanup  runtime.Cleanup
	released atomic.Bool
}

type strBridgeCacheEntry struct {
	cVal  uint64
	goVal val.Value
}

// VM wraps an isolated C23 CvmVM instance and its Go-side handle table.
type VM struct {
	cvm  *C.CvmVM
	vmID uint64

	// strCache pins up to 8 heap CvmStrings on the C side so their
	// decoded Go string values can be reused across bridge calls. Single
	// owner thread, matching the rest of the VM bridge state.
	strCache     [8]strBridgeCacheEntry
	strCacheNext uint8

	handleMu  sync.Mutex
	handles   []goHandleSlot
	freeHead  int32
	liveGoCnt int

	// typeHandleCache preserves Go type/module identity across the
	// bridge: repeated wraps of the same Go type or module return the
	// same C proxy object so `is` comparisons hold in Python code.
	typeHandleCache map[unsafe.Pointer]typeProxyEntry
	valueProxyCache map[unsafe.Pointer]typeProxyEntry

	goHostOnce    sync.Once
	goVM          *vm.VM
	goCtx         *val.ExecContext
	runtimeCfg    vm.RuntimeConfig
	hasRuntimeCfg bool
	// inHostImportHook guards hostImportModuleForGo against re-entering the
	// Go-host import path while it probes whether the host can supply a module.
	inHostImportHook bool

	sysGoExtrasOnce sync.Once

	textIOWrapperOnce        sync.Once
	textIOWrapperSub         *val.PyType
	textIOWrapperUnsupported *val.PyType

	cgoStats *cgoStatsCollector

	// flatScratch is reused across lowerCodeObject calls (single owner
	// thread; the C lowering copies the bytes synchronously and retains
	// no pointer into the buffer).
	flatScratch []byte

	pendingMu      sync.Mutex
	pendingDecref  []C.CvmValue
	pendingDecrefN atomic.Int32
	// pendingSharedBuffers holds the release hooks of borrowed CVM buffers
	// that a native extension has not released yet. Each hook drops the
	// reference that keeps the owner's backing storage alive. Close releases
	// whatever is left.
	pendingSharedBuffers map[uint64]func()
	sharedBufferSeq      uint64
	callbackHandles      []*Handle
	cvmCallbacks         map[*val.PyBuiltinFunc]*Handle
	cvmCallbacksActive   atomic.Bool
	cvmExcBackrefs       map[unsafe.Pointer]C.CvmValue
	cvmExcBackrefsActive atomic.Bool
	mirrorTypeCache      map[uintptr]*val.PyType
	mirrorTypeByGo       map[*val.PyType]uintptr
	typeRefs             []C.CvmValue
	shadowGoType         map[uintptr]*val.PyType
	mirrorBackrefs       map[unsafe.Pointer]C.CvmValue
	cinstOrigGetAttr     map[*val.PyType]func(*val.ExecContext, val.Value, val.Value) val.Value
	cinstByCv            map[uintptr]val.Value
	cinstBaseByType      map[unsafe.Pointer]*val.PyType
	pendingGoToCvmSyncs  []mutContainerSync
	extOwned             map[string]bool
	hostImportRefs       []C.CvmValue
	mirrorByCv           map[uintptr]val.Value
	goValByCv            map[uintptr]val.Value
	dictMirrorCache      map[uintptr]*cvmDictMirrorEntry
	dictMirrorOrder      []uintptr
	mirrorActive         atomic.Bool
	extOwnedAny          atomic.Bool
	ctxRefs              map[uintptr]cvmCtxRefEntry
	closed               bool
	lastLiveObjects      uint64
	lastJitLiveArenas    uint64
	ownerTID             atomic.Uint64
	deadHandleBuf        [64]C.uint64_t

	// GIL-serialized cooperative thread runner state.
	gilMu        sync.Mutex
	vmClosed     bool
	shutdownCh   chan struct{}
	threadWG     sync.WaitGroup
	threads      map[uint64]*cvmThread
	cvmLocks     map[uint64]*cvmLockEntry
	nextThreadID uint64
	activeThread *cvmThread
	mainThread   *cvmThread
	waitersCount uint32
}

type cvmThread struct {
	ident     uint64
	daemon    bool
	state     *C.CvmThreadExecState
	goExcSave val.Value
	target    C.CvmValue
	args      C.CvmValue
	kwargs    C.CvmValue
	done      chan struct{}
	alive     bool
	hasState  bool
}

type cvmLockEntry struct {
	locked bool
	owner  uint64
	count  int64
	waitCh chan struct{}
}

var (
	vmRegMu sync.RWMutex
	vmReg   = make(map[uint64]*VM)
	nextVM  atomic.Uint64
)

// NewVM allocates and initializes a new C23 VM instance.
func NewVM() *VM {
	return newVMInternal(vm.RuntimeConfig{}, false)
}

// NewVMWithConfig allocates a new C23 VM instance with the given RuntimeConfig.
func NewVMWithConfig(cfg vm.RuntimeConfig) *VM {
	return newVMInternal(cfg, true)
}

func newVMInternal(cfg vm.RuntimeConfig, hasCfg bool) *VM {
	id := nextVM.Add(1)
	raw := (*C.CvmVM)(C.malloc(C.size_t(unsafe.Sizeof(C.CvmVM{}))))
	C.cvm_vm_init(raw, C.uint64_t(id), C.cvm_go_invoke_fn_ptr())

	v := &VM{
		cvm:           raw,
		vmID:          id,
		freeHead:      -1,
		runtimeCfg:    cfg,
		hasRuntimeCfg: hasCfg,

		pendingSharedBuffers: make(map[uint64]func()),
		shutdownCh:           make(chan struct{}),
		threads:              make(map[uint64]*cvmThread),
		cvmLocks:             make(map[uint64]*cvmLockEntry),
		nextThreadID:         1,
	}
	v.mainThread = &cvmThread{
		ident: 1,
		state: C.cvm_thread_state_new(0),
		alive: true,
	}
	v.activeThread = v.mainThread
	v.initBridgeHooks()
	if cgoStatsEnabled {
		v.cgoStats = &cgoStatsCollector{}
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

	// Signal shutdown and wait for any spawned goroutines to exit BEFORE
	// touching v.cvm or running cvm_vm_destroy (prevents daemon UAF).
	v.gilMu.Lock()
	if !v.vmClosed {
		v.vmClosed = true
		if v.shutdownCh != nil {
			close(v.shutdownCh)
		}
		for _, lk := range v.cvmLocks {
			if lk.waitCh != nil {
				close(lk.waitCh)
				lk.waitCh = nil
			}
		}
	}
	v.gilMu.Unlock()
	v.threadWG.Wait()

	v.gilMu.Lock()
	threads := v.threads
	v.threads = nil
	v.cvmLocks = nil
	mainTh := v.mainThread
	v.mainThread = nil
	v.activeThread = nil
	v.gilMu.Unlock()

	if v.cvm != nil {
		for _, th := range threads {
			if th.target != 0 && th.target != C.cvm_val_unbound() {
				C.cvm_decref(v.cvm, th.target)
				th.target = 0
			}
			if th.args != 0 && th.args != C.cvm_val_unbound() && th.args != C.cvm_val_none() {
				C.cvm_decref(v.cvm, th.args)
				th.args = 0
			}
			if th.kwargs != 0 && th.kwargs != C.cvm_val_unbound() && th.kwargs != C.cvm_val_none() {
				C.cvm_decref(v.cvm, th.kwargs)
				th.kwargs = 0
			}
			if th.state != nil {
				C.cvm_thread_state_free(v.cvm, th.state)
				th.state = nil
			}
		}
		if mainTh != nil && mainTh.state != nil {
			// Active main thread fields live inside v.cvm already; only free buffers.
			C.cvm_thread_state_free_buffers(mainTh.state)
			mainTh.state = nil
		}
	}

	v.pendingMu.Lock()
	if v.closed {
		v.pendingMu.Unlock()
		return
	}
	v.closed = true
	pending := v.pendingDecref
	v.pendingDecref = nil
	v.pendingDecrefN.Store(0)
	ctxRefs := v.ctxRefs
	v.ctxRefs = nil
	sharedReleases := v.pendingSharedBuffers
	v.pendingSharedBuffers = nil
	cbHandles := v.callbackHandles
	v.callbackHandles = nil
	v.cvmCallbacks = nil
	v.cvmCallbacksActive.Store(false)
	v.pendingMu.Unlock()

	for _, ent := range ctxRefs {
		ent.cleanup.Stop()
		pending = append(pending, ent.val)
	}

	for _, h := range cbHandles {
		if h != nil && h.released.CompareAndSwap(false, true) {
			h.cleanup.Stop()
			C.cvm_decref(v.cvm, h.val)
		}
	}
	// Release any borrowed buffer whose owner reference is still outstanding.
	for _, release := range sharedReleases {
		if release != nil {
			release()
		}
	}
	for _, cv := range pending {
		C.cvm_decref(v.cvm, cv)
	}
	// Shared-buffer release hooks invoked above enqueue their owner decrefs
	// onto pendingDecref; drain them on the VM thread before teardown.
	v.drainPendingDecrefs()

	vmRegMu.Lock()
	delete(vmReg, v.vmID)
	vmRegMu.Unlock()

	if v.cgoStats != nil {
		v.DumpCGOStats(os.Stderr)
	}

	v.handleMu.Lock()
	var proxyRefs []C.CvmValue
	for _, ent := range v.typeHandleCache {
		proxyRefs = append(proxyRefs, ent.cv)
	}
	for _, ent := range v.valueProxyCache {
		proxyRefs = append(proxyRefs, ent.cv)
	}
	v.typeHandleCache = nil
	v.valueProxyCache = nil
	v.handleMu.Unlock()
	for _, cv := range proxyRefs {
		C.cvm_decref(v.cvm, cv)
	}

	for _, s := range v.pendingGoToCvmSyncs {
		C.cvm_decref(v.cvm, s.cvmVal)
	}
	v.pendingGoToCvmSyncs = nil
	v.pendingMu.Lock()
	for _, src := range v.mirrorBackrefs {
		C.cvm_decref(v.cvm, src)
	}
	v.mirrorBackrefs = nil
	v.mirrorByCv = nil
	v.goValByCv = nil
	dictMirrors := v.dictMirrorCache
	v.dictMirrorCache = nil
	v.dictMirrorOrder = nil
	v.cinstByCv = nil
	v.cinstBaseByType = nil
	for tp, orig := range v.cinstOrigGetAttr {
		tp.Slots.TpGetAttr = orig
	}
	v.cinstOrigGetAttr = nil
	for _, src := range v.cvmExcBackrefs {
		C.cvm_decref(v.cvm, src)
	}
	v.cvmExcBackrefs = nil
	v.cvmExcBackrefsActive.Store(false)
	hostRefs := v.hostImportRefs
	v.hostImportRefs = nil
	typeRefs := v.typeRefs
	v.typeRefs = nil
	v.pendingMu.Unlock()
	for _, src := range hostRefs {
		C.cvm_decref(v.cvm, src)
	}
	for _, src := range typeRefs {
		C.cvm_decref(v.cvm, src)
	}
	for _, ent := range dictMirrors {
		if ent.stub != 0 {
			capi.Py_DecRef(cvmAddrPtr(ent.stub))
		}
		C.cvm_decref(v.cvm, ent.cv)
	}

	// Drop Go references to cached strings so GC can reclaim them; the C
	// side releases its matching pins in cvm_vm_destroy.
	v.strCache = [8]strBridgeCacheEntry{}
	v.strCacheNext = 0

	v.clearAllGoHandles()
	C.cvm_bridge_free_tables(v.cvm)
	C.cvm_vm_destroy(v.cvm)
	v.lastLiveObjects = uint64(C.cvm_live_objects(v.cvm))
	v.lastJitLiveArenas = uint64(C.cvm_jit_live_arenas(v.cvm))
	v.closeGoHost()

	C.free(unsafe.Pointer(v.cvm))
	v.cvm = nil
}

func enqueueDecref(arg cleanupArg) {
	v := arg.vm
	v.pendingMu.Lock()
	if !v.closed {
		v.pendingDecref = append(v.pendingDecref, arg.val)
		v.pendingDecrefN.Add(1)
	}
	v.pendingMu.Unlock()
}

func (v *VM) drainPendingDecrefs() {
	if v.cvm == nil || v.pendingDecrefN.Load() == 0 {
		return
	}
	v.pendingMu.Lock()
	if len(v.pendingDecref) == 0 {
		v.pendingMu.Unlock()
		return
	}
	pending := v.pendingDecref
	v.pendingDecref = nil
	v.pendingDecrefN.Store(0)
	v.pendingMu.Unlock()

	for _, cv := range pending {
		C.cvm_decref(v.cvm, cv)
	}
}

func (v *VM) makeCtxRefValue(cv C.CvmValue) val.Value {
	C.cvm_incref(cv)
	ref := &cvmCtxRef{Header: val.ObjectHeader{Kind: val.KindNative, Type: getCvmCtxRefType()}, vm: v}
	id := uintptr(unsafe.Pointer(ref))
	cleanup := runtime.AddCleanup(ref, v.cleanupCtxRef, cvmCtxCleanupArg{vm: v, id: id, val: cv})
	v.pendingMu.Lock()
	if v.closed {
		v.pendingMu.Unlock()
		cleanup.Stop()
		C.cvm_decref(v.cvm, cv)
		return val.NoneVal()
	}
	if v.ctxRefs == nil {
		v.ctxRefs = make(map[uintptr]cvmCtxRefEntry)
	}
	v.ctxRefs[id] = cvmCtxRefEntry{val: cv, cleanup: cleanup}
	v.pendingMu.Unlock()
	return val.ObjectVal(&ref.Header)
}

func (v *VM) cleanupCtxRef(arg cvmCtxCleanupArg) {
	v.pendingMu.Lock()
	if ent, ok := v.ctxRefs[arg.id]; ok {
		delete(v.ctxRefs, arg.id)
		if !v.closed {
			v.pendingDecref = append(v.pendingDecref, ent.val)
			v.pendingDecrefN.Add(1)
		}
	}
	v.pendingMu.Unlock()
}

// lookupCtxRef returns the original CVM value for a Go context wrapper,
// incremented for the caller, or false if it is not a recorded wrapper.
func (v *VM) lookupCtxRef(pv val.Value) (C.CvmValue, bool) {
	if cvmCtxRefType == nil || pv.HeaderPtr() == nil || pv.Type() != cvmCtxRefType {
		return 0, false
	}
	v.pendingMu.Lock()
	ent, ok := v.ctxRefs[uintptr(unsafe.Pointer(pv.HeaderPtr()))]
	v.pendingMu.Unlock()
	if !ok {
		return 0, false
	}
	C.cvm_incref(ent.val)
	return ent.val, true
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
	return h.vm.cvmValToGo(h.val)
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
	if int(idx) >= len(v.handles) {
		v.handleMu.Unlock()
		return nil, false
	}
	slot := &v.handles[idx]
	if !slot.live || slot.gen != gen {
		v.handleMu.Unlock()
		return nil, false
	}
	fn := slot.fn
	v.handleMu.Unlock()
	return fn, true
}

func (v *VM) releaseGoHandle(handleID uint64) {
	idx := uint32(handleID)
	gen := uint32(handleID >> 32)
	v.handleMu.Lock()
	if int(idx) >= len(v.handles) {
		v.handleMu.Unlock()
		return
	}
	slot := &v.handles[idx]
	if !slot.live || slot.gen != gen {
		v.handleMu.Unlock()
		return
	}
	wasVal := slot.isVal
	cacheKey := slot.cacheKey
	nativeStub := slot.nativeStub
	slot.live = false
	slot.isVal = false
	slot.fn = nil
	slot.pyVal = val.NoneVal()
	slot.nativeStub = 0
	slot.modName = ""
	slot.symName = ""
	slot.cacheKey = nil
	slot.next = v.freeHead
	v.freeHead = int32(idx)
	v.liveGoCnt--
	var staleProxy C.CvmValue
	if wasVal && cacheKey != nil && v.valueProxyCache != nil {
		if ent, ok := v.valueProxyCache[cacheKey]; ok && ent.hid == handleID {
			staleProxy = ent.cv
			delete(v.valueProxyCache, cacheKey)
		}
	}
	v.handleMu.Unlock()
	if staleProxy != 0 && v.cvm != nil {
		C.cvm_decref(v.cvm, staleProxy)
	}
	if nativeStub != 0 {
		capi.Py_DecRef(cvmAddrPtr(nativeStub))
	}
}

func (v *VM) clearAllGoHandles() {
	v.handleMu.Lock()
	var stubs []uintptr
	for i := range v.handles {
		if v.handles[i].nativeStub != 0 {
			stubs = append(stubs, v.handles[i].nativeStub)
		}
		v.handles[i].live = false
		v.handles[i].isVal = false
		v.handles[i].fn = nil
		v.handles[i].pyVal = val.NoneVal()
		v.handles[i].nativeStub = 0
		v.handles[i].modName = ""
		v.handles[i].symName = ""
		v.handles[i].cacheKey = nil
	}
	v.freeHead = -1
	v.liveGoCnt = 0
	v.typeHandleCache = nil
	v.valueProxyCache = nil
	v.handleMu.Unlock()
	for _, stub := range stubs {
		capi.Py_DecRef(cvmAddrPtr(stub))
	}
}

func (v *VM) drainDeadGoHandles() {
	if v.cvm == nil || v.cvm.dead_go_len == 0 {
		return
	}
	for {
		n := C.cvm_drain_dead_go_handles(v.cvm, &v.deadHandleBuf[0], 64)
		if n == 0 {
			return
		}
		for i := range n {
			v.releaseGoHandle(uint64(v.deadHandleBuf[i]))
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

// JitLiveArenas returns the number of live JIT code arenas. After Close it
// reports the count observed at teardown.
func (v *VM) JitLiveArenas() uint64 {
	if v == nil {
		return 0
	}
	if v.cvm == nil {
		return v.lastJitLiveArenas
	}
	return uint64(C.cvm_jit_live_arenas(v.cvm))
}

// Exec lowers a compiled *vm.CodeObject and executes it in the C23 VM.
func (v *VM) Exec(co *vm.CodeObject) (*Handle, error) {
	runtime.LockOSThread()
	v.gilMu.Lock()
	v.activeThread = v.mainThread
	prevTID := v.ownerTID.Swap(uint64(C.cvm_current_tid()))
	defer func() {
		v.ownerTID.Store(prevTID)
		v.gilMu.Unlock()
		runtime.UnlockOSThread()
	}()
	v.drainPendingDecrefs()
	cCode, err := v.lowerCodeObject(co)
	if err != nil {
		return nil, err
	}
	res := C.cvm_exec(v.cvm, cCode)
	C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(cCode)))
	v.drainDeadGoHandles()

	if bool(v.cvm.exc_pending) {
		if C.cvm_exc_is_system_exit_zero(v.cvm) != 0 {
			C.cvm_clear_exception(v.cvm)
			return v.wrapOwnedHandle(res), nil
		}
		excType := C.GoString(&v.cvm.exc_type[0])
		excMsg := C.GoString(&v.cvm.exc_msg[0])
		var tbBuf [192]C.char
		C.cvm_exc_top_frame(v.cvm, &tbBuf[0], 192)
		tbStr := C.GoString(&tbBuf[0])
		C.cvm_clear_exception(v.cvm)
		return nil, fmt.Errorf("%s: %s%s", excType, excMsg, tbStr)
	}
	return v.wrapOwnedHandle(res), nil
}

//export cvmGoNormalizeIdentifier
func cvmGoNormalizeIdentifier(vmID C.uint64_t, s *C.char, n C.uint32_t, out *C.char, cap C.uint32_t) C.int {
	_ = vmID
	in := C.GoStringN(s, C.int(n))
	res, ok := unicodedata.Normalize("NFKC", in)
	if !ok || len(res) > int(cap) {
		return -1
	}
	if cap > 0 {
		dst := unsafe.Slice((*byte)(unsafe.Pointer(out)), int(cap))
		copy(dst, res)
	}
	return C.int(len(res))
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
		goArgs[i] = v.cvmValToGo(C.cvm_arg_at(args, C.uint32_t(i)))
	}

	res, err := fn(v, goArgs)
	if err != nil {
		setCvmGoError(v, err)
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

func setCvmImportErrorInfo(v *VM, info *val.ImportErrorInfo) {
	excType := "ImportError"
	if info.ModuleNotFound {
		excType = "ModuleNotFoundError"
	}
	ct := C.CString(excType)
	defer C.free(unsafe.Pointer(ct))
	var cm *C.char
	if info.HasMsg {
		cm = C.CString(info.Msg)
		defer C.free(unsafe.Pointer(cm))
	}
	name := C.cvm_val_unbound()
	if info.HasName {
		name = v.goValToCvm(info.Name, "", "")
		defer C.cvm_decref(v.cvm, name)
	}
	path := C.cvm_val_unbound()
	if info.HasPath {
		path = v.goValToCvm(info.Path, "", "")
		defer C.cvm_decref(v.cvm, path)
	}
	C.cvm_set_import_exception(v.cvm, ct, cm, name, path)
}

func setCvmGoError(v *VM, err error) {
	var info *val.ImportErrorInfo
	if errors.As(err, &info) {
		setCvmImportErrorInfo(v, info)
		return
	}
	excType, excMsg := splitGoErr(err)
	setCvmException(v.cvm, excType, excMsg)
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
	case val.Value:
		return v.goValToCvm(val, "", ""), nil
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

func (v *VM) cvmStringCacheLookup(cv C.CvmValue) (val.Value, bool) {
	key := uint64(cv)
	for i := range v.strCache {
		if e := &v.strCache[i]; e.cVal != 0 && e.cVal == key {
			return e.goVal, true
		}
	}
	return val.Value{}, false
}

func (v *VM) cvmStringCacheStore(cv C.CvmValue, gv val.Value) {
	slot := v.strCacheNext & 7
	v.strCache[slot] = strBridgeCacheEntry{cVal: uint64(cv), goVal: gv}
	v.strCacheNext++
	C.cvm_str_cache_pin(v.cvm, C.uint8_t(slot), cv)
}

// cvmStringValFromC converts a C string value into a Go string value with the
// CVM's cached ASCII classification. Inline short strings decode directly from
// the tagged CvmValue; heap strings are cached and pinned for 8 VM slots.
func (v *VM) cvmStringValFromC(cv C.CvmValue, kind int) val.Value {
	if kind == 101 { // CVM_TAG_SSTR inline short string
		raw := uint64(cv)
		n := int((raw >> 3) & 7)
		var buf [7]byte
		ascii := true
		for i := 0; i < n; i++ {
			b := byte(raw >> uint(8+8*i))
			buf[i] = b
			if b >= 0x80 {
				ascii = false
			}
		}
		return val.NewStringValWithASCII(string(buf[:n]), ascii)
	}
	if gv, ok := v.cvmStringCacheLookup(cv); ok {
		return gv
	}
	view := C.cvm_heap_str_view(cv)
	if view.len == 0 {
		return val.NewStringValWithASCII("", view.ascii != 0)
	}
	s := C.GoStringN(view.ptr, C.int(view.len))
	gv := val.NewStringValWithASCII(s, view.ascii != 0)
	v.cvmStringCacheStore(cv, gv)
	return gv
}

func (v *VM) cvmValToGo(cv C.CvmValue) any {
	kind := int(C.cvm_val_kind_go(cv))
	switch kind {
	case 100: // SMI
		var out C.int64_t
		C.cvm_val_as_i64(cv, &out)
		return int64(out)
	case 101, int(C.CVM_OBJ_STRING):
		return v.cvmStringValFromC(cv, kind).AsString()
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
	case int(C.CVM_OBJ_TUPLE):
		n := uint32(C.cvm_tuple_len(cv))
		res := make([]any, n)
		for i := range n {
			res[i] = v.cvmValToGo(C.cvm_tuple_item(cv, C.uint32_t(i)))
		}
		return res
	case int(C.CVM_OBJ_LIST):
		n := uint32(C.cvm_list_len(cv))
		res := make([]any, n)
		for i := range n {
			res[i] = v.cvmValToGo(C.cvm_list_item(cv, C.uint32_t(i)))
		}
		return res
	case int(C.CVM_OBJ_DICT):
		capN := uint32(C.cvm_dict_cap(cv))
		res := make(map[any]any)
		for i := range capN {
			var ck, cv2 C.CvmValue
			if C.cvm_dict_entry_at(cv, C.uint32_t(i), &ck, &cv2) != 0 {
				res[v.cvmValToGo(ck)] = v.cvmValToGo(cv2)
			}
		}
		return res
	default:
		return errors.New("opaque cvm object")
	}
}
