package vm

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/servusdei2018/fython/pkg/val"
)

var pep263CookieRE = regexp.MustCompile(`^[ \t\f]*#.*?coding[:=][ \t]*([-A-Za-z0-9_.]+)`)

// DecodePythonSource converts a compile()/eval()/exec() source argument into
// UTF-8 bytes following CPython's str/bytes source handling (PEP 263 coding
// cookies, UTF-8 BOM, null-byte and non-printable validation). isStr reports
// that the argument was a Python str rather than bytes/bytearray/memoryview.
func DecodePythonSource(src []byte, isStr bool) ([]byte, error) {
	if bytes.IndexByte(src, 0) >= 0 {
		return nil, errors.New("source code string cannot contain null bytes")
	}
	if isStr {
		if err := checkNonPrintableSource(src); err != nil {
			return nil, err
		}
		return src, nil
	}

	data := src
	hasBOM := false
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		hasBOM = true
		data = data[3:]
	}

	cookie, hasCookie := findPEP263Cookie(data)
	encName := "utf-8"
	if hasCookie {
		norm := normalizePEP263Name(cookie)
		if hasBOM && norm != "utf-8" {
			return nil, fmt.Errorf("encoding problem: %s with BOM", pep263BOMDisplay(cookie, norm))
		}
		if !hasBOM && !val.IsSupportedCodec(norm) {
			return nil, fmt.Errorf("unknown encoding: %s", norm)
		}
		encName = norm
	}

	modName, _, ok := val.CanonicalCodecName(encName)
	if !ok {
		if hasCookie {
			return nil, fmt.Errorf("unknown encoding: %s", encName)
		}
		modName = "utf_8"
	}

	var decoded []byte
	if modName == "utf_8" || modName == "utf_8_sig" {
		if !utf8.Valid(data) {
			idx := max(firstInvalidUTF8(data), 0)
			return nil, fmt.Errorf("Non-UTF-8 code starting with '\\x%02x' on line %d, but no encoding declared; see https://peps.python.org/pep-0263/ for details", data[idx], lineNumberAt(data, idx))
		}
		decoded = data
	} else {
		s, err := val.DecodeBytesWithErrors(data, encName, "strict")
		if err != nil {
			if detail, ok := err.(*val.UnicodeDecodeDetail); ok {
				return nil, fmt.Errorf("%s", formatUnicodeDecodeDetail(detail, encName))
			}
			msg := err.Error()
			msg = strings.TrimPrefix(msg, "UnicodeDecodeError: ")
			msg = strings.TrimPrefix(msg, "SyntaxError: ")
			return nil, fmt.Errorf("%s", msg)
		}
		decoded = []byte(s)
	}
	if err := checkNonPrintableSource(decoded); err != nil {
		return nil, err
	}
	return decoded, nil
}

func decodePythonSourceValue(v val.Value) ([]byte, bool, error) {
	switch {
	case v.IsAnyString():
		b, err := DecodePythonSource([]byte(v.AsString()), true)
		return b, true, err
	case v.IsBytes():
		b, err := DecodePythonSource(v.AsBytes().Data, false)
		return b, true, err
	case v.IsByteArray():
		b, err := DecodePythonSource(v.AsByteArray().Data, false)
		return b, true, err
	case v.IsMemoryView():
		b, err := DecodePythonSource(append([]byte(nil), v.AsMemoryView().Buf...), false)
		return b, true, err
	}
	return nil, false, nil
}

func normalizePEP263Name(orig string) string {
	enc := strings.ToLower(orig)
	if len(enc) > 12 {
		enc = enc[:12]
	}
	enc = strings.ReplaceAll(enc, "_", "-")
	if enc == "utf-8" || strings.HasPrefix(enc, "utf-8-") {
		return "utf-8"
	}
	if enc == "latin-1" || enc == "iso-8859-1" || enc == "iso-latin-1" ||
		strings.HasPrefix(enc, "latin-1-") || strings.HasPrefix(enc, "iso-8859-1-") ||
		strings.HasPrefix(enc, "iso-latin-1-") {
		return "iso-8859-1"
	}
	return orig
}

func pep263BOMDisplay(cookie, norm string) string {
	if norm == "iso-8859-1" {
		return "iso-8859-1"
	}
	low := strings.ToLower(strings.ReplaceAll(cookie, "_", "-"))
	if low == "iso8859-1" || strings.HasPrefix(low, "iso8859-1-") {
		return "iso-8859-1"
	}
	return cookie
}

func splitPEP263FirstLines(data []byte) (line1, line2 []byte) {
	if len(data) == 0 {
		return nil, nil
	}
	i := 0
	for i < len(data) && data[i] != '\n' && data[i] != '\r' {
		i++
	}
	line1 = data[:i]
	if i >= len(data) {
		return line1, nil
	}
	if data[i] == '\r' && i+1 < len(data) && data[i+1] == '\n' {
		i += 2
	} else {
		i++
	}
	if i >= len(data) {
		return line1, nil
	}
	j := i
	for j < len(data) && data[j] != '\n' && data[j] != '\r' {
		j++
	}
	return line1, data[i:j]
}

func pep263LineAllowsSecond(line []byte) bool {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t' || line[i] == '\f') {
		i++
	}
	return i == len(line) || line[i] == '#'
}

func findPEP263Cookie(data []byte) (string, bool) {
	line1, line2 := splitPEP263FirstLines(data)
	if m := pep263CookieRE.FindSubmatch(line1); m != nil {
		return string(m[1]), true
	}
	if pep263LineAllowsSecond(line1) {
		if m := pep263CookieRE.FindSubmatch(line2); m != nil {
			return string(m[1]), true
		}
	}
	return "", false
}

func firstInvalidUTF8(data []byte) int {
	for i := 0; i < len(data); {
		if data[i] < 0x80 {
			i++
			continue
		}
		r, size := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && size == 1 {
			return i
		}
		i += size
	}
	return -1
}

func lineNumberAt(data []byte, idx int) int {
	line := 1
	for i := 0; i < idx && i < len(data); i++ {
		switch data[i] {
		case '\n':
			line++
		case '\r':
			if i+1 < len(data) && data[i+1] == '\n' {
				i++
			}
			line++
		}
	}
	return line
}

// checkNonPrintableSource rejects U+FEFF outside string literals and
// comments, mirroring CPython 3.15's tokenizer error for BOM code points in
// source text.
func checkNonPrintableSource(src []byte) error {
	const (
		stNormal = iota
		stSingle
		stDouble
		stTripleSingle
		stTripleDouble
		stComment
	)
	state := stNormal
	for i := 0; i < len(src); {
		if state == stNormal {
			if i+2 < len(src) && src[i] == 0xEF && src[i+1] == 0xBB && src[i+2] == 0xBF {
				return errors.New("invalid non-printable character U+FEFF")
			}
			switch src[i] {
			case '#':
				state = stComment
				i++
			case '\'':
				if i+2 < len(src) && src[i+1] == '\'' && src[i+2] == '\'' {
					state = stTripleSingle
					i += 3
				} else {
					state = stSingle
					i++
				}
			case '"':
				if i+2 < len(src) && src[i+1] == '"' && src[i+2] == '"' {
					state = stTripleDouble
					i += 3
				} else {
					state = stDouble
					i++
				}
			default:
				i++
			}
			continue
		}
		switch state {
		case stComment:
			if src[i] == '\n' || src[i] == '\r' {
				state = stNormal
			}
			i++
		case stSingle, stDouble:
			quote := byte('\'')
			if state == stDouble {
				quote = '"'
			}
			if src[i] == '\\' {
				i += 2
				continue
			}
			if src[i] == quote || src[i] == '\n' || src[i] == '\r' {
				state = stNormal
			}
			i++
		case stTripleSingle, stTripleDouble:
			quote := byte('\'')
			if state == stTripleDouble {
				quote = '"'
			}
			if src[i] == '\\' {
				i += 2
				continue
			}
			if i+2 < len(src) && src[i] == quote && src[i+1] == quote && src[i+2] == quote {
				state = stNormal
				i += 3
				continue
			}
			i++
		}
	}
	return nil
}

func formatUnicodeDecodeDetail(detail *val.UnicodeDecodeDetail, fallbackEncoding string) string {
	enc := detail.Encoding
	if enc == "" {
		enc = fallbackEncoding
	}
	if detail.End-detail.Start > 1 {
		return fmt.Sprintf("'%s' codec can't decode bytes in position %d-%d: %s", enc, detail.Start, detail.End-1, detail.Reason)
	}
	var b byte
	if detail.Start >= 0 && detail.Start < len(detail.Object) {
		b = detail.Object[detail.Start]
	}
	return fmt.Sprintf("'%s' codec can't decode byte 0x%02x in position %d: %s", enc, b, detail.Start, detail.Reason)
}
