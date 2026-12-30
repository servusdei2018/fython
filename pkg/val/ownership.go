package val

import (
	"runtime"
	"sync/atomic"
	"unsafe"
	"weak"
)

// arenaOwnershipActive is a fast-path gate for Go-side ownership bookkeeping.
// Pure-Python workloads that never materialize a C stub skip all ledger work.
var arenaOwnershipActive atomic.Bool

type childRef struct {
	count int
	stub  uintptr
}

type ownerLedger struct {
	// owner is a weak identity reference to the Go object that owns this
	// ledger. A raw header address can be reused by the Go allocator after
	// the original owner is collected, so lookups must verify object
	// identity rather than trusting the address alone.
	owner      weak.Pointer[ObjectHeader]
	children   map[Value]childRef
	cleanup    runtime.Cleanup
	hasCleanup bool
}

type ownerCleanupArg struct {
	a      *ShadowArena
	owner  uintptr
	ledger *ownerLedger
}

func isImmortalValue(v Value) bool {
	if v.ptr == nil {
		return true
	}
	return v.IsNone() || v.IsBool() || v.IsNotImplemented() || v.IsEllipsis() || v.IsUnbound()
}

// isOwnerKind reports whether values of this kind can hold child Values that
// need stub references while the owner is reachable from C or holds a C
// payload.
func isOwnerKind(k Kind) bool {
	switch k {
	case KindList, KindTuple, KindDict, KindSet,
		KindInstance, KindCell, KindFunction, KindMappingProxy,
		KindBoundMethod, KindProperty, KindSuper, KindSlice,
		KindClassMethod, KindStaticMethod, KindMemberDescr:
		return true
	}
	return false
}

func ownerNeedsAllChildStubs(owner Value) bool {
	return owner.Kind() == KindList || owner.Kind() == KindTuple
}

// isPersistentOwnerKind reports whether an owner kind represents a long-lived
// Python object whose hidden KindNative children must keep their C payloads
// alive even before the owner itself is exposed to C. Transient wrapper
// objects (bound methods, descriptors, slices) only retain children once they
// are themselves C-visible.
func isPersistentOwnerKind(k Kind) bool {
	switch k {
	case KindList, KindTuple, KindDict, KindSet, KindInstance,
		KindCell, KindFunction, KindMappingProxy:
		return true
	}
	return false
}

// shouldRetainChild reports whether owner should hold a stub reference for
// child. C-visible lists/tuples retain every child so their inline ob_item
// mirror stays valid. Other C-visible owners retain KindNative payloads and
// child owners (containers/instances) whose stub identity matters; scalar
// non-owner children are materialized lazily on demand. Hidden persistent
// owners retain only KindNative payloads.
func (a *ShadowArena) shouldRetainChild(owner, child Value, visible bool) bool {
	if isImmortalValue(child) || child.IsType() {
		return false
	}
	if child.Kind() == KindNative {
		return visible || isPersistentOwnerKind(owner.Kind())
	}
	if !visible {
		return false
	}
	if ownerNeedsAllChildStubs(owner) {
		return true
	}
	return isOwnerKind(child.Kind())
}

func (a *ShadowArena) ownerVisible(owner Value) bool {
	if owner.ptr == nil {
		return false
	}
	hdr := owner.HeaderPtr()
	ownerPtr := uintptr(unsafe.Pointer(hdr))
	v, ok := a.visibleOwners.Load(ownerPtr)
	if !ok {
		return false
	}
	wp, ok := v.(weak.Pointer[ObjectHeader])
	if !ok {
		return false
	}
	if wp.Value() != hdr {
		// The address was reused by a new owner after the old one was
		// collected. Drop the stale visibility entry so the new owner
		// hydrates normally.
		a.visibleOwners.CompareAndDelete(ownerPtr, wp)
		return false
	}
	return true
}

// ownerLedgerLocked returns the ledger for owner, verifying that the ledger's
// weak identity reference still points at owner. Stale entries left behind by
// a collected owner whose header address was reused are ignored; their own
// cleanup callback will release the old children.
func (a *ShadowArena) ownerLedgerLocked(owner Value) *ownerLedger {
	if owner.ptr == nil {
		return nil
	}
	ownerPtr := uintptr(unsafe.Pointer(owner.HeaderPtr()))
	l := a.ledger[ownerPtr]
	if l == nil {
		return nil
	}
	if l.owner.Value() != owner.HeaderPtr() {
		return nil
	}
	return l
}

func (a *ShadowArena) clearOwnerVisible(owner Value) {
	if owner.ptr == nil {
		return
	}
	hdr := owner.HeaderPtr()
	ownerPtr := uintptr(unsafe.Pointer(hdr))
	if v, ok := a.visibleOwners.Load(ownerPtr); ok {
		if wp, ok := v.(weak.Pointer[ObjectHeader]); ok && wp.Value() == hdr {
			a.visibleOwners.CompareAndDelete(ownerPtr, wp)
		}
	}
}

func (a *ShadowArena) ensureLedgerLocked(owner Value) *ownerLedger {
	hdr := owner.HeaderPtr()
	ownerPtr := uintptr(unsafe.Pointer(hdr))
	if l := a.ownerLedgerLocked(owner); l != nil {
		return l
	}
	l := &ownerLedger{
		owner:    weak.Make(hdr),
		children: make(map[Value]childRef),
	}
	// Replace any stale ledger at this address. The old ledger's cleanup
	// callback holds its own ledger pointer and will release its children
	// without touching this new owner.
	a.ledger[ownerPtr] = l
	l.cleanup = runtime.AddCleanup(hdr, func(arg ownerCleanupArg) {
		arg.a.ownerCleanup(arg)
	}, ownerCleanupArg{a: a, owner: ownerPtr, ledger: l})
	l.hasCleanup = true
	return l
}

func (a *ShadowArena) dropLedgerLocked(ownerPtr uintptr, l *ownerLedger) {
	delete(a.ledger, ownerPtr)
	if l.hasCleanup {
		l.cleanup.Stop()
		l.hasCleanup = false
	}
}

func (a *ShadowArena) queueDeallocLocked(stub unsafe.Pointer) {
	if stub != nil {
		a.pendingDealloc = append(a.pendingDealloc, ptrAddr(stub))
	}
}

// drainPendingDealloc releases stubs whose refcount reached zero while the
// arena lock was held. Callers must not hold a.mu.
func (a *ShadowArena) drainPendingDealloc() {
	for {
		a.mu.Lock()
		if len(a.pendingDealloc) == 0 {
			a.mu.Unlock()
			return
		}
		pending := a.pendingDealloc
		a.pendingDealloc = nil
		a.mu.Unlock()
		for _, p := range pending {
			a.DeallocStub(addrPtr(p))
		}
	}
}

// reconcileOwnerLocked adjusts the owner's ledger to match desired occurrence
// counts using only stubs that already exist in reverse. Any stubs whose
// refcount reaches zero are queued for deallocation after the arena lock is
// released.
func (a *ShadowArena) reconcileOwnerLocked(owner Value, desired map[Value]int) {
	ownerPtr := uintptr(unsafe.Pointer(owner.HeaderPtr()))
	l := a.ownerLedgerLocked(owner)
	if l == nil {
		if len(desired) == 0 {
			return
		}
		l = a.ensureLedgerLocked(owner)
	}
	for child, cr := range l.children {
		want := desired[child]
		if want >= cr.count {
			continue
		}
		diff := cr.count - want
		if want == 0 {
			delete(l.children, child)
		} else {
			cr.count = want
			l.children[child] = cr
		}
		if cr.stub != 0 {
			rc := *stubRefcnt(addrPtr(cr.stub))
			if rc > 0 && rc < ImmortalRefcnt {
				dec := min(int64(diff), rc)
				rc -= dec
				*stubRefcnt(addrPtr(cr.stub)) = rc
				if rc == 0 {
					a.queueDeallocLocked(addrPtr(cr.stub))
				}
			}
		}
	}
	for child, want := range desired {
		if isImmortalValue(child) || child.IsType() {
			continue
		}
		cr := l.children[child]
		if want <= cr.count {
			continue
		}
		diff := want - cr.count
		stub := addrPtr(cr.stub)
		if stub == nil {
			if s, ok := a.reverseStub(child); ok {
				stub = s
			} else {
				continue
			}
		}
		rc := *stubRefcnt(stub)
		if rc < ImmortalRefcnt {
			*stubRefcnt(stub) = rc + int64(diff)
		}
		cr.count = want
		cr.stub = ptrAddr(stub)
		l.children[child] = cr
	}
	if len(l.children) == 0 {
		a.dropLedgerLocked(ownerPtr, l)
	}
}

// ownTransfer removes one ledger occurrence without releasing its stub
// reference, transferring that reference to the caller.
func (a *ShadowArena) ownTransfer(owner, child Value) {
	if owner.ptr == nil || child.ptr == nil {
		return
	}
	ownerPtr := uintptr(unsafe.Pointer(owner.HeaderPtr()))
	a.mu.Lock()
	l := a.ownerLedgerLocked(owner)
	if l != nil {
		if cr, ok := l.children[child]; ok && cr.count > 0 {
			cr.count--
			if cr.count == 0 {
				delete(l.children, child)
			} else {
				l.children[child] = cr
			}
			if len(l.children) == 0 {
				a.dropLedgerLocked(ownerPtr, l)
			}
		}
	}
	a.mu.Unlock()
}

func (a *ShadowArena) ownerCleanup(arg ownerCleanupArg) {
	ownerPtr := arg.owner
	l := arg.ledger
	if l == nil {
		return
	}
	a.mu.Lock()
	if a.ledger[ownerPtr] == l {
		delete(a.ledger, ownerPtr)
	}
	// Only clear visibility if it still belongs to this owner's object.
	// A new owner may have reused the header address and installed its own
	// visibility entry; CompareAndDelete leaves that entry intact.
	a.visibleOwners.CompareAndDelete(ownerPtr, l.owner)
	type rel struct {
		child Value
		stub  uintptr
		count int
	}
	rels := make([]rel, 0, len(l.children))
	for child, cr := range l.children {
		if cr.count > 0 && cr.stub != 0 {
			rels = append(rels, rel{child, cr.stub, cr.count})
		}
	}
	l.children = nil
	a.mu.Unlock()
	for _, r := range rels {
		a.releaseStubRefs(r.child, addrPtr(r.stub), r.count)
	}
}

// releaseStubRefs decrements count references on stub for child, but only if
// stub is still the current reverse stub for child. Stale entries (for example
// after a direct C decref freed the stub) are skipped.
func (a *ShadowArena) releaseStubRefs(child Value, stub unsafe.Pointer, count int) {
	if stub == nil || count <= 0 {
		return
	}
	var toDealloc []uintptr
	a.mu.Lock()
	if cur, ok := a.reverseStub(child); ok && cur == stub {
		rc := *stubRefcnt(stub)
		if rc > 0 && rc < ImmortalRefcnt {
			dec := min(int64(count), rc)
			rc -= dec
			*stubRefcnt(stub) = rc
			if rc == 0 {
				toDealloc = append(toDealloc, ptrAddr(stub))
			}
		}
	}
	a.mu.Unlock()
	for _, p := range toDealloc {
		a.DeallocStub(addrPtr(p))
	}
}

// ownSetCount adjusts the number of stub references owned by owner for child
// to desired. It is used for hydration and bulk reconciliation.
func (a *ShadowArena) ownSetCount(owner, child Value, desired int) {
	if owner.ptr == nil || child.ptr == nil || isImmortalValue(child) || child.IsType() {
		return
	}
	ownerPtr := uintptr(unsafe.Pointer(owner.HeaderPtr()))
	for {
		a.mu.Lock()
		visible := a.ownerVisible(owner)
		if desired > 0 && !a.shouldRetainChild(owner, child, visible) {
			a.mu.Unlock()
			return
		}
		l := a.ownerLedgerLocked(owner)
		cur := 0
		var stub unsafe.Pointer
		if l != nil {
			if cr, ok := l.children[child]; ok {
				cur = cr.count
				stub = addrPtr(cr.stub)
			}
		}
		if desired == cur {
			a.mu.Unlock()
			return
		}
		if desired < cur {
			diff := cur - desired
			if l != nil {
				if desired == 0 {
					delete(l.children, child)
				} else {
					cr := l.children[child]
					cr.count = desired
					l.children[child] = cr
				}
				if len(l.children) == 0 {
					a.dropLedgerLocked(ownerPtr, l)
				}
			}
			a.mu.Unlock()
			a.releaseStubRefs(child, stub, diff)
			return
		}
		// desired > cur
		if stub != nil {
			rc := *stubRefcnt(stub)
			if rc >= ImmortalRefcnt {
				a.mu.Unlock()
				return
			}
			diff := desired - cur
			*stubRefcnt(stub) = rc + int64(diff)
			l = a.ensureLedgerLocked(owner)
			cr := l.children[child]
			cr.count = desired
			cr.stub = ptrAddr(stub)
			l.children[child] = cr
			a.mu.Unlock()
			return
		}
		if s, ok := a.reverseStub(child); ok {
			rc := *stubRefcnt(s)
			if rc >= ImmortalRefcnt {
				a.mu.Unlock()
				return
			}
			*stubRefcnt(s) = rc + int64(desired)
			l = a.ensureLedgerLocked(owner)
			l.children[child] = childRef{count: desired, stub: ptrAddr(s)}
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()
		if child.Kind() != KindNative && !ownerNeedsAllChildStubs(owner) {
			return
		}
		// Create the stub outside the arena lock. toStubRaw acquires one ref.
		s := a.toStubRaw(child)
		if s == nil {
			return
		}
		a.mu.Lock()
		visible = a.ownerVisible(owner)
		if child.Kind() != KindNative && !visible {
			a.mu.Unlock()
			a.releaseStubRefs(child, s, 1)
			return
		}
		l = a.ensureLedgerLocked(owner)
		cr := l.children[child]
		cr.count++
		cr.stub = ptrAddr(s)
		l.children[child] = cr
		a.mu.Unlock()
		// Loop to acquire any remaining references.
	}
}

// ownAdjust adds delta occurrences of child to owner. Negative delta releases.
func (a *ShadowArena) ownAdjust(owner, child Value, delta int) {
	if !arenaOwnershipActive.Load() || owner.ptr == nil || child.ptr == nil || delta == 0 {
		return
	}
	if isImmortalValue(child) || child.IsType() {
		return
	}
	if delta > 0 && !a.shouldRetainChild(owner, child, a.ownerVisible(owner)) {
		return
	}
	ownerPtr := uintptr(unsafe.Pointer(owner.HeaderPtr()))
	for {
		a.mu.Lock()
		visible := a.ownerVisible(owner)
		if delta > 0 && !a.shouldRetainChild(owner, child, visible) {
			a.mu.Unlock()
			return
		}
		l := a.ownerLedgerLocked(owner)
		var cr childRef
		if l != nil {
			cr = l.children[child]
		}
		if delta < 0 {
			if cr.count <= 0 {
				a.mu.Unlock()
				return
			}
			n := min(-delta, cr.count)
			cr.count -= n
			if cr.count == 0 {
				delete(l.children, child)
			} else {
				l.children[child] = cr
			}
			if len(l.children) == 0 {
				a.dropLedgerLocked(ownerPtr, l)
			}
			a.mu.Unlock()
			a.releaseStubRefs(child, addrPtr(cr.stub), n)
			return
		}
		// delta > 0
		if cr.stub != 0 {
			rc := *stubRefcnt(addrPtr(cr.stub))
			if rc >= ImmortalRefcnt {
				a.mu.Unlock()
				return
			}
			*stubRefcnt(addrPtr(cr.stub)) = rc + int64(delta)
			cr.count += delta
			l.children[child] = cr
			a.mu.Unlock()
			return
		}
		if s, ok := a.reverseStub(child); ok {
			rc := *stubRefcnt(s)
			if rc >= ImmortalRefcnt {
				a.mu.Unlock()
				return
			}
			add := int64(delta)
			if cr.count > 0 {
				add += int64(cr.count)
			}
			*stubRefcnt(s) = rc + add
			l = a.ensureLedgerLocked(owner)
			cr.count += delta
			cr.stub = ptrAddr(s)
			l.children[child] = cr
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()
		if child.Kind() != KindNative && !ownerNeedsAllChildStubs(owner) {
			return
		}
		s := a.toStubRaw(child)
		if s == nil {
			return
		}
		a.mu.Lock()
		visible = a.ownerVisible(owner)
		if child.Kind() != KindNative && !visible {
			a.mu.Unlock()
			a.releaseStubRefs(child, s, 1)
			return
		}
		l = a.ensureLedgerLocked(owner)
		cr = l.children[child]
		cr.count++
		cr.stub = ptrAddr(s)
		l.children[child] = cr
		a.mu.Unlock()
		delta--
		if delta == 0 {
			return
		}
	}
}

func (a *ShadowArena) OwnRetain(owner, child Value) {
	if !arenaOwnershipActive.Load() || owner.ptr == nil || child.ptr == nil {
		return
	}
	if isImmortalValue(child) || child.IsType() {
		return
	}
	if !a.shouldRetainChild(owner, child, a.ownerVisible(owner)) {
		return
	}
	a.ownAdjust(owner, child, 1)
}

func (a *ShadowArena) OwnRelease(owner, child Value) {
	if !arenaOwnershipActive.Load() || owner.ptr == nil || child.ptr == nil {
		return
	}
	if isImmortalValue(child) || child.IsType() {
		return
	}
	if !a.shouldRetainChild(owner, child, a.ownerVisible(owner)) {
		return
	}
	a.ownAdjust(owner, child, -1)
}

// OwnSteal records a stolen reference (already counted in stub's refcount) as
// owned by owner. If owner does not need to retain the child, the stolen ref is
// released.
func (a *ShadowArena) OwnSteal(owner, child Value, stub unsafe.Pointer) {
	if !arenaOwnershipActive.Load() || owner.ptr == nil || child.ptr == nil {
		return
	}
	if isImmortalValue(child) || child.IsType() {
		return
	}
	if stub == nil {
		a.OwnRetain(owner, child)
		return
	}
	a.mu.Lock()
	visible := a.ownerVisible(owner)
	if !a.shouldRetainChild(owner, child, visible) {
		a.mu.Unlock()
		a.releaseStubRefs(child, stub, 1)
		return
	}
	l := a.ensureLedgerLocked(owner)
	cr := l.children[child]
	if cr.stub == 0 {
		cr.stub = ptrAddr(stub)
	}
	cr.count++
	l.children[child] = cr
	a.mu.Unlock()
}

func (a *ShadowArena) OwnReplace(owner, old, new Value) {
	if old == new {
		return
	}
	a.OwnRelease(owner, old)
	a.OwnRetain(owner, new)
}

func (a *ShadowArena) OwnReplaceSteal(owner, old, new Value, newStub unsafe.Pointer) {
	if old == new {
		if newStub != nil {
			a.releaseStubRefs(new, newStub, 1)
		}
		return
	}
	a.OwnRelease(owner, old)
	a.OwnSteal(owner, new, newStub)
}

// OwnPop removes one occurrence of child from owner and returns a new reference
// to its stub, transferring the owner's retained reference when present.
func (a *ShadowArena) OwnPop(owner, child Value) unsafe.Pointer {
	if !arenaOwnershipActive.Load() || owner.ptr == nil || child.ptr == nil {
		return a.ToStub(child)
	}
	if isImmortalValue(child) || child.IsType() {
		return a.ToStub(child)
	}
	ownerPtr := uintptr(unsafe.Pointer(owner.HeaderPtr()))
	a.mu.Lock()
	l := a.ownerLedgerLocked(owner)
	if l != nil {
		if cr, ok := l.children[child]; ok && cr.count > 0 {
			cr.count--
			if cr.count == 0 {
				delete(l.children, child)
			} else {
				l.children[child] = cr
			}
			if len(l.children) == 0 {
				a.dropLedgerLocked(ownerPtr, l)
			}
			stub := addrPtr(cr.stub)
			if stub != nil {
				if cur, ok := a.reverseStub(child); ok && cur == stub {
					a.mu.Unlock()
					return stub
				}
			}
			a.mu.Unlock()
			return a.ToStub(child)
		}
	}
	a.mu.Unlock()
	return a.ToStub(child)
}

// OwnClear releases every retained reference owned by owner.
func (a *ShadowArena) OwnClear(owner Value) {
	if !arenaOwnershipActive.Load() || owner.ptr == nil {
		return
	}
	ownerPtr := uintptr(unsafe.Pointer(owner.HeaderPtr()))
	a.mu.Lock()
	l := a.ownerLedgerLocked(owner)
	if l == nil {
		a.mu.Unlock()
		return
	}
	type rel struct {
		child Value
		stub  uintptr
		count int
	}
	rels := make([]rel, 0, len(l.children))
	for child, cr := range l.children {
		if cr.count > 0 && cr.stub != 0 {
			rels = append(rels, rel{child, cr.stub, cr.count})
		}
	}
	l.children = nil
	a.dropLedgerLocked(ownerPtr, l)
	a.mu.Unlock()
	for _, r := range rels {
		a.releaseStubRefs(r.child, addrPtr(r.stub), r.count)
	}
}

// OwnDeactivate is called when an owner's C stub is deallocated. Non-native
// children no longer need stub references; KindNative children keep theirs
// because the Go owner still holds the C payload.
func (a *ShadowArena) OwnDeactivate(owner Value) {
	if !arenaOwnershipActive.Load() || owner.ptr == nil {
		return
	}
	ownerPtr := uintptr(unsafe.Pointer(owner.HeaderPtr()))
	a.clearOwnerVisible(owner)
	a.mu.Lock()
	l := a.ownerLedgerLocked(owner)
	if l == nil {
		a.mu.Unlock()
		return
	}
	type rel struct {
		child Value
		stub  uintptr
		count int
	}
	rels := make([]rel, 0, len(l.children))
	for child, cr := range l.children {
		if child.Kind() == KindNative {
			continue
		}
		if cr.stub != 0 && cr.count > 0 {
			rels = append(rels, rel{child, cr.stub, cr.count})
		}
		delete(l.children, child)
	}
	if len(l.children) == 0 {
		a.dropLedgerLocked(ownerPtr, l)
	}
	a.mu.Unlock()
	for _, r := range rels {
		a.releaseStubRefs(r.child, addrPtr(r.stub), r.count)
	}
	a.reconcileKindNativeChildren(owner)
}

func (a *ShadowArena) reconcileKindNativeChildren(owner Value) {
	if owner.ptr == nil || !isOwnerKind(owner.Kind()) {
		return
	}
	children := snapshotOwnerChildren(owner)
	counts := make(map[Value]int)
	for _, c := range children {
		if c.Kind() == KindNative && !isImmortalValue(c) && !c.IsType() {
			counts[c]++
		}
	}
	a.reconcileOwner(owner, counts)
}

// snapshotListItems copies a list's items without holding the list lock while
// calling into the arena.
func snapshotListItems(v Value) []Value {
	l := v.AsList()
	l.mu.RLock()
	items := make([]Value, len(l.Items))
	copy(items, l.Items)
	l.mu.RUnlock()
	return items
}

func snapshotTupleItems(v Value) []Value {
	t := v.AsTuple()
	items := make([]Value, len(t.Items))
	copy(items, t.Items)
	return items
}

func snapshotDictChildren(v Value) []Value {
	d := v.AsDict()
	if d.Live != nil {
		return nil
	}
	if d.rlockDict() {
		defer d.mu.RUnlock()
	}
	if sp := d.split; sp != nil {
		n := sp.keys.Count
		out := make([]Value, 0, n*2)
		for i := range n {
			out = append(out, sp.keys.Keys[i], sp.vals[i])
		}
		return out
	}
	out := make([]Value, 0, int(d.used)*2)
	for i := range d.Entries {
		e := &d.Entries[i]
		if e.Active {
			out = append(out, e.Key, e.Value)
		}
	}
	return out
}

func snapshotSetChildren(v Value) []Value {
	s := v.AsSet()
	locked := s.lockSet()
	out := make([]Value, 0, int(s.count))
	for i := range s.entries {
		e := &s.entries[i]
		if e.State == setEntryOccupied {
			out = append(out, e.Key)
		}
	}
	if locked {
		s.mu.Unlock()
	}
	return out
}

func snapshotInstanceSlots(v Value) []Value {
	inst := v.AsInstance()
	if !MultiThreadedFlag.Load() {
		out := make([]Value, len(inst.Slots))
		copy(out, inst.Slots)
		return out
	}
	mu := inst.lock()
	mu.RLock()
	out := make([]Value, len(inst.Slots))
	copy(out, inst.Slots)
	mu.RUnlock()
	return out
}

func snapshotOwnerChildren(v Value) []Value {
	switch v.Kind() {
	case KindList:
		return snapshotListItems(v)
	case KindTuple:
		return snapshotTupleItems(v)
	case KindDict:
		return snapshotDictChildren(v)
	case KindSet:
		return snapshotSetChildren(v)
	case KindInstance:
		return snapshotInstanceSlots(v)
	case KindCell:
		return []Value{v.AsCell().Value}
	case KindFunction:
		fn := v.AsFunction()
		out := make([]Value, 0, len(fn.Defaults)+len(fn.Closure)+1)
		out = append(out, fn.Code)
		out = append(out, fn.Defaults...)
		out = append(out, fn.Closure...)
		return out
	case KindMappingProxy:
		return []Value{v.AsMappingProxy().Mapping}
	case KindBoundMethod:
		bm := v.AsBoundMethod()
		return []Value{bm.Self, bm.Func}
	case KindProperty:
		p := v.AsProperty()
		return []Value{p.FGet, p.FSet, p.FDel, p.Doc}
	case KindSuper:
		return []Value{v.AsSuper().Self}
	case KindSlice:
		s := v.AsSlice()
		return []Value{s.Start, s.Stop, s.Step}
	case KindClassMethod:
		return []Value{v.AsClassMethod().Callable}
	case KindStaticMethod:
		return []Value{v.AsStaticMethod().Callable}
	case KindMemberDescr:
		return []Value{v.AsMemberDescr().Name}
	}
	return nil
}

func (a *ShadowArena) stubForChildLocked(v Value) unsafe.Pointer {
	if v.ptr == nil {
		return nil
	}
	if v.IsType() {
		return a.shadowTypeLocked(v.AsType())
	}
	if s, ok := a.reverseStub(v); ok {
		return s
	}
	return nil
}

func (a *ShadowArena) reconcileOwner(owner Value, counts map[Value]int) {
	a.mu.Lock()
	var existing []Value
	if l := a.ownerLedgerLocked(owner); l != nil {
		existing = make([]Value, 0, len(l.children))
		for child := range l.children {
			existing = append(existing, child)
		}
	}
	a.mu.Unlock()
	for child, desired := range counts {
		a.ownSetCount(owner, child, desired)
	}
	for _, child := range existing {
		if _, ok := counts[child]; !ok {
			a.ownSetCount(owner, child, 0)
		}
	}
}

func (a *ShadowArena) fillListTupleMirror(owner Value, items []Value) {
	a.mu.Lock()
	stub, ok := a.reverseStub(owner)
	if !ok {
		a.mu.Unlock()
		return
	}
	switch owner.Kind() {
	case KindList:
		if a.customStubs[uintptr(stub)].kind != customKindList {
			a.mu.Unlock()
			return
		}
		n := int(*(*int64)(unsafe.Add(stub, pyListSizeOff)))
		itemsPtr := *(*unsafe.Pointer)(unsafe.Add(stub, pyListItemsPtrOff))
		if itemsPtr != nil {
			limit := min(n, len(items))
			for i := range limit {
				storeOffHeapPtr(unsafe.Add(itemsPtr, i*8), a.stubForChildLocked(items[i]))
			}
		}
		a.listMirrorReady[uintptr(stub)] = struct{}{}
	case KindTuple:
		if a.customStubs[uintptr(stub)].kind != customKindTuple {
			a.mu.Unlock()
			return
		}
		n := int(*(*int64)(unsafe.Add(stub, pyTupleSizeOff)))
		limit := min(n, len(items))
		for i := range limit {
			storeOffHeapPtr(unsafe.Add(stub, pyTupleItemsOff+i*8), a.stubForChildLocked(items[i]))
		}
	}
	a.mu.Unlock()
}

// activateOwner marks owner C-visible and hydrates its children, iteratively
// activating any child owners that become reachable.
func (a *ShadowArena) activateOwner(root Value) {
	if !arenaOwnershipActive.Load() || root.ptr == nil || !isOwnerKind(root.Kind()) {
		return
	}
	queue := []Value{root}
	for len(queue) > 0 {
		owner := queue[0]
		queue = queue[1:]
		if owner.ptr == nil || !isOwnerKind(owner.Kind()) {
			continue
		}
		if owner.IsDict() && owner.AsDict().Live != nil {
			inst := owner.AsDict().Live
			queue = append(queue, Value{ptr: &inst.Header})
			continue
		}
		if a.ownerVisible(owner) {
			continue
		}
		a.visibleOwners.Store(uintptr(unsafe.Pointer(owner.HeaderPtr())), weak.Make(owner.HeaderPtr()))
		children := snapshotOwnerChildren(owner)
		counts := make(map[Value]int, len(children))
		for _, c := range children {
			if isImmortalValue(c) || c.IsType() {
				continue
			}
			counts[c]++
		}
		a.reconcileOwner(owner, counts)
		if owner.IsList() || owner.IsTuple() {
			a.fillListTupleMirror(owner, children)
		}
		for c := range counts {
			if !isOwnerKind(c.Kind()) || a.ownerVisible(c) {
				continue
			}
			a.mu.Lock()
			_, hasStub := a.reverse[c]
			a.mu.Unlock()
			if hasStub {
				queue = append(queue, c)
			}
		}
	}
}

// OwnershipActive reports whether any C stub has been materialized, enabling
// the ownership fast-path gate for VM hot loops.
func OwnershipActive() bool { return arenaOwnershipActive.Load() }

// Package-level helpers used by container/instance mutators.
func ownRetain(owner, child Value) {
	if !arenaOwnershipActive.Load() {
		return
	}
	GetDefaultArena().OwnRetain(owner, child)
}

func ownRelease(owner, child Value) {
	if !arenaOwnershipActive.Load() {
		return
	}
	GetDefaultArena().OwnRelease(owner, child)
}

func ownReplace(owner, old, new Value) {
	if !arenaOwnershipActive.Load() {
		return
	}
	GetDefaultArena().OwnReplace(owner, old, new)
}

func ownClear(owner Value) {
	if !arenaOwnershipActive.Load() {
		return
	}
	GetDefaultArena().OwnClear(owner)
}

func ownInitial(owner Value) {
	if !arenaOwnershipActive.Load() || owner.ptr == nil || !isPersistentOwnerKind(owner.Kind()) {
		return
	}
	a := GetDefaultArena()
	retain := func(c Value) {
		if a.shouldRetainChild(owner, c, false) {
			a.OwnRetain(owner, c)
		}
	}
	// Hot constructors (tuples/lists) must stay allocation-free when they
	// contain no KindNative payloads, so walk their storage directly instead
	// of snapshotting into a fresh slice.
	switch owner.Kind() {
	case KindTuple:
		for _, c := range owner.AsTuple().Items {
			retain(c)
		}
		return
	case KindList:
		l := owner.AsList()
		l.mu.RLock()
		for _, c := range l.Items {
			retain(c)
		}
		l.mu.RUnlock()
		return
	}
	for _, c := range snapshotOwnerChildren(owner) {
		retain(c)
	}
}

// Exported arena helpers for capi.
func ArenaOwnRetain(owner, child Value)  { GetDefaultArena().OwnRetain(owner, child) }
func ArenaOwnRelease(owner, child Value) { GetDefaultArena().OwnRelease(owner, child) }
func ArenaOwnSteal(owner, child Value, stub unsafe.Pointer) {
	GetDefaultArena().OwnSteal(owner, child, stub)
}
func ArenaOwnReplace(owner, old, new Value) { GetDefaultArena().OwnReplace(owner, old, new) }
func ArenaOwnReplaceSteal(owner, old, new Value, newStub unsafe.Pointer) {
	GetDefaultArena().OwnReplaceSteal(owner, old, new, newStub)
}
func ArenaOwnClear(owner Value) { GetDefaultArena().OwnClear(owner) }
func ArenaOwnPop(owner, child Value) unsafe.Pointer {
	return GetDefaultArena().OwnPop(owner, child)
}
func ArenaOwnActivate(owner Value) { GetDefaultArena().activateOwner(owner) }
