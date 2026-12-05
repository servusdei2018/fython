package val

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

// NormalizeEncodingName mirrors CPython's encodings.normalize_encoding:
// ASCII alphanumerics and '.' are kept (lowercased), and any other run
// collapses to a single underscore.
func NormalizeEncodingName(encoding string) string {
	var b strings.Builder
	b.Grow(len(encoding))
	prevSep := false
	for i := range len(encoding) {
		c := encoding[i]
		switch {
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + ('a' - 'A'))
			prevSep = false
		case (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.':
			b.WriteByte(c)
			prevSep = false
		default:
			if !prevSep {
				b.WriteByte('_')
				prevSep = true
			}
		}
	}
	return b.String()
}

var (
	extCodecsOnce sync.Once
	extCharmaps   map[string]*charmap.Charmap
	extMultibyte  map[string]encoding.Encoding
	extAliases    map[string]string
)

// initExtCodecs lazily initializes the extended charmap, CJK multibyte, and
// alias tables on first use so package init() does zero work.
func initExtCodecs() {
	extCodecsOnce.Do(func() {
		extCharmaps = map[string]*charmap.Charmap{
			"cp037":        charmap.CodePage037,
			"cp437":        charmap.CodePage437,
			"cp850":        charmap.CodePage850,
			"cp852":        charmap.CodePage852,
			"cp855":        charmap.CodePage855,
			"cp858":        charmap.CodePage858,
			"cp860":        charmap.CodePage860,
			"cp862":        charmap.CodePage862,
			"cp863":        charmap.CodePage863,
			"cp865":        charmap.CodePage865,
			"cp866":        charmap.CodePage866,
			"cp874":        charmap.Windows874,
			"tis_620":      charmap.Windows874,
			"cp1047":       charmap.CodePage1047,
			"cp1140":       charmap.CodePage1140,
			"cp1250":       charmap.Windows1250,
			"cp1251":       charmap.Windows1251,
			"cp1252":       charmap.Windows1252,
			"cp1253":       charmap.Windows1253,
			"cp1254":       charmap.Windows1254,
			"cp1255":       charmap.Windows1255,
			"cp1256":       charmap.Windows1256,
			"cp1257":       charmap.Windows1257,
			"cp1258":       charmap.Windows1258,
			"iso8859_2":    charmap.ISO8859_2,
			"iso8859_3":    charmap.ISO8859_3,
			"iso8859_4":    charmap.ISO8859_4,
			"iso8859_5":    charmap.ISO8859_5,
			"iso8859_6":    charmap.ISO8859_6,
			"iso8859_7":    charmap.ISO8859_7,
			"iso8859_8":    charmap.ISO8859_8,
			"iso8859_9":    charmap.ISO8859_9,
			"iso8859_10":   charmap.ISO8859_10,
			"iso8859_13":   charmap.ISO8859_13,
			"iso8859_14":   charmap.ISO8859_14,
			"iso8859_15":   charmap.ISO8859_15,
			"iso8859_16":   charmap.ISO8859_16,
			"koi8_r":       charmap.KOI8R,
			"koi8_u":       charmap.KOI8U,
			"mac_roman":    charmap.Macintosh,
			"mac_cyrillic": charmap.MacintoshCyrillic,
		}

		extMultibyte = map[string]encoding.Encoding{
			"shift_jis":       japanese.ShiftJIS,
			"shift_jis_2004":  japanese.ShiftJIS,
			"shift_jisx0213":  japanese.ShiftJIS,
			"cp932":           japanese.ShiftJIS,
			"euc_jp":          japanese.EUCJP,
			"euc_jis_2004":    japanese.EUCJP,
			"euc_jisx0213":    japanese.EUCJP,
			"iso2022_jp":      japanese.ISO2022JP,
			"iso2022_jp_1":    japanese.ISO2022JP,
			"iso2022_jp_2":    japanese.ISO2022JP,
			"iso2022_jp_2004": japanese.ISO2022JP,
			"iso2022_jp_3":    japanese.ISO2022JP,
			"iso2022_jp_ext":  japanese.ISO2022JP,
			"euc_kr":          korean.EUCKR,
			"cp949":           korean.EUCKR,
			"johab":           korean.EUCKR,
			"iso2022_kr":      korean.EUCKR,
			"gb18030":         simplifiedchinese.GB18030,
			"gbk":             simplifiedchinese.GBK,
			"gb2312":          simplifiedchinese.GBK,
			"hz":              simplifiedchinese.HZGB2312,
			"big5":            traditionalchinese.Big5,
			"big5hkscs":       traditionalchinese.Big5,
			"cp950":           traditionalchinese.Big5,
		}

		extAliases = map[string]string{
			// UTF / ASCII / Latin-1
			"utf8":             "utf_8",
			"u8":               "utf_8",
			"utf":              "utf_8",
			"utf8_sig":         "utf_8_sig",
			"utf_8_sig":        "utf_8_sig",
			"us_ascii":         "ascii",
			"646":              "ascii",
			"ansi_x3.4_1968":   "ascii",
			"cp367":            "ascii",
			"iso646_us":        "ascii",
			"latin1":           "latin_1",
			"latin":            "latin_1",
			"l1":               "latin_1",
			"iso8859_1":        "latin_1",
			"iso_8859_1":       "latin_1",
			"8859":             "latin_1",
			"cp819":            "latin_1",
			"utf16":            "utf_16",
			"u16":              "utf_16",
			"utf16_le":         "utf_16_le",
			"utf_16le":         "utf_16_le",
			"utf16_be":         "utf_16_be",
			"utf_16be":         "utf_16_be",
			"utf32":            "utf_32",
			"u32":              "utf_32",
			"utf32_le":         "utf_32_le",
			"utf_32le":         "utf_32_le",
			"utf32_be":         "utf_32_be",
			"utf_32be":         "utf_32_be",
			"rawunicodeescape": "raw_unicode_escape",
			"unicodeescape":    "unicode_escape",
			// Windows / IBM / ISO-8859 / KOI8 / Mac
			"037":                 "cp037",
			"ibm037":              "cp037",
			"437":                 "cp437",
			"ibm437":              "cp437",
			"cspc8codepage437":    "cp437",
			"850":                 "cp850",
			"ibm850":              "cp850",
			"cspc850multilingual": "cp850",
			"852":                 "cp852",
			"ibm852":              "cp852",
			"855":                 "cp855",
			"ibm855":              "cp855",
			"858":                 "cp858",
			"ibm858":              "cp858",
			"860":                 "cp860",
			"ibm860":              "cp860",
			"862":                 "cp862",
			"ibm862":              "cp862",
			"863":                 "cp863",
			"ibm863":              "cp863",
			"865":                 "cp865",
			"ibm865":              "cp865",
			"866":                 "cp866",
			"ibm866":              "cp866",
			"874":                 "cp874",
			"windows_874":         "cp874",
			"tis620":              "tis_620",
			"1140":                "cp1140",
			"ibm1140":             "cp1140",
			"1250":                "cp1250",
			"windows_1250":        "cp1250",
			"1251":                "cp1251",
			"windows_1251":        "cp1251",
			"1252":                "cp1252",
			"windows_1252":        "cp1252",
			"1253":                "cp1253",
			"windows_1253":        "cp1253",
			"1254":                "cp1254",
			"windows_1254":        "cp1254",
			"1255":                "cp1255",
			"windows_1255":        "cp1255",
			"1256":                "cp1256",
			"windows_1256":        "cp1256",
			"1257":                "cp1257",
			"windows_1257":        "cp1257",
			"1258":                "cp1258",
			"windows_1258":        "cp1258",
			"iso_8859_2":          "iso8859_2",
			"latin2":              "iso8859_2",
			"l2":                  "iso8859_2",
			"iso_8859_3":          "iso8859_3",
			"latin3":              "iso8859_3",
			"l3":                  "iso8859_3",
			"iso_8859_4":          "iso8859_4",
			"latin4":              "iso8859_4",
			"l4":                  "iso8859_4",
			"iso_8859_5":          "iso8859_5",
			"cyrillic":            "iso8859_5",
			"iso_8859_6":          "iso8859_6",
			"arabic":              "iso8859_6",
			"iso_8859_7":          "iso8859_7",
			"greek":               "iso8859_7",
			"iso_8859_8":          "iso8859_8",
			"hebrew":              "iso8859_8",
			"iso_8859_9":          "iso8859_9",
			"latin5":              "iso8859_9",
			"l5":                  "iso8859_9",
			"iso_8859_10":         "iso8859_10",
			"latin6":              "iso8859_10",
			"l6":                  "iso8859_10",
			"iso_8859_13":         "iso8859_13",
			"latin7":              "iso8859_13",
			"l7":                  "iso8859_13",
			"iso_8859_14":         "iso8859_14",
			"latin8":              "iso8859_14",
			"l8":                  "iso8859_14",
			"iso_8859_15":         "iso8859_15",
			"latin9":              "iso8859_15",
			"l9":                  "iso8859_15",
			"iso_8859_16":         "iso8859_16",
			"latin10":             "iso8859_16",
			"l10":                 "iso8859_16",
			"koi8r":               "koi8_r",
			"koi8u":               "koi8_u",
			"macroman":            "mac_roman",
			"macintosh":           "mac_roman",
			"maccyrillic":         "mac_cyrillic",
			// CJK aliases
			"sjis":            "shift_jis",
			"shiftjis":        "shift_jis",
			"s_jis":           "shift_jis",
			"csshiftjis":      "shift_jis",
			"932":             "cp932",
			"ms932":           "cp932",
			"mskanji":         "cp932",
			"eucjp":           "euc_jp",
			"ujis":            "euc_jp",
			"u_jis":           "euc_jp",
			"iso_2022_jp":     "iso2022_jp",
			"csiso2022jp":     "iso2022_jp",
			"euckr":           "euc_kr",
			"korean":          "euc_kr",
			"ks_c_5601":       "euc_kr",
			"ksc5601":         "euc_kr",
			"949":             "cp949",
			"ms949":           "cp949",
			"uhc":             "cp949",
			"gb18030_2000":    "gb18030",
			"936":             "gbk",
			"cp936":           "gbk",
			"ms936":           "gbk",
			"chinese":         "gb2312",
			"csiso58gb231280": "gb2312",
			"euc_cn":          "gb2312",
			"euccn":           "gb2312",
			"gb_2312_80":      "gb2312",
			"hz_gb_2312":      "hz",
			"hzgb":            "hz",
			"big5_tw":         "big5",
			"csbig5":          "big5",
			"big5_hkscs":      "big5hkscs",
			"hkscs":           "big5hkscs",
			"950":             "cp950",
			"ms950":           "cp950",
		}
	})
}

// ResolveCodecModName normalizes enc and resolves aliases to the canonical
// encodings.<modName> name (e.g. "windows-1252" -> "cp1252", "latin1" -> "latin_1").
func ResolveCodecModName(enc string) string {
	norm := NormalizeEncodingName(enc)
	// Fast path for the most common encodings without triggering lazy init.
	switch norm {
	case "", "utf_8", "utf8", "u8":
		return "utf_8"
	case "ascii", "us_ascii", "646":
		return "ascii"
	case "latin_1", "latin1", "iso_8859_1", "iso8859_1", "8859", "cp819":
		return "latin_1"
	}
	initExtCodecs()
	if target, ok := extAliases[norm]; ok {
		return target
	}
	return norm
}

// CanonicalCodecName resolves enc to (modName, codecInfoName, ok).
// codecInfoName matches CPython's codecs.lookup(enc).name (e.g. "utf-8", "iso8859-1", "cp1252").
func CanonicalCodecName(enc string) (modName string, codecInfoName string, ok bool) {
	modName = ResolveCodecModName(enc)
	switch modName {
	case "utf_8":
		return "utf_8", "utf-8", true
	case "utf_8_sig":
		return "utf_8_sig", "utf-8-sig", true
	case "ascii":
		return "ascii", "ascii", true
	case "latin_1":
		return "latin_1", "iso8859-1", true
	case "raw_unicode_escape":
		return "raw_unicode_escape", "raw-unicode-escape", true
	case "unicode_escape":
		return "unicode_escape", "unicode-escape", true
	case "utf_16":
		return "utf_16", "utf-16", true
	case "utf_16_le":
		return "utf_16_le", "utf-16-le", true
	case "utf_16_be":
		return "utf_16_be", "utf-16-be", true
	case "utf_32":
		return "utf_32", "utf-32", true
	case "utf_32_le":
		return "utf_32_le", "utf-32-le", true
	case "utf_32_be":
		return "utf_32_be", "utf-32-be", true
	case "idna":
		return "idna", "idna", true
	case "punycode":
		return "punycode", "punycode", true
	}
	initExtCodecs()
	if _, found := extCharmaps[modName]; found {
		return modName, strings.ReplaceAll(modName, "_", "-"), true
	}
	if _, found := extMultibyte[modName]; found {
		return modName, modName, true
	}
	return "", "", false
}

// CharmapDecodingTable returns the 256-rune decoding_table string for a
// single-byte charmap codec (with '\ufffe' for undefined byte positions,
// matching CPython's encodings.<name>.decoding_table).
func CharmapDecodingTable(modName string) (string, bool) {
	modName = ResolveCodecModName(modName)
	if modName == "latin_1" {
		runes := make([]rune, 256)
		for i := range 256 {
			runes[i] = rune(i)
		}
		return string(runes), true
	}
	initExtCodecs()
	cm, ok := extCharmaps[modName]
	if !ok {
		return "", false
	}
	runes := make([]rune, 256)
	for b := range 256 {
		r := cm.DecodeByte(byte(b))
		if r == unicode.ReplacementChar && b != 0xFFFD {
			// CPython marks undefined single-byte code points as U+FFFE.
			runes[b] = '\ufffe'
		} else {
			runes[b] = r
		}
	}
	return string(runes), true
}

// IsSupportedCodec reports whether enc resolves to any built-in or extended codec.
func IsSupportedCodec(enc string) bool {
	_, _, ok := CanonicalCodecName(enc)
	return ok
}

// EncodeExtCodec encodes s with an extended codec (idna, punycode, charmap, or CJK).
func EncodeExtCodec(s, modName, errNorm, origEnc string) ([]byte, error) {
	switch modName {
	case "punycode":
		return []byte(PunycodeEncode([]rune(s))), nil
	case "idna":
		if errNorm != "strict" {
			return nil, fmt.Errorf("UnicodeError: Unsupported error handling: %s", errNorm)
		}
		return encodeIDNA(s)
	}
	initExtCodecs()
	if cm, ok := extCharmaps[modName]; ok {
		return encodeCharmap(s, cm, modName, errNorm)
	}
	if enc, ok := extMultibyte[modName]; ok {
		return encodeMultibyte(s, enc, modName, errNorm)
	}
	return nil, fmt.Errorf("LookupError: unknown encoding: %s", origEnc)
}

// DecodeExtCodec decodes data with an extended codec (idna, punycode, charmap, or CJK).
func DecodeExtCodec(data []byte, modName, errNorm, origEnc string) (string, error) {
	switch modName {
	case "punycode":
		rs, ok := PunycodeDecode(data)
		if !ok {
			if errNorm == "ignore" {
				return "", nil
			}
			if errNorm == "replace" {
				return "\ufffd", nil
			}
			return "", errors.New("UnicodeError: invalid punycode input")
		}
		return string(rs), nil
	case "idna":
		if errNorm != "strict" {
			return "", fmt.Errorf("UnicodeError: Unsupported error handling: %s", errNorm)
		}
		return decodeIDNA(data)
	}
	initExtCodecs()
	if cm, ok := extCharmaps[modName]; ok {
		return decodeCharmap(data, cm, modName, errNorm)
	}
	if enc, ok := extMultibyte[modName]; ok {
		return decodeMultibyte(data, enc, modName, errNorm)
	}
	return "", fmt.Errorf("LookupError: unknown encoding: %s", origEnc)
}

func encodeCharmap(s string, cm *charmap.Charmap, encName, errNorm string) ([]byte, error) {
	out := make([]byte, 0, len(s))
	runeIdx := 0
	for _, r := range s {
		if b, ok := cm.EncodeRune(r); ok {
			out = append(out, b)
		} else {
			switch errNorm {
			case "strict":
				return nil, &UnicodeEncodeDetail{Encoding: encName, Object: s, Start: runeIdx, End: runeIdx + 1, Reason: "character maps to <undefined>"}
			case "ignore":
			case "replace":
				out = append(out, '?')
			case "backslashreplace":
				out = append(out, formatBackslashEscape(r)...)
			case "xmlcharrefreplace":
				out = append(out, fmt.Sprintf("&#%d;", r)...)
			case "surrogateescape":
				if r >= 0xDC80 && r <= 0xDCFF {
					out = append(out, byte(r-0xDC00))
				} else {
					return nil, &UnicodeEncodeDetail{Encoding: encName, Object: s, Start: runeIdx, End: runeIdx + 1, Reason: "character maps to <undefined>"}
				}
			default:
				return nil, &UnicodeEncodeDetail{Encoding: encName, Object: s, Start: runeIdx, End: runeIdx + 1, Reason: "character maps to <undefined>"}
			}
		}
		runeIdx++
	}
	return out, nil
}

func decodeCharmap(data []byte, cm *charmap.Charmap, encName, errNorm string) (string, error) {
	var b strings.Builder
	b.Grow(len(data))
	for i, c := range data {
		r := cm.DecodeByte(c)
		if r != unicode.ReplacementChar {
			b.WriteRune(r)
			continue
		}
		switch errNorm {
		case "strict":
			return "", fmt.Errorf("UnicodeDecodeError: '%s' codec can't decode byte 0x%02x in position %d: character maps to <undefined>", encName, c, i)
		case "ignore":
		case "replace":
			b.WriteRune('\ufffd')
		case "backslashreplace":
			fmt.Fprintf(&b, "\\x%02x", c)
		case "surrogateescape":
			if c >= 0x80 {
				b.WriteRune(rune(0xDC00 + int(c)))
			} else {
				return "", fmt.Errorf("UnicodeDecodeError: '%s' codec can't decode byte 0x%02x in position %d: character maps to <undefined>", encName, c, i)
			}
		default:
			return "", fmt.Errorf("UnicodeDecodeError: '%s' codec can't decode byte 0x%02x in position %d: character maps to <undefined>", encName, c, i)
		}
	}
	return b.String(), nil
}

func encodeMultibyte(s string, enc encoding.Encoding, encName, errNorm string) ([]byte, error) {
	if errNorm == "strict" {
		out, err := enc.NewEncoder().Bytes([]byte(s))
		if err != nil {
			return nil, &UnicodeEncodeDetail{Encoding: encName, Object: s, Start: 0, End: 1, Reason: "illegal multibyte sequence"}
		}
		return out, nil
	}
	// Non-strict error handling: encode rune-by-rune using a single encoder.
	e := enc.NewEncoder()
	var out bytes.Buffer
	out.Grow(len(s))
	var rbuf [4]byte
	runeIdx := 0
	for _, r := range s {
		n := utf8.EncodeRune(rbuf[:], r)
		e.Reset()
		encoded, err := e.Bytes(rbuf[:n])
		if err == nil {
			out.Write(encoded)
		} else {
			switch errNorm {
			case "ignore":
			case "replace":
				out.WriteByte('?')
			case "backslashreplace":
				out.WriteString(formatBackslashEscape(r))
			case "xmlcharrefreplace":
				fmt.Fprintf(&out, "&#%d;", r)
			case "surrogateescape":
				if r >= 0xDC80 && r <= 0xDCFF {
					out.WriteByte(byte(r - 0xDC00))
				} else {
					return nil, &UnicodeEncodeDetail{Encoding: encName, Object: s, Start: runeIdx, End: runeIdx + 1, Reason: "illegal multibyte sequence"}
				}
			default:
				return nil, &UnicodeEncodeDetail{Encoding: encName, Object: s, Start: runeIdx, End: runeIdx + 1, Reason: "illegal multibyte sequence"}
			}
		}
		runeIdx++
	}
	return out.Bytes(), nil
}

func decodeMultibyte(data []byte, enc encoding.Encoding, encName, errNorm string) (string, error) {
	if len(data) == 0 {
		return "", nil
	}
	dec := enc.NewDecoder()
	if errNorm == "replace" {
		out, err := dec.Bytes(data)
		if err == nil {
			return string(out), nil
		}
	}
	// Transform incrementally so we can detect invalid sequences and apply
	// strict / ignore / replace / backslashreplace / surrogateescape accurately.
	var out strings.Builder
	out.Grow(len(data))
	dst := make([]byte, 256)
	pos := 0
	for pos < len(data) {
		nDst, nSrc, err := dec.Transform(dst, data[pos:], true)
		if nDst > 0 {
			chunk := string(dst[:nDst])
			if errNorm == "strict" && strings.ContainsRune(chunk, '\ufffd') {
				// x/text decoders emit U+FFFD on invalid bytes rather than returning an error.
				return "", fmt.Errorf("UnicodeDecodeError: '%s' codec can't decode byte 0x%02x in position %d: illegal multibyte sequence", encName, data[pos], pos)
			}
			if errNorm == "ignore" && strings.ContainsRune(chunk, '\ufffd') {
				out.WriteString(strings.ReplaceAll(chunk, "\ufffd", ""))
			} else {
				out.WriteString(chunk)
			}
		}
		pos += nSrc
		if err == nil {
			break
		}
		if errors.Is(err, transform.ErrShortDst) {
			if nDst == 0 {
				dst = make([]byte, len(dst)*2)
			}
			continue
		}
		// ErrShortSrc or invalid sequence at pos:
		if pos < len(data) {
			b := data[pos]
			switch errNorm {
			case "strict":
				return "", fmt.Errorf("UnicodeDecodeError: '%s' codec can't decode byte 0x%02x in position %d: illegal multibyte sequence", encName, b, pos)
			case "ignore":
			case "replace":
				out.WriteRune('\ufffd')
			case "backslashreplace":
				fmt.Fprintf(&out, "\\x%02x", b)
			case "surrogateescape":
				if b >= 0x80 {
					out.WriteRune(rune(0xDC00 + int(b)))
				} else {
					return "", fmt.Errorf("UnicodeDecodeError: '%s' codec can't decode byte 0x%02x in position %d: illegal multibyte sequence", encName, b, pos)
				}
			default:
				return "", fmt.Errorf("UnicodeDecodeError: '%s' codec can't decode byte 0x%02x in position %d: illegal multibyte sequence", encName, b, pos)
			}
			pos++
			dec.Reset()
		}
	}
	return out.String(), nil
}

func formatBackslashEscape(r rune) string {
	switch {
	case r <= 0xFF:
		return fmt.Sprintf("\\x%02x", r)
	case r <= 0xFFFF:
		return fmt.Sprintf("\\u%04x", r)
	default:
		return fmt.Sprintf("\\U%08x", r)
	}
}

// --- Punycode (RFC 3492) & IDNA (RFC 3490) ---

const (
	punyBase        = 36
	punyTMin        = 1
	punyTMax        = 26
	punySkew        = 38
	punyDamp        = 700
	punyInitialBias = 72
	punyInitialN    = 128
	punyDelimiter   = '-'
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
	return k + ((punyBase-punyTMin+1)*delta)/(delta+punySkew)
}

func punyDigitToChar(d int) byte {
	if d < 26 {
		return byte('a' + d)
	}
	return byte('0' + (d - 26))
}

func punyCharToDigit(c byte) int {
	switch {
	case c >= 'a' && c <= 'z':
		return int(c - 'a')
	case c >= 'A' && c <= 'Z':
		return int(c - 'A')
	case c >= '0' && c <= '9':
		return int(c-'0') + 26
	default:
		return -1
	}
}

// PunycodeEncode implements RFC 3492 section 6.3.
func PunycodeEncode(input []rune) string {
	var out strings.Builder
	basic := 0
	for _, r := range input {
		if r < 0x80 {
			out.WriteByte(byte(r))
			basic++
		}
	}
	handled := basic
	if basic > 0 {
		out.WriteByte(punyDelimiter)
	}
	n := punyInitialN
	delta := 0
	bias := punyInitialBias
	for handled < len(input) {
		m := 0x10FFFF
		for _, r := range input {
			if int(r) >= n && int(r) < m {
				m = int(r)
			}
		}
		delta += (m - n) * (handled + 1)
		n = m
		for _, r := range input {
			if int(r) < n {
				delta++
			} else if int(r) == n {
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
					out.WriteByte(punyDigitToChar(t + (q-t)%(punyBase-t)))
					q = (q - t) / (punyBase - t)
				}
				out.WriteByte(punyDigitToChar(q))
				bias = punyAdapt(delta, handled+1, handled == basic)
				delta = 0
				handled++
			}
		}
		delta++
		n++
	}
	return out.String()
}

// PunycodeDecode implements RFC 3492 section 6.2.
func PunycodeDecode(input []byte) ([]rune, bool) {
	var out []rune
	idx := 0
	if delim := bytes.LastIndexByte(input, punyDelimiter); delim >= 0 {
		for i := range delim {
			if input[i] >= 0x80 {
				return nil, false
			}
			out = append(out, rune(input[i]))
		}
		idx = delim + 1
	}
	n := punyInitialN
	i := 0
	bias := punyInitialBias
	for idx < len(input) {
		oldi := i
		w := 1
		for k := punyBase; ; k += punyBase {
			if idx >= len(input) {
				return nil, false
			}
			digit := punyCharToDigit(input[idx])
			idx++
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
		outLen := len(out) + 1
		bias = punyAdapt(i-oldi, outLen, oldi == 0)
		n += i / outLen
		i %= outLen
		if n > 0x10FFFF {
			return nil, false
		}
		out = append(out, 0)
		copy(out[i+1:], out[i:])
		out[i] = rune(n)
		i++
	}
	return out, true
}

func isIDNALabelDot(r rune) bool {
	return r == '.' || r == '\u3002' || r == '\uff0e' || r == '\uff61'
}

func encodeIDNA(s string) ([]byte, error) {
	if s == "" {
		return []byte{}, nil
	}
	var out bytes.Buffer
	labels := strings.FieldsFunc(s, isIDNALabelDot)
	// Preserve trailing dot if present.
	trailingDot := false
	if r, _ := utf8.DecodeLastRuneInString(s); isIDNALabelDot(r) {
		trailingDot = true
	}
	// Handle pure-dot or empty-label cases by splitting manually.
	if strings.ContainsAny(s, ".\u3002\uff0e\uff61") {
		labels = splitIDNALabels(s)
		trailingDot = false
	}
	for i, lbl := range labels {
		if i > 0 {
			out.WriteByte('.')
		}
		if lbl == "" {
			continue
		}
		asciiLbl, err := idnaLabelToASCII(lbl)
		if err != nil {
			return nil, err
		}
		out.WriteString(asciiLbl)
	}
	if trailingDot {
		out.WriteByte('.')
	}
	return out.Bytes(), nil
}

func splitIDNALabels(s string) []string {
	var parts []string
	start := 0
	for i, r := range s {
		if isIDNALabelDot(r) {
			parts = append(parts, s[start:i])
			start = i + utf8.RuneLen(r)
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func idnaLabelToASCII(label string) (string, error) {
	allASCII := true
	for i := range len(label) {
		if label[i] >= 0x80 {
			allASCII = false
			break
		}
	}
	if allASCII {
		if len(label) > 63 {
			return "", errors.New("UnicodeError: label empty or too long")
		}
		return label, nil
	}
	prepped := strings.ToLower(label)
	ace := "xn--" + PunycodeEncode([]rune(prepped))
	if len(ace) > 63 {
		return "", errors.New("UnicodeError: label empty or too long")
	}
	return ace, nil
}

func decodeIDNA(data []byte) (string, error) {
	if len(data) == 0 {
		return "", nil
	}
	s := string(data)
	parts := strings.Split(s, ".")
	var out strings.Builder
	for i, p := range parts {
		if i > 0 {
			out.WriteByte('.')
		}
		if strings.HasPrefix(strings.ToLower(p), "xn--") {
			rs, ok := PunycodeDecode([]byte(p[4:]))
			if !ok {
				return "", errors.New("UnicodeError: invalid IDNA label")
			}
			out.WriteString(string(rs))
		} else {
			out.WriteString(p)
		}
	}
	return out.String(), nil
}
