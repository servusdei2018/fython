package sre

// asciiDFA implements a lazily-built, bounded, priority-preserving DFA over the
// ASCII plane for a conservative subset of programs: capture-free, no
// look-around, no conditionals, greedy-only quantifiers, and -- new -- arbitrary
// zero-width anchors (\A \Z ^ $ \b \B) with full boundary-context support.
//
// Boundary context (numRC = number of context symbols per state): a state knows
// its LEFT context (the byte immediately before the match attempt, or BOF) and
// resolves RIGHT context at transition time from the byte being consumed
// (or EOS at endpos). Anchors are evaluated exactly like asciiMatcher.atMatch
// (the local parity oracle), which inspects ABSOLUTE text[pos-1] for left
// context even when pos > 0, and hard-bounds right context at endpos.
//
// Priority (leftmost-first) parity comes from subset construction over the
// ordered epsilon-closure with accept-cut: once opMatch is reached in a closure
// walk, lower-priority threads stop expanding. The full-match variant omits the
// cut, traversing exactly to endpos and accepting only at EOS.
//
// The DFA is immutable once built and read lock-free; built at most once
// (sync.Once), bounded by maxDFAStates; permanently ineligible (nil) on cap
// overflow or on any construct this file does not model exactly.

const (
	maxDFAStates   = 256
	maxDFANFANodes = 4096
)

type dfaNodeKind uint8

const (
	nkConsume dfaNodeKind = iota
	nkSplit
	nkMatch
	nkAssert
)

type dfaNode struct {
	kind  dfaNodeKind
	sub   opcode
	r     rune
	flags uint8
	set   *charSet
	next  int
	x, y  int
	at    atKind
	mask  [2]uint64
}

type lbClass uint8

const (
	lbBOS lbClass = iota
	lbNL
	lbWORD
	lbOTHER
	numLBClasses
)

func classifyByte(b byte) lbClass {
	if b == '\n' {
		return lbNL
	}
	if b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') {
		return lbWORD
	}
	return lbOTHER
}

type asciiDFA struct {
	numClasses  int
	numSyms     int
	hasLast     bool
	classOf     [128]uint8
	trans       []uint16
	acceptEdge  []bool
	acceptEnd   []bool
	nonempty    []bool
	startByLeft [numLBClasses]uint16
}

func (re *Regexp) dfaForMode(mode Mode) *asciiDFA {
	if !re.dfaEligible {
		return nil
	}
	re.dfaOnce.Do(re.buildDFA)
	if mode == ModeFullMatch {
		return re.dfaFull.Load()
	}
	return re.dfaSearch.Load()
}

func canBuildASCII_DFA(re *Regexp) bool {
	if re.NumGroups > 0 {
		return false
	}
	for i := range re.prog {
		in := &re.prog[i]
		switch in.op {
		case opChar, opCharFold, opAny, opAnyNL, opSet, opSplit, opJmp, opMatch, opLoopInit:
			// Modelled exactly.
		case opAt:
			if in.x < int(atBOL) || in.x > int(atNotWordB) {
				return false
			}
		case opRepeat:
			if in.flags&flGreedy == 0 || in.flags&flPossessive != 0 {
				return false
			}
		case opLoop:
			if in.flags&flGreedy == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (re *Regexp) buildDFA() {
	b := &dfaBuilder{re: re, prog: re.prog, memo: map[int]int{}, matchIdx: -1}
	entry := b.build(0, b.match())
	if b.over || len(b.nodes) > maxDFANFANodes || b.hasEpsilonCycle() {
		return
	}
	consume := make([]int, 0, len(b.nodes))
	for i := range b.nodes {
		if b.nodes[i].kind == nkConsume {
			consume = append(consume, i)
		}
	}
	classOf, numClasses := buildAlphabet(b.nodes, consume)
	if numClasses <= 0 {
		return
	}
	buildHasLast := false
	for i := range b.nodes {
		if b.nodes[i].kind == nkAssert && (b.nodes[i].at == atEOL || b.nodes[i].at == atEOLMulti || b.nodes[i].at == atEOS) {
			buildHasLast = true
			break
		}
	}
	srch := subsetConstruct(b.nodes, entry, classOf, numClasses, buildHasLast, true)
	full := subsetConstruct(b.nodes, entry, classOf, numClasses, buildHasLast, false)
	if srch == nil || full == nil {
		return
	}
	re.dfaSearch.Store(srch)
	re.dfaFull.Store(full)
}

type dfaBuilder struct {
	re       *Regexp
	prog     []inst
	nodes    []dfaNode
	memo     map[int]int
	matchIdx int
	over     bool
}

func (b *dfaBuilder) newNode(nd dfaNode) int {
	if len(b.nodes) >= maxDFANFANodes {
		b.over = true
		return 0
	}
	b.nodes = append(b.nodes, nd)
	return len(b.nodes) - 1
}

func (b *dfaBuilder) match() int {
	if b.matchIdx < 0 {
		b.matchIdx = b.newNode(dfaNode{kind: nkMatch})
	}
	return b.matchIdx
}

func (b *dfaBuilder) consume(sub opcode, r rune, flags uint8, set *charSet, next int) int {
	if b.over {
		return 0
	}
	n := b.newNode(dfaNode{kind: nkConsume, sub: sub, r: r, flags: flags, set: set, next: next})
	if b.over {
		return 0
	}
	b.fillMask(n)
	return n
}

func (b *dfaBuilder) fillMask(n int) {
	nd := &b.nodes[n]
	for by := range 128 {
		if dfaPredicate(nd, byte(by)) {
			nd.mask[by>>6] |= 1 << (uint(by) & 63)
		}
	}
}

func (b *dfaBuilder) build(pc, follow int) int {
	if b.over {
		return follow
	}
	if pc < 0 || pc >= len(b.prog) {
		return follow
	}
	if mn, ok := b.memo[pc]; ok {
		return mn
	}
	in := &b.prog[pc]
	switch in.op {
	case opMatch:
		return b.match()
	case opChar, opCharFold, opAny, opAnyNL, opSet:
		n := b.consume(in.op, in.r, in.flags, in.set, 0)
		if b.over {
			return follow
		}
		b.nodes[n].next = b.build(pc+1, follow)
		return n
	case opJmp:
		return b.build(in.x, follow)
	case opSplit:
		nx := b.build(in.x, follow)
		ny := b.build(in.y, follow)
		if nx == ny {
			return nx
		}
		n := b.newNode(dfaNode{kind: nkSplit, x: nx, y: ny})
		if b.over {
			return follow
		}
		return n
	case opAt:
		n := b.newNode(dfaNode{kind: nkAssert, at: atKind(in.x), flags: in.flags & flAscii})
		if b.over {
			return follow
		}
		b.nodes[n].next = b.build(pc+1, follow)
		return n
	case opRepeat:
		return b.buildRepeat(in, pc+1, follow)
	case opLoopInit:
		return b.buildLoop(pc, follow)
	}
	b.over = true
	return follow
}

func (b *dfaBuilder) buildRepeat(in *inst, nextPC, follow int) int {
	cont := b.build(nextPC, follow)
	if b.over {
		return follow
	}
	min, max := in.min, in.max
	mk := func(next int) int { return b.consume(in.sub, in.r, in.flags, in.set, next) }
	if max >= 0 {
		result := cont
		for range max - min {
			child := mk(result)
			if b.over {
				return follow
			}
			result = b.newNode(dfaNode{kind: nkSplit, x: child, y: result})
			if b.over {
				return follow
			}
		}
		for range min {
			result = mk(result)
			if b.over {
				return follow
			}
		}
		return result
	}
	loop := b.newNode(dfaNode{kind: nkSplit})
	if b.over {
		return follow
	}
	child := mk(loop)
	if b.over {
		return follow
	}
	b.nodes[loop].x = child
	b.nodes[loop].y = cont
	result := loop
	for range min {
		result = mk(result)
		if b.over {
			return follow
		}
	}
	return result
}

func (b *dfaBuilder) buildLoop(initPC, follow int) int {
	L := initPC + 1
	if L >= len(b.prog) || b.prog[L].op != opLoop {
		b.over = true
		return follow
	}
	lp := &b.prog[L]
	bodyStart := L + 1
	min, max := lp.min, lp.max
	cont := b.build(lp.y, follow)
	if b.over {
		return follow
	}
	if max >= 0 {
		result := cont
		for range max - min {
			b.memo[L] = result
			body := b.build(bodyStart, result)
			if b.over {
				return follow
			}
			result = b.newNode(dfaNode{kind: nkSplit, x: body, y: result})
			if b.over {
				return follow
			}
		}
		for range min {
			b.memo[L] = result
			result = b.build(bodyStart, result)
			if b.over {
				return follow
			}
		}
		return result
	}
	loop := b.newNode(dfaNode{kind: nkSplit})
	if b.over {
		return follow
	}
	b.memo[L] = loop
	body := b.build(bodyStart, loop)
	if b.over {
		return follow
	}
	b.nodes[loop].x = body
	b.nodes[loop].y = cont
	result := loop
	for range min {
		b.memo[L] = result
		result = b.build(bodyStart, result)
		if b.over {
			return follow
		}
	}
	return result
}

func (b *dfaBuilder) hasEpsilonCycle() bool {
	const (
		white uint8 = iota
		gray
		black
	)
	color := make([]uint8, len(b.nodes))
	var visit func(n int) bool
	visit = func(n int) bool {
		color[n] = gray
		nd := &b.nodes[n]
		if nd.kind == nkSplit {
			for _, c := range [2]int{nd.x, nd.y} {
				if c < 0 || c >= len(b.nodes) {
					continue
				}
				switch color[c] {
				case gray:
					return true
				case white:
					if visit(c) {
						return true
					}
				}
			}
		}
		color[n] = black
		return false
	}
	for i := range b.nodes {
		if color[i] == white && visit(i) {
			return true
		}
	}
	return false
}

func dfaPredicate(nd *dfaNode, b byte) bool {
	switch nd.sub {
	case opChar:
		return rune(b) == nd.r
	case opCharFold:
		return canon(rune(b), nd.flags&flAscii != 0) == nd.r
	case opAny:
		return b != '\n'
	case opAnyNL:
		return true
	case opSet:
		return nd.set != nil && nd.set.hasByte(b)
	}
	return false
}

func buildAlphabet(nodes []dfaNode, consume []int) ([128]uint8, int) {
	var classOf [128]uint8
	rep := make(map[string]uint8, 128)
	// The last signature byte carries the anchor-relevant byte properties
	// (newline-ness and word-ness) so anchor predicates are class-invariant.
	words := (len(consume)+7)/8 + 1
	var sig []byte
	for by := range 128 {
		if cap(sig) < words {
			sig = make([]byte, words)
		} else {
			sig = sig[:words]
			for i := range sig {
				sig[i] = 0
			}
		}
		for ci, n := range consume {
			if nodes[n].mask[by>>6]>>(uint(by)&63)&1 != 0 {
				sig[ci>>3] |= 1 << (uint(ci) & 7)
			}
		}
		extra := byte(0)
		if by == '\n' {
			extra |= 1
		}
		if isWordByte(byte(by)) {
			extra |= 2
		}
		sig[words-1] = extra
		k := string(sig)
		c, ok := rep[k]
		if !ok {
			c = uint8(len(rep))
			rep[k] = c
		}
		classOf[by] = c
	}
	return classOf, len(rep)
}

type rightCtx struct {
	b     byte
	last  bool
	isEOS bool
}

func isWordByte(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func wordRight(rc rightCtx) bool {
	return !rc.isEOS && isWordByte(rc.b)
}

// assertOK mirrors asciiMatcher.atMatch exactly: left context comes from lc
// (classification of the absolute byte before this position, or BOF), right
// context is hard-bounded at endpos with rc.last marking the final byte.
// Written as an if-chain rather than a switch so the compiler emits no dense
// jump table; a switch here would add a 64-byte table to shared relro and move
// the jump-table relocation operands inside the VM loop functions (which must
// stay byte-identical to base; see OPTIM.md loop guardrails).
func assertOK(nd *dfaNode, lc lbClass, rc rightCtx) bool {
	at := nd.at
	if at == atBOL || at == atBOS { // ^ and \A (non-multiline): BOF only.
		return lc == lbBOS
	}
	if at == atBOLMulti { // (?m)^: BOF or after a newline.
		return lc == lbBOS || lc == lbNL
	}
	if at == atEOL { // $ (non-multiline): EOS, or final-byte newline before endpos.
		return rc.isEOS || (rc.last && rc.b == '\n')
	}
	if at == atEOLMulti { // (?m)$: EOS or newline at the current position.
		return rc.isEOS || rc.b == '\n'
	}
	if at == atEOS { // \Z: absolute end of window only.
		return rc.isEOS
	}
	if at == atWordB { // \b: word-ness flips across this position.
		return (lc == lbWORD) != wordRight(rc)
	}
	if at == atNotWordB { // \B: word-ness holds across this position.
		return (lc == lbWORD) == wordRight(rc)
	}
	return false
}

type dfaState struct {
	left  lbClass
	items []int
	acc   bool
}

type dfaSubsetBuilder struct {
	nodes      []dfaNode
	classOf    [128]uint8
	numClasses int
	hasLast    bool
	numSyms    int
	cut        bool

	gen      int32
	cSeen    []int32
	gen2     int32
	descSeen []int32
	seedSeen []int32
	seedBuf  []int

	reps     []byte
	states   []dfaState
	index    map[string]int
	rows     [][]uint16
	accRows  [][]bool
	overflow bool
}

func subsetConstruct(nodes []dfaNode, entry int, classOf [128]uint8, numClasses int, hasLast, cut bool) *asciiDFA {
	numSyms := numClasses
	if hasLast {
		numSyms = numClasses * 2
	}
	numSyms++
	s := &dfaSubsetBuilder{
		nodes:      nodes,
		classOf:    classOf,
		numClasses: numClasses,
		hasLast:    hasLast,
		numSyms:    numSyms,
		cut:        cut,
		reps:       make([]byte, numClasses),
		gen:        1,
		cSeen:      make([]int32, len(nodes)),
		gen2:       1,
		descSeen:   make([]int32, len(nodes)),
		seedSeen:   make([]int32, len(nodes)),
		index:      make(map[string]int),
	}
	for by := range 128 {
		s.reps[int(classOf[by])] = byte(by)
	}
	s.run(entry)
	if s.overflow {
		return nil
	}
	return s.frozen()
}

func (s *dfaSubsetBuilder) encodeEOS() int { return s.numSyms - 1 }

func (s *dfaSubsetBuilder) rcFromSym(sym int) rightCtx {
	if sym == s.encodeEOS() {
		return rightCtx{isEOS: true}
	}
	c := sym % s.numClasses
	last := s.hasLast && sym >= s.numClasses
	return rightCtx{b: s.reps[c], last: last}
}

// closure computes the ordered, right-deferred epsilon closure of roots:
// consume/assert leaves, split.x before split.y, dedup first occurrence,
// opMatch accepts and stops expansion when cut.
func (s *dfaSubsetBuilder) closure(roots []int) ([]int, bool) {
	s.gen++
	var items []int
	acc := false
	var walk func(n int)
	walk = func(n int) {
		if s.cut && acc {
			return
		}
		if n < 0 || n >= len(s.nodes) || s.cSeen[n] == s.gen {
			return
		}
		s.cSeen[n] = s.gen
		nd := &s.nodes[n]
		switch nd.kind {
		case nkConsume, nkAssert:
			items = append(items, n)
		case nkMatch:
			acc = true
		case nkSplit:
			walk(nd.x)
			walk(nd.y)
		}
	}
	for _, r := range roots {
		walk(r)
	}
	return items, acc
}

// resolve walks the ordered item stream at one position with fully known left
// and right contexts. It yields the ordered successors at the next position
// (empty when isAccept) and reports whether a thread reaches opMatch here.
func (s *dfaSubsetBuilder) resolve(items []int, lc lbClass, rc rightCtx, acc0 bool, isAccept bool) ([]int, bool) {
	s.gen2++
	seeds := s.seedBuf[:0]
	acc := acc0
	hitMatch := false
	var walk func(n int)
	walk = func(n int) {
		if s.cut && hitMatch {
			return
		}
		if n < 0 || n >= len(s.nodes) || s.descSeen[n] == s.gen2 {
			return
		}
		s.descSeen[n] = s.gen2
		nd := &s.nodes[n]
		switch nd.kind {
		case nkConsume:
			if !isAccept && !rc.isEOS && dfaPredicate(nd, rc.b) {
				seeds = s.addSeed(seeds, nd.next)
			}
		case nkAssert:
			if assertOK(nd, lc, rc) {
				walk(nd.next)
			}
		case nkSplit:
			walk(nd.x)
			walk(nd.y)
		case nkMatch:
			acc = true
			hitMatch = true
		}
	}
	for _, it := range items {
		if s.cut && hitMatch {
			break
		}
		nd := &s.nodes[it]
		switch nd.kind {
		case nkConsume:
			if !isAccept && !rc.isEOS && dfaPredicate(nd, rc.b) {
				seeds = s.addSeed(seeds, nd.next)
			}
		case nkAssert:
			if assertOK(nd, lc, rc) {
				walk(nd.next)
			}
		}
	}
	out := make([]int, len(seeds))
	copy(out, seeds)
	s.seedBuf = seeds[:0]
	return out, acc
}

func (s *dfaSubsetBuilder) addSeed(seeds []int, n int) []int {
	if n < 0 || n >= len(s.nodes) || s.seedSeen[n] == s.gen2 {
		return seeds
	}
	s.seedSeen[n] = s.gen2
	return append(seeds, n)
}

func (s *dfaSubsetBuilder) addState(left lbClass, items []int, acc bool) int {
	key := make([]byte, 0, 3*len(items)+2)
	key = append(key, byte(left))
	if acc {
		key = append(key, 1)
	} else {
		key = append(key, 0)
	}
	for _, n := range items {
		key = append(key, byte(n), byte(n>>8), byte(n>>16))
	}
	k := string(key)
	if idx, ok := s.index[k]; ok {
		return idx
	}
	if len(s.states) >= maxDFAStates {
		s.overflow = true
		return 0
	}
	idx := len(s.states)
	s.index[k] = idx
	it := make([]int, len(items))
	copy(it, items)
	s.states = append(s.states, dfaState{left: left, items: it, acc: acc})
	return idx
}

func (s *dfaSubsetBuilder) run(entry int) {
	items0, acc0 := s.closure([]int{entry})
	for lc := range numLBClasses {
		s.addState(lc, items0, acc0)
		if s.overflow {
			return
		}
	}
	// The worklist grows as new states are discovered, so iterate by index.
	qi := 0
	for qi < len(s.states) {
		st := s.states[qi]
		row := make([]uint16, s.numSyms)
		accRow := make([]bool, s.numSyms)
		for sym := range s.numSyms {
			rc := s.rcFromSym(sym)
			_, acc := s.resolve(st.items, st.left, rc, st.acc, true)
			accRow[sym] = acc
			seeds, _ := s.resolve(st.items, st.left, rc, st.acc, false)
			nextLeft := st.left
			if !rc.isEOS {
				nextLeft = classifyByte(rc.b)
			}
			ni, nacc := s.closure(seeds)
			idx := s.addState(nextLeft, ni, nacc)
			if s.overflow {
				return
			}
			row[sym] = uint16(idx)
		}
		s.rows = append(s.rows, row)
		s.accRows = append(s.accRows, accRow)
		qi++
	}
}

func (s *dfaSubsetBuilder) frozen() *asciiDFA {
	n := len(s.states)
	d := &asciiDFA{
		numClasses: s.numClasses,
		numSyms:    s.numSyms,
		hasLast:    s.hasLast,
		classOf:    s.classOf,
		acceptEnd:  make([]bool, n),
		nonempty:   make([]bool, n),
	}
	d.trans = make([]uint16, 0, n*s.numSyms)
	for _, r := range s.rows {
		d.trans = append(d.trans, r...)
	}
	d.acceptEdge = make([]bool, 0, n*s.numSyms)
	for _, r := range s.accRows {
		d.acceptEdge = append(d.acceptEdge, r...)
	}
	eos := s.numSyms - 1
	for i := range n {
		d.nonempty[i] = len(s.states[i].items) > 0
		d.acceptEnd[i] = d.acceptEdge[i*s.numSyms+eos]
	}
	for lc := range numLBClasses {
		d.startByLeft[lc] = uint16(lc)
	}
	return d
}

// symAt returns the context symbol at position q: the byte class plus a
// final-byte flag, or EOS at endpos.
// symAt returns the context symbol at position q: the byte class plus a
// final-byte flag, or EOS at endpos. ok is false if the byte is >= 0x80, which
// the 7-bit DFA cannot model; callers then fall back to the backtracker.
func (d *asciiDFA) symAt(input []byte, q, endpos int) (int, bool) {
	if q >= endpos {
		return d.numSyms - 1, true
	}
	b := input[q]
	if b >= 0x80 {
		return 0, false
	}
	c := int(d.classOf[b])
	if d.hasLast && q+1 == endpos {
		return c + d.numClasses, true
	}
	return c, true
}

// runFrom returns the end of the leftmost-first match starting at start: the
// last accepted end wins, but accept-cut guarantees earlier branches are never
// extended past a match (see resolve).
func (d *asciiDFA) runFrom(input []byte, start, endpos int) (int, bool, bool) {
	lc := lbBOS
	if start > 0 {
		if input[start-1] >= 0x80 {
			return 0, false, false
		}
		lc = classifyByte(input[start-1])
	}
	s := int(d.startByLeft[lc])
	matchEnd := -1
	for q := start; q <= endpos; q++ {
		sym, ok := d.symAt(input, q, endpos)
		if !ok {
			return 0, false, false
		}
		if d.acceptEdge[s*d.numSyms+sym] {
			matchEnd = q
		}
		if q == endpos {
			break
		}
		if !d.nonempty[s] {
			break
		}
		s = int(d.trans[s*d.numSyms+sym])
	}
	if matchEnd < 0 {
		return 0, false, true
	}
	return matchEnd, true, true
}

// fullFrom reports whether some thread spans exactly start..endpos. It omits
// the accept-cut entirely and accepts only when the state at endpos does.
func (d *asciiDFA) fullFrom(input []byte, start, endpos int) (bool, bool) {
	lc := lbBOS
	if start > 0 {
		if input[start-1] >= 0x80 {
			return false, false
		}
		lc = classifyByte(input[start-1])
	}
	s := int(d.startByLeft[lc])
	for q := start; q < endpos; q++ {
		sym, ok := d.symAt(input, q, endpos)
		if !ok {
			return false, false
		}
		s = int(d.trans[s*d.numSyms+sym])
	}
	return d.acceptEnd[s], true
}
