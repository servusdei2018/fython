package sre

// Compile-time multi-branch first-byte dispatch for alternations that cannot
// use the capture-free ASCII DFA (capture groups, look-around, backrefs,
// conditionals, lazy/possessive quantifiers). The backtracking spine compiles
// an N-way alternation to N-1 chained opSplit instructions walked one at a
// time per candidate byte; for a shared head split we instead precompute, for
// every ASCII byte, exactly which branches could possibly match starting with
// that byte, in original source order.
//
// The table is a pure superset-safe accelerator: a branch is a candidate for a
// byte when it is nullable/unbounded/unknown (branchMask reports ok=false) or
// when the byte is in its bounded first-byte set. Pruning is therefore only
// ever applied to branches that provably cannot match on the current byte, so
// capture groups, lastindex, backrefs, look-arounds and backtracking order are
// byte-for-byte identical to the unindexed spine.
//
// slots[b] encodes one of three outcomes for the byte b := subject[pos]
// (0x00..0x7F):
//
//	0                       no branch can match -> fail and backtrack
//	1+ordinal (1..N)        exactly one branch matches -> jump straight to it
//	altMultiFlag|offset     K >= 2 branches match -> altPool[offset] holds K,
//	                        then the K branch ordinals in source order
//
// All offsets are absolute indices into Regexp.altPool and fit in 15 bits.
// Tables and the pool are built once during Compile and never mutated
// afterwards, so a shared compiled Regexp stays race-free.

// altMultiFlag marks a slots entry as a multi-candidate (K >= 2) encoding; the
// low 15 bits are an absolute offset into Regexp.altPool.
const altMultiFlag = 0x8000

// altSite records a maximal top-level alternation emitted as an opSplit chain:
// head is the first opSplit and targets holds each branch's entry pc in source
// order.
type altSite struct {
	head    int
	targets []int
}

// altDispatchTable is an immutable, 128-entry first-byte dispatch table for one
// alternation. targets[ordinal] is the entry pc of the branch with that
// ordinal.
type altDispatchTable struct {
	slots   [128]uint16
	targets []uint32
}

// buildAltDispatchTables computes and attaches first-byte dispatch tables for
// every eligible site. A table is built only when it actually prunes work
// (N >= 3 and at least one byte excludes or dead-ends a branch); trivial
// all-wildcard alternations are left on the plain opSplit spine.
func buildAltDispatchTables(re *Regexp, sites []altSite) {
	if len(sites) == 0 {
		return
	}
	var tables []altDispatchTable
	var pool []uint32
	for si := range sites {
		s := &sites[si]
		n := len(s.targets)
		if n < 3 || s.head < 0 || s.head >= len(re.prog) || n >= 0x7fff {
			continue
		}
		masks := make([][4]uint64, n)
		known := make([]bool, n)
		for i, t := range s.targets {
			if t < 0 || t >= len(re.prog) {
				known[i] = false
				continue
			}
			m, ok := branchMask(re.prog, t, 0)
			masks[i] = m
			known[i] = ok
		}

		// Per-byte candidate ordinal lists, in source order.
		var lists [128][]uint16
		prune := false
		for b := range 128 {
			var l []uint16
			for i := range n {
				if !known[i] || (masks[i][b>>6]>>(uint(b)&63))&1 != 0 {
					l = append(l, uint16(i))
				}
			}
			lists[b] = l
			if len(l) < n {
				// len 0 (dead byte) or a pruned subset both prune work.
				prune = true
			}
		}
		if !prune {
			continue
		}

		var slots [128]uint16
		var local []uint32
		seen := make(map[string]int, 8)
		keybuf := make([]byte, 0, 2*n)
		okTable := true
		for b := 0; b < 128 && okTable; b++ {
			l := lists[b]
			switch {
			case len(l) == 0:
				slots[b] = 0
			case len(l) == 1:
				slots[b] = l[0] + 1
			default:
				keybuf = keybuf[:0]
				for _, o := range l {
					keybuf = append(keybuf, byte(o), byte(o>>8))
				}
				ks := string(keybuf)
				off, found := seen[ks]
				if !found {
					off = len(pool) + len(local)
					if off < 0 || off > altMultiFlag-1-len(l) {
						okTable = false
						break
					}
					local = append(local, uint32(len(l)))
					for _, o := range l {
						local = append(local, uint32(o))
					}
					seen[ks] = off
				}
				slots[b] = altMultiFlag | uint16(off)
			}
		}
		if !okTable {
			continue
		}

		pool = append(pool, local...)
		table := altDispatchTable{slots: slots}
		table.targets = make([]uint32, n)
		for i, t := range s.targets {
			table.targets[i] = uint32(t)
		}
		re.prog[s.head].altIdx = int32(len(tables) + 1)
		tables = append(tables, table)
	}
	re.altTables = tables
	re.altPool = pool
}
