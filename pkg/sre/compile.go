package sre

import (
	"sync"
	"sync/atomic"
	"unicode"
)

type opcode uint8

const (
	opChar opcode = iota
	opCharFold
	opAny
	opAnyNL
	opSet
	opSplit // x = preferred pc, y = alternative pc
	opJmp
	opSave
	opAt
	opBackref
	opLook       // lookahead: x = after, neg
	opLookBehind // x = after, y = width, neg
	opAtomic     // x = after
	opSubEnd
	opCond // x = group, y = else pc
	opLoopInit
	opLoop // x = reg base, y = exit pc
	opRepeat
	opMatch
)

const (
	flGreedy uint8 = 1 << iota
	flAscii
	flNeg
	flPossessive
	flLowerOnly
)

var (
	foldCanonTable [65536]int32
	lowerTable     [65536]int32
	canonHead      [65536]int32
	canonNext      [65536]int32
	foldTablesOnce sync.Once
)

func ensureFoldTables() {
	foldTablesOnce.Do(func() {
		for r := range 65536 {
			rr := rune(r)
			lo := unicode.ToLower(rr)
			up := unicode.ToUpper(rr)
			m := min(rr, lo, up, unicode.ToLower(up), unicode.ToUpper(lo))
			foldCanonTable[r] = m
			lowerTable[r] = lo
			canonHead[r] = -1
			canonNext[r] = -1
		}
		for r := range 65536 {
			c := foldCanonTable[r]
			canonNext[r] = canonHead[c]
			canonHead[c] = int32(r)
		}
	})
}

func foldEqual(a, b rune, ascii bool) bool {
	if a == b {
		return true
	}
	if ascii {
		if 'A' <= a && a <= 'Z' && a+32 == b {
			return true
		}
		if 'A' <= b && b <= 'Z' && b+32 == a {
			return true
		}
		return false
	}
	if a < 65536 && b < 65536 {
		ensureFoldTables()
		return foldCanonTable[a] == foldCanonTable[b]
	}
	if unicode.ToLower(a) == unicode.ToLower(b) {
		return true
	}
	if unicode.ToUpper(a) == unicode.ToUpper(b) {
		return true
	}
	if unicode.ToLower(unicode.ToUpper(a)) == unicode.ToLower(unicode.ToUpper(b)) {
		return true
	}
	if unicode.ToUpper(unicode.ToLower(a)) == unicode.ToUpper(unicode.ToLower(b)) {
		return true
	}
	return false
}

func lowerEqual(a, b rune, ascii bool) bool {
	if a == b {
		return true
	}
	if ascii {
		if 'A' <= a && a <= 'Z' && a+32 == b {
			return true
		}
		if 'A' <= b && b <= 'Z' && b+32 == a {
			return true
		}
		return false
	}
	if a < 65536 && b < 65536 {
		ensureFoldTables()
		return lowerTable[a] == lowerTable[b]
	}
	return unicode.ToLower(a) == unicode.ToLower(b)
}

type inst struct {
	op    opcode
	sub   opcode // single-character matcher kind for opRepeat
	flags uint8
	r     rune
	x, y  int
	min   int
	max   int
	set   *charSet
	// xMask guards the preferred branch of opSplit: when set, the branch
	// starting at x can only match subjects whose first byte is in the
	// bitmap, so the matcher may jump straight to y.
	xMask    [4]uint64
	yMask    [4]uint64
	xHasMask bool
	yHasMask bool
	// altIdx, when > 0, marks this opSplit as the head of a multi-branch
	// alternation whose first-byte dispatch table lives at
	// Regexp.altTables[altIdx-1]. It is 0 for every other instruction. The
	// field occupies the struct's trailing alignment padding, so inst does
	// not grow.
	altIdx int32
}

// Regexp is a compiled Python regular expression.
type Regexp struct {
	Pattern    []rune
	Flags      int
	IsBytes    bool
	NumGroups  int
	GroupIndex map[string]int
	GroupNames []string // indexed by group number, "" when unnamed

	prog             []inst
	nregs            int
	prefix           []rune
	asciiPrefix      []byte
	nonASCIIPrefix   bool
	hasFirst         bool
	firstLit         rune
	firstFold        bool
	hasFirstMask     bool
	firstMask        [4]uint64
	bosOnly          bool
	matcherPool      sync.Pool
	asciiMatcherPool sync.Pool

	// ASCII DFA lifecycle. dfaEligible is set once at the end of Compile; the
	// DFA itself is built lazily on first ExecASCIIIntoWithState and only for
	// patterns that are actually executed.
	dfaEligible bool
	dfaOnce     sync.Once
	dfaSearch   atomic.Pointer[asciiDFA]
	dfaFull     atomic.Pointer[asciiDFA]

	// altTables holds immutable first-byte dispatch tables for eligible
	// multi-branch alternations, indexed by inst.altIdx-1. altPool is the
	// shared overflow pool backing the >=2-candidate byte slots (offsets are
	// absolute indices into it). Both are written only during Compile and
	// read-only afterwards, so a compiled Regexp may be shared across
	// goroutines without synchronisation.
	altTables []altDispatchTable
	altPool   []uint32
}

// Compile parses and compiles a pattern. For bytes patterns every rune must
// be below 256.
func Compile(pattern []rune, flags int, isBytes bool) (*Regexp, error) {
	pr, err := parse(pattern, flags, isBytes)
	if err != nil {
		return nil, err
	}
	re := &Regexp{
		Pattern:    append([]rune(nil), pattern...),
		IsBytes:    isBytes,
		NumGroups:  pr.ngroups,
		GroupIndex: pr.names,
		GroupNames: make([]string, pr.ngroups+1),
	}
	for gid, name := range pr.groupNm {
		re.GroupNames[gid] = name
	}
	re.Flags = pr.flags
	if !isBytes && re.Flags&FlagASCII == 0 {
		re.Flags |= FlagUnicode
	}
	c := &compiler{re: re, groupWidths: buildGroupWidths(pr.root, pr.ngroups), groupNodes: collectGroupNodes(pr.root)}
	if err := c.compile(pr.root); err != nil {
		return nil, err
	}
	c.emit(inst{op: opMatch})
	re.prog = c.prog
	re.nregs = c.nregs
	if len(re.prog) > 0 {
		if re.prog[0].op == opAt && (atKind(re.prog[0].x) == atBOS || atKind(re.prog[0].x) == atBOL) {
			re.bosOnly = true
		}
		startPC := 0
		for startPC < len(re.prog) && re.prog[startPC].op == opSave {
			startPC++
		}
		if startPC < len(re.prog) {
			first := &re.prog[startPC]
			if first.op == opAt && (atKind(first.x) == atBOS || atKind(first.x) == atBOL) {
				re.bosOnly = true
			}
			switch {
			case first.op == opChar:
				re.hasFirst = true
				re.firstLit = first.r
				var pref []rune
				for pc := startPC; pc < len(re.prog); pc++ {
					if re.prog[pc].op == opSave {
						continue
					}
					if re.prog[pc].op == opChar {
						pref = append(pref, re.prog[pc].r)
						continue
					}
					break
				}
				if len(pref) > 1 {
					re.prefix = pref
					ap := make([]byte, len(pref))
					asciiPref := true
					for i, r := range pref {
						if uint32(r) >= 128 {
							asciiPref = false
							break
						}
						ap[i] = byte(r)
					}
					if asciiPref {
						re.asciiPrefix = ap
					} else {
						re.nonASCIIPrefix = true
					}
				}
			case first.op == opCharFold:
				re.hasFirst = true
				re.firstLit = first.r
				re.firstFold = true
			case first.op == opSet && first.set != nil:
				re.hasFirstMask = true
				for b := range 256 {
					if first.set.has(rune(b)) {
						re.firstMask[b>>6] |= 1 << (uint(b) & 63)
					}
				}
			default:
				if m, ok := branchMask(re.prog, startPC, 0); ok {
					re.hasFirstMask = true
					re.firstMask = m
				}
			}
		}
	}
	for i := range re.prog {
		if re.prog[i].op == opSplit {
			if m, ok := branchMask(re.prog, re.prog[i].x, 0); ok {
				re.prog[i].xMask = m
				re.prog[i].xHasMask = true
			}
			if m, ok := branchMask(re.prog, re.prog[i].y, 0); ok {
				re.prog[i].yMask = m
				re.prog[i].yHasMask = true
			}
		}
	}
	buildAltDispatchTables(re, c.altSites)
	re.matcherPool.New = func() any {
		return &matcher{
			re:   re,
			prog: re.prog,
			caps: make([]int, 2*(re.NumGroups+1)),
			regs: make([]int, re.nregs),
		}
	}
	re.dfaEligible = canBuildASCII_DFA(re)
	return re, nil
}

// branchMask computes the set of ASCII first bytes for the code at pc as a
// 256-bit bitmap. It reports false when the branch may match without
// consuming a byte (empty match) or starts with a construct whose first set
// cannot be bounded cheaply; callers then skip filtering for that branch.
// The result is always a superset-safe guard: filtering only skips branches
// that provably fail on the current subject byte.
func branchMask(prog []inst, pc, depth int) ([4]uint64, bool) {
	var out [4]uint64
	if depth > 16 || pc < 0 || pc >= len(prog) {
		return out, false
	}
	in := &prog[pc]
	switch in.op {
	case opChar:
		if in.r >= 0 && in.r < 256 {
			out[in.r>>6] |= 1 << (uint(in.r) & 63)
		}
		return out, true
	case opCharFold:
		ensureFoldTables()
		for b := range rune(256) {
			if foldCanonTable[b] == in.r || (in.flags&flAscii != 0 && foldEqual(b, in.r, true)) {
				out[b>>6] |= 1 << (uint(b) & 63)
			}
		}
		return out, true
	case opSet:
		if in.set == nil {
			return out, false
		}
		for b := range 256 {
			if in.set.has(rune(b)) {
				out[b>>6] |= 1 << (uint(b) & 63)
			}
		}
		return out, true
	case opAny:
		out = [4]uint64{^uint64(0), ^uint64(0), ^uint64(0), ^uint64(0)}
		out['\n'>>6] &^= 1 << (uint('\n') & 63)
		return out, true
	case opAnyNL:
		out = [4]uint64{^uint64(0), ^uint64(0), ^uint64(0), ^uint64(0)}
		return out, true
	case opSave, opAt:
		return branchMask(prog, pc+1, depth+1)
	case opJmp:
		return branchMask(prog, in.x, depth+1)
	case opSplit:
		xm, ok := branchMask(prog, in.x, depth+1)
		if !ok {
			return out, false
		}
		ym, ok := branchMask(prog, in.y, depth+1)
		if !ok {
			return out, false
		}
		for i := range 4 {
			out[i] = xm[i] | ym[i]
		}
		return out, true
	case opRepeat:
		if in.min <= 0 {
			return out, false
		}
		switch in.sub {
		case opChar:
			if in.r >= 0 && in.r < 256 {
				out[in.r>>6] |= 1 << (uint(in.r) & 63)
			}
			return out, true
		case opCharFold:
			ensureFoldTables()
			for b := range rune(256) {
				if foldCanonTable[b] == in.r || (in.flags&flAscii != 0 && foldEqual(b, in.r, true)) {
					out[b>>6] |= 1 << (uint(b) & 63)
				}
			}
			return out, true
		case opSet:
			if in.set == nil {
				return out, false
			}
			for b := range 256 {
				if in.set.has(rune(b)) {
					out[b>>6] |= 1 << (uint(b) & 63)
				}
			}
			return out, true
		}
		return out, false
	default:
		return out, false
	}
}

type compiler struct {
	re          *Regexp
	prog        []inst
	nregs       int
	groupWidths []groupWidth
	groupNodes  map[int]*node
	altSites    []altSite
}

func (c *compiler) emit(in inst) int {
	c.prog = append(c.prog, in)
	return len(c.prog) - 1
}

func isSimple(n *node) bool {
	return n.kind == nLit || n.kind == nAny || n.kind == nSet
}

func (c *compiler) singleInst(n *node) inst {
	switch n.kind {
	case nLit:
		if n.fold {
			in := inst{op: opCharFold, r: canon(n.r, n.ascii)}
			if n.ascii {
				in.flags |= flAscii
			}
			return in
		}
		return inst{op: opChar, r: n.r}
	case nAny:
		if n.dotall {
			return inst{op: opAnyNL}
		}
		return inst{op: opAny}
	default:
		n.set.init()
		return inst{op: opSet, set: n.set}
	}
}

func (c *compiler) compile(n *node) error {
	switch n.kind {
	case nEmpty:
	case nLit, nAny, nSet:
		c.emit(c.singleInst(n))
	case nCat:
		for _, k := range n.kids {
			if err := c.compile(k); err != nil {
				return err
			}
		}
	case nAlt:
		var jumps []int
		var targets []int
		head := -1
		for i, k := range n.kids {
			if i == len(n.kids)-1 {
				targets = append(targets, len(c.prog))
				if err := c.compile(k); err != nil {
					return err
				}
				break
			}
			sp := c.emit(inst{op: opSplit})
			if head < 0 {
				head = sp
			}
			c.prog[sp].x = len(c.prog)
			targets = append(targets, c.prog[sp].x)
			if err := c.compile(k); err != nil {
				return err
			}
			jumps = append(jumps, c.emit(inst{op: opJmp}))
			c.prog[sp].y = len(c.prog)
		}
		for _, j := range jumps {
			c.prog[j].x = len(c.prog)
		}
		if head >= 0 && len(n.kids) >= 3 {
			c.altSites = append(c.altSites, altSite{head: head, targets: targets})
		}
	case nGroup:
		c.emit(inst{op: opSave, x: 2 * n.idx})
		if err := c.compile(n.kids[0]); err != nil {
			return err
		}
		c.emit(inst{op: opSave, x: 2*n.idx + 1})
	case nBackref:
		in := inst{op: opBackref, x: n.idx}
		if n.fold {
			in.sub = opCharFold
			in.flags |= flLowerOnly
			if n.ascii {
				in.flags |= flAscii
			}
		}
		c.emit(in)
	case nAt:
		in := inst{op: opAt, x: int(n.at)}
		if n.ascii {
			in.flags |= flAscii
		}
		c.emit(in)
	case nAtomic:
		at := c.emit(inst{op: opAtomic})
		if err := c.compile(n.kids[0]); err != nil {
			return err
		}
		c.emit(inst{op: opSubEnd})
		c.prog[at].x = len(c.prog)
	case nLook:
		if n.ahead {
			at := c.emit(inst{op: opLook})
			if n.neg {
				c.prog[at].flags |= flNeg
			}
			if err := c.compile(n.kids[0]); err != nil {
				return err
			}
			c.emit(inst{op: opSubEnd})
			c.prog[at].x = len(c.prog)
		} else {
			_, groupNodes := groupMaps(c)
			lo, hi, ok := widthWithGroups(n.kids[0], groupNodes, c.groupWidths, make(map[int]bool))
			if !ok || lo != hi {
				return &Error{Msg: "look-behind requires fixed-width pattern", Pos: -1}
			}
			at := c.emit(inst{op: opLookBehind, y: lo})
			if n.neg {
				c.prog[at].flags |= flNeg
			}
			if err := c.compile(n.kids[0]); err != nil {
				return err
			}
			c.emit(inst{op: opSubEnd})
			c.prog[at].x = len(c.prog)
		}
	case nCond:
		cond := c.emit(inst{op: opCond, x: n.idx})
		if err := c.compile(n.kids[0]); err != nil {
			return err
		}
		jmp := c.emit(inst{op: opJmp})
		c.prog[cond].y = len(c.prog)
		if err := c.compile(n.kids[1]); err != nil {
			return err
		}
		c.prog[jmp].x = len(c.prog)
	case nRepeat:
		return c.compileRepeat(n)
	}
	return nil
}

func (c *compiler) compileRepeat(n *node) error {
	child := n.kids[0]
	if n.max == 0 {
		return nil
	}
	if n.min == 1 && n.max == 1 {
		return c.compile(child)
	}
	if isSimple(child) {
		in := c.singleInst(child)
		rep := inst{op: opRepeat, sub: in.op, r: in.r, set: in.set, flags: in.flags & flAscii, min: n.min, max: n.max}
		if n.greedy {
			rep.flags |= flGreedy
		}
		if n.possessive {
			rep.flags |= flPossessive
			rep.flags |= flGreedy
		}
		c.emit(rep)
		return nil
	}
	if n.possessive {
		inner := *n
		inner.possessive = false
		inner.greedy = true
		return c.compile(&node{kind: nAtomic, kids: []*node{&inner}})
	}
	if n.min == 0 && n.max == 1 {
		sp := c.emit(inst{op: opSplit})
		bodyStart := len(c.prog)
		if err := c.compile(child); err != nil {
			return err
		}
		end := len(c.prog)
		if n.greedy {
			c.prog[sp].x, c.prog[sp].y = bodyStart, end
		} else {
			c.prog[sp].x, c.prog[sp].y = end, bodyStart
		}
		return nil
	}
	reg := c.nregs
	c.nregs += 2
	c.emit(inst{op: opLoopInit, x: reg})
	loop := c.emit(inst{op: opLoop, x: reg, min: n.min, max: n.max})
	if n.greedy {
		c.prog[loop].flags |= flGreedy
	}
	if err := c.compile(child); err != nil {
		return err
	}
	c.emit(inst{op: opJmp, x: loop})
	c.prog[loop].y = len(c.prog)
	return nil
}

type groupWidth struct {
	lo, hi int
	fixed  bool
}

func groupMaps(c *compiler) ([]groupWidth, map[int]*node) {
	return c.groupWidths, c.groupNodes
}

func collectGroupNodes(root *node) map[int]*node {
	groupNodes := make(map[int]*node)
	if root == nil {
		return groupNodes
	}
	var walk func(n *node)
	walk = func(n *node) {
		if n == nil {
			return
		}
		if n.kind == nGroup {
			if _, exists := groupNodes[n.idx]; !exists {
				groupNodes[n.idx] = n
			}
		}
		for _, k := range n.kids {
			walk(k)
		}
	}
	walk(root)
	return groupNodes
}

func buildGroupWidths(root *node, ngroups int) []groupWidth {
	gw := make([]groupWidth, ngroups+1)
	if root == nil || ngroups == 0 {
		return gw
	}
	groupNodes := collectGroupNodes(root)
	for gid := 1; gid <= ngroups; gid++ {
		gn, found := groupNodes[gid]
		if !found || len(gn.kids) == 0 {
			continue
		}
		l, h, good := widthWithGroups(gn.kids[0], groupNodes, gw, make(map[int]bool))
		if good && l == h {
			gw[gid] = groupWidth{lo: l, hi: h, fixed: true}
		}
	}
	return gw
}

func widthWithGroups(n *node, groupNodes map[int]*node, gw []groupWidth, visiting map[int]bool) (lo, hi int, ok bool) {
	switch n.kind {
	case nEmpty, nAt, nLook:
		return 0, 0, true
	case nLit, nAny, nSet:
		return 1, 1, true
	case nBackref:
		if gw != nil && n.idx >= 1 && n.idx < len(gw) && gw[n.idx].fixed {
			return gw[n.idx].lo, gw[n.idx].hi, true
		}
		return 0, 0, false
	case nCat:
		for _, k := range n.kids {
			l, h, ok := widthWithGroups(k, groupNodes, gw, visiting)
			if !ok {
				return 0, 0, false
			}
			lo += l
			hi += h
		}
		return lo, hi, true
	case nAlt:
		first := true
		for _, k := range n.kids {
			l, h, ok := widthWithGroups(k, groupNodes, gw, visiting)
			if !ok {
				return 0, 0, false
			}
			if first {
				lo, hi = l, h
				first = false
			} else {
				if l < lo {
					lo = l
				}
				if h > hi {
					hi = h
				}
			}
		}
		return lo, hi, true
	case nGroup, nAtomic:
		return widthWithGroups(n.kids[0], groupNodes, gw, visiting)
	case nRepeat:
		l, h, ok := widthWithGroups(n.kids[0], groupNodes, gw, visiting)
		if !ok {
			return 0, 0, false
		}
		if n.max < 0 {
			if h != 0 {
				return 0, 0, false
			}
			return 0, 0, true
		}
		return l * n.min, h * n.max, true
	case nCond:
		l1, h1, ok1 := widthWithGroups(n.kids[0], groupNodes, gw, visiting)
		l2, h2, ok2 := widthWithGroups(n.kids[1], groupNodes, gw, visiting)
		if !ok1 || !ok2 {
			return 0, 0, false
		}
		if l2 < l1 {
			l1 = l2
		}
		if h2 > h1 {
			h1 = h2
		}
		return l1, h1, true
	}
	return 0, 0, false
}

// canon returns a canonical representative of r's case-folding orbit.
func canon(r rune, ascii bool) rune {
	if ascii {
		if r >= 'A' && r <= 'Z' {
			return r + 32
		}
		return r
	}
	if r < 65536 {
		ensureFoldTables()
		return foldCanonTable[r]
	}
	m := r
	if lo := unicode.ToLower(r); lo < m {
		m = lo
	}
	if up := unicode.ToUpper(r); up < m {
		m = up
	}
	if loUp := unicode.ToLower(unicode.ToUpper(r)); loUp < m {
		m = loUp
	}
	if upLo := unicode.ToUpper(unicode.ToLower(r)); upLo < m {
		m = upLo
	}
	return m
}

func isWordRune(r rune, ascii bool) bool {
	if r < 0x80 {
		return r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
	}
	if ascii {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

func isDigitRune(r rune, ascii bool) bool {
	if r < 0x80 {
		return r >= '0' && r <= '9'
	}
	if ascii {
		return false
	}
	return unicode.Is(unicode.Nd, r)
}

func isSpaceRune(r rune, ascii bool) bool {
	if r < 0x80 {
		return r == ' ' || (r >= 9 && r <= 13) || (r >= 0x1c && r <= 0x1f && !ascii)
	}
	if ascii {
		return false
	}
	return r == 0x85 || unicode.IsSpace(r)
}

func catMatch(cat catKind, r rune, ascii bool) bool {
	switch cat {
	case catDigit:
		return isDigitRune(r, ascii)
	case catNotDigit:
		return !isDigitRune(r, ascii)
	case catSpace:
		return isSpaceRune(r, ascii)
	case catNotSpace:
		return !isSpaceRune(r, ascii)
	case catWord:
		return isWordRune(r, ascii)
	case catNotWord:
		return !isWordRune(r, ascii)
	}
	return false
}

func (cs *charSet) itemsMatch(r rune) bool {
	for i := range cs.items {
		it := &cs.items[i]
		if it.cat != catNone {
			if catMatch(it.cat, r, cs.ascii) {
				return true
			}
		} else if r >= it.lo && r <= it.hi {
			return true
		}
	}
	return false
}

func (cs *charSet) slow(r rune) bool {
	in := cs.itemsMatch(r)
	if !in && cs.fold {
		if cs.ascii {
			if r >= 'a' && r <= 'z' {
				in = cs.itemsMatch(r - 32)
			} else if r >= 'A' && r <= 'Z' {
				in = cs.itemsMatch(r + 32)
			}
		} else {
			ensureFoldTables()
			c := canon(r, false)
			if c < 65536 {
				for s := canonHead[c]; s >= 0 && !in; s = canonNext[s] {
					in = cs.itemsMatch(s)
				}
			} else {
				in = cs.itemsMatch(unicode.ToLower(r)) ||
					cs.itemsMatch(unicode.ToUpper(r)) ||
					cs.itemsMatch(unicode.ToLower(unicode.ToUpper(r))) ||
					cs.itemsMatch(unicode.ToUpper(unicode.ToLower(r)))
			}
		}
	}
	return in != cs.negate
}

func (cs *charSet) init() {
	for i := range rune(256) {
		if cs.slow(i) {
			cs.table[i] = true
			cs.latinBits[i>>3] |= 1 << (uint(i) & 7)
		}
	}
}

func (cs *charSet) has(r rune) bool {
	if uint32(r) < 256 {
		return cs.table[r]
	}
	return cs.slow(r)
}
