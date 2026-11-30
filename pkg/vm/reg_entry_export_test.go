package vm

// RegEntryState reports, for the inline cache this VM uses for co, whether the
// OP_ENTER_REG entry patch is currently installed and whether that fast path
// was permanently retired after a failed entry guard.
//
// It is declared in a _test.go file so production builds (make build and
// make build-pgo) never compile it and gain no public API surface. The bridge
// lets the external tier-2 entry-guard tests assert that the guard is applied
// at most once per cache without leaving anything in the shipped package.
func (vm *VM) RegEntryState(co *CodeObject) (installed, blocked bool) {
	if co == nil {
		return false, false
	}
	cache := vm.cacheFor(co)
	if cache == nil {
		return false, false
	}
	return cache.regEntryInstalled, cache.regEntryBlocked
}
