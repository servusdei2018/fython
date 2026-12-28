package val

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"
)

// normalizeCodecName lowercases and unifies separators for codec lookup.
//
//go:noinline
func normalizeCodecName(enc string) string {
	norm := strings.ToLower(enc)
	norm = strings.ReplaceAll(norm, "-", "_")
	norm = strings.ReplaceAll(norm, " ", "_")
	return norm
}

// UnicodeEncodeDetail carries strict encode failure info.
type UnicodeEncodeDetail struct {
	Encoding string
	Object   string
	Start    int
	End      int
	Reason   string
}

//go:noinline
func (e *UnicodeEncodeDetail) Error() string {
	return fmt.Sprintf("UnicodeEncodeError: '%s' codec can't encode characters in position %d-%d: %s", e.Encoding, e.Start, e.End, e.Reason)
}

//go:noinline
func RaiseUnicodeEncodeError(ctx *ExecContext, encoding string, object string, start, end int, reason string) Value {
	msg := fmt.Sprintf("'%s' codec can't encode characters in position %d-%d: %s", encoding, start, end, reason)
	exc := NewException(UnicodeEncodeErrorType, msg)
	inst := exc.AsInstance()
	objCopy := object
	args := NewTupleVal(NewStringVal(encoding), NewStringVal(objCopy), Int64Val(int64(start)), Int64Val(int64(end)), NewStringVal(reason))
	inst.SetAttr(strArgs, args)
	inst.SetAttr(InternString("encoding"), NewStringVal(encoding))
	inst.SetAttr(InternString("object"), NewStringVal(objCopy))
	inst.SetAttr(InternString("start"), Int64Val(int64(start)))
	inst.SetAttr(InternString("end"), Int64Val(int64(end)))
	inst.SetAttr(InternString("reason"), NewStringVal(reason))
	ctx.Raise(exc)
	return NoneVal()
}

//go:noinline
func codecErrorAction(errors string) string {
	norm := strings.ToLower(errors)
	norm = strings.ReplaceAll(norm, "-", "")
	norm = strings.ReplaceAll(norm, "_", "")
	norm = strings.ReplaceAll(norm, " ", "")
	return norm
}

// cp1252 table for 0x80-0x9F; 0x81,0x8D,0x8F,0x90,0x9D undefined.
var cp1252ToRune = [32]rune{
	0x20AC, 0xFFFD, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
	0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0xFFFD, 0x017D, 0xFFFD,
	0xFFFD, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0xFFFD, 0x017E, 0x0178,
}

//go:noinline
func cp1252DecodeByte(b byte) (rune, bool) {
	if b < 0x80 || b >= 0xA0 {
		return rune(b), true
	}
	r := cp1252ToRune[b-0x80]
	if r == 0xFFFD && (b == 0x81 || b == 0x8D || b == 0x8F || b == 0x90 || b == 0x9D) {
		return 0xFFFD, false
	}
	return r, true
}

//go:noinline
func cp1252EncodeRune(r rune) (byte, bool) {
	if r < 0x80 || (r >= 0xA0 && r <= 0xFF) {
		return byte(r), true
	}
	for i, v := range cp1252ToRune {
		if v == r {
			b := byte(0x80 + i)
			if b == 0x81 || b == 0x8D || b == 0x8F || b == 0x90 || b == 0x9D {
				continue
			}
			return b, true
		}
	}
	// Euro and others handled above; check direct map for common cases
	if r == 0x20AC {
		return 0x80, true
	}
	return 0, false
}

// cp437 table for 0x80-0xFF per CPython (IBM PC OEM charset).
var cp437ToRune = [128]rune{
	0x00C7, 0x00FC, 0x00E9, 0x00E2, 0x00E4, 0x00E0, 0x00E5, 0x00E7,
	0x00EA, 0x00EB, 0x00E8, 0x00EF, 0x00EE, 0x00EC, 0x00C4, 0x00C5,
	0x00C9, 0x00E6, 0x00C6, 0x00F4, 0x00F6, 0x00F2, 0x00FB, 0x00F9,
	0x00FF, 0x00D6, 0x00DC, 0x00A2, 0x00A3, 0x00A5, 0x20A7, 0x0192,
	0x00E1, 0x00ED, 0x00F3, 0x00FA, 0x00F1, 0x00D1, 0x00AA, 0x00BA,
	0x00BF, 0x2310, 0x00AC, 0x00BD, 0x00BC, 0x00A1, 0x00AB, 0x00BB,
	0x2591, 0x2592, 0x2593, 0x2502, 0x2524, 0x2561, 0x2562, 0x2556,
	0x2555, 0x2563, 0x2551, 0x2557, 0x255D, 0x255C, 0x255B, 0x2510,
	0x2514, 0x2534, 0x252C, 0x251C, 0x2500, 0x253C, 0x255E, 0x255F,
	0x255A, 0x2554, 0x2569, 0x2566, 0x2560, 0x2550, 0x256C, 0x2567,
	0x2568, 0x2564, 0x2565, 0x2559, 0x2558, 0x2552, 0x2553, 0x256B,
	0x256A, 0x2518, 0x250C, 0x2588, 0x2584, 0x258C, 0x2590, 0x2580,
	0x03B1, 0x00DF, 0x0393, 0x03C0, 0x03A3, 0x03C3, 0x00B5, 0x03C4,
	0x03A6, 0x0398, 0x03A9, 0x03B4, 0x221E, 0x03C6, 0x03B5, 0x2229,
	0x2261, 0x00B1, 0x2265, 0x2264, 0x2320, 0x2321, 0x00F7, 0x2248,
	0x00B0, 0x2219, 0x00B7, 0x221A, 0x207F, 0x00B2, 0x25A0, 0x00A0,
}

//go:noinline
func cp437DecodeByte(b byte) rune {
	if b < 0x80 {
		return rune(b)
	}
	return cp437ToRune[b-0x80]
}

//go:noinline
func cp437EncodeRune(r rune) (byte, bool) {
	if r < 0x80 {
		return byte(r), true
	}
	for i, v := range cp437ToRune {
		if v == r {
			return byte(0x80 + i), true
		}
	}
	return 0, false
}

// cp850 table for 0x80-0xFF per CPython (IBM PC multilingual charset).
var cp850ToRune = [128]rune{
	0x00C7, 0x00FC, 0x00E9, 0x00E2, 0x00E4, 0x00E0, 0x00E5, 0x00E7,
	0x00EA, 0x00EB, 0x00E8, 0x00EF, 0x00EE, 0x00EC, 0x00C4, 0x00C5,
	0x00C9, 0x00E6, 0x00C6, 0x00F4, 0x00F6, 0x00F2, 0x00FB, 0x00F9,
	0x00FF, 0x00D6, 0x00DC, 0x00F8, 0x00A3, 0x00D8, 0x00D7, 0x0192,
	0x00E1, 0x00ED, 0x00F3, 0x00FA, 0x00F1, 0x00D1, 0x00AA, 0x00BA,
	0x00BF, 0x00AE, 0x00AC, 0x00BD, 0x00BC, 0x00A1, 0x00AB, 0x00BB,
	0x2591, 0x2592, 0x2593, 0x2502, 0x2524, 0x00C1, 0x00C2, 0x00C0,
	0x00A9, 0x2563, 0x2551, 0x2557, 0x255D, 0x00A2, 0x00A5, 0x2510,
	0x2514, 0x2534, 0x252C, 0x251C, 0x2500, 0x253C, 0x00E3, 0x00C3,
	0x255A, 0x2554, 0x2569, 0x2566, 0x2560, 0x2550, 0x256C, 0x00A4,
	0x00F0, 0x00D0, 0x00CA, 0x00CB, 0x00C8, 0x0131, 0x00CD, 0x00CE,
	0x00CF, 0x2518, 0x250C, 0x2588, 0x2584, 0x00A6, 0x00CC, 0x2580,
	0x00D3, 0x00DF, 0x00D4, 0x00D2, 0x00F5, 0x00D5, 0x00B5, 0x00FE,
	0x00DE, 0x00DA, 0x00DB, 0x00D9, 0x00FD, 0x00DD, 0x00AF, 0x00B4,
	0x00AD, 0x00B1, 0x2017, 0x00BE, 0x00B6, 0x00A7, 0x00F7, 0x00B8,
	0x00B0, 0x00A8, 0x00B7, 0x00B9, 0x00B3, 0x00B2, 0x25A0, 0x00A0,
}

//go:noinline
func cp850DecodeByte(b byte) rune {
	if b < 0x80 {
		return rune(b)
	}
	return cp850ToRune[b-0x80]
}

//go:noinline
func cp850EncodeRune(r rune) (byte, bool) {
	if r < 0x80 {
		return byte(r), true
	}
	for i, v := range cp850ToRune {
		if v == r {
			return byte(0x80 + i), true
		}
	}
	return 0, false
}

//go:noinline
func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

//go:noinline
func hexVal(b byte) uint32 {
	if b >= '0' && b <= '9' {
		return uint32(b - '0')
	}
	if b >= 'a' && b <= 'f' {
		return uint32(b-'a') + 10
	}
	return uint32(b-'A') + 10
}

//go:noinline
func decodeUnicodeEscape(data []byte, encoding string, errNorm string) (string, error) {
	var sb strings.Builder
	sb.Grow(len(data))
	i := 0
	for i < len(data) {
		b := data[i]
		if b != '\\' {
			if b < 0x80 {
				sb.WriteByte(b)
			} else {
				sb.WriteRune(rune(b))
			}
			i++
			continue
		}
		// backslash escape
		if i+1 >= len(data) {
			if errNorm == "strict" {
				cp := append([]byte(nil), data...)
				return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 1, Reason: "\\ at end of string"}
			}
			if errNorm == "ignore" {
				i++
				continue
			}
			if errNorm == "replace" {
				sb.WriteRune(0xFFFD)
				i++
				continue
			}
			sb.WriteByte(b)
			i++
			continue
		}
		c := data[i+1]
		switch c {
		case 'n':
			sb.WriteByte('\n')
			i += 2
		case 't':
			sb.WriteByte('\t')
			i += 2
		case 'r':
			sb.WriteByte('\r')
			i += 2
		case 'b':
			sb.WriteByte('\b')
			i += 2
		case 'f':
			sb.WriteByte('\f')
			i += 2
		case 'a':
			sb.WriteByte('\a')
			i += 2
		case 'v':
			sb.WriteByte('\v')
			i += 2
		case '\\':
			sb.WriteByte('\\')
			i += 2
		case '\'':
			sb.WriteByte('\'')
			i += 2
		case '"':
			sb.WriteByte('"')
			i += 2
		case '\n':
			i += 2
		case '\r':
			if i+2 < len(data) && data[i+2] == '\n' {
				i += 3
			} else {
				i += 2
			}
		case '0', '1', '2', '3', '4', '5', '6', '7':
			j := i + 1
			var v uint32
			n := 0
			for j < len(data) && n < 3 && data[j] >= '0' && data[j] <= '7' {
				v = v*8 + uint32(data[j]-'0')
				j++
				n++
			}
			sb.WriteRune(rune(v))
			i = j
		case 'x':
			if i+3 >= len(data) || !isHexDigit(data[i+2]) || !isHexDigit(data[i+3]) {
				if errNorm == "strict" {
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: min(i+2, len(data)), Reason: "truncated \\xXX escape"}
				}
				if errNorm == "ignore" {
					i += 2
					continue
				}
				if errNorm == "replace" {
					sb.WriteRune(0xFFFD)
					i += 2
					continue
				}
				sb.WriteByte(b)
				i++
				continue
			}
			v := hexVal(data[i+2])*16 + hexVal(data[i+3])
			sb.WriteRune(rune(v))
			i += 4
		case 'u':
			if i+5 >= len(data) {
				if errNorm == "strict" {
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: len(data), Reason: "truncated \\uXXXX escape"}
				}
				sb.WriteByte(b)
				i++
				continue
			}
			ok := true
			var v uint32
			for k := 2; k < 6; k++ {
				if !isHexDigit(data[i+k]) {
					ok = false
					break
				}
				v = v*16 + hexVal(data[i+k])
			}
			if !ok {
				if errNorm == "strict" {
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 2, Reason: "truncated \\uXXXX escape"}
				}
				sb.WriteByte(b)
				i++
				continue
			}
			sb.WriteRune(rune(v))
			i += 6
		case 'U':
			if i+9 >= len(data) {
				if errNorm == "strict" {
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: len(data), Reason: "truncated \\UXXXXXXXX escape"}
				}
				sb.WriteByte(b)
				i++
				continue
			}
			ok := true
			var v uint32
			for k := 2; k < 10; k++ {
				if !isHexDigit(data[i+k]) {
					ok = false
					break
				}
				v = v*16 + hexVal(data[i+k])
			}
			if !ok || v > 0x10FFFF {
				if errNorm == "strict" {
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 2, Reason: "truncated \\UXXXXXXXX escape"}
				}
				sb.WriteByte(b)
				i++
				continue
			}
			sb.WriteRune(rune(v))
			i += 10
		case 'N':
			if i+2 >= len(data) || data[i+2] != '{' {
				if errNorm == "strict" {
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: min(i+3, len(data)), Reason: "malformed \\N character escape"}
				}
				sb.WriteByte(b)
				i++
				continue
			}
			end := -1
			for k := i + 3; k < len(data); k++ {
				if data[k] == '}' {
					end = k
					break
				}
			}
			if end < 0 {
				if errNorm == "strict" {
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: len(data), Reason: "malformed \\N character escape"}
				}
				sb.WriteByte(b)
				i++
				continue
			}
			// No name database; keep strict error to match CPython for unknown names.
			// Common case never hits this path in practice.
			if errNorm == "strict" {
				cp := append([]byte(nil), data...)
				return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: end + 1, Reason: "unknown Unicode character name"}
			}
			sb.Write(data[i : end+1])
			i = end + 1
		default:
			// Invalid escape like \d stays as backslash + char per CPython.
			sb.WriteByte('\\')
			sb.WriteByte(c)
			i += 2
		}
	}
	return sb.String(), nil
}

//go:noinline
func decodeRawUnicodeEscape(data []byte, encoding string, errNorm string) (string, error) {
	var sb strings.Builder
	sb.Grow(len(data))
	i := 0
	for i < len(data) {
		b := data[i]
		if b != '\\' {
			if b < 0x80 {
				sb.WriteByte(b)
			} else {
				sb.WriteRune(rune(b))
			}
			i++
			continue
		}
		if i+1 >= len(data) {
			if errNorm == "strict" {
				cp := append([]byte(nil), data...)
				return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 1, Reason: "\\ at end of string"}
			}
			sb.WriteByte(b)
			i++
			continue
		}
		c := data[i+1]
		if c == 'u' {
			if i+5 >= len(data) {
				sb.WriteByte(b)
				i++
				continue
			}
			ok := true
			var v uint32
			for k := 2; k < 6; k++ {
				if !isHexDigit(data[i+k]) {
					ok = false
					break
				}
				v = v*16 + hexVal(data[i+k])
			}
			if !ok {
				sb.Write(data[i : i+2])
				i += 2
				continue
			}
			sb.WriteRune(rune(v))
			i += 6
			continue
		}
		if c == 'U' {
			if i+9 >= len(data) {
				sb.WriteByte(b)
				i++
				continue
			}
			ok := true
			var v uint32
			for k := 2; k < 10; k++ {
				if !isHexDigit(data[i+k]) {
					ok = false
					break
				}
				v = v*16 + hexVal(data[i+k])
			}
			if !ok || v > 0x10FFFF {
				sb.Write(data[i : i+2])
				i += 2
				continue
			}
			sb.WriteRune(rune(v))
			i += 10
			continue
		}
		sb.WriteByte(b)
		i++
	}
	return sb.String(), nil
}

//go:noinline
func encodeUnicodeEscape(s string) []byte {
	var out []byte
	out = make([]byte, 0, len(s))
	for _, r := range s {
		switch r {
		case '\n':
			out = append(out, '\\', 'n')
		case '\t':
			out = append(out, '\\', 't')
		case '\r':
			out = append(out, '\\', 'r')
		case '\\':
			out = append(out, '\\', '\\')
		default:
			switch {
			case r >= 0x20 && r <= 0x7E:
				out = append(out, byte(r))
			case r < 0x100:
				out = append(out, '\\', 'x')
				out = append(out, "0123456789abcdef"[byte(r)>>4], "0123456789abcdef"[byte(r)&0xF])
			case r < 0x10000:
				out = append(out, '\\', 'u')
				for shift := 12; shift >= 0; shift -= 4 {
					out = append(out, "0123456789abcdef"[(r>>uint(shift))&0xF])
				}
			default:
				out = append(out, '\\', 'U')
				for shift := 28; shift >= 0; shift -= 4 {
					out = append(out, "0123456789abcdef"[(r>>uint(shift))&0xF])
				}
			}
		}
	}
	return out
}

//go:noinline
func encodeRawUnicodeEscape(s string) []byte {
	var out []byte
	out = make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case r < 0x100:
			out = append(out, byte(r))
		case r < 0x10000:
			out = append(out, '\\', 'u')
			for shift := 12; shift >= 0; shift -= 4 {
				out = append(out, "0123456789abcdef"[(r>>uint(shift))&0xF])
			}
		default:
			out = append(out, '\\', 'U')
			for shift := 28; shift >= 0; shift -= 4 {
				out = append(out, "0123456789abcdef"[(r>>uint(shift))&0xF])
			}
		}
	}
	return out
}

//go:noinline
func EncodeStringToBytes(s string, encoding string, errors string) ([]byte, error) {
	norm := normalizeCodecName(encoding)
	errNorm := codecErrorAction(errors)
	if errNorm == "" {
		errNorm = "strict"
	}
	switch norm {
	case "", "utf_8", "utf8", "u8":
		out := make([]byte, len(s))
		copy(out, s)
		return out, nil
	case "utf_8_sig", "utf8_sig":
		out := make([]byte, 3+len(s))
		out[0], out[1], out[2] = 0xEF, 0xBB, 0xBF
		copy(out[3:], s)
		return out, nil
	case "ascii", "us_ascii", "646":
		if IsASCII(s) {
			out := make([]byte, len(s))
			copy(out, s)
			return out, nil
		}
		for i, r := range s {
			if r > 127 {
				if errNorm == "strict" {
					return nil, &UnicodeEncodeDetail{Encoding: encoding, Object: s, Start: i, End: i + 1, Reason: "ordinal not in range(128)"}
				}
				// handled by caller substitution
				return encodeWithErrors(s, norm, errNorm, encoding)
			}
		}
		out := make([]byte, len(s))
		copy(out, s)
		return out, nil
	case "latin_1", "latin1", "iso_8859_1", "iso8859_1", "8859", "cp819":
		return encodeWithErrors(s, norm, errNorm, encoding)
	case "raw_unicode_escape", "rawunicodeescape":
		return encodeWithErrors(s, norm, errNorm, encoding)
	case "unicode_escape", "unicodeescape":
		return encodeWithErrors(s, norm, errNorm, encoding)
	case "utf_16", "utf16", "utf_16_le", "utf16_le", "utf_16_be", "utf16_be":
		return encodeWithErrors(s, norm, errNorm, encoding)
	case "utf_32", "utf32", "utf_32_le", "utf32_le", "utf_32_be", "utf32_be":
		return encodeWithErrors(s, norm, errNorm, encoding)
	case "cp1252", "windows_1252":
		return encodeWithErrors(s, norm, errNorm, encoding)
	case "cp437", "437", "ibm437", "cspc8codepage437", "cp850", "850", "ibm850", "cspc850multilingual":
		return encodeWithErrors(s, norm, errNorm, encoding)
	default:
		modName := ResolveCodecModName(encoding)
		switch modName {
		case "utf_8", "utf_8_sig", "ascii", "latin_1", "raw_unicode_escape", "unicode_escape",
			"utf_16", "utf_16_le", "utf_16_be", "utf_32", "utf_32_le", "utf_32_be",
			"cp1252", "cp437", "cp850":
			if modName != norm {
				return EncodeStringToBytes(s, modName, errors)
			}
		}
		return EncodeExtCodec(s, modName, errNorm, encoding)
	}
}

//go:noinline
func encodeWithErrors(s string, norm string, errNorm string, origEnc string) ([]byte, error) {
	switch norm {
	case "latin_1", "latin1", "iso_8859_1", "iso8859_1", "8859", "cp819":
		var out []byte
		out = make([]byte, 0, len(s))
		for idx, r := range s {
			if r <= 0xFF {
				out = append(out, byte(r))
			} else {
				switch errNorm {
				case "strict":
					return nil, &UnicodeEncodeDetail{Encoding: origEnc, Object: s, Start: idx, End: idx + 1, Reason: "ordinal not in range(256)"}
				case "ignore":
					continue
				case "replace":
					out = append(out, '?')
				case "backslashreplace":
					for _, c := range fmt.Sprintf("\\u%04x", r) {
						out = append(out, byte(c))
					}
				case "xmlcharrefreplace":
					for _, c := range fmt.Sprintf("&#%d;", r) {
						out = append(out, byte(c))
					}
				case "surrogateescape":
					return nil, &UnicodeEncodeDetail{Encoding: origEnc, Object: s, Start: idx, End: idx + 1, Reason: "ordinal not in range(256)"}
				default:
					return nil, &UnicodeEncodeDetail{Encoding: origEnc, Object: s, Start: idx, End: idx + 1, Reason: "ordinal not in range(256)"}
				}
			}
		}
		return out, nil
	case "ascii", "us_ascii", "646", "idna":
		var out []byte
		out = make([]byte, 0, len(s))
		for idx, r := range s {
			if r <= 127 {
				out = append(out, byte(r))
			} else {
				switch errNorm {
				case "strict":
					return nil, &UnicodeEncodeDetail{Encoding: origEnc, Object: s, Start: idx, End: idx + 1, Reason: "ordinal not in range(128)"}
				case "ignore":
					continue
				case "replace":
					out = append(out, '?')
				case "backslashreplace":
					for _, c := range fmt.Sprintf("\\u%04x", r) {
						out = append(out, byte(c))
					}
				case "xmlcharrefreplace":
					for _, c := range fmt.Sprintf("&#%d;", r) {
						out = append(out, byte(c))
					}
				default:
					return nil, &UnicodeEncodeDetail{Encoding: origEnc, Object: s, Start: idx, End: idx + 1, Reason: "ordinal not in range(128)"}
				}
			}
		}
		return out, nil
	case "utf_16", "utf16":
		// BOM + LE
		var out []byte
		out = append(out, 0xFF, 0xFE)
		for _, r := range s {
			if r < 0x10000 {
				out = append(out, byte(r), byte(r>>8))
			} else {
				r -= 0x10000
				hi := 0xD800 + (r >> 10)
				lo := 0xDC00 + (r & 0x3FF)
				out = append(out, byte(hi), byte(hi>>8), byte(lo), byte(lo>>8))
			}
		}
		return out, nil
	case "utf_16_le", "utf16_le":
		var out []byte
		for _, r := range s {
			if r < 0x10000 {
				out = append(out, byte(r), byte(r>>8))
			} else {
				r -= 0x10000
				hi := 0xD800 + (r >> 10)
				lo := 0xDC00 + (r & 0x3FF)
				out = append(out, byte(hi), byte(hi>>8), byte(lo), byte(lo>>8))
			}
		}
		return out, nil
	case "utf_16_be", "utf16_be":
		var out []byte
		for _, r := range s {
			if r < 0x10000 {
				out = append(out, byte(r>>8), byte(r))
			} else {
				r -= 0x10000
				hi := 0xD800 + (r >> 10)
				lo := 0xDC00 + (r & 0x3FF)
				out = append(out, byte(hi>>8), byte(hi), byte(lo>>8), byte(lo))
			}
		}
		return out, nil
	case "utf_32", "utf32":
		var out []byte
		out = append(out, 0xFF, 0xFE, 0x00, 0x00)
		for _, r := range s {
			out = append(out, byte(r), byte(r>>8), byte(r>>16), byte(r>>24))
		}
		return out, nil
	case "utf_32_le", "utf32_le":
		var out []byte
		for _, r := range s {
			out = append(out, byte(r), byte(r>>8), byte(r>>16), byte(r>>24))
		}
		return out, nil
	case "utf_32_be", "utf32_be":
		var out []byte
		for _, r := range s {
			out = append(out, byte(r>>24), byte(r>>16), byte(r>>8), byte(r))
		}
		return out, nil
	case "cp1252", "windows_1252":
		var out []byte
		out = make([]byte, 0, len(s))
		i := 0
		for _, r := range s {
			if b, ok := cp1252EncodeRune(r); ok {
				out = append(out, b)
			} else {
				switch errNorm {
				case "strict":
					return nil, &UnicodeEncodeDetail{Encoding: origEnc, Object: s, Start: i, End: i + 1, Reason: "character maps to <undefined>"}
				case "ignore":
				case "replace":
					out = append(out, '?')
				case "backslashreplace":
					for _, c := range fmt.Sprintf("\\u%04x", r) {
						out = append(out, byte(c))
					}
				case "xmlcharrefreplace":
					for _, c := range fmt.Sprintf("&#%d;", r) {
						out = append(out, byte(c))
					}
				default:
					return nil, &UnicodeEncodeDetail{Encoding: origEnc, Object: s, Start: i, End: i + 1, Reason: "character maps to <undefined>"}
				}
			}
			i++
		}
		return out, nil
	case "cp437", "437", "ibm437", "cspc8codepage437":
		var out []byte
		out = make([]byte, 0, len(s))
		i := 0
		for _, r := range s {
			if b, ok := cp437EncodeRune(r); ok {
				out = append(out, b)
			} else {
				switch errNorm {
				case "strict":
					return nil, &UnicodeEncodeDetail{Encoding: origEnc, Object: s, Start: i, End: i + 1, Reason: "character maps to <undefined>"}
				case "ignore":
				case "replace":
					out = append(out, '?')
				case "backslashreplace":
					for _, c := range fmt.Sprintf("\\u%04x", r) {
						out = append(out, byte(c))
					}
				case "xmlcharrefreplace":
					for _, c := range fmt.Sprintf("&#%d;", r) {
						out = append(out, byte(c))
					}
				default:
					return nil, &UnicodeEncodeDetail{Encoding: origEnc, Object: s, Start: i, End: i + 1, Reason: "character maps to <undefined>"}
				}
			}
			i++
		}
		return out, nil
	case "cp850", "850", "ibm850", "cspc850multilingual":
		var out []byte
		out = make([]byte, 0, len(s))
		i := 0
		for _, r := range s {
			if b, ok := cp850EncodeRune(r); ok {
				out = append(out, b)
			} else {
				switch errNorm {
				case "strict":
					return nil, &UnicodeEncodeDetail{Encoding: origEnc, Object: s, Start: i, End: i + 1, Reason: "character maps to <undefined>"}
				case "ignore":
				case "replace":
					out = append(out, '?')
				case "backslashreplace":
					for _, c := range fmt.Sprintf("\\u%04x", r) {
						out = append(out, byte(c))
					}
				case "xmlcharrefreplace":
					for _, c := range fmt.Sprintf("&#%d;", r) {
						out = append(out, byte(c))
					}
				default:
					return nil, &UnicodeEncodeDetail{Encoding: origEnc, Object: s, Start: i, End: i + 1, Reason: "character maps to <undefined>"}
				}
			}
			i++
		}
		return out, nil
	case "unicode_escape", "unicodeescape":
		return encodeUnicodeEscape(s), nil
	case "raw_unicode_escape", "rawunicodeescape":
		return encodeRawUnicodeEscape(s), nil
	}
	return nil, fmt.Errorf("LookupError: unknown encoding: %s", origEnc)
}

//go:noinline
func DecodeBytesWithErrors(data []byte, encoding string, errors string) (string, error) {
	norm := normalizeCodecName(encoding)
	errNorm := codecErrorAction(errors)
	if errNorm == "" {
		errNorm = "strict"
	}
	switch norm {
	case "", "utf_8", "utf8", "u8":
		if utf8.Valid(data) {
			return string(data), nil
		}
		return decodeUTF8WithErrors(data, encoding, errNorm)
	case "utf_8_sig", "utf8_sig":
		d := data
		if len(d) >= 3 && d[0] == 0xEF && d[1] == 0xBB && d[2] == 0xBF {
			d = d[3:]
		}
		if utf8.Valid(d) {
			return string(d), nil
		}
		return decodeUTF8WithErrors(d, encoding, errNorm)
	case "ascii", "us_ascii", "646":
		for i, b := range data {
			if b > 127 {
				switch errNorm {
				case "strict":
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 1, Reason: "ordinal not in range(128)"}
				case "ignore":
					// fall through to filtered decode
					return decodeASCIIFiltered(data, errNorm, encoding)
				case "replace":
					return decodeASCIIFiltered(data, errNorm, encoding)
				case "surrogateescape":
					// map 0x80-0xFF to U+DC80-DCFF
					var sb strings.Builder
					for _, bb := range data {
						if bb <= 127 {
							sb.WriteByte(bb)
						} else {
							sb.WriteRune(0xDC00 + rune(bb))
						}
					}
					return sb.String(), nil
				case "backslashreplace":
					var sb strings.Builder
					for _, bb := range data {
						if bb <= 127 {
							sb.WriteByte(bb)
						} else {
							fmt.Fprintf(&sb, "\\x%02x", bb)
						}
					}
					return sb.String(), nil
				default:
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 1, Reason: "ordinal not in range(128)"}
				}
			}
		}
		return string(data), nil
	case "latin_1", "latin1", "iso_8859_1", "iso8859_1", "8859", "cp819":
		// never fails
		if IsASCIIBytes(data) {
			return string(data), nil
		}
		runes := make([]rune, len(data))
		for i, b := range data {
			runes[i] = rune(b)
		}
		return string(runes), nil
	case "raw_unicode_escape", "rawunicodeescape":
		return decodeRawUnicodeEscape(data, encoding, errNorm)
	case "unicode_escape", "unicodeescape":
		return decodeUnicodeEscape(data, encoding, errNorm)
	case "utf_16", "utf16":
		return decodeUTF16(data, encoding, errNorm, true)
	case "utf_16_le", "utf16_le":
		return decodeUTF16(data, encoding, errNorm, false)
	case "utf_16_be", "utf16_be":
		return decodeUTF16BE(data, encoding, errNorm)
	case "utf_32", "utf32":
		return decodeUTF32(data, encoding, errNorm, true)
	case "utf_32_le", "utf32_le":
		return decodeUTF32LE(data, encoding, errNorm)
	case "utf_32_be", "utf32_be":
		return decodeUTF32BE(data, encoding, errNorm)
	case "cp1252", "windows_1252":
		var sb strings.Builder
		for i, b := range data {
			r, ok := cp1252DecodeByte(b)
			if !ok {
				switch errNorm {
				case "strict":
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 1, Reason: "character maps to <undefined>"}
				case "ignore":
					continue
				case "replace":
					sb.WriteRune(0xFFFD)
				case "backslashreplace":
					fmt.Fprintf(&sb, "\\x%02x", b)
				case "xmlcharrefreplace":
					fmt.Fprintf(&sb, "&#%d;", b)
				default:
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 1, Reason: "character maps to <undefined>"}
				}
				continue
			}
			sb.WriteRune(r)
		}
		return sb.String(), nil
	case "cp437", "437", "ibm437", "cspc8codepage437":
		var sb strings.Builder
		sb.Grow(len(data))
		for _, b := range data {
			sb.WriteRune(cp437DecodeByte(b))
		}
		return sb.String(), nil
	case "cp850", "850", "ibm850", "cspc850multilingual":
		var sb strings.Builder
		sb.Grow(len(data))
		for _, b := range data {
			sb.WriteRune(cp850DecodeByte(b))
		}
		return sb.String(), nil
	default:
		modName := ResolveCodecModName(encoding)
		switch modName {
		case "utf_8", "utf_8_sig", "ascii", "latin_1", "raw_unicode_escape", "unicode_escape",
			"utf_16", "utf_16_le", "utf_16_be", "utf_32", "utf_32_le", "utf_32_be",
			"cp1252", "cp437", "cp850":
			if modName != norm {
				return DecodeBytesWithErrors(data, modName, errors)
			}
		}
		return DecodeExtCodec(data, modName, errNorm, encoding)
	}
}

//go:noinline
func decodeUTF8WithErrors(data []byte, encoding string, errNorm string) (string, error) {
	if errNorm == "strict" {
		for i := 0; i < len(data); {
			if data[i] < 0x80 {
				i++
				continue
			}
			_, size := utf8.DecodeRune(data[i:])
			if size == 1 {
				cp := append([]byte(nil), data...)
				// match CPython reason strings loosely
				reason := "invalid start byte"
				if data[i] >= 0x80 && data[i] < 0xC2 {
					reason = "invalid start byte"
				}
				return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 1, Reason: reason}
			}
			i += size
		}
		return string(data), nil
	}
	var sb strings.Builder
	i := 0
	for i < len(data) {
		if data[i] < 0x80 {
			sb.WriteByte(data[i])
			i++
			continue
		}
		r, size := utf8.DecodeRune(data[i:])
		if size == 1 {
			switch errNorm {
			case "ignore":
				i++
			case "replace":
				sb.WriteRune(0xFFFD)
				i++
			case "surrogateescape":
				sb.WriteRune(0xDC00 + rune(data[i]))
				i++
			case "backslashreplace":
				fmt.Fprintf(&sb, "\\x%02x", data[i])
				i++
			case "xmlcharrefreplace":
				fmt.Fprintf(&sb, "&#%d;", data[i])
				i++
			default:
				cp := append([]byte(nil), data...)
				return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 1, Reason: "invalid start byte"}
			}
			continue
		}
		sb.WriteRune(r)
		i += size
	}
	return sb.String(), nil
}

//go:noinline
func decodeASCIIFiltered(data []byte, errNorm string, encoding string) (string, error) {
	var sb strings.Builder
	for _, b := range data {
		if b <= 127 {
			sb.WriteByte(b)
		} else {
			switch errNorm {
			case "ignore":
			case "replace":
				sb.WriteRune(0xFFFD)
			case "backslashreplace":
				fmt.Fprintf(&sb, "\\x%02x", b)
			default:
				sb.WriteRune(0xFFFD)
			}
		}
	}
	return sb.String(), nil
}

//go:noinline
func decodeUTF16(data []byte, encoding string, errNorm string, bom bool) (string, error) {
	d := data
	le := true
	if bom {
		switch {
		case len(d) >= 2 && d[0] == 0xFF && d[1] == 0xFE:
			d = d[2:]
			le = true
		case len(d) >= 2 && d[0] == 0xFE && d[1] == 0xFF:
			d = d[2:]
			return decodeUTF16BE(d, encoding, errNorm)
		default:
			le = true
		}
	}
	if !le {
		return decodeUTF16BE(d, encoding, errNorm)
	}
	if len(d)%2 == 1 {
		if errNorm == "strict" {
			cp := append([]byte(nil), data...)
			return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: len(d) - 1, End: len(d), Reason: "truncated data"}
		}
		d = d[:len(d)-1]
	}
	var sb strings.Builder
	for i := 0; i < len(d); i += 2 {
		u := uint16(d[i]) | uint16(d[i+1])<<8
		switch {
		case u >= 0xD800 && u <= 0xDBFF:
			if i+3 >= len(d) {
				if errNorm == "strict" {
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 2, Reason: "unexpected end of data"}
				}
				sb.WriteRune(0xFFFD)
				break
			}
			lo := uint16(d[i+2]) | uint16(d[i+3])<<8
			if lo < 0xDC00 || lo > 0xDFFF {
				if errNorm == "strict" {
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 2, Reason: "invalid low surrogate"}
				}
				sb.WriteRune(0xFFFD)
				continue
			}
			r := 0x10000 + (rune(u-0xD800) << 10) + rune(lo-0xDC00)
			sb.WriteRune(r)
			i += 2
		case u >= 0xDC00 && u <= 0xDFFF:
			if errNorm == "strict" {
				cp := append([]byte(nil), data...)
				return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 2, Reason: "unexpected low surrogate"}
			}
			sb.WriteRune(0xFFFD)
		default:
			sb.WriteRune(rune(u))
		}
	}
	return sb.String(), nil
}

//go:noinline
func decodeUTF16BE(data []byte, encoding string, errNorm string) (string, error) {
	d := data
	if len(d)%2 == 1 {
		if errNorm == "strict" {
			cp := append([]byte(nil), data...)
			return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: len(d) - 1, End: len(d), Reason: "truncated data"}
		}
		d = d[:len(d)-1]
	}
	var sb strings.Builder
	for i := 0; i < len(d); i += 2 {
		u := uint16(d[i])<<8 | uint16(d[i+1])
		switch {
		case u >= 0xD800 && u <= 0xDBFF:
			if i+3 >= len(d) {
				if errNorm == "strict" {
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 2, Reason: "unexpected end of data"}
				}
				sb.WriteRune(0xFFFD)
				break
			}
			lo := uint16(d[i+2])<<8 | uint16(d[i+3])
			if lo < 0xDC00 || lo > 0xDFFF {
				if errNorm == "strict" {
					cp := append([]byte(nil), data...)
					return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 2, Reason: "invalid low surrogate"}
				}
				sb.WriteRune(0xFFFD)
				continue
			}
			r := 0x10000 + (rune(u-0xD800) << 10) + rune(lo-0xDC00)
			sb.WriteRune(r)
			i += 2
		case u >= 0xDC00 && u <= 0xDFFF:
			if errNorm == "strict" {
				cp := append([]byte(nil), data...)
				return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 2, Reason: "unexpected low surrogate"}
			}
			sb.WriteRune(0xFFFD)
		default:
			sb.WriteRune(rune(u))
		}
	}
	return sb.String(), nil
}

//go:noinline
func decodeUTF32(data []byte, encoding string, errNorm string, bom bool) (string, error) {
	d := data
	le := true
	if bom {
		if len(d) >= 4 && d[0] == 0xFF && d[1] == 0xFE && d[2] == 0x00 && d[3] == 0x00 {
			d = d[4:]
			le = true
		} else if len(d) >= 4 && d[0] == 0x00 && d[1] == 0x00 && d[2] == 0xFE && d[3] == 0xFF {
			d = d[4:]
			return decodeUTF32BE(d, encoding, errNorm)
		}
	}
	if !le {
		return decodeUTF32BE(d, encoding, errNorm)
	}
	return decodeUTF32LE(d, encoding, errNorm)
}

//go:noinline
func decodeUTF32LE(data []byte, encoding string, errNorm string) (string, error) {
	if len(data)%4 != 0 {
		if errNorm == "strict" {
			cp := append([]byte(nil), data...)
			return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: len(data) - len(data)%4, End: len(data), Reason: "truncated data"}
		}
	}
	var sb strings.Builder
	for i := 0; i+4 <= len(data); i += 4 {
		u := uint32(data[i]) | uint32(data[i+1])<<8 | uint32(data[i+2])<<16 | uint32(data[i+3])<<24
		if u > 0x10FFFF || (u >= 0xD800 && u <= 0xDFFF) {
			if errNorm == "strict" {
				cp := append([]byte(nil), data...)
				return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 4, Reason: "invalid code point"}
			}
			sb.WriteRune(0xFFFD)
			continue
		}
		sb.WriteRune(rune(u))
	}
	return sb.String(), nil
}

//go:noinline
func decodeUTF32BE(data []byte, encoding string, errNorm string) (string, error) {
	var sb strings.Builder
	for i := 0; i+4 <= len(data); i += 4 {
		u := uint32(data[i])<<24 | uint32(data[i+1])<<16 | uint32(data[i+2])<<8 | uint32(data[i+3])
		if u > 0x10FFFF || (u >= 0xD800 && u <= 0xDFFF) {
			if errNorm == "strict" {
				cp := append([]byte(nil), data...)
				return "", &UnicodeDecodeDetail{Encoding: encoding, Object: cp, Start: i, End: i + 4, Reason: "invalid code point"}
			}
			sb.WriteRune(0xFFFD)
			continue
		}
		sb.WriteRune(rune(u))
	}
	return sb.String(), nil
}

//go:noinline
func bytesSplitLinesStrict(data []byte, keepends bool) [][]byte {
	if len(data) == 0 {
		return [][]byte{}
	}
	var out [][]byte
	start := 0
	i := 0
	for i < len(data) {
		switch data[i] {
		case '\r':
			if i+1 < len(data) && data[i+1] == '\n' {
				if keepends {
					out = append(out, data[start:i+2])
				} else {
					out = append(out, data[start:i])
				}
				i += 2
				start = i
			} else {
				if keepends {
					out = append(out, data[start:i+1])
				} else {
					out = append(out, data[start:i])
				}
				i++
				start = i
			}
		case '\n':
			if keepends {
				out = append(out, data[start:i+1])
			} else {
				out = append(out, data[start:i])
			}
			i++
			start = i
		default:
			i++
		}
	}
	if start < len(data) {
		out = append(out, data[start:])
	}
	return out
}

//go:noinline
func bytesOrderCompare(a, b []byte) int {
	return bytes.Compare(a, b)
}

//go:noinline
func unwrapBytesForCompare(v Value) ([]byte, bool) {
	if v.IsBytes() {
		return v.AsBytes().Data, true
	}
	if v.IsByteArray() {
		ba := v.AsByteArray()
		ba.mu.RLock()
		d := ba.Bytes()
		ba.mu.RUnlock()
		return d, true
	}
	if v.IsMemoryView() {
		return v.AsMemoryView().Bytes(), true
	}
	if v.IsInstance() && len(v.AsInstance().Slots) > 0 {
		return unwrapBytesForCompare(v.AsInstance().Slots[0])
	}
	return nil, false
}

//go:noinline
func bytesRichCompare(ctx *ExecContext, a, b Value, op int) Value {
	ab, okA := unwrapBytesForCompare(a)
	bb, okB := unwrapBytesForCompare(b)
	if !okA || !okB {
		return NotImplementedVal()
	}
	c := bytesOrderCompare(ab, bb)
	switch op {
	case int(CmpLT):
		return BoolVal(c < 0)
	case int(CmpLTE):
		return BoolVal(c <= 0)
	case int(CmpEQ):
		return BoolVal(c == 0)
	case int(CmpNEQ):
		return BoolVal(c != 0)
	case int(CmpGT):
		return BoolVal(c > 0)
	case int(CmpGTE):
		return BoolVal(c >= 0)
	}
	return NotImplementedVal()
}

//go:noinline
func equalsCtx(ctx *ExecContext, a, b Value) bool {
	if a.ptr == b.ptr {
		if a.ptr == &tagInt64 || a.ptr == &tagBool || a.ptr == &tagNone || a.ptr == &tagInlineStr {
			return a.num == b.num
		}
		if a.ptr == &tagFloat64 {
			return a.num == b.num
		}
		return true
	}
	if ctx != nil {
		r := RichCompare(ctx, a, b, CmpEQ)
		if ctx.HasException() {
			return false
		}
		return r.IsTruthy()
	}
	return Equals(a, b)
}

//go:noinline
func listContainsCtx(ctx *ExecContext, l *PyList, needle Value) bool {
	items := l.CopyItems()
	for _, it := range items {
		if it == needle {
			return true
		}
		if equalsCtx(ctx, it, needle) {
			return true
		}
		if ctx != nil && ctx.HasException() {
			return false
		}
	}
	return false
}

//go:noinline
func tupleContainsCtx(ctx *ExecContext, items []Value, needle Value) bool {
	for _, it := range items {
		if it == needle {
			return true
		}
		if equalsCtx(ctx, it, needle) {
			return true
		}
		if ctx != nil && ctx.HasException() {
			return false
		}
	}
	return false
}

//go:noinline
func isBytesLike(v Value) bool {
	if v.IsBytes() || v.IsByteArray() || v.IsMemoryView() {
		return true
	}
	if v.IsInstance() && len(v.AsInstance().Slots) > 0 {
		return isBytesLike(v.AsInstance().Slots[0])
	}
	return false
}

//go:noinline
func bytesOrderRichCompare(a, b Value, op uint8) Value {
	ab, okA := unwrapBytesForCompare(a)
	bb, okB := unwrapBytesForCompare(b)
	if !okA || !okB {
		return NotImplementedVal()
	}
	c := bytesOrderCompare(ab, bb)
	switch op {
	case CmpLT:
		return BoolVal(c < 0)
	case CmpLTE:
		return BoolVal(c <= 0)
	case CmpEQ:
		return BoolVal(c == 0)
	case CmpNEQ:
		return BoolVal(c != 0)
	case CmpGT:
		return BoolVal(c > 0)
	case CmpGTE:
		return BoolVal(c >= 0)
	}
	return NotImplementedVal()
}

//go:noinline
func ByteArraySingleByte(v Value) (byte, bool) {
	if !v.IsByteArray() {
		return 0, false
	}
	ba := v.AsByteArray()
	ba.mu.RLock()
	defer ba.mu.RUnlock()
	if len(ba.Bytes()) != 1 {
		return 0, false
	}
	return ba.Bytes()[0], true
}

//go:noinline
func ByteArrayLen(v Value) int {
	if !v.IsByteArray() {
		return -1
	}
	ba := v.AsByteArray()
	ba.mu.RLock()
	n := len(ba.Bytes())
	ba.mu.RUnlock()
	return n
}
