package vm

import "testing"

// The eight sparse side tables on VMCodeCache are backed by pagedTable so a
// code object that populates a handful of instruction offsets never allocates a
// table sized to its whole stream. The PIC slices that the hot dispatch loops
// (VM.runLoopWithGlobals, VM.runRegLoop) index directly stay flat, because
// paging them would require rewriting those loops and lose byte-identity. These
// tests pin the paged representation: sparsity, pointer stability across page
// growth, and the reset/clear semantics the cache lifecycle relies on.

// countPagedSlots reports how many T slots the paged table has allocated.
func countPagedSlots[T any](p *pagedTable[T]) int {
	n := 0
	for _, pg := range p.pages {
		if pg != nil {
			n += pagedPICSize
		}
	}
	return n
}

func TestPagedTableSparsityAndAllocationBound(t *testing.T) {
	var tbl pagedTable[[2]KwPICEntry]
	const codeLen = 512
	// Distant IPs spanned across pages 0, 0, 1, 1, 2 and 8.
	ips := []int{0, 31, 32, 63, 64, 256}
	for _, ip := range ips {
		e := tbl.ensure(ip)
		if e == nil {
			t.Fatalf("ensure(%d) returned nil", ip)
		}
		e[0].PosCount = ip
	}

	wantDir := (ips[len(ips)-1] >> pagedPICShift) + 1
	if len(tbl.pages) != wantDir {
		t.Fatalf("directory length = %d, want %d (highest touched page + 1)", len(tbl.pages), wantDir)
	}
	allocated := 0
	for _, pg := range tbl.pages {
		if pg != nil {
			allocated++
		}
	}
	if allocated != 4 {
		t.Fatalf("allocated page count = %d, want 4 distinct touched pages", allocated)
	}

	// A flat table would hold codeLen slots; the paged one holds only the four
	// touched pages.
	slots := countPagedSlots(&tbl)
	if slots >= codeLen {
		t.Fatalf("paged slots = %d, want far fewer than codeLen = %d", slots, codeLen)
	}
	if slots > 4*pagedPICSize {
		t.Fatalf("paged slots = %d, want at most %d", slots, 4*pagedPICSize)
	}

	for _, ip := range ips {
		got := tbl.get(ip)
		if got == nil || got[0].PosCount != ip {
			t.Fatalf("get(%d) = %+v, want PosCount %d", ip, got, ip)
		}
	}
	// Untouched pages stay nil and are never allocated by a read.
	if tbl.get(1024) != nil {
		t.Fatalf("get(1024) = %+v, want nil for untouched page", tbl.get(1024))
	}
	if tbl.get(-1) != nil {
		t.Fatalf("get(-1) must return nil for a negative IP")
	}
	if tbl.ensure(-1) != nil {
		t.Fatalf("ensure(-1) must return nil for a negative IP")
	}
}

func TestPagedTablePointerStabilityAcrossGrowth(t *testing.T) {
	var tbl pagedTable[setAttrICEntry]
	a := tbl.ensure(0)
	if a == nil {
		t.Fatal("ensure(0) returned nil")
	}
	a.slotIdx = 7

	// Force a directory growth far above the first page.
	b := tbl.ensure(300)
	if b == nil {
		t.Fatal("ensure(300) returned nil")
	}
	b.slotIdx = 9

	// Growing the directory must not relocate the page handed out earlier.
	if tbl.get(0) != a {
		t.Fatalf("get(0) = %p, want the original pointer %p", tbl.get(0), a)
	}
	if tbl.get(300) != b {
		t.Fatalf("get(300) = %p, want the original pointer %p", tbl.get(300), b)
	}
	if a == b {
		t.Fatal("distinct IPs must alias distinct entries")
	}

	// Mutation through the held pointer is observed by get.
	a.slotIdx = 42
	if got := tbl.get(0); got.slotIdx != 42 {
		t.Fatalf("get(0).slotIdx = %d, want 42", got.slotIdx)
	}
	if b.slotIdx != 9 {
		t.Fatalf("get(300).slotIdx = %d, want 9 (no aliasing)", b.slotIdx)
	}

	// ensure is idempotent for an already-present page.
	if tbl.ensure(0) != a {
		t.Fatal("ensure(0) returned a different pointer on a repeated call")
	}
}

func TestPagedTableResetAndClear(t *testing.T) {
	var tbl pagedTable[ConstKeyMapTemplate]
	tbl.ensure(5).Valid = true
	tbl.ensure(200).Valid = true
	if tbl.get(5) == nil || tbl.get(200) == nil {
		t.Fatal("entries missing after ensure")
	}

	tbl.clearEntries()
	if tbl.get(5) == nil || tbl.get(200) == nil {
		t.Fatal("clearEntries dropped pages; it must only zero entries")
	}
	if tbl.get(5).Valid || tbl.get(200).Valid {
		t.Fatal("clearEntries left stale entry data")
	}
	kept := tbl.get(5)
	if tbl.ensure(5) != kept {
		t.Fatal("ensure after clearEntries must reuse the kept page")
	}

	tbl.reset()
	if len(tbl.pages) != 0 {
		t.Fatalf("reset left %d directory entries", len(tbl.pages))
	}
	if tbl.get(5) != nil {
		t.Fatal("reset must drop every page")
	}
	if tbl.ensure(5) == nil {
		t.Fatal("ensure after reset must fault in a fresh page")
	}
}

func TestVMCodeCachePagedSideTablesAreSparse(t *testing.T) {
	code := make([]uint32, 512)
	for i := range code {
		code[i] = Encode(OP_NOP, 0, 0)
	}
	co := &CodeObject{Name: "sparse", Code: code, NumLocals: 1, MaxStackSize: 4}
	co.Init()
	v := NewVM()
	cc := v.cacheFor(co)

	ips := []int{0, 31, 256}
	for _, ip := range ips {
		cc.kwPIC.ensure(ip)
		cc.constKeyMaps.ensure(ip)
		cc.typeMethodPIC.ensure(ip)
		cc.setAttrIC.ensure(ip)
		cc.attrQueryPICExt.ensure(ip)
		cc.dictKwSplit.ensure(ip)
		cc.callKwSplit.ensure(ip)
		cc.regTransitionIC.ensure(ip)
	}

	tables := []struct {
		name string
		slot int
	}{
		{"kwPIC", countPagedSlots(&cc.kwPIC)},
		{"constKeyMaps", countPagedSlots(&cc.constKeyMaps)},
		{"typeMethodPIC", countPagedSlots(&cc.typeMethodPIC)},
		{"setAttrIC", countPagedSlots(&cc.setAttrIC)},
		{"attrQueryPICExt", countPagedSlots(&cc.attrQueryPICExt)},
		{"dictKwSplit", countPagedSlots(&cc.dictKwSplit)},
		{"callKwSplit", countPagedSlots(&cc.callKwSplit)},
		{"regTransitionIC", countPagedSlots(&cc.regTransitionIC)},
	}
	for _, tb := range tables {
		if tb.slot == 0 {
			t.Fatalf("%s allocated no slots after ensure", tb.name)
		}
		if tb.slot >= len(co.Code) {
			t.Fatalf("%s allocated %d slots, want far fewer than len(co.Code)=%d", tb.name, tb.slot, len(co.Code))
		}
	}
}
