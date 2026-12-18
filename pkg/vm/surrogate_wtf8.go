package vm

import (
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/servusdei2018/fython/pkg/val"
)

// WTF-8 helpers preserve lone surrogate code points in Go strings as three
// bytes (ED A0..BF 80..BF).  Python exposes them as single code points with
// len/ord/chr/repr and codec semantics matching CPython.
func appendWTF8Rune(dst []byte, cp int64) []byte {
	if cp >= 0xD800 && cp <= 0xDFFF {
		return append(dst,
			byte(0xE0|((cp>>12)&0x0F)),
			byte(0x80|((cp>>6)&0x3F)),
			byte(0x80|(cp&0x3F)))
	}
	return utf8.AppendRune(dst, rune(cp))
}

func wtf8FromCodePoint(cp int64) string {
	if cp >= 0xD800 && cp <= 0xDFFF {
		return string(appendWTF8Rune(nil, cp))
	}
	return string(rune(cp))
}

func wtf8SurrogateAt(s string, i int) (rune, int, bool) {
	if i+2 >= len(s) || s[i] != 0xED {
		return 0, 0, false
	}
	b1, b2 := s[i+1], s[i+2]
	if b1 < 0xA0 || b1 > 0xBF || (b2&0xC0) != 0x80 {
		return 0, 0, false
	}
	cp := (rune(0x0F&s[i]) << 12) | (rune(0x3F&b1) << 6) | rune(0x3F&b2)
	return cp, 3, true
}

func wtf8DecodeRuneAt(s string, i int) (rune, int) {
	if i >= len(s) {
		return utf8.RuneError, 0
	}
	if s[i] < 0x80 {
		return rune(s[i]), 1
	}
	if r, sz, ok := wtf8SurrogateAt(s, i); ok {
		return r, sz
	}
	r, sz := utf8.DecodeRuneInString(s[i:])
	if sz == 0 {
		return utf8.RuneError, 1
	}
	return r, sz
}

func wtf8RuneCount(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if s[i] < 0x80 {
			i++
			n++
			continue
		}
		if _, _, ok := wtf8SurrogateAt(s, i); ok {
			i += 3
			n++
			continue
		}
		_, sz := utf8.DecodeRuneInString(s[i:])
		if sz == 0 {
			sz = 1
		}
		i += sz
		n++
	}
	return n
}

func wtf8HasSurrogate(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		if s[i] == 0xED {
			if _, _, ok := wtf8SurrogateAt(s, i); ok {
				return true
			}
		}
	}
	return false
}

func wtf8HasNonASCIIString(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

func wtf8HasNonASCIIBytes(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return true
		}
	}
	return false
}

func wtf8StringLen(s string) int {
	if !wtf8HasNonASCIIString(s) {
		return len(s)
	}
	return wtf8RuneCount(s)
}

func wtf8StrRepr(s string) string {
	quote := byte('\'')
	if strings.IndexByte(s, '\'') >= 0 && strings.IndexByte(s, '"') < 0 {
		quote = '"'
	}
	var sb strings.Builder
	sb.Grow(len(s) + 2)
	sb.WriteByte(quote)
	for i := 0; i < len(s); {
		r, sz := wtf8DecodeRuneAt(s, i)
		i += sz
		switch {
		case r >= 0xD800 && r <= 0xDFFF:
			fmt.Fprintf(&sb, "\\u%04x", r)
		case r == rune(quote):
			sb.WriteByte('\\')
			sb.WriteByte(byte(r))
		case r == '\\':
			sb.WriteString("\\\\")
		case r == '\n':
			sb.WriteString("\\n")
		case r == '\r':
			sb.WriteString("\\r")
		case r == '\t':
			sb.WriteString("\\t")
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&sb, "\\x%02x", r)
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte(quote)
	return sb.String()
}

func wtf8UTF8Kind(enc string) int {
	n := strings.ToLower(enc)
	n = strings.ReplaceAll(n, "-", "_")
	n = strings.ReplaceAll(n, " ", "_")
	switch n {
	case "", "utf_8", "utf8", "u8":
		return 1
	case "utf_8_sig", "utf8_sig":
		return 2
	}
	return 0
}

func wtf8NormalizeErrors(errs string) string {
	n := strings.ToLower(errs)
	n = strings.ReplaceAll(n, "-", "")
	n = strings.ReplaceAll(n, "_", "")
	n = strings.ReplaceAll(n, " ", "")
	if n == "" {
		return "strict"
	}
	return n
}

func appendWTF8BackslashEscape(dst []byte, r rune) []byte {
	switch {
	case r < 0x100:
		return append(dst, fmt.Sprintf("\\x%02x", r)...)
	case r < 0x10000:
		return append(dst, fmt.Sprintf("\\u%04x", r)...)
	default:
		return append(dst, fmt.Sprintf("\\U%08x", r)...)
	}
}

func encodeWTF8UTF8(s string, kind int, errs string) ([]byte, error) {
	errN := wtf8NormalizeErrors(errs)
	out := make([]byte, 0, len(s)+3)
	if kind == 2 {
		out = append(out, 0xEF, 0xBB, 0xBF)
	}
	charIdx := 0
	for i := 0; i < len(s); {
		var r rune
		var sz int
		isSurr := false
		if sr, nsz, ok := wtf8SurrogateAt(s, i); ok {
			r, sz, isSurr = sr, nsz, true
		} else {
			r, sz = utf8.DecodeRuneInString(s[i:])
			if sz == 0 {
				r, sz = utf8.RuneError, 1
			}
		}
		if isSurr {
			switch errN {
			case "strict":
				return nil, &val.UnicodeEncodeDetail{Encoding: "utf-8", Object: s, Start: charIdx, End: charIdx + 1, Reason: "surrogates not allowed"}
			case "ignore":
			case "replace":
				out = append(out, '?')
			case "backslashreplace":
				out = appendWTF8BackslashEscape(out, r)
			case "surrogatepass":
				out = append(out, s[i:i+sz]...)
			case "surrogateescape":
				if r >= 0xDC80 && r <= 0xDCFF {
					out = append(out, byte(r-0xDC00))
				} else {
					return nil, &val.UnicodeEncodeDetail{Encoding: "utf-8", Object: s, Start: charIdx, End: charIdx + 1, Reason: "surrogates not allowed"}
				}
			case "xmlcharrefreplace":
				out = append(out, fmt.Sprintf("&#%d;", r)...)
			default:
				return nil, fmt.Errorf("LookupError: unknown error handler name '%s'", errs)
			}
		} else {
			out = append(out, s[i:i+sz]...)
		}
		i += sz
		charIdx++
	}
	return out, nil
}

func encodeWTF8ForCodec(s, enc, errs string) ([]byte, bool, error) {
	kind := wtf8UTF8Kind(enc)
	if kind == 0 {
		return nil, false, nil
	}
	b, err := encodeWTF8UTF8(s, kind, errs)
	return b, true, err
}

func decodeWTF8UTF8(data []byte, kind int, errs string) (string, error) {
	body := data
	if kind == 2 && len(body) >= 3 && body[0] == 0xEF && body[1] == 0xBB && body[2] == 0xBF {
		body = body[3:]
	}
	s, _, err := decodeUTF8Codec(body, errs, true)
	if err != nil {
		if d, ok := err.(*val.UnicodeDecodeDetail); ok && kind == 2 {
			cp := *d
			cp.Start += len(data) - len(body)
			cp.End += len(data) - len(body)
			return "", &cp
		}
		return "", err
	}
	return s, nil
}

func decodeWTF8ForCodec(data []byte, enc, errs string) (string, bool, error) {
	kind := wtf8UTF8Kind(enc)
	if kind == 0 {
		return "", false, nil
	}
	s, err := decodeWTF8UTF8(data, kind, errs)
	return s, true, err
}

func wtf8ParseCodecMethodArgs(args, kwnames []val.Value, encPos, errPos int) (enc, errs string, ok bool) {
	enc, errs = "utf-8", "strict"
	npos := len(args) - len(kwnames)
	if npos > encPos && !args[encPos].IsNone() {
		if !args[encPos].IsAnyString() {
			return "", "", false
		}
		enc = args[encPos].AsString()
	}
	if npos > errPos && !args[errPos].IsNone() {
		if !args[errPos].IsAnyString() {
			return "", "", false
		}
		errs = args[errPos].AsString()
	}
	for i, kn := range kwnames {
		if !kn.IsAnyString() {
			return "", "", false
		}
		v := args[npos+i]
		if v.IsNone() {
			continue
		}
		if !v.IsAnyString() {
			return "", "", false
		}
		switch kn.AsString() {
		case "encoding":
			enc = v.AsString()
		case "errors":
			errs = v.AsString()
		}
	}
	return enc, errs, true
}

var surrogateCodecInstallOnce sync.Once

func installSurrogateCodecMethods() {
	surrogateCodecInstallOnce.Do(func() {
		installStrEncodeOverride()
		installBytesDecodeOverride(val.BytesType, false)
		installBytesDecodeOverride(val.ByteArrayType, true)
	})
}

func installStrEncodeOverride() {
	orig, ok := val.StrType.Dict.Get(val.InternString("encode"))
	if !ok || !orig.IsBuiltinFunc() {
		return
	}
	base := orig
	wrapped := val.NewBuiltinFuncVal("encode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) >= 1 && args[0].IsAnyString() {
			if enc, errs, ok := wtf8ParseCodecMethodArgs(args, kwnames, 1, 2); ok {
				s := args[0].AsString()
				kind := wtf8UTF8Kind(enc)
				if kind != 0 && (wtf8HasSurrogate(s) || wtf8NormalizeErrors(errs) != "strict") {
					b, err := encodeWTF8UTF8(s, kind, errs)
					if err != nil {
						raiseCodecError(ctx, err, true)
						return val.NoneVal()
					}
					return val.NewBytesVal(b)
				}
			}
		}
		return base.AsBuiltinFunc().Fn(ctx, base, args, kwnames)
	})
	val.StrType.Dict.Set(val.InternString("encode"), wrapped)
	val.StrType.InvalidateVersion()
}

func installBytesDecodeOverride(tp *val.PyType, byteArray bool) {
	orig, ok := tp.Dict.Get(val.InternString("decode"))
	if !ok || !orig.IsBuiltinFunc() {
		return
	}
	base := orig
	wrapped := val.NewBuiltinFuncVal("decode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) >= 1 {
			var raw []byte
			switch {
			case byteArray && args[0].IsByteArray():
				raw = args[0].AsByteArray().Data
			case !byteArray && args[0].IsBytes():
				raw = args[0].AsBytes().Data
			}
			if raw != nil {
				if enc, errs, ok := wtf8ParseCodecMethodArgs(args, kwnames, 1, 2); ok {
					kind := wtf8UTF8Kind(enc)
					if kind != 0 && (wtf8HasNonASCIIBytes(raw) || wtf8NormalizeErrors(errs) != "strict") {
						s, err := decodeWTF8UTF8(raw, kind, errs)
						if err != nil {
							raiseCodecDecodeErr(ctx, err)
							return val.NoneVal()
						}
						return val.NewStringVal(s)
					}
				}
			}
		}
		return base.AsBuiltinFunc().Fn(ctx, base, args, kwnames)
	})
	tp.Dict.Set(val.InternString("decode"), wrapped)
	tp.InvalidateVersion()
}
