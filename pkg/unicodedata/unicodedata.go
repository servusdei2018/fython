// Package unicodedata is a pure-Go, dependency-free subset of CPython's
// unicodedata module: character names (for \N{...} escapes, lookup and name),
// general categories, decimal digits and a table-driven normalize.
//
// Names come from a compact embedded table covering the blocks listed in
// gen.py; CJK ideographs and Hangul syllables are derived algorithmically.
package unicodedata

//go:generate python3 gen.py

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unsafe"

	"golang.org/x/text/unicode/bidi"
	"golang.org/x/text/unicode/norm"
)

//go:embed names.txt.gz
var namesGz []byte

//go:embed decomp.txt.gz
var decompGz []byte

//go:embed east_asian_width.txt.gz
var eastAsianWidthGz []byte

var (
	namesOnce  sync.Once
	decompOnce sync.Once
	catOnce    sync.Once
	eawOnce    sync.Once

	// eastAsianRanges holds non-neutral East Asian Width intervals
	// sorted by code point: [lo, hi, class byte].
	eastAsianRanges []eawRange

	// nameBlob holds every character name back to back; entries index it.
	nameBlob string
	// official lists the non-alias names sorted by code point.
	official []nameEntry
	// byNameIdx indexes every name and alias (into allNames), sorted by name.
	allNames  []nameEntry
	byNameIdx []uint32

	decomp  map[rune]decomposition
	compose map[[2]rune]rune
	catList []string
)

type nameEntry struct {
	cp  rune
	off uint32
	n   uint16
}

func (e nameEntry) name() string { return nameBlob[e.off : e.off+uint32(e.n)] }

type decomposition struct {
	compat bool
	runes  []rune
}

type eawRange struct {
	lo, hi rune
	class  byte
}

func loadEastAsianWidth() {
	eawOnce.Do(func() {
		gunzipLines(eastAsianWidthGz, func(line string) {
			f := strings.Fields(line)
			if len(f) != 3 || len(f[2]) != 1 {
				return
			}
			lo, err1 := strconv.ParseUint(f[0], 16, 32)
			hi, err2 := strconv.ParseUint(f[1], 16, 32)
			if err1 != nil || err2 != nil {
				return
			}
			eastAsianRanges = append(eastAsianRanges, eawRange{rune(lo), rune(hi), f[2][0]})
		})
	})
}

// EastAsianWidth returns the Unicode East Asian Width class of r:
// one of "N", "Na", "A", "H", "W", "F" (see unicodedata.east_asian_width).
func EastAsianWidth(r rune) string {
	loadEastAsianWidth()
	i := sort.Search(len(eastAsianRanges), func(i int) bool {
		return eastAsianRanges[i].hi >= r
	})
	if i < len(eastAsianRanges) && eastAsianRanges[i].lo <= r {
		return string(eastAsianRanges[i].class)
	}
	return "N"
}

// gunzipLines decompresses b once and calls fn for every line; the lines are
// substrings of a single buffer, so no per-line allocation happens.
func gunzipLines(b []byte, fn func(line string)) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return
	}
	defer func() { _ = zr.Close() }()
	raw, err := io.ReadAll(zr)
	if err != nil && len(raw) == 0 {
		return
	}
	text := unsafe.String(unsafe.SliceData(raw), len(raw))
	for len(text) > 0 {
		line, rest, _ := strings.Cut(text, "\n")
		text = rest
		line = strings.TrimSuffix(line, "\r")
		fn(line)
	}
}

// loadNames builds the compact name tables (Name, Lookup).
func loadNames() {
	namesOnce.Do(func() {
		blob := make([]byte, 0, 208<<10)
		allNames = make([]nameEntry, 0, 6600)
		official = make([]nameEntry, 0, 6600)
		var isAlias []bool
		gunzipLines(namesGz, func(line string) {
			alias := strings.HasPrefix(line, "@")
			if alias {
				line = line[1:]
			}
			hexCP, name, ok := strings.Cut(line, "\t")
			if !ok || len(name) > 0xFFFF {
				return
			}
			cp, err := strconv.ParseUint(hexCP, 16, 32)
			if err != nil {
				return
			}
			allNames = append(allNames, nameEntry{rune(cp), uint32(len(blob)), uint16(len(name))})
			isAlias = append(isAlias, alias)
			blob = append(blob, name...)
		})
		nameBlob = unsafe.String(unsafe.SliceData(blob), len(blob))
		for i, e := range allNames {
			if !isAlias[i] {
				official = append(official, e)
			}
		}
		sort.SliceStable(official, func(i, j int) bool { return official[i].cp < official[j].cp })
		byNameIdx = make([]uint32, len(allNames))
		for i := range byNameIdx {
			byNameIdx[i] = uint32(i)
		}
		// Stable so that, as with the former map, a later duplicate wins.
		sort.SliceStable(byNameIdx, func(i, j int) bool {
			return allNames[byNameIdx[i]].name() < allNames[byNameIdx[j]].name()
		})
	})
}

// lookupName finds a name or alias; later entries win over earlier duplicates.
func lookupName(name string) (rune, bool) {
	i := sort.Search(len(byNameIdx), func(i int) bool { return allNames[byNameIdx[i]].name() > name })
	if i > 0 {
		if e := allNames[byNameIdx[i-1]]; e.name() == name {
			return e.cp, true
		}
	}
	return 0, false
}

// officialName finds the official name of r.
func officialName(r rune) (string, bool) {
	i := sort.Search(len(official), func(i int) bool { return official[i].cp > r })
	if i > 0 && official[i-1].cp == r {
		// Later duplicates win, matching the former map semantics.
		return official[i-1].name(), true
	}
	return "", false
}

// loadDecomp builds the decomposition and composition tables (Normalize).
func loadDecomp() {
	decompOnce.Do(func() {
		decomp = make(map[rune]decomposition, 1200)
		compose = make(map[[2]rune]rune, 1000)
		gunzipLines(decompGz, func(line string) {
			hexCP, rest, ok := strings.Cut(line, "\t")
			if !ok {
				return
			}
			cp, err := strconv.ParseUint(hexCP, 16, 32)
			if err != nil {
				return
			}
			var d decomposition
			for f := range strings.FieldsSeq(rest) {
				if strings.HasPrefix(f, "<") {
					d.compat = true
					continue
				}
				r, err := strconv.ParseUint(f, 16, 32)
				if err != nil {
					return
				}
				d.runes = append(d.runes, rune(r))
			}
			decomp[rune(cp)] = d
			if !d.compat && len(d.runes) == 2 {
				compose[[2]rune{d.runes[0], d.runes[1]}] = rune(cp)
			}
		})
	})
}

// loadCats builds the sorted category list (Category).
func loadCats() {
	catOnce.Do(func() {
		for k := range unicode.Categories {
			if len(k) == 2 && k != "LC" && k != "Cn" {
				catList = append(catList, k)
			}
		}
		sort.Strings(catList)
	})
}

// Hangul syllable constants (Unicode §3.12).
const (
	sBase  = 0xAC00
	lCount = 19
	vCount = 21
	tCount = 28
	nCount = vCount * tCount
	sCount = lCount * nCount
)

var (
	jamoL = []string{"G", "GG", "N", "D", "DD", "R", "M", "B", "BB", "S", "SS", "", "J", "JJ", "C", "K", "T", "P", "H"}
	jamoV = []string{"A", "AE", "YA", "YAE", "EO", "E", "YEO", "YE", "O", "WA", "WAE", "OE", "YO", "U", "WEO", "WE", "WI", "YU", "EU", "YI", "I"}
	jamoT = []string{"", "G", "GG", "GS", "N", "NJ", "NH", "D", "L", "LG", "LM", "LB", "LS", "LT", "LP", "LH", "M", "B", "BS", "S", "SS", "NG", "J", "C", "K", "T", "P", "H"}
)

const (
	cjkPrefix    = "CJK UNIFIED IDEOGRAPH-"
	hangulPrefix = "HANGUL SYLLABLE "
)

func isCJK(r rune) bool {
	return (r >= 0x3400 && r <= 0x4DBF) || (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0x20000 && r <= 0x2A6DF) || (r >= 0x2A700 && r <= 0x2EBEF) || (r >= 0x30000 && r <= 0x323AF)
}

// Name returns the official Unicode name of r. Aliases are not returned.
func Name(r rune) (string, bool) {
	loadNames()
	if n, ok := officialName(r); ok {
		return n, true
	}
	if isCJK(r) {
		return cjkPrefix + strings.ToUpper(strconv.FormatInt(int64(r), 16)), true
	}
	if r >= sBase && r < sBase+sCount {
		s := int(r - sBase)
		return hangulPrefix + jamoL[s/nCount] + jamoV[(s%nCount)/tCount] + jamoT[s%tCount], true
	}
	return "", false
}

// Lookup resolves a character name or alias (case-insensitively), as accepted
// by \N{...} and unicodedata.lookup.
func Lookup(name string) (rune, bool) {
	loadNames()
	name = strings.ToUpper(name)
	if r, ok := lookupName(name); ok {
		return r, true
	}
	if rest, ok := strings.CutPrefix(name, cjkPrefix); ok {
		if v, err := strconv.ParseUint(rest, 16, 32); err == nil && len(rest) >= 4 && isCJK(rune(v)) {
			return rune(v), true
		}
	}
	if rest, ok := strings.CutPrefix(name, hangulPrefix); ok {
		for s := range sCount {
			if jamoL[s/nCount]+jamoV[(s%nCount)/tCount]+jamoT[s%tCount] == rest {
				return rune(sBase + s), true
			}
		}
	}
	return 0, false
}

// Category returns the two-letter general category of r ("Lu", "Nd", ...).
func Category(r rune) string {
	loadCats()
	for _, c := range catList {
		if unicode.Is(unicode.Categories[c], r) {
			return c
		}
	}
	return "Cn"
}

// Decimal returns the decimal digit value of r when it is in category Nd.
func Decimal(r rune) (int, bool) {
	if !unicode.Is(unicode.Nd, r) {
		return 0, false
	}
	for _, rg := range unicode.Nd.R16 {
		if r >= rune(rg.Lo) && r <= rune(rg.Hi) {
			return int(r-rune(rg.Lo)) % 10, true
		}
	}
	for _, rg := range unicode.Nd.R32 {
		if r >= rune(rg.Lo) && r <= rune(rg.Hi) {
			return int(r-rune(rg.Lo)) % 10, true
		}
	}
	return 0, false
}

func decompose(dst []rune, r rune, compat bool) []rune {
	if r >= sBase && r < sBase+sCount {
		s := int(r - sBase)
		dst = append(dst, rune(0x1100+s/nCount), rune(0x1161+(s%nCount)/tCount))
		if t := s % tCount; t != 0 {
			dst = append(dst, rune(0x11A7+t))
		}
		return dst
	}
	if d, ok := decomp[r]; ok && (compat || !d.compat) {
		for _, x := range d.runes {
			dst = decompose(dst, x, compat)
		}
		return dst
	}
	return append(dst, r)
}

// Normalize implements NFC, NFD, NFKC and NFKD over the embedded
// decomposition tables (Latin, Greek, Cyrillic, ligatures, compatibility
// forms and Hangul). ok is false for an unknown form.
func Normalize(form, s string) (string, bool) {
	loadDecomp()
	var compat, comp bool
	switch form {
	case "NFC":
		comp = true
	case "NFD":
	case "NFKC":
		compat, comp = true, true
	case "NFKD":
		compat = true
	default:
		return "", false
	}
	var rs []rune
	for _, r := range s {
		rs = decompose(rs, r, compat)
	}
	if !comp || len(rs) == 0 {
		return string(rs), true
	}
	out := rs[:1:1]
	out = append([]rune(nil), out...)
	starter := -1
	if !unicode.Is(unicode.Mn, out[0]) {
		starter = 0
	}
	for _, r := range rs[1:] {
		if starter >= 0 {
			last := out[len(out)-1]
			if starter == len(out)-1 || unicode.Is(unicode.Mn, last) {
				if c, ok := composePair(out[starter], r); ok {
					out[starter] = c
					continue
				}
			}
		}
		out = append(out, r)
		if !unicode.Is(unicode.Mn, r) {
			starter = len(out) - 1
		}
	}
	return string(out), true
}

func composePair(a, b rune) (rune, bool) {
	// Hangul LV / LVT composition.
	if a >= 0x1100 && a < 0x1100+lCount && b >= 0x1161 && b < 0x1161+vCount {
		return rune(sBase + ((int(a-0x1100)*vCount)+int(b-0x1161))*tCount), true
	}
	if a >= sBase && a < sBase+sCount && (int(a-sBase))%tCount == 0 && b > 0x11A7 && b < 0x11A7+tCount {
		return a + (b - 0x11A7), true
	}
	c, ok := compose[[2]rune{a, b}]
	return c, ok
}

// Decomposition returns the character decomposition mapping assigned to r as a
// space-separated hex string (matching CPython's unicodedata.decomposition).
func Decomposition(r rune) string {
	// Algorithmic Hangul decomposition.
	if r >= sBase && r < sBase+sCount {
		sIdx := int(r - sBase)
		l := 0x1100 + sIdx/nCount
		v := 0x1161 + (sIdx%nCount)/tCount
		t := 0x11A7 + sIdx%tCount
		if t != 0x11A7 {
			return formatHexRune(rune(l)) + " " + formatHexRune(rune(v)) + " " + formatHexRune(rune(t))
		}
		return formatHexRune(rune(l)) + " " + formatHexRune(rune(v))
	}
	loadDecomp()
	d, ok := decomp[r]
	if !ok || len(d.runes) == 0 {
		return ""
	}
	var b strings.Builder
	if d.compat {
		b.WriteString("<compat> ")
	}
	for i, cp := range d.runes {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(formatHexRune(cp))
	}
	return b.String()
}

func formatHexRune(r rune) string {
	s := strings.ToUpper(strconv.FormatInt(int64(r), 16))
	for len(s) < 4 {
		s = "0" + s
	}
	return s
}

// Bidirectional returns the Unicode Bidi_Class string for r, matching CPython's
// unicodedata.bidirectional(chr).
func Bidirectional(r rune) string {
	if Category(r) == "Cn" {
		return ""
	}
	switch r {
	case 0x202A:
		return "LRE"
	case 0x202B:
		return "RLE"
	case 0x202C:
		return "PDF"
	case 0x202D:
		return "LRO"
	case 0x202E:
		return "RLO"
	case 0x2066:
		return "LRI"
	case 0x2067:
		return "RLI"
	case 0x2068:
		return "FSI"
	case 0x2069:
		return "PDI"
	}
	props, _ := bidi.LookupRune(r)
	switch props.Class() {
	case bidi.L:
		return "L"
	case bidi.R:
		return "R"
	case bidi.EN:
		return "EN"
	case bidi.ES:
		return "ES"
	case bidi.ET:
		return "ET"
	case bidi.AN:
		return "AN"
	case bidi.CS:
		return "CS"
	case bidi.B:
		return "B"
	case bidi.S:
		return "S"
	case bidi.WS:
		return "WS"
	case bidi.ON:
		return "ON"
	case bidi.BN:
		return "BN"
	case bidi.NSM:
		return "NSM"
	case bidi.AL:
		return "AL"
	case bidi.LRO:
		return "LRO"
	case bidi.RLO:
		return "RLO"
	case bidi.LRE:
		return "LRE"
	case bidi.RLE:
		return "RLE"
	case bidi.PDF:
		return "PDF"
	case bidi.LRI:
		return "LRI"
	case bidi.RLI:
		return "RLI"
	case bidi.FSI:
		return "FSI"
	case bidi.PDI:
		return "PDI"
	default:
		return ""
	}
}

// Combining returns the canonical combining class (CCC) for r, matching
// CPython's unicodedata.combining(chr).
func Combining(r rune) int {
	return int(norm.NFD.PropertiesString(string(r)).CCC())
}

// Mirrored returns 1 if r has the Bidi_Mirrored property, else 0.
func Mirrored(r rune) int {
	props, _ := bidi.LookupRune(r)
	if props.IsBracket() {
		return 1
	}
	switch r {
	case '<', '>', 0x00AB, 0x00BB, 0x2039, 0x203A:
		return 1
	}
	return 0
}
