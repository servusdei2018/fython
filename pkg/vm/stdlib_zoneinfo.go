package vm

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

// zoneInfoType is the native type of the _zoneinfo.ZoneInfo class.
var zoneInfoType *val.PyType

// zoneInfoNotFoundType is zoneinfo.ZoneInfoNotFoundError, a KeyError subclass.
var zoneInfoNotFoundType *val.PyType

// ziMu guards ziInsts. It is never held across Python callbacks
// (tzinfo protocol methods or file_obj.read()).
var ziMu sync.Mutex

// ziInsts caches ZoneInfo instances by key for identity (ZoneInfo(k) is ZoneInfo(k)).
var ziInsts = make(map[string]val.Value)

// tzRec is a single resolved zone record: UTC offset, DST delta and name.
type tzRec struct {
	off  int32
	dst  int32
	abbr string
}

// tzifData holds the parsed contents of a TZif file.
type tzifData struct {
	// transitions holds the UTC timestamps of the zone changes.
	transitions []int64
	// offsets holds the UTC offset in seconds in effect at and after
	// each transition.
	offsets []int32
	// abbreviations holds the abbreviation in effect at each transition.
	abbreviations []string
	// dstDeltas holds the DST delta (utoff - standard offset) at each transition.
	dstDeltas []int32
	// stdOffsets holds the standard (non-DST) offset of the era of each transition.
	stdOffsets []int32
	// defaultRec is the record in effect before the first transition.
	defaultRec tzRec
	// hasFooter is true when a POSIX TZ footer string is present.
	hasFooter bool
	// footer rules for post-transition times.
	foot footerRules
}

// pyZoneInfo is the native payload of a _zoneinfo.ZoneInfo object.
type pyZoneInfo struct {
	inst val.PyInstance // must be first: Header lives at offset 0
	key  string
	data *tzifData
}

// zoneInfoPaths returns the directories that hold the time zone database.
func zoneInfoPaths() []string {
	paths := []string{"/usr/share/zoneinfo", "/usr/lib/zoneinfo", "/usr/share/lib/zoneinfo", "/etc/zoneinfo"}
	if tz := os.Getenv("TZDIR"); tz != "" {
		paths = append([]string{tz}, paths...)
	}
	return paths
}

// daysFromCivil returns days since 1970-01-01 (Howard Hinnant's algorithm).
func daysFromCivil(y, m, d int) int64 {
	yy := int64(y)
	mm := int64(m)
	dd := int64(d)
	if mm <= 2 {
		yy--
		mm += 12
	}
	era := yy / 400
	if yy < 0 && yy%400 != 0 {
		era--
	}
	yoe := yy - era*400
	doy := (153*(mm-3)+2)/5 + dd - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}

// civilWeekday returns the Monday-based weekday (Mon=0..Sun=6) for a civil date.
func civilWeekday(y, m, d int) int {
	days := daysFromCivil(y, m, d)
	w := (days + 3) % 7 // 1970-01-01 was a Thursday (Mon=0 -> 3)
	if w < 0 {
		w += 7
	}
	return int(w)
}

// daysInMonthGregorian returns the number of days in a month.
func daysInMonthGregorian(y, m int) int {
	switch m {
	case 1, 3, 5, 7, 8, 10, 12:
		return 31
	case 4, 6, 9, 11:
		return 30
	case 2:
		if (y%4 == 0 && y%100 != 0) || y%400 == 0 {
			return 29
		}
		return 28
	}
	return 0
}

// daysToCivil converts days since 1970-01-01 back to (year, month, day).
func daysToCivil(days int64) (int, int, int) {
	z := days + 719468
	era := z / 146097
	if z < 0 && z%146097 != 0 {
		era--
	}
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y := yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d := int(doy - (153*mp+2)/5 + 1)
	m := int(mp + 3)
	if m > 12 {
		m -= 12
		y++
	}
	return int(y), m, d
}

// wallMicrosToFields converts wall-clock micros since the Unix epoch to fields.
func wallMicrosToFields(wallUS int64) (y, mo, d, h, mi, s, us int) {
	const dayUS = int64(86400000000)
	days := wallUS / dayUS
	rem := wallUS % dayUS
	if rem < 0 {
		rem += dayUS
		days--
	}
	h = int(rem / 3600000000)
	rem %= 3600000000
	mi = int(rem / 60000000)
	rem %= 60000000
	s = int(rem / 1000000)
	us = int(rem % 1000000)
	y, mo, d = daysToCivil(days)
	return y, mo, d, h, mi, s, us
}

// wallFieldsMicros converts civil wall-clock fields to micros since the epoch.
func wallFieldsMicros(y, mo, d, h, mi, s, us int) int64 {
	days := daysFromCivil(y, mo, d)
	return ((days*24+int64(h))*60+int64(mi))*60*1000000 + int64(s)*1000000 + int64(us)
}

// parseTZif reads the transitions and the type table of a TZif file.
func parseTZif(data []byte) (*tzifData, error) {
	if len(data) < 44 || string(data[:4]) != "TZif" {
		return nil, os.ErrInvalid
	}
	version := data[4]
	readCounts := func(off int) (isutcnt, isstdcnt, leapcnt, timecnt, typecnt, charcnt, next int, ok bool) {
		if off+24 > len(data) {
			return 0, 0, 0, 0, 0, 0, 0, false
		}
		isutcnt = int(int32(binary.BigEndian.Uint32(data[off:])))
		isstdcnt = int(int32(binary.BigEndian.Uint32(data[off+4:])))
		leapcnt = int(int32(binary.BigEndian.Uint32(data[off+8:])))
		timecnt = int(int32(binary.BigEndian.Uint32(data[off+12:])))
		typecnt = int(int32(binary.BigEndian.Uint32(data[off+16:])))
		charcnt = int(int32(binary.BigEndian.Uint32(data[off+20:])))
		return isutcnt, isstdcnt, leapcnt, timecnt, typecnt, charcnt, off + 24, true
	}
	isutcnt, isstdcnt, leapcnt, timecnt, typecnt, charcnt, off, ok := readCounts(20)
	if !ok {
		return nil, os.ErrInvalid
	}
	skip := func(n int) bool {
		if off+n > len(data) {
			return false
		}
		off += n
		return true
	}
	// The first block holds 32 bit transition times.
	if !skip(timecnt*4) || !skip(timecnt) || !skip(typecnt*6) || !skip(charcnt) ||
		!skip(leapcnt*8) || !skip(isstdcnt) || !skip(isutcnt) {
		return nil, os.ErrInvalid
	}
	if version >= '2' {
		// The second block repeats the header and holds 64 bit times.
		if off+44 > len(data) || string(data[off:off+4]) != "TZif" {
			return nil, os.ErrInvalid
		}
		var leap2, isstd2, isgmt2 int
		var isut2 int
		isut2, isstd2, leap2, timecnt, typecnt, charcnt, off, ok = readCounts(off + 20)
		if !ok {
			return nil, os.ErrInvalid
		}
		isgmt2 = isut2
		if off+timecnt*8 > len(data) {
			return nil, os.ErrInvalid
		}
		out := &tzifData{}
		for i := range timecnt {
			out.transitions = append(out.transitions, int64(binary.BigEndian.Uint64(data[off+i*8:])))
		}
		off += timecnt * 8
		if off+timecnt > len(data) {
			return nil, os.ErrInvalid
		}
		typeIndexes := make([]byte, timecnt)
		copy(typeIndexes, data[off:off+timecnt])
		off += timecnt
		if off+typecnt*6 > len(data) {
			return nil, os.ErrInvalid
		}
		typeTable := off
		typeOffsets := make([]int32, typecnt)
		typeIsDst := make([]bool, typecnt)
		typeAbbr := make([]string, typecnt)
		for i := range typecnt {
			typeOffsets[i] = int32(binary.BigEndian.Uint32(data[typeTable+i*6:]))
			typeIsDst[i] = data[typeTable+i*6+4] != 0
		}
		off += typecnt * 6
		if off+charcnt > len(data) {
			return nil, os.ErrInvalid
		}
		chars := string(data[off : off+charcnt])
		for i := range typecnt {
			idx := int(data[typeTable+i*6+5])
			if idx < len(chars) {
				end := strings.IndexByte(chars[idx:], 0)
				if end < 0 {
					typeAbbr[i] = chars[idx:]
				} else {
					typeAbbr[i] = chars[idx : idx+end]
				}
			}
		}
		_ = leap2
		_ = isstd2
		assembleRecords(out, typeOffsets, typeIsDst, typeAbbr, typeIndexes)
		off += charcnt
		// Skip leap-second records (12 bytes each in v2+), std/gmt indicators.
		if !skip(leap2*12) || !skip(isstd2) || !skip(isgmt2) {
			return nil, os.ErrInvalid
		}
		// POSIX TZ footer: "\n<tzstring>\n".
		if rest := data[off:]; len(rest) > 0 {
			s := string(rest)
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = s[i+1:]
				if j := strings.IndexByte(s, '\n'); j >= 0 {
					s = s[:j]
				}
				s = strings.TrimSpace(s)
				if s != "" {
					if fr, ok := parseFooter(s); ok {
						out.hasFooter = true
						out.foot = fr
					}
				}
			}
		}
		return out, nil
	}
	// v1 file: single 32-bit block, no footer.
	out := &tzifData{}
	if off+timecnt*4 > len(data) && timecnt > 0 {
		return nil, os.ErrInvalid
	}
	// Re-parse v1 transitions (32-bit). off currently past first block; recompute.
	_, _, _, timecnt, typecnt, charcnt, off2, ok := readCounts(20)
	if !ok {
		return nil, os.ErrInvalid
	}
	_ = off2
	for i := range timecnt {
		out.transitions = append(out.transitions, int64(int32(binary.BigEndian.Uint32(data[off2+i*4:]))))
	}
	off2 += timecnt * 4
	typeIndexes := make([]byte, timecnt)
	if off2+timecnt <= len(data) {
		copy(typeIndexes, data[off2:off2+timecnt])
	}
	off2 += timecnt
	typeTable := off2
	typeOffsets := make([]int32, typecnt)
	typeIsDst := make([]bool, typecnt)
	typeAbbr := make([]string, typecnt)
	for i := range typecnt {
		if typeTable+i*6+6 <= len(data) {
			typeOffsets[i] = int32(binary.BigEndian.Uint32(data[typeTable+i*6:]))
			typeIsDst[i] = data[typeTable+i*6+4] != 0
		}
	}
	off2 += typecnt * 6
	if off2+charcnt <= len(data) {
		chars := string(data[off2 : off2+charcnt])
		for i := range typecnt {
			idx := int(data[typeTable+i*6+5])
			if idx < len(chars) {
				end := strings.IndexByte(chars[idx:], 0)
				if end < 0 {
					typeAbbr[i] = chars[idx:]
				} else {
					typeAbbr[i] = chars[idx : idx+end]
				}
			}
		}
	}
	assembleRecords(out, typeOffsets, typeIsDst, typeAbbr, typeIndexes)
	_ = off
	return out, nil
}

// assembleRecords fills offsets/abbreviations/dstDeltas/stdOffsets from the
// type table and per-transition type indexes, tracking the standard offset
// of each era chronologically.
func assembleRecords(out *tzifData, typeOffsets []int32, typeIsDst []bool, typeAbbr []string, typeIndexes []byte) {
	typecnt := len(typeOffsets)
	fallbackStd := int32(0)
	for i := range typecnt {
		if !typeIsDst[i] {
			fallbackStd = typeOffsets[i]
			break
		}
	}
	if typecnt > 0 {
		var dst0 int32
		if typeIsDst[0] {
			dst0 = typeOffsets[0] - fallbackStd
		}
		out.defaultRec = tzRec{off: typeOffsets[0], dst: dst0, abbr: typeAbbr[0]}
	} else {
		out.defaultRec = tzRec{abbr: "UTC"}
	}
	lastStd := fallbackStd
	if typecnt > 0 && !typeIsDst[0] {
		lastStd = typeOffsets[0]
	}
	for _, ti := range typeIndexes {
		if int(ti) < len(typeOffsets) {
			std := lastStd
			if !typeIsDst[ti] {
				std = typeOffsets[ti]
				lastStd = std
			}
			var dd int32
			if typeIsDst[ti] {
				dd = typeOffsets[ti] - std
			}
			out.offsets = append(out.offsets, typeOffsets[ti])
			out.abbreviations = append(out.abbreviations, typeAbbr[ti])
			out.dstDeltas = append(out.dstDeltas, dd)
			out.stdOffsets = append(out.stdOffsets, std)
		} else {
			out.offsets = append(out.offsets, 0)
			out.abbreviations = append(out.abbreviations, "UTC")
			out.dstDeltas = append(out.dstDeltas, 0)
			out.stdOffsets = append(out.stdOffsets, 0)
		}
	}
}

// ---- POSIX TZ footer ------------------------------------------------

// tzRule is one DST transition rule (Mm.n.d, Jn or n) with a time of day.
type tzRule struct {
	kind int // 0 = Mm.n.d, 1 = Jn, 2 = n
	m    int
	n    int
	d    int
	sec  int // seconds after midnight (may exceed 24h)
	mode int // 0 = wall, 1 = standard, 2 = UTC
}

// footerRules describes post-transition POSIX TZ recurrences.
type footerRules struct {
	stdName string
	stdOff  int32
	hasDST  bool
	dstName string
	dstOff  int32
	start   tzRule
	end     tzRule
}

func parseTZOffset(s string, i int) (int32, int, bool) {
	neg := false
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}
	// POSIX sign is reversed: positive means west of Greenwich.
	h := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		h = h*10 + int(s[i]-'0')
		i++
	}
	m, sec := 0, 0
	if i < len(s) && s[i] == ':' {
		i++
		if i+2 > len(s) {
			return 0, i, false
		}
		m = int(s[i]-'0')*10 + int(s[i+1]-'0')
		i += 2
		if m < 0 || m > 59 {
			return 0, i, false
		}
		if i < len(s) && s[i] == ':' {
			i++
			if i+2 > len(s) {
				return 0, i, false
			}
			sec = int(s[i]-'0')*10 + int(s[i+1]-'0')
			i += 2
			if sec < 0 || sec > 59 {
				return 0, i, false
			}
		}
	}
	off := int32(h*3600 + m*60 + sec)
	if !neg {
		off = -off
	}
	return off, i, true
}

func parseName(s string, i int) (string, int) {
	if i < len(s) && s[i] == '<' {
		j := strings.IndexByte(s[i:], '>')
		if j < 0 {
			return "", i
		}
		return s[i+1 : i+j], i + j + 1
	}
	j := i
	for j < len(s) && ((s[j] >= 'A' && s[j] <= 'Z') || (s[j] >= 'a' && s[j] <= 'z')) {
		j++
	}
	return s[i:j], j
}

func parseRule(s string, i int) (tzRule, int, bool) {
	var r tzRule
	if i >= len(s) {
		return r, i, false
	}
	switch {
	case s[i] == 'M':
		i++
		m, n, d := 0, 0, 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			m = m*10 + int(s[i]-'0')
			i++
		}
		if i >= len(s) || s[i] != '.' {
			return r, i, false
		}
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			n = n*10 + int(s[i]-'0')
			i++
		}
		if i >= len(s) || s[i] != '.' {
			return r, i, false
		}
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			d = d*10 + int(s[i]-'0')
			i++
		}
		if m < 1 || m > 12 || n < 1 || n > 5 || d < 0 || d > 6 {
			return r, i, false
		}
		r = tzRule{kind: 0, m: m, n: n, d: d, sec: 7200}
	case s[i] == 'J':
		i++
		n := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			n = n*10 + int(s[i]-'0')
			i++
		}
		if n < 1 || n > 365 {
			return r, i, false
		}
		r = tzRule{kind: 1, n: n, sec: 7200}
	case s[i] >= '0' && s[i] <= '9':
		n := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			n = n*10 + int(s[i]-'0')
			i++
		}
		if n < 0 || n > 365 {
			return r, i, false
		}
		r = tzRule{kind: 2, n: n, sec: 7200}
	default:
		return r, i, false
	}
	if i < len(s) && s[i] == '/' {
		i++
		sign := 1
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			if s[i] == '-' {
				sign = -1
			}
			i++
		}
		h := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			h = h*10 + int(s[i]-'0')
			i++
		}
		mm, ss := 0, 0
		if i < len(s) && s[i] == ':' {
			i++
			for k := 0; k < 2 && i < len(s) && s[i] >= '0' && s[i] <= '9'; k++ {
				mm = mm*10 + int(s[i]-'0')
				i++
			}
			if i < len(s) && s[i] == ':' {
				i++
				for k := 0; k < 2 && i < len(s) && s[i] >= '0' && s[i] <= '9'; k++ {
					ss = ss*10 + int(s[i]-'0')
					i++
				}
			}
		}
		r.sec = sign * (h*3600 + mm*60 + ss)
	}
	if i < len(s) {
		switch s[i] {
		case 's':
			r.mode = 1
			i++
		case 'w':
			r.mode = 0
			i++
		case 'u', 'g', 'z':
			r.mode = 2
			i++
		}
	}
	return r, i, true
}

// parseFooter parses a POSIX TZ string like "EST5EDT,M3.2.0,M11.1.0".
func parseFooter(s string) (footerRules, bool) {
	var fr footerRules
	name, ni := parseName(s, 0)
	if ni == 0 || name == "" {
		return fr, false
	}
	fr.stdName = name
	i := ni
	off, oi, ok := parseTZOffset(s, i)
	if !ok {
		return fr, false
	}
	fr.stdOff = off
	i = oi
	if i >= len(s) {
		return fr, true // fixed zone, no DST
	}
	if s[i] == ',' {
		return fr, false
	}
	dname, di := parseName(s, i)
	if di == i || dname == "" {
		return fr, false
	}
	fr.dstName = dname
	i = di
	if i < len(s) && s[i] != ',' {
		off2, oi2, ok2 := parseTZOffset(s, i)
		if !ok2 {
			return fr, false
		}
		fr.dstOff = off2
		i = oi2
	} else {
		fr.dstOff = fr.stdOff + 3600
	}
	if i >= len(s) {
		// No rules: permanent DST? Treat as fixed DST.
		fr.hasDST = true
		return fr, true
	}
	if s[i] != ',' {
		return fr, false
	}
	i++
	sr, si, ok := parseRule(s, i)
	if !ok {
		return fr, false
	}
	fr.start = sr
	i = si
	if i >= len(s) || s[i] != ',' {
		return fr, false
	}
	i++
	er, ei, ok := parseRule(s, i)
	if !ok {
		return fr, false
	}
	fr.end = er
	i = ei
	if i != len(s) {
		return fr, false
	}
	fr.hasDST = true
	return fr, true
}

// ruleDate resolves a tzRule to a (month, day) in the given year.
func ruleDate(year int, r tzRule) (int, int) {
	switch r.kind {
	case 0:
		// Mm.n.d: nth weekday d of month m (n=5 means last).
		last := daysInMonthGregorian(year, r.m)
		if r.n < 5 {
			first := civilWeekday(year, r.m, 1)
			delta := (r.d - (first+1)%7 + 7) % 7 // target Sun=0
			day := min(1+delta+(r.n-1)*7, last)
			return r.m, day
		}
		// Last weekday d of month.
		lastW := civilWeekday(year, r.m, last) // Mon=0
		lastSun0 := (lastW + 1) % 7
		delta := (lastSun0 - r.d + 7) % 7
		return r.m, last - delta
	case 1:
		// Jn: Julian day without Feb 29.
		n := r.n - 1
		leap := (year%4 == 0 && year%100 != 0) || year%400 == 0
		if leap && n >= 59 {
			n++
		}
		mo, day := 1, n+1
		for mo <= 12 {
			dim := daysInMonthGregorian(year, mo)
			if day <= dim {
				return mo, day
			}
			day -= dim
			mo++
		}
		return 12, 31
	default:
		// n: day-of-year with leap counted (0-based).
		n := r.n
		maxDoy := 364
		if (year%4 == 0 && year%100 != 0) || year%400 == 0 {
			maxDoy = 365
		}
		if n > maxDoy {
			n = maxDoy
		}
		mo, day := 1, n+1
		for mo <= 12 {
			dim := daysInMonthGregorian(year, mo)
			if day <= dim {
				return mo, day
			}
			day -= dim
			mo++
		}
		return 12, 31
	}
}

// ruleWallUTC converts a rule wall time for the given year to a UTC timestamp.
// off is the UTC offset (east-positive, seconds) of the wall clock the
// rule time is expressed in (already selected by the caller per suffix).
func ruleWallUTC(year int, r tzRule, off int32) int64 {
	mo, day := ruleDate(year, r)
	sec := int64(r.sec)
	// Normalize time-of-day overflow (e.g. 25:00) or negative values.
	extraDays := sec / 86400
	tod := sec % 86400
	if tod < 0 {
		tod += 86400
		extraDays--
	}
	wallUS := wallFieldsMicros(year, mo, day, 0, 0, 0, 0) + (tod+extraDays*86400)*1000000
	return (wallUS - int64(off)*1000000) / 1000000
}

// startOffForRule returns the offset the start rule's wall time is in.
func (fr *footerRules) startOffForRule() int32 {
	switch fr.start.mode {
	case 2:
		return 0
	case 1:
		return fr.stdOff
	default:
		return fr.stdOff
	}
}

// endOffForRule returns the offset the end rule's wall time is in.
func (fr *footerRules) endOffForRule() int32 {
	switch fr.end.mode {
	case 2:
		return 0
	case 1:
		return fr.stdOff
	default:
		return fr.dstOff
	}
}

// footerTransitions returns the DST start/end UTC instants for a year.
func (fr *footerRules) footerTransitions(year int) (startUTC, endUTC int64) {
	startUTC = ruleWallUTC(year, fr.start, fr.startOffForRule())
	endUTC = ruleWallUTC(year, fr.end, fr.endOffForRule())
	return startUTC, endUTC
}

// atFooter resolves a UTC timestamp beyond the explicit table via footer rules.
func (fr *footerRules) atFooter(ts int64) tzRec {
	std := tzRec{off: fr.stdOff, dst: 0, abbr: fr.stdName}
	if !fr.hasDST {
		return std
	}
	dst := tzRec{off: fr.dstOff, dst: fr.dstOff - fr.stdOff, abbr: fr.dstName}
	y, _, _, _, _, _, _ := wallMicrosToFields(ts * 1000000)
	// Gather surrounding transitions; state before the earliest is standard.
	type evt struct {
		t   int64
		dst bool // state at and after t
	}
	var evts []evt
	for _, Y := range []int{y - 1, y, y + 1} {
		s, e := fr.footerTransitions(Y)
		evts = append(evts, evt{s, true}, evt{e, false})
	}
	// Insertion sort (6 elements).
	for i := 1; i < len(evts); i++ {
		for j := i; j > 0 && evts[j].t < evts[j-1].t; j-- {
			evts[j], evts[j-1] = evts[j-1], evts[j]
		}
	}
	state := false
	for _, e := range evts {
		if e.t > ts {
			break
		}
		state = e.dst
	}
	if state {
		return dst
	}
	return std
}

// at returns the record in effect at the given UTC timestamp (seconds).
func (z *tzifData) at(ts int64) tzRec {
	n := len(z.transitions)
	if n == 0 {
		return z.defaultRec
	}
	if ts < z.transitions[0] {
		return z.defaultRec
	}
	if ts > z.transitions[n-1] {
		if z.hasFooter {
			return z.foot.atFooter(ts)
		}
		return tzRec{off: z.offsets[n-1], dst: z.dstDeltas[n-1], abbr: z.abbreviations[n-1]}
	}
	// Binary search: last transition <= ts.
	lo, hi := 0, n-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if z.transitions[mid] <= ts {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return tzRec{off: z.offsets[lo], dst: z.dstDeltas[lo], abbr: z.abbreviations[lo]}
}

// resolve maps wall-clock micros + fold to the in-effect record (PEP 495).
// Unambiguous walls resolve directly. Ambiguous walls (fall-back overlap)
// and nonexistent walls (spring-forward gap) resolve by era side:
// fold=0 selects the pre-transition era, fold=1 the post-transition era.
func (z *tzifData) resolve(wallUS int64, fold int) tzRec {
	wallSec := wallUS / 1000000
	if wallUS < 0 && wallUS%1000000 != 0 {
		wallSec--
	}
	// Sample offsets around the wall (allocation-free).
	var offs [3]int32
	offs[0] = z.at(wallSec - 86400).off
	offs[1] = z.at(wallSec).off
	offs[2] = z.at(wallSec + 86400).off
	var distinct [3]int32
	dn := 0
	for _, o := range offs {
		dup := false
		for i := range dn {
			if distinct[i] == o {
				dup = true
				break
			}
		}
		if !dup {
			distinct[dn] = o
			dn++
		}
	}
	if dn == 1 {
		if r := z.at(wallSec - int64(distinct[0])); r.off == distinct[0] {
			return r
		}
	}
	// Validate each candidate: ts maps back to its own offset.
	var validTS [3]int64
	var validOff [3]int32
	vn := 0
	for i := range dn {
		ts := wallSec - int64(distinct[i])
		if z.at(ts).off == distinct[i] {
			validTS[vn] = ts
			validOff[vn] = distinct[i]
			vn++
		}
	}
	if vn == 1 {
		return z.at(validTS[0])
	}
	_ = validOff
	// Zero or several self-consistent candidates: bracket the straddling
	// transition from all candidate timestamps and pick the era side.
	minTS := wallSec - int64(distinct[0])
	for i := 1; i < dn; i++ {
		if ts := wallSec - int64(distinct[i]); ts < minTS {
			minTS = ts
		}
	}
	// Earliest transition strictly after the smallest candidate.
	T := int64(1 << 62)
	for _, t := range z.transitions {
		if t > minTS && t < T {
			T = t
		}
	}
	if z.hasFooter {
		y, _, _, _, _, _, _ := wallMicrosToFields(wallUS)
		for _, Y := range []int{y - 1, y, y + 1, y + 2} {
			s, e := z.foot.footerTransitions(Y)
			for _, t := range []int64{s, e} {
				if t > minTS && t < T {
					T = t
				}
			}
		}
	}
	if T == int64(1<<62) {
		if dn == 1 {
			return z.at(wallSec - int64(distinct[0]))
		}
		return z.at(wallSec)
	}
	if fold == 0 {
		return z.at(T - 1)
	}
	return z.at(T)
}

// ---- loading & cache ------------------------------------------------

// loadZoneData reads and parses the TZif file for key (no caching, no callbacks).
func loadZoneData(key string) (*tzifData, error) {
	clean := strings.TrimPrefix(key, "/")
	for _, dir := range zoneInfoPaths() {
		path := filepath.Join(dir, clean)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		parsed, err := parseTZif(data)
		if err != nil {
			continue
		}
		return parsed, nil
	}
	return nil, os.ErrNotExist
}

func newZoneInfoVal(key string, data *tzifData) val.Value {
	z := &pyZoneInfo{
		inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: zoneInfoType}, Shape: zoneInfoType.RootShape},
		key:  key,
		data: data,
	}
	return val.ObjectVal(&z.inst.Header)
}

// zoneInfoErr builds a ZoneInfoNotFoundError for key.
func zoneInfoErr(key string) val.Value {
	return val.NewException(zoneInfoNotFoundType, "No time zone found with key "+key)
}

// getZoneInstance returns the cached instance for key, loading on miss.
// The mutex is never held across file I/O.
func getZoneInstance(key string) (val.Value, bool) {
	ziMu.Lock()
	if v, ok := ziInsts[key]; ok {
		ziMu.Unlock()
		return v, true
	}
	ziMu.Unlock()
	data, err := loadZoneData(key)
	if err != nil {
		return val.NoneVal(), false
	}
	ziMu.Lock()
	defer ziMu.Unlock()
	if v, ok := ziInsts[key]; ok {
		return v, true
	}
	v := newZoneInfoVal(key, data)
	ziInsts[key] = v
	return v, true
}

// zoneWallFields extracts wall-clock fields and fold from a datetime value.
// Exact datetimeType instances use the fast path; subclasses use attributes.
func zoneWallFields(ctx *val.ExecContext, v val.Value) (y, mo, d, h, mi, s, us, fold int, ok bool) {
	if v.Type() == datetimeType {
		dt := (*pyDateTime)(val.AsPointer(v))
		return dt.year, dt.month, dt.day, dt.hour, dt.minute, dt.second, dt.microsecond, dt.fold, true
	}
	get := func(name string) (int64, bool) {
		a := val.GetAttrCtx(ctx, v, val.InternString(name))
		if ctx.HasException() {
			return 0, false
		}
		n, ok := intOf(ctx, a)
		if !ok {
			return 0, false
		}
		return n, true
	}
	var vals [8]int64
	for i, name := range []string{"year", "month", "day", "hour", "minute", "second", "microsecond", "fold"} {
		n, ok := get(name)
		if !ok {
			if i == 7 {
				vals[7] = 0
				ctx.ClearException()
				break
			}
			return 0, 0, 0, 0, 0, 0, 0, 0, false
		}
		vals[i] = n
	}
	return int(vals[0]), int(vals[1]), int(vals[2]), int(vals[3]), int(vals[4]), int(vals[5]), int(vals[6]), int(vals[7]), true
}

// zoneResolveSelf resolves (offset, dst, name) for a ZoneInfo + datetime.
func zoneResolveSelf(ctx *val.ExecContext, z *pyZoneInfo, dt val.Value) (tzRec, bool) {
	y, mo, d, h, mi, s, us, fold, ok := zoneWallFields(ctx, dt)
	if !ok {
		return tzRec{}, false
	}
	if y < 1 || y > 9999 || mo < 1 || mo > 12 || d < 1 || d > 31 ||
		h < 0 || h > 23 || mi < 0 || mi > 59 || s < 0 || s > 59 || us < 0 || us > 999999 {
		return tzRec{}, false
	}
	return z.data.resolve(wallFieldsMicros(y, mo, d, h, mi, s, us), fold), true
}

// zoneResolveArg resolves a ZoneInfo method argument: None yields None
// (caller returns None), non-datetime values raise natural AttributeErrors
// matching CPython, datetimes resolve via the wall clock and fold.
func zoneResolveArg(ctx *val.ExecContext, z *pyZoneInfo, dt val.Value, _ string) (tzRec, bool) {
	if dt.IsNone() {
		return tzRec{}, false
	}
	if !isDateTimeLike(dt) {
		// Mirror CPython's attribute access errors.
		if a := val.GetAttrCtx(ctx, dt, val.InternString("toordinal")); ctx.HasException() {
			return tzRec{}, false
		} else {
			_ = a
		}
		if a := val.GetAttrCtx(ctx, dt, val.InternString("hour")); ctx.HasException() {
			return tzRec{}, false
		} else {
			_ = a
		}
		return tzRec{}, false
	}
	rec, ok := zoneResolveSelf(ctx, z, dt)
	if !ok {
		return tzRec{}, false
	}
	return rec, true
}

// isDateTimeLike reports whether v is a datetime (exact or subclass).
func isDateTimeLike(v val.Value) bool {
	t := v.Type()
	if t == nil {
		return false
	}
	if t == datetimeType {
		return true
	}
	return val.IsSubclass(t, datetimeType)
}

// initZoneInfoType creates the native ZoneInfo type.
func initZoneInfoType() {
	if zoneInfoType != nil {
		return
	}
	initDatetimeTypes()
	zoneInfoType = val.MustNewType("ZoneInfo", []*val.PyType{tzinfoType}, nil)
	zoneInfoType.Dict.Set(val.InternString("__module__"), val.InternString("zoneinfo"))

	zoneInfoNotFoundType = val.MustNewType("ZoneInfoNotFoundError", []*val.PyType{val.KeyErrorType}, nil)
	zoneInfoNotFoundType.Dict.Set(val.InternString("__module__"), val.InternString("zoneinfo"))
	zoneInfoNotFoundType.InvalidateVersion()

	zoneInfoType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		start := 0
		if len(pa) > 0 && pa[0].IsType() {
			start = 1
		}
		if len(pa)-start < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "ZoneInfo() takes exactly 1 argument"))
			return val.NoneVal()
		}
		key := pa[start].AsString()
		v, ok := getZoneInstance(key)
		if !ok {
			ctx.Raise(zoneInfoErr(key))
			return val.NoneVal()
		}
		return v
	}

	zoneInfoType.Dict.Set(val.InternString("key"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("ZoneInfo.key", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			z := (*pyZoneInfo)(val.AsPointer(args[0]))
			return val.NewStringVal(z.key)
		}),
		val.NoneVal(),
		val.NoneVal(),
	))

	zoneInfoType.Dict.Set(val.InternString("utcoffset"), val.NewBuiltinFuncVal("ZoneInfo.utcoffset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		z := (*pyZoneInfo)(val.AsPointer(args[0]))
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "utcoffset() takes exactly 1 positional argument (0 given)"))
			return val.NoneVal()
		}
		rec, ok := zoneResolveArg(ctx, z, args[1], "utcoffset")
		if !ok {
			return val.NoneVal()
		}
		return newTimeDeltaVal(0, int64(rec.off), 0)
	}))

	zoneInfoType.Dict.Set(val.InternString("dst"), val.NewBuiltinFuncVal("ZoneInfo.dst", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		z := (*pyZoneInfo)(val.AsPointer(args[0]))
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "dst() takes exactly 1 positional argument (0 given)"))
			return val.NoneVal()
		}
		rec, ok := zoneResolveArg(ctx, z, args[1], "dst")
		if !ok {
			return val.NoneVal()
		}
		return newTimeDeltaVal(0, int64(rec.dst), 0)
	}))

	zoneInfoType.Dict.Set(val.InternString("tzname"), val.NewBuiltinFuncVal("ZoneInfo.tzname", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		z := (*pyZoneInfo)(val.AsPointer(args[0]))
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "tzname() takes exactly 1 positional argument (0 given)"))
			return val.NoneVal()
		}
		rec, ok := zoneResolveArg(ctx, z, args[1], "tzname")
		if !ok {
			return val.NoneVal()
		}
		return val.NewStringVal(rec.abbr)
	}))

	quoteKey := func(k string) string {
		var b strings.Builder
		b.WriteByte('\'')
		for i := range k {
			c := k[i]
			if c == '\'' || c == '\\' {
				b.WriteByte('\\')
			}
			b.WriteByte(c)
		}
		b.WriteByte('\'')
		return b.String()
	}
	zoneInfoType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("ZoneInfo.__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		z := (*pyZoneInfo)(val.AsPointer(args[0]))
		return val.NewStringVal("zoneinfo.ZoneInfo(key=" + quoteKey(z.key) + ")")
	}))

	zoneInfoType.Dict.Set(val.InternString("__str__"), val.NewBuiltinFuncVal("ZoneInfo.__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		z := (*pyZoneInfo)(val.AsPointer(args[0]))
		return val.NewStringVal(z.key)
	}))

	zoneInfoType.Dict.Set(val.InternString("no_cache"), val.NewBuiltinFuncVal("ZoneInfo.no_cache", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		start := 0
		if len(pa) > 0 && pa[0].IsType() {
			start = 1
		}
		if len(pa)-start < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "no_cache() takes exactly 1 argument"))
			return val.NoneVal()
		}
		key := pa[start].AsString()
		// Never inserts into the instance cache.
		data, err := loadZoneData(key)
		if err != nil {
			ctx.Raise(zoneInfoErr(key))
			return val.NoneVal()
		}
		return newZoneInfoVal(key, data)
	}))

	zoneInfoType.Dict.Set(val.InternString("clear_cache"), val.NewBuiltinFuncVal("ZoneInfo.clear_cache", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		start := 0
		if len(pa) > 0 && pa[0].IsType() {
			start = 1
		}
		rest := pa[start:]
		var onlyKeys val.Value
		hasOnly := false
		if v, ok := kwArg(args, kwnames, "only_keys"); ok {
			onlyKeys = v
			hasOnly = true
		}
		if len(rest) > 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "clear_cache() takes no positional arguments"))
			return val.NoneVal()
		}
		if !hasOnly || onlyKeys.IsNone() {
			ziMu.Lock()
			ziInsts = make(map[string]val.Value)
			ziMu.Unlock()
			return val.NoneVal()
		}
		// Materialize keys without holding the lock.
		items := val.ExtractIterableItems(ctx, onlyKeys)
		if ctx.HasException() {
			return val.NoneVal()
		}
		keys := make([]string, 0, len(items))
		for _, it := range items {
			if !it.IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "clear_cache() keys must be strings"))
				return val.NoneVal()
			}
			keys = append(keys, it.AsString())
		}
		ziMu.Lock()
		for _, k := range keys {
			delete(ziInsts, k)
		}
		ziMu.Unlock()
		return val.NoneVal()
	}))

	zoneInfoType.Dict.Set(val.InternString("from_file"), val.NewBuiltinFuncVal("ZoneInfo.from_file", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		start := 0
		if len(pa) > 0 && pa[0].IsType() {
			start = 1
		}
		if len(pa)-start < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "from_file() takes at least 1 argument"))
			return val.NoneVal()
		}
		fileObj := pa[start]
		key := ""
		if len(pa)-start > 1 && pa[start+1].IsAnyString() {
			key = pa[start+1].AsString()
		}
		if v, ok := kwArg(args, kwnames, "key"); ok {
			if !v.IsNone() && v.IsAnyString() {
				key = v.AsString()
			} else if v.IsNone() {
				key = ""
			}
		}
		// Read bytes via Python callback WITHOUT holding the cache lock.
		readFn := val.GetAttrCtx(ctx, fileObj, val.InternString("read"))
		if ctx.HasException() {
			return val.NoneVal()
		}
		raw := ctx.Invoke0(readFn)
		if ctx.HasException() {
			return val.NoneVal()
		}
		var data []byte
		switch {
		case raw.IsBytes():
			data = append([]byte(nil), raw.AsBytes().Data...)
		case raw.IsAnyString():
			s := raw.AsString()
			data = make([]byte, len(s))
			for i := range s {
				data[i] = s[i]
			}
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "from_file() read() must return bytes"))
			return val.NoneVal()
		}
		parsed, err := parseTZif(data)
		if err != nil {
			ctx.Raise(zoneInfoErr(key))
			return val.NoneVal()
		}
		// Never inserts into the instance cache, even when key is given.
		return newZoneInfoVal(key, parsed)
	}))

	zoneInfoType.InvalidateVersion()
}

// createZoneInfoModule builds the _zoneinfo accelerator.
func (e *Engine) createZoneInfoModule() val.Value {
	initZoneInfoType()
	modVal := val.NewModuleVal("_zoneinfo", "time zone database")
	mod := modVal.AsModule()
	mod.Dict.Set(val.InternString("ZoneInfo"), val.TypeVal(zoneInfoType))
	mod.Dict.Set(val.InternString("ZoneInfoNotFoundError"), val.TypeVal(zoneInfoNotFoundType))
	mod.Dict.Set(val.InternString("InvalidTZPathWarning"), val.TypeVal(val.UserWarningType))
	return modVal
}
