package decimal

import (
	"math/big"
	"strings"
)

// Kind identifies special values.
type Kind uint8

const (
	Finite Kind = iota
	Inf
	QNaN
	SNaN
)

// Decimal is a GDA value: sign * coeff * 10^exp, or special.
// Coeff is non-negative. For values fitting in 128 bits the big field
// stays nil and hi:lo holds the coeff. Larger coeffs use big.
type Decimal struct {
	Neg  bool
	Kind Kind
	Exp  int64
	Hi   uint64
	Lo   uint64
	Big  *big.Int
	// NaN payload digits. Small payloads stay inline.
	PaySmall uint64
	PayBig   *big.Int
	HasPay   bool
}

func (d Decimal) isZero() bool {
	if d.Kind != Finite {
		return false
	}
	if d.Big != nil {
		return d.Big.Sign() == 0
	}
	return d.Hi == 0 && d.Lo == 0
}

// CoeffBig returns a copy of the unsigned coeff.
func (d Decimal) CoeffBig() *big.Int {
	if d.Big != nil {
		return new(big.Int).Set(d.Big)
	}
	hi := d.Hi
	lo := d.Lo
	if hi == 0 {
		return new(big.Int).SetUint64(lo)
	}
	v := new(big.Int).SetUint64(hi)
	v.Lsh(v, 64)
	v.Or(v, new(big.Int).SetUint64(lo))
	return v
}

// PayloadBig returns payload digits as big int, or nil.
func (d Decimal) PayloadBig() *big.Int {
	if !d.HasPay {
		return nil
	}
	if d.PayBig != nil {
		return new(big.Int).Set(d.PayBig)
	}
	return new(big.Int).SetUint64(d.PaySmall)
}

var (
	big10 = big.NewInt(10)
)

// coeffFromBig builds hi/lo/big from an unsigned big coeff.
func coeffFromBig(c *big.Int) (uint64, uint64, *big.Int) {
	if c == nil || c.Sign() == 0 {
		return 0, 0, nil
	}
	if c.BitLen() <= 128 {
		// Split into hi:lo.
		var hi, lo uint64
		// Use words.
		words := c.Bits()
		// Portable across 32/64 bit limbs: reassemble low 128 bits.
		tmp := new(big.Int).Set(c)
		mask := new(big.Int).SetUint64(^uint64(0))
		loBig := new(big.Int).And(tmp, mask)
		lo = loBig.Uint64()
		tmp.Rsh(tmp, 64)
		hiBig := new(big.Int).And(tmp, mask)
		hi = hiBig.Uint64()
		_ = words
		return hi, lo, nil
	}
	return 0, 0, new(big.Int).Set(c)
}

func newFinite(neg bool, coeff *big.Int, exp int64) Decimal {
	if coeff == nil {
		coeff = new(big.Int)
	}
	if coeff.Sign() < 0 {
		coeff = new(big.Int).Neg(coeff)
	}
	hi, lo, b := coeffFromBig(coeff)
	return Decimal{Neg: neg, Kind: Finite, Exp: exp, Hi: hi, Lo: lo, Big: b}
}

func newFiniteSmall(neg bool, lo uint64, exp int64) Decimal {
	return Decimal{Neg: neg, Kind: Finite, Exp: exp, Hi: 0, Lo: lo, Big: nil}
}

func newInf(neg bool) Decimal { return Decimal{Neg: neg, Kind: Inf} }

func newQNaN(neg bool, pay *big.Int, hasPay bool) Decimal {
	d := Decimal{Neg: neg, Kind: QNaN, HasPay: hasPay}
	if hasPay && pay != nil {
		if pay.BitLen() <= 64 {
			d.PaySmall = pay.Uint64()
		} else {
			d.PayBig = new(big.Int).Set(pay)
		}
	}
	return d
}

func newSNaN(neg bool, pay *big.Int, hasPay bool) Decimal {
	d := Decimal{Neg: neg, Kind: SNaN, HasPay: hasPay}
	if hasPay && pay != nil {
		if pay.BitLen() <= 64 {
			d.PaySmall = pay.Uint64()
		} else {
			d.PayBig = new(big.Int).Set(pay)
		}
	}
	return d
}

// Copy returns a deep copy.
func (d Decimal) Copy() Decimal {
	out := d
	if d.Big != nil {
		out.Big = new(big.Int).Set(d.Big)
	}
	if d.PayBig != nil {
		out.PayBig = new(big.Int).Set(d.PayBig)
	}
	return out
}

// coeffDigits returns count of decimal digits in coeff. Zero has 1 digit.

// coeffString returns coeff digits without sign, no leading zeros
// except single zero.
func (d Decimal) coeffString() string {
	if d.Big != nil {
		if d.Big.Sign() == 0 {
			return "0"
		}
		return d.Big.String()
	}
	if d.Hi == 0 && d.Lo == 0 {
		return "0"
	}
	if d.Hi == 0 {
		return u64String(d.Lo)
	}
	return d.CoeffBig().String()
}

func u64String(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

// ParseError reports ConversionSyntax.
type ParseError struct{ Msg string }

func (e *ParseError) Error() string { return e.Msg }

// Parse converts a decimal literal. Underscores must be validated by caller;
// this function enforces PEP 515 placement.
func Parse(s string) (Decimal, error) {
	orig := s
	// Strip ASCII whitespace (space, tab, newline, CR, formfeed).
	t := strings.Trim(s, " \t\n\r\f\v")
	if t == "" {
		return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
	}
	neg := false
	if t[0] == '+' || t[0] == '-' {
		neg = t[0] == '-'
		t = t[1:]
		if t == "" {
			return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
		}
	}
	low := strings.ToLower(t)
	// Specials.
	if low == "inf" || low == "infinity" {
		return newInf(neg), nil
	}
	if low == "nan" {
		return newQNaN(neg, nil, false), nil
	}
	if low == "snan" {
		return newSNaN(neg, nil, false), nil
	}
	if strings.HasPrefix(low, "nan") {
		pay := t[3:]
		if pay == "" {
			return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
		}
		c, ok := parsePayload(pay)
		if !ok {
			return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
		}
		return newQNaN(neg, c, true), nil
	}
	if strings.HasPrefix(low, "snan") {
		pay := t[4:]
		if pay == "" {
			return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
		}
		c, ok := parsePayload(pay)
		if !ok {
			return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
		}
		return newSNaN(neg, c, true), nil
	}
	return parseFinite(neg, t, orig)
}

func parsePayload(pay string) (*big.Int, bool) {
	if pay == "" {
		return nil, false
	}
	// Underscores allowed between digits.
	if !validUnderscores(pay, true) {
		return nil, false
	}
	clean := strings.ReplaceAll(pay, "_", "")
	if clean == "" {
		return nil, false
	}
	for i := range clean {
		if clean[i] < '0' || clean[i] > '9' {
			return nil, false
		}
	}
	v := new(big.Int)
	if _, ok := v.SetString(clean, 10); !ok {
		return nil, false
	}
	return v, true
}

func validUnderscores(s string, digitsOnly bool) bool {
	if s == "" {
		return false
	}
	if s[0] == '_' || s[len(s)-1] == '_' {
		return false
	}
	prevUnder := false
	for i := range s {
		c := s[i]
		if c == '_' {
			if prevUnder {
				return false
			}
			prevUnder = true
			continue
		}
		prevUnder = false
		if digitsOnly {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	return true
}

func parseFinite(neg bool, t, orig string) (Decimal, error) {
	// Split exponent.
	mant := t
	expPart := ""
	expVal := int64(0)
	hasExp := false
	for i := range t {
		if t[i] == 'e' || t[i] == 'E' {
			mant = t[:i]
			expPart = t[i+1:]
			hasExp = true
			break
		}
	}
	if hasExp {
		if mant == "" || expPart == "" {
			return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
		}
		// Exp may have sign and underscores.
		e := expPart
		eneg := false
		if e[0] == '+' || e[0] == '-' {
			eneg = e[0] == '-'
			e = e[1:]
			if e == "" {
				return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
			}
		}
		if !validUnderscores(e, true) && !allDigits(e) {
			return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
		}
		if strings.Contains(e, "_") {
			if !validUnderscores(e, true) {
				return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
			}
			e = strings.ReplaceAll(e, "_", "")
		}
		if !allDigits(e) {
			return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
		}
		// Parse exponent value (may be large, clamp to int64 range).
		ev := new(big.Int)
		if _, ok := ev.SetString(e, 10); !ok {
			return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
		}
		if !ev.IsInt64() {
			// Exponent out of range: treat as invalid -> clamped later?
			// CPython allows huge exponents up to MAX_EMAX in parsing,
			// larger values become InvalidOperation at context apply.
			// Keep as int64 clamp with big flag: use max int64.
			if eneg {
				expVal = -9223372036854775807
			} else {
				expVal = 9223372036854775807
			}
		} else {
			expVal = ev.Int64()
			if eneg {
				expVal = -expVal
			}
		}
	}
	// Mantissa: digits with optional single dot and underscores.
	if mant == "" || mant == "." {
		return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
	}
	dotCount := 0
	for i := range mant {
		if mant[i] == '.' {
			dotCount++
		}
	}
	if dotCount > 1 {
		return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
	}
	// Underscore validation: underscores allowed between digits and
	// around dot per PEP 515 (e.g. 1_000.25_0). Reject leading/trailing
	// and consecutive.
	if strings.Contains(mant, "_") {
		if mant[0] == '_' || mant[len(mant)-1] == '_' || strings.Contains(mant, "__") {
			return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
		}
		// Underscore adjacent to dot is not allowed in CPython? Check:
		// "1_.2" and "1._2" are invalid. Enforce.
		for i := range mant {
			if mant[i] == '_' {
				if i > 0 && mant[i-1] == '.' {
					return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
				}
				if i+1 < len(mant) && mant[i+1] == '.' {
					return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
				}
			}
		}
	}
	clean := strings.ReplaceAll(mant, "_", "")
	// After cleaning, must be digits with optional dot.
	intPart := clean
	fracLen := 0
	if idx := strings.IndexByte(clean, '.'); idx >= 0 {
		intPart = clean[:idx] + clean[idx+1:]
		fracLen = len(clean) - idx - 1
		// Both sides may be empty? "." already rejected. "1." allowed,
		// ".1" allowed.
	}
	if intPart == "" {
		return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
	}
	for i := range intPart {
		if intPart[i] < '0' || intPart[i] > '9' {
			return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
		}
	}
	// Strip leading zeros for coeff but keep at least one digit.
	// Note: coeff must preserve trailing zeros (significance), but
	// leading zeros do not affect value; keep them? CPython
	// Decimal('001.20') -> digits (1,2,0)? Leading zeros removed.
	// So strip leading zeros.
	stripped := strings.TrimLeft(intPart, "0")
	if stripped == "" {
		// Zero: coeff 0, exp = -fracLen + expVal? For "0.00",
		// intPart "000", fracLen 2 -> coeff 0, exp -2.
		// For "0E-100", intPart "0", fracLen 0 -> exp -100? Actually
		// exp = expVal - fracLen. Zero with E: "0E-100" -> exp -100.
		exp := expVal - int64(fracLen)
		return newFiniteSmall(neg, 0, exp), nil
	}
	coeff := new(big.Int)
	if _, ok := coeff.SetString(stripped, 10); !ok {
		return Decimal{}, &ParseError{Msg: "[" + orig + "]"}
	}
	// Trailing zeros in stripped are significant; keep them.
	// But note: intPart had leading zeros removed; fracLen unchanged.
	exp := expVal - int64(fracLen)
	return newFinite(neg, coeff, exp), nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range s {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ToString renders with capitals flag (true => E, Infinity, NaN).
func (d Decimal) ToString(capitals bool) string {
	eChar := "E"
	infStr := "Infinity"
	nanStr := "NaN"
	snanStr := "sNaN"
	if !capitals {
		eChar = "e"
		infStr = "infinity"
		nanStr = "nan"
		snanStr = "snan"
	}
	sign := ""
	if d.Neg {
		sign = "-"
	}
	switch d.Kind {
	case Inf:
		return sign + infStr
	case QNaN:
		if d.HasPay {
			return sign + nanStr + d.payloadString()
		}
		return sign + nanStr
	case SNaN:
		if d.HasPay {
			return sign + snanStr + d.payloadString()
		}
		return sign + snanStr
	}
	if d.isZero() {
		// Zero preserves exponent.
		if d.Exp == 0 {
			return sign + "0"
		}
		if d.Exp > 0 || d.Exp < -6 {
			// Scientific zero: 0E±exp
			return sign + "0" + eChar + formatExp(d.Exp)
		}
		// Plain zero: 0.00...
		if d.Exp < 0 {
			return sign + "0." + strings.Repeat("0", int(-d.Exp))
		}
		// Exp > 0 handled above.
		return sign + "0" + eChar + formatExp(d.Exp)
	}
	coeffStr := d.coeffString()
	exp := d.Exp
	adjusted := exp + int64(len(coeffStr)) - 1
	if exp > 0 || adjusted < -6 {
		// Scientific.
		if len(coeffStr) == 1 {
			return sign + coeffStr + eChar + formatExp(adjusted)
		}
		return sign + coeffStr[:1] + "." + coeffStr[1:] + eChar + formatExp(adjusted)
	}
	if exp == 0 {
		return sign + coeffStr
	}
	// exp < 0 plain.
	need := int(-exp)
	if len(coeffStr) > need {
		return sign + coeffStr[:len(coeffStr)-need] + "." + coeffStr[len(coeffStr)-need:]
	}
	return sign + "0." + strings.Repeat("0", need-len(coeffStr)) + coeffStr
}

// TupleDigits returns coeff digits as slice.
func (d Decimal) TupleDigits() []int {
	return d.tupleDigits()
}

func (d Decimal) payloadString() string {
	if !d.HasPay {
		return ""
	}
	if d.PayBig != nil {
		return d.PayBig.String()
	}
	return u64String(d.PaySmall)
}

func formatExp(e int64) string {
	if e >= 0 {
		return "+" + itoa64(e)
	}
	return itoa64(e)
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	var u uint64
	if neg {
		u = uint64(-(n + 1)) + 1
	} else {
		u = uint64(n)
	}
	var buf [24]byte
	i := len(buf)
	for u > 0 {
		i--
		buf[i] = byte('0' + u%10)
		u /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// Sign returns 0/1 for DecimalTuple.

// Digits returns coeff digits as slice.
func (d Decimal) tupleDigits() []int {
	if d.Kind == QNaN || d.Kind == SNaN {
		if !d.HasPay {
			return []int{}
		}
		s := d.payloadString()
		// Strip leading zeros? CPython keeps payload digits without
		// leading zeros? sNaN123 -> (1,2,3). sNaN007 -> (7,)? Actually
		// payload "007" -> digits (7,)? Verify: payload is stored as
		// integer? Leading zeros lost. Keep integer string stripped.
		s = strings.TrimLeft(s, "0")
		if s == "" {
			return []int{0}
		}
		out := make([]int, len(s))
		for i := range s {
			out[i] = int(s[i] - '0')
		}
		return out
	}
	if d.Kind == Inf {
		return []int{0}
	}
	s := d.coeffString()
	out := make([]int, len(s))
	for i := range s {
		out[i] = int(s[i] - '0')
	}
	return out
}
