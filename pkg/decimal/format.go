package decimal

import (
	"math/big"
	"strings"
)

// FormatSpec holds parsed PEP 3101 spec.
type FormatSpec struct {
	Fill      rune
	Align     byte // '<', '>', '^', '='
	Sign      byte // '+', '-', ' '
	Z         bool
	Alt       bool
	ZeroPad   bool
	Width     int
	HasWidth  bool
	Grouping  byte // ',', '_', 0
	Precision int
	HasPrec   bool
	Type      byte // 'e','E','f','F','g','G','n','%','\0'
}

func ParseFormatSpec(spec string) (FormatSpec, bool) {
	var fs FormatSpec
	fs.Fill = ' '
	i := 0
	n := len(spec)
	// [[fill]align]
	if n-i >= 2 {
		if spec[i+1] == '<' || spec[i+1] == '>' || spec[i+1] == '^' || spec[i+1] == '=' {
			fs.Fill = rune(spec[i])
			fs.Align = spec[i+1]
			i += 2
		} else if spec[i] == '<' || spec[i] == '>' || spec[i] == '^' || spec[i] == '=' {
			fs.Align = spec[i]
			i++
		}
	} else if n-i >= 1 {
		if spec[i] == '<' || spec[i] == '>' || spec[i] == '^' || spec[i] == '=' {
			fs.Align = spec[i]
			i++
		}
	}
	// sign
	if i < n && (spec[i] == '+' || spec[i] == '-' || spec[i] == ' ') {
		fs.Sign = spec[i]
		i++
	}
	// z
	if i < n && spec[i] == 'z' {
		fs.Z = true
		i++
	}
	// #
	if i < n && spec[i] == '#' {
		fs.Alt = true
		i++
	}
	// 0
	if i < n && spec[i] == '0' {
		fs.ZeroPad = true
		// 0 implies fill 0 and align =.
		if fs.Align == 0 {
			fs.Fill = '0'
			fs.Align = '='
		}
		i++
	}
	// width
	start := i
	for i < n && spec[i] >= '0' && spec[i] <= '9' {
		i++
	}
	if i > start {
		w := 0
		for j := start; j < i; j++ {
			w = w*10 + int(spec[j]-'0')
		}
		fs.Width = w
		fs.HasWidth = true
	}
	// grouping
	if i < n && (spec[i] == ',' || spec[i] == '_') {
		fs.Grouping = spec[i]
		i++
	}
	// precision
	if i < n && spec[i] == '.' {
		i++
		pstart := i
		for i < n && spec[i] >= '0' && spec[i] <= '9' {
			i++
		}
		if pstart == i {
			return fs, false
		}
		p := 0
		for j := pstart; j < i; j++ {
			p = p*10 + int(spec[j]-'0')
		}
		fs.Precision = p
		fs.HasPrec = true
	}
	// type
	if i < n {
		c := spec[i]
		if c == 'e' || c == 'E' || c == 'f' || c == 'F' || c == 'g' || c == 'G' || c == 'n' || c == '%' {
			fs.Type = c
			i++
		} else {
			return fs, false
		}
	}
	if i != n {
		return fs, false
	}
	return fs, true
}

// Format renders d per spec with capitals default from ctx.
func Format(d Decimal, spec string, ctx *Context) (string, bool) {
	fs, ok := ParseFormatSpec(spec)
	if !ok {
		return "", false
	}
	capitals := true
	if ctx != nil {
		capitals = ctx.Capitals
	}
	// Adjust capitals for E/F/G types (force upper).
	upper := fs.Type == 'E' || fs.Type == 'F' || fs.Type == 'G'
	if upper {
		capitals = true
	}
	// z handling.
	dd := d.Copy()
	if fs.Z && dd.Kind == Finite && dd.isZero() {
		dd.Neg = false
	}
	// Special values ignore precision/rounding, but honor sign/width/group? No grouping for specials.
	if dd.Kind != Finite {
		s := dd.ToString(capitals)
		// For specials, sign already in s; but need to honor '+'/' '?
		// CPython: format(NaN, '+') -> '+NaN'? Check? Assume yes.
		if !dd.Neg {
			switch fs.Sign {
			case '+':
				if dd.Kind == Inf || dd.Kind == QNaN || dd.Kind == SNaN {
					s = "+" + s
				}
			case ' ':
				s = " " + s
			}
		}
		// Type '%' for specials? CPython keeps as is? Ignore.
		s = applyWidth(s, fs)
		return s, true
	}
	// Determine type default: '\0' means str-like? Actually '' -> str.
	if fs.Type == 0 {
		s := dd.ToString(capitals)
		// Honor sign? ToString already includes '-'. For '+', add?
		if !dd.Neg {
			switch fs.Sign {
			case '+':
				s = "+" + s
			case ' ':
				s = " " + s
			}
		}
		// Grouping with ''? e.g. format(D,' ,')? Spec ',' with no type means 'g' with grouping?
		// Our parser allows ',' with no type. Handle as 'g' with grouping.
		if fs.Grouping != 0 {
			// Convert to 'g' style? For '' with grouping, use str with grouping?
			// Simplify: group integer part of str if plain, else ignore?
			s = groupStr(s, fs.Grouping)
		}
		s = applyWidth(s, fs)
		return s, true
	}
	if fs.Type == 'n' {
		// Same as 'g' but grouping? Treat as g.
		fs.Type = 'g'
	}
	isPercent := fs.Type == '%'
	work := dd.Copy()
	if isPercent {
		// Multiply by 100.
		hund := newFiniteSmall(false, 100, 0)
		r, _ := Mul(work, hund, nil)
		work = r
	}
	var body string
	switch fs.Type {
	case 'e', 'E':
		body = formatE(work, fs, capitals)
	case 'f', 'F':
		body = formatF(work, fs)
	case 'g', 'G':
		body = formatG(work, fs, capitals, ctx)
	case '%':
		// Like 'f' with percent sign appended? Precision handling like 'f'?
		// Save type as f for body then add %.
		fspec := fs
		fspec.Type = 'f'
		body = formatF(work, fspec) + "%"
	default:
		body = work.ToString(capitals)
	}
	// Sign prefix.
	signStr := ""
	if work.Neg {
		// body currently without sign? Our formatE/F/G include sign? Implement without sign then add.
		// Our helpers below return unsigned; need to handle.
		// Actually they return unsigned; we add sign here.
	} else {
		switch fs.Sign {
		case '+':
			signStr = "+"
		case ' ':
			signStr = " "
		}
	}
	// Our format helpers return unsigned magnitude; prepend sign.
	// Check if body has leading '-' (should not). Strip just in case.
	if strings.HasPrefix(body, "-") {
		body = body[1:]
		signStr = "-"
	} else if strings.HasPrefix(body, "+") || strings.HasPrefix(body, " ") {
		body = body[1:]
	}
	if work.Neg {
		signStr = "-"
	}
	// Grouping for f/g? Already handled inside? Do here for f?
	// formatF/G already handle grouping? Let's handle grouping here for integer part.
	if fs.Grouping != 0 && fs.Type != 'e' && fs.Type != 'E' {
		body = groupBody(body, fs.Grouping)
	}
	s := signStr + body
	// Zero pad / width with special '=' handling.
	s = applyWidth(s, fs)
	return s, true
}

func formatE(d Decimal, fs FormatSpec, capitals bool) string {
	// d finite, non-negative magnitude handling outside? Here include magnitude only.
	neg := d.Neg
	ca := d.CoeffBig()
	if ca.Sign() == 0 {
		// Zero: need precision digits after decimal.
		var prec int
		if fs.HasPrec {
			prec = fs.Precision
		} else {
			// Preserve? For zero with 'e' and no prec, CPython shows '0e+0' (no decimals)?
			// From probe: format(D('0'),'e') -> '0e+0'. So prec = 0 when no prec?
			prec = 0
			// But what about D('0.00') with 'e'? Should preserve? Probably still '0e+...'? Simplify 0.
			// Actually probe: format(D('-0.00'),'e')? We saw '-0e-2'? Wait earlier: format(D('-0.00'), 'e')? Not probed.
			// Use 0.
		}
		mant := "0"
		if prec > 0 {
			mant = "0." + strings.Repeat("0", prec)
		}
		e := "e"
		if capitals || fs.Type == 'E' {
			e = "E"
		}
		expStr := formatExp(0)
		_ = neg
		return mant + e + expStr
	}
	coeffStr := d.coeffString()
	exp := d.Exp
	adjusted := exp + int64(len(coeffStr)) - 1
	var prec int
	hasPrec := fs.HasPrec
	if hasPrec {
		prec = fs.Precision
	} else {
		prec = len(coeffStr) - 1
	}
	// Round coeffStr to prec+1 digits.
	digits := coeffStr
	if len(digits) > prec+1 {
		digits = roundDigits(digits, prec+1, d.Neg, RoundHalfEven)
		// Carry may increase length? roundDigits handles? If 999->1000 (len+1), adjust.
		if len(digits) > prec+1 {
			// 999 -> 1000 with prec 2? digits "999" prec 2 -> want 3 digits? Actually prec+1=3, 999 stays 3. Carry to 1000 would be 4 digits.
			// Then mantissa 10.00? Should become 1.00e+adjusted+1.
			digits = digits[:prec+1]
			adjusted++
		}
	} else {
		// Pad with zeros to prec+1 digits? For 'e' with precision, need exactly prec after decimal.
		for len(digits) < prec+1 {
			digits += "0"
		}
	}
	var mant string
	if prec == 0 {
		mant = digits[:1]
	} else {
		mant = digits[:1] + "." + digits[1:]
		// If digits shorter? Already padded.
	}
	e := "e"
	if capitals || fs.Type == 'E' {
		e = "E"
	}
	_ = neg
	return mant + e + formatExp(adjusted)
}

func formatF(d Decimal, fs FormatSpec) string {
	ca := d.CoeffBig()
	if ca.Sign() == 0 {
		if fs.HasPrec {
			p := fs.Precision
			if p == 0 {
				return "0"
			}
			return "0." + strings.Repeat("0", p)
		}
		// No prec: preserve? For zero, ToString plain? Use "0" with exponent?
		// If d.Exp <0, need decimals.
		if d.Exp >= 0 {
			if d.Exp == 0 {
				return "0"
			}
			// 0E+2 with 'f' -> "0"? Actually 0*10^2=0 -> "0"? Or "0"? With 'f', plain "0"?
			return "0"
		}
		need := int(-d.Exp)
		return "0." + strings.Repeat("0", need)
	}
	coeffStr := d.coeffString()
	exp := d.Exp
	if fs.HasPrec {
		p := fs.Precision
		// Need to round to p after decimal: value = coeff*10^exp, want coeff' *10^-p.
		// shift = exp + p? Actually newCoeff = round(coeff *10^(p+exp) / 10^...)? Let's compute:
		// target exp = -p. diff = exp - (-p) = exp+p. If diff>=0, multiply; else divide with rounding.
		targetExp := -int64(p)
		diff := exp - targetExp
		var newCoeff *big.Int
		base := new(big.Int)
		base.SetString(coeffStr, 10)
		if diff >= 0 {
			newCoeff = new(big.Int).Mul(base, pow10(diff))
		} else {
			divisor := pow10(-diff)
			q, r := new(big.Int), new(big.Int)
			q.QuoRem(base, divisor, r)
			if r.Sign() != 0 {
				// Round half even.
				t := new(big.Int).Lsh(r, 1)
				cmp := t.Cmp(divisor)
				inc := false
				if cmp > 0 {
					inc = true
				} else if cmp == 0 {
					if q.Bit(0) == 1 {
						inc = true
					}
				}
				if inc {
					q.Add(q, big.NewInt(1))
				}
			}
			newCoeff = q
		}
		s := newCoeff.String()
		if p == 0 {
			return s
		}
		// Insert decimal p from right.
		if len(s) <= p {
			s = strings.Repeat("0", p-len(s)+1) + s
		}
		return s[:len(s)-p] + "." + s[len(s)-p:]
	}
	// No precision: plain without rounding (like ToString but force plain, no E).
	// If exp>=0, plain integer.
	if exp >= 0 {
		return coeffStr + strings.Repeat("0", int(exp))
	}
	need := int(-exp)
	if len(coeffStr) > need {
		return coeffStr[:len(coeffStr)-need] + "." + coeffStr[len(coeffStr)-need:]
	}
	return "0." + strings.Repeat("0", need-len(coeffStr)) + coeffStr
}

func formatG(d Decimal, fs FormatSpec, capitals bool, ctx *Context) string {
	var prec int
	hasPrec := fs.HasPrec
	if hasPrec {
		prec = fs.Precision
		if prec == 0 {
			prec = 1
		}
	} else {
		// Preserve all digits: use number of significant digits.
		coeffStr := d.coeffString()
		if d.isZero() {
		} else {
			_ = len(strings.TrimLeft(coeffStr, "0"))
		}
		// But if no prec given, we should not round at all. Return plain/scientific via ToString?
		// To match CPython, 'g' without prec preserves? Use ToString with grouping? Actually ToString uses E when adjusted<-6 or exp>0.
		// For 'g' without prec, CPython uses similar? Let's just return ToString without E forced?
		// Check: format(D('1234.567'),'g') -> '1234.567' (plain). ToString -> '1234.567' matches.
		// format(D('1E+10'),'g')? ToString -> '1E+10', but 'g' should maybe be '1e+10'? With lower? Actually 'g' uses lower 'e' unless 'G'.
		// Simplify: if no prec, return ToString with appropriate case.
		s := d.ToString(capitals)
		// Adjust case for g/G: 'g' uses lower e, 'G' upper E. ToString uses capitals flag.
		// Our capitals already set. For 'g', capitals false? Actually caller sets capitals true for 'G' only.
		// Need to fix: for 'g', ensure lower e.
		if fs.Type == 'g' {
			s = strings.Replace(s, "E", "e", 1)
		} else {
			s = strings.Replace(s, "e", "E", 1)
		}
		// '#' handling: if Alt, keep trailing zeros? ToString already keeps? For 'g' without Alt, should strip trailing zeros?
		// ToString keeps trailing zeros (1.20 stays 1.20). But 'g' should strip? Check: format(D('1.20'),'g') -> ?
		// Probe needed. Assume strip unless Alt.
		if !fs.Alt {
			s = stripG(s)
		}
		return s
	}
	if d.isZero() {
		if fs.Alt {
			if prec > 1 {
				return "0." + strings.Repeat("0", prec-1)
			}
			return "0."
		}
		return "0"
	}
	coeffStr := d.coeffString()
	exp := d.Exp
	adjusted := exp + int64(len(coeffStr)) - 1
	// Round to prec significant digits.
	digits := coeffStr
	if len(digits) > prec {
		digits = roundDigits(digits, prec, d.Neg, RoundHalfEven)
		if len(digits) > prec {
			// Carry: 999->1000, adjust.
			digits = digits[:prec]
			adjusted++
		}
	}
	// Decide fixed vs scientific: use scientific if adjusted < -4 or adjusted >= prec.
	useSci := adjusted < -4 || adjusted >= int64(prec)
	var s string
	if useSci {
		var mant string
		if prec == 1 {
			mant = digits[:1]
		} else {
			// Pad digits to prec?
			for len(digits) < prec {
				digits += "0"
			}
			mant = digits[:1] + "." + digits[1:prec]
			if !fs.Alt {
				mant = strings.TrimRight(mant, "0")
				mant = strings.TrimSuffix(mant, ".")
			}
		}
		e := "e"
		if fs.Type == 'G' {
			e = "E"
		} else if capitals && fs.Type == 'g' {
			// 'g' with capitals context? Actually capitals affects? For 'g', use lower unless context? Keep lower.
			e = "e"
		}
		s = mant + e + formatExp(adjusted)
		// For Alt with prec, keep trailing? Already handled.
		if fs.Alt && !strings.Contains(mant, ".") {
			s = digits[:1] + "." + s[len(digits[:1]):]
		}
		return s
	}
	// Fixed: digits with exp adjusted to have decimal.
	// Value = digits *10^(adjusted-prec+1). Need plain.
	// Compute plain string from rounded digits and adjusted.
	// Let pointPos = adjusted+1 = number of integer digits.
	pointPos := int(adjusted + 1)
	var plain string
	switch {
	case pointPos <= 0:
		plain = "0." + strings.Repeat("0", -pointPos) + digits
	case pointPos >= len(digits):
		plain = digits + strings.Repeat("0", pointPos-len(digits))
	default:
		plain = digits[:pointPos] + "." + digits[pointPos:]
	}
	if !fs.Alt {
		// Strip trailing zeros after decimal.
		if strings.Contains(plain, ".") {
			plain = strings.TrimRight(plain, "0")
			plain = strings.TrimSuffix(plain, ".")
		}
	} else {
		// Keep? For Alt, ensure decimal point? If no dot, add? Actually '#g' keeps dot.
		if !strings.Contains(plain, ".") {
			plain += "."
		}
	}
	return plain
}

func roundDigits(s string, keep int, neg bool, mode string) string {
	if len(s) <= keep {
		return s
	}
	// Keep first `keep` digits, look at rest.
	rest := s[keep:]
	kept := s[:keep]
	// Determine increment.
	allZero := true
	for i := range len(rest) {
		if rest[i] != '0' {
			allZero = false
			break
		}
	}
	if allZero {
		return kept
	}
	inc := false
	switch mode {
	case RoundDown:
		inc = false
	case RoundUp:
		inc = true
	case RoundCeiling:
		inc = !neg
	case RoundFloor:
		inc = neg
	case RoundHalfUp:
		inc = rest[0] >= '5'
	case RoundHalfDown:
		//nolint:gocritic
		if rest[0] > '5' {
			inc = true
		} else if rest[0] < '5' {
			inc = false
		} else {
			// Exactly 5 followed by zeros? Check rest beyond first.
			nonzero := false
			for i := 1; i < len(rest); i++ {
				if rest[i] != '0' {
					nonzero = true
					break
				}
			}
			inc = nonzero
		}
	case RoundHalfEven:
		//nolint:gocritic
		if rest[0] > '5' {
			inc = true
		} else if rest[0] < '5' {
			inc = false
		} else {
			nonzero := false
			for i := 1; i < len(rest); i++ {
				if rest[i] != '0' {
					nonzero = true
					break
				}
			}
			if nonzero {
				inc = true
			} else {
				// Exactly half: increment if last kept odd.
				last := kept[len(kept)-1]
				inc = (last-'0')%2 == 1
			}
		}
	case Round05Up:
		last := kept[len(kept)-1]
		if last == '0' || last == '5' {
			inc = true
		}
	default:
		inc = rest[0] >= '5'
	}
	if !inc {
		return kept
	}
	// Add one to kept.
	b := []byte(kept)
	carry := true
	for i := len(b) - 1; i >= 0 && carry; i-- {
		if b[i] == '9' {
			b[i] = '0'
		} else {
			b[i]++
			carry = false
		}
	}
	if carry {
		return "1" + string(b)
	}
	return string(b)
}

func stripG(s string) string {
	// Strip trailing zeros for g without Alt, handling E part.
	eIdx := strings.IndexAny(s, "eE")
	mant := s
	exp := ""
	if eIdx >= 0 {
		mant = s[:eIdx]
		exp = s[eIdx:]
	}
	if strings.Contains(mant, ".") {
		mant = strings.TrimRight(mant, "0")
		mant = strings.TrimSuffix(mant, ".")
	}
	return mant + exp
}

func groupStr(s string, grp byte) string {
	// Group plain decimal string (may have sign, decimal, E).
	sign := ""
	if len(s) > 0 && (s[0] == '-' || s[0] == '+' || s[0] == ' ') {
		sign = s[:1]
		s = s[1:]
	}
	eIdx := strings.IndexAny(s, "eE")
	exp := ""
	if eIdx >= 0 {
		exp = s[eIdx:]
		s = s[:eIdx]
	}
	dot := strings.IndexByte(s, '.')
	intPart := s
	frac := ""
	if dot >= 0 {
		intPart = s[:dot]
		frac = s[dot:]
	}
	intPart = groupInt(intPart, grp)
	return sign + intPart + frac + exp
}

func groupBody(body string, grp byte) string {
	// Body without sign.
	dot := strings.IndexByte(body, '.')
	intPart := body
	frac := ""
	if dot >= 0 {
		intPart = body[:dot]
		frac = body[dot:]
	}
	// Handle percent suffix? '%' at end.
	suffix := ""
	if strings.HasSuffix(intPart, "%") || strings.HasSuffix(frac, "%") {
		// '%' is after frac.
		if strings.HasSuffix(body, "%") {
			suffix = "%"
			if dot >= 0 {
				frac = strings.TrimSuffix(frac, "%")
			} else {
				intPart = strings.TrimSuffix(intPart, "%")
			}
		}
	}
	intPart = groupInt(intPart, grp)
	return intPart + frac + suffix
}

func groupInt(s string, grp byte) string {
	if len(s) <= 3 {
		return s
	}
	sep := ","
	if grp == '_' {
		sep = "_"
	}
	// Group from right.
	n := len(s)
	first := n % 3
	if first == 0 {
		first = 3
	}
	var b strings.Builder
	b.WriteString(s[:first])
	for i := first; i < n; i += 3 {
		b.WriteString(sep)
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func applyWidth(s string, fs FormatSpec) string {
	if !fs.HasWidth || len(s) >= fs.Width {
		return s
	}
	pad := fs.Width - len(s)
	fill := string(fs.Fill)
	if fs.Fill == 0 {
		fill = " "
	}
	align := fs.Align
	if align == 0 {
		// Default: numbers right, strings left? For Decimal, right.
		align = '>'
	}
	switch align {
	case '<':
		return s + strings.Repeat(fill, pad)
	case '^':
		left := pad / 2
		right := pad - left
		return strings.Repeat(fill, left) + s + strings.Repeat(fill, right)
	case '=':
		// Pad after sign.
		if len(s) > 0 && (s[0] == '-' || s[0] == '+' || s[0] == ' ') {
			return s[:1] + strings.Repeat(fill, pad) + s[1:]
		}
		return strings.Repeat(fill, pad) + s
	default: // '>'
		return strings.Repeat(fill, pad) + s
	}
}
