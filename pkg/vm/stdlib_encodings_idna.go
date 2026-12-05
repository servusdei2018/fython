package vm

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/servusdei2018/fython/pkg/val"
)

// Punycode (RFC 3492) parameters used by the IDNA helpers below.
const (
	punyBase        = 36
	punyTMin        = 1
	punyTMax        = 26
	punySkew        = 38
	punyDamp        = 700
	punyInitialBias = 72
	punyInitialN    = 128
)

func punyAdapt(delta, numPoints int, firstTime bool) int {
	if firstTime {
		delta /= punyDamp
	} else {
		delta /= 2
	}
	delta += delta / numPoints
	k := 0
	for delta > ((punyBase-punyTMin)*punyTMax)/2 {
		delta /= punyBase - punyTMin
		k += punyBase
	}
	return k + (punyBase-punyTMin+1)*delta/(delta+punySkew)
}

func punyDigitToChar(d int) byte {
	if d < 26 {
		return byte('a' + d)
	}
	return byte('0' + d - 26)
}

func punyCharToDigit(c byte) int {
	switch {
	case c >= 'a' && c <= 'z':
		return int(c - 'a')
	case c >= 'A' && c <= 'Z':
		return int(c - 'A')
	case c >= '0' && c <= '9':
		return int(c-'0') + 26
	}
	return -1
}

// punyEncode implements RFC 3492 section 6.3.
func punyEncode(input []rune) string {
	var out []byte
	basic := 0
	for _, c := range input {
		if c < 0x80 {
			out = append(out, byte(c))
			basic++
		}
	}
	h := basic
	if basic > 0 {
		out = append(out, '-')
	}
	n, delta, bias := punyInitialN, 0, punyInitialBias
	for h < len(input) {
		m := int(^uint(0) >> 1)
		for _, c := range input {
			if int(c) >= n && int(c) < m {
				m = int(c)
			}
		}
		delta += (m - n) * (h + 1)
		n = m
		for _, c := range input {
			if int(c) < n {
				delta++
			}
			if int(c) == n {
				q := delta
				for k := punyBase; ; k += punyBase {
					t := k - bias
					if t < punyTMin {
						t = punyTMin
					} else if t > punyTMax {
						t = punyTMax
					}
					if q < t {
						break
					}
					out = append(out, punyDigitToChar(t+(q-t)%(punyBase-t)))
					q = (q - t) / (punyBase - t)
				}
				out = append(out, punyDigitToChar(q))
				bias = punyAdapt(delta, h+1, h == basic)
				delta = 0
				h++
			}
		}
		delta++
		n++
	}
	return string(out)
}

// punyDecode implements RFC 3492 section 6.2.
func punyDecode(input []byte) ([]rune, bool) {
	var output []rune
	b := 0
	if idx := lastIndexByte(input, '-'); idx >= 0 {
		for _, c := range input[:idx] {
			if c >= 0x80 {
				return nil, false
			}
			output = append(output, rune(c))
		}
		b = idx + 1
	}
	n, i, bias := punyInitialN, 0, punyInitialBias
	for pos := b; pos < len(input); {
		oldi := i
		w := 1
		for k := punyBase; ; k += punyBase {
			if pos >= len(input) {
				return nil, false
			}
			digit := punyCharToDigit(input[pos])
			pos++
			if digit < 0 {
				return nil, false
			}
			i += digit * w
			t := k - bias
			if t < punyTMin {
				t = punyTMin
			} else if t > punyTMax {
				t = punyTMax
			}
			if digit < t {
				break
			}
			w *= punyBase - t
		}
		bias = punyAdapt(i-oldi, len(output)+1, oldi == 0)
		n += i / (len(output) + 1)
		i %= len(output) + 1
		if n > utf8.MaxRune {
			return nil, false
		}
		output = append(output, 0)
		copy(output[i+1:], output[i:])
		output[i] = rune(n)
		i++
	}
	return output, true
}

func lastIndexByte(b []byte, c byte) int {
	return bytes.LastIndexByte(b, c)
}

// idnaNameprep performs the subset of nameprep that IDNA relies on for the
// labels the stdlib accepts: lowercase mapping plus prohibited-character
// rejection. Full Unicode nameprep tables are out of scope.
func idnaNameprep(label string) (string, bool) {
	var b strings.Builder
	for _, r := range label {
		if r == 0 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return "", false
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String()), true
}

// idnaToASCII converts one Unicode label to its ASCII (ACE) form.
func idnaToASCII(label string) (string, bool) {
	if isASCII(label) {
		if len(label) == 0 || len(label) > 63 {
			return "", false
		}
		return label, true
	}
	prepped, ok := idnaNameprep(label)
	if !ok {
		return "", false
	}
	if isASCII(prepped) {
		if len(prepped) == 0 || len(prepped) > 63 {
			return "", false
		}
		return prepped, true
	}
	if strings.HasPrefix(prepped, "xn--") {
		return "", false
	}
	ace := "xn--" + punyEncode([]rune(prepped))
	if len(ace) == 0 || len(ace) > 63 {
		return "", false
	}
	return ace, true
}

// idnaToUnicode converts one ASCII (ACE) label back to Unicode.
func idnaToUnicode(label string) (string, bool) {
	if len(label) >= 4 && (label[:4] == "xn--" || label[:4] == "XN--") {
		decoded, ok := punyDecode([]byte(label[4:]))
		if !ok {
			return "", false
		}
		return string(decoded), true
	}
	return label, isASCII(label)
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// createEncodingsIDNAModule builds the encodings.idna module.
func (e *Engine) createEncodingsIDNAModule() val.Value {
	modVal := val.NewModuleVal("encodings.idna", "")
	mod := modVal.AsModule()

	mod.Dict.Set(val.InternString("ToASCII"), val.NewModuleFuncVal("ToASCII", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "ToASCII() takes 1 argument"))
			return val.NoneVal()
		}
		label := args[0].AsString()
		out, ok := idnaToASCII(label)
		if !ok {
			ctx.Raise(val.NewException(val.UnicodeErrorType, "Invalid character in IDN label"))
			return val.NoneVal()
		}
		return val.NewBytesVal([]byte(out))
	}))

	mod.Dict.Set(val.InternString("ToUnicode"), val.NewModuleFuncVal("ToUnicode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "ToUnicode() takes 1 argument"))
			return val.NoneVal()
		}
		var label string
		if args[0].IsBytes() {
			label = string(args[0].AsBytes().Data)
		} else {
			label = args[0].AsString()
		}
		out, ok := idnaToUnicode(label)
		if !ok {
			return val.NewTupleVal(val.NewStringVal(""), val.Int64Val(0))
		}
		return val.NewTupleVal(val.NewStringVal(out), val.Int64Val(1))
	}))

	mod.Dict.Set(val.InternString("nameprep"), val.NewModuleFuncVal("nameprep", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "nameprep() takes 1 argument"))
			return val.NoneVal()
		}
		out, ok := idnaNameprep(args[0].AsString())
		if !ok {
			ctx.Raise(val.NewException(val.UnicodeErrorType, "Invalid character in IDN label"))
			return val.NoneVal()
		}
		return val.NewStringVal(out)
	}))

	return modVal
}
