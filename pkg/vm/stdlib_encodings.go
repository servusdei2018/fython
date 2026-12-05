package vm

import (
	"strings"
	"unicode"

	"github.com/servusdei2018/fython/pkg/val"
)

// encodingsAliasTable mirrors CPython 3.15's encodings.aliases.aliases mapping
// (normalized alias -> canonical codec name). Kept in Go so the encodings
// package ships without any .py overlay.
var encodingsAliasTable = map[string]string{
	"037":                      "cp037",
	"1026":                     "cp1026",
	"1125":                     "cp1125",
	"1140":                     "cp1140",
	"1250":                     "cp1250",
	"1251":                     "cp1251",
	"1252":                     "cp1252",
	"1253":                     "cp1253",
	"1254":                     "cp1254",
	"1255":                     "cp1255",
	"1256":                     "cp1256",
	"1257":                     "cp1257",
	"1258":                     "cp1258",
	"273":                      "cp273",
	"424":                      "cp424",
	"437":                      "cp437",
	"500":                      "cp500",
	"646":                      "ascii",
	"775":                      "cp775",
	"850":                      "cp850",
	"852":                      "cp852",
	"855":                      "cp855",
	"857":                      "cp857",
	"858":                      "cp858",
	"860":                      "cp860",
	"861":                      "cp861",
	"862":                      "cp862",
	"863":                      "cp863",
	"864":                      "cp864",
	"865":                      "cp865",
	"866":                      "cp866",
	"869":                      "cp869",
	"874":                      "cp874",
	"8859":                     "latin_1",
	"932":                      "cp932",
	"936":                      "gbk",
	"949":                      "cp949",
	"950":                      "cp950",
	"ansi":                     "mbcs",
	"ansi_x3.4_1968":           "ascii",
	"ansi_x3.4_1986":           "ascii",
	"ansi_x3_4_1968":           "ascii",
	"arabic":                   "iso8859_6",
	"asmo_708":                 "iso8859_6",
	"base64":                   "base64_codec",
	"base_64":                  "base64_codec",
	"big5_hkscs":               "big5hkscs",
	"big5_tw":                  "big5",
	"bz2":                      "bz2_codec",
	"ccsid00858":               "cp858",
	"ccsid01140":               "cp1140",
	"chinese":                  "gb2312",
	"cp00858":                  "cp858",
	"cp01140":                  "cp1140",
	"cp1051":                   "hp_roman8",
	"cp1361":                   "johab",
	"cp154":                    "ptcp154",
	"cp367":                    "ascii",
	"cp65001":                  "utf_8",
	"cp819":                    "latin_1",
	"cp866u":                   "cp1125",
	"cp936":                    "gbk",
	"cp_gr":                    "cp869",
	"cp_is":                    "cp861",
	"csascii":                  "ascii",
	"csbig5":                   "big5",
	"csbig5hkscs":              "big5hkscs",
	"cseuckr":                  "euc_kr",
	"cseucpkdfmtjapanese":      "euc_jp",
	"csgb18030":                "gb18030",
	"csgb2312":                 "gb2312",
	"csgbk":                    "gbk",
	"cshproman8":               "hp_roman8",
	"csibm00858":               "cp858",
	"csibm01140":               "cp1140",
	"csibm037":                 "cp037",
	"csibm1026":                "cp1026",
	"csibm273":                 "cp273",
	"csibm424":                 "cp424",
	"csibm500":                 "cp500",
	"csibm855":                 "cp855",
	"csibm857":                 "cp857",
	"csibm858":                 "cp858",
	"csibm860":                 "cp860",
	"csibm861":                 "cp861",
	"csibm863":                 "cp863",
	"csibm864":                 "cp864",
	"csibm865":                 "cp865",
	"csibm866":                 "cp866",
	"csibm869":                 "cp869",
	"csiso2022jp":              "iso2022_jp",
	"csiso2022jp2":             "iso2022_jp_2",
	"csiso2022kr":              "iso2022_kr",
	"csiso58gb231280":          "gb2312",
	"csiso885913":              "iso8859_13",
	"csiso885914":              "iso8859_14",
	"csiso885915":              "iso8859_15",
	"csiso885916":              "iso8859_16",
	"csiso88598e":              "iso8859_8",
	"csiso88598i":              "iso8859_8",
	"csisolatin1":              "latin_1",
	"csisolatin2":              "iso8859_2",
	"csisolatin3":              "iso8859_3",
	"csisolatin4":              "iso8859_4",
	"csisolatin5":              "iso8859_9",
	"csisolatin6":              "iso8859_10",
	"csisolatinarabic":         "iso8859_6",
	"csisolatincyrillic":       "iso8859_5",
	"csisolatingreek":          "iso8859_7",
	"csisolatinhebrew":         "iso8859_8",
	"cskoi8r":                  "koi8_r",
	"cskoi8u":                  "koi8_u",
	"csksc56011987":            "cp949",
	"cskz1048":                 "kz1048",
	"csmacintosh":              "mac_roman",
	"cspc775baltic":            "cp775",
	"cspc850multilingual":      "cp850",
	"cspc862latinhebrew":       "cp862",
	"cspc8codepage437":         "cp437",
	"cspcp852":                 "cp852",
	"csptcp154":                "ptcp154",
	"csshiftjis":               "shift_jis",
	"cstis620":                 "tis_620",
	"csunicode11utf7":          "utf_7",
	"csutf16":                  "utf_16",
	"csutf16be":                "utf_16_be",
	"csutf16le":                "utf_16_le",
	"csutf32":                  "utf_32",
	"csutf32be":                "utf_32_be",
	"csutf32le":                "utf_32_le",
	"csutf7":                   "utf_7",
	"csutf8":                   "utf_8",
	"cswindows1250":            "cp1250",
	"cswindows1251":            "cp1251",
	"cswindows1252":            "cp1252",
	"cswindows1253":            "cp1253",
	"cswindows1254":            "cp1254",
	"cswindows1255":            "cp1255",
	"cswindows1256":            "cp1256",
	"cswindows1257":            "cp1257",
	"cswindows1258":            "cp1258",
	"cswindows31j":             "cp932",
	"cswindows874":             "cp874",
	"cyrillic":                 "iso8859_5",
	"cyrillic_asian":           "ptcp154",
	"dbcs":                     "mbcs",
	"ebcdic_cp_be":             "cp500",
	"ebcdic_cp_ca":             "cp037",
	"ebcdic_cp_ch":             "cp500",
	"ebcdic_cp_he":             "cp424",
	"ebcdic_cp_nl":             "cp037",
	"ebcdic_cp_us":             "cp037",
	"ebcdic_cp_wt":             "cp037",
	"ebcdic_us_37_euro":        "cp1140",
	"ecma_114":                 "iso8859_6",
	"ecma_118":                 "iso8859_7",
	"elot_928":                 "iso8859_7",
	"euc_cn":                   "gb2312",
	"euc_jis2004":              "euc_jis_2004",
	"euccn":                    "gb2312",
	"eucgb2312_cn":             "gb2312",
	"eucjis2004":               "euc_jis_2004",
	"eucjisx0213":              "euc_jisx0213",
	"eucjp":                    "euc_jp",
	"euckr":                    "euc_kr",
	"gb18030_2000":             "gb18030",
	"gb2312_1980":              "gb2312",
	"gb2312_80":                "gb2312",
	"gb_2312_80":               "gb2312",
	"greek":                    "iso8859_7",
	"greek8":                   "iso8859_7",
	"hebrew":                   "iso8859_8",
	"hex":                      "hex_codec",
	"hkscs":                    "big5hkscs",
	"hz_gb":                    "hz",
	"hz_gb_2312":               "hz",
	"hzgb":                     "hz",
	"ibm00858":                 "cp858",
	"ibm01140":                 "cp1140",
	"ibm037":                   "cp037",
	"ibm039":                   "cp037",
	"ibm1026":                  "cp1026",
	"ibm1051":                  "hp_roman8",
	"ibm1125":                  "cp1125",
	"ibm1140":                  "cp1140",
	"ibm273":                   "cp273",
	"ibm367":                   "ascii",
	"ibm424":                   "cp424",
	"ibm437":                   "cp437",
	"ibm500":                   "cp500",
	"ibm775":                   "cp775",
	"ibm819":                   "latin_1",
	"ibm850":                   "cp850",
	"ibm852":                   "cp852",
	"ibm855":                   "cp855",
	"ibm857":                   "cp857",
	"ibm858":                   "cp858",
	"ibm860":                   "cp860",
	"ibm861":                   "cp861",
	"ibm862":                   "cp862",
	"ibm863":                   "cp863",
	"ibm864":                   "cp864",
	"ibm865":                   "cp865",
	"ibm866":                   "cp866",
	"ibm869":                   "cp869",
	"iso2022jp":                "iso2022_jp",
	"iso2022jp_1":              "iso2022_jp_1",
	"iso2022jp_2":              "iso2022_jp_2",
	"iso2022jp_2004":           "iso2022_jp_2004",
	"iso2022jp_3":              "iso2022_jp_3",
	"iso2022jp_ext":            "iso2022_jp_ext",
	"iso2022kr":                "iso2022_kr",
	"iso646_us":                "ascii",
	"iso8859":                  "latin_1",
	"iso8859_1":                "latin_1",
	"iso_2022_jp":              "iso2022_jp",
	"iso_2022_jp_1":            "iso2022_jp_1",
	"iso_2022_jp_2":            "iso2022_jp_2",
	"iso_2022_jp_2004":         "iso2022_jp_2004",
	"iso_2022_jp_3":            "iso2022_jp_3",
	"iso_2022_jp_ext":          "iso2022_jp_ext",
	"iso_2022_kr":              "iso2022_kr",
	"iso_646.irv_1991":         "ascii",
	"iso_8859_1":               "latin_1",
	"iso_8859_10":              "iso8859_10",
	"iso_8859_10_1992":         "iso8859_10",
	"iso_8859_11":              "iso8859_11",
	"iso_8859_11_2001":         "iso8859_11",
	"iso_8859_13":              "iso8859_13",
	"iso_8859_14":              "iso8859_14",
	"iso_8859_14_1998":         "iso8859_14",
	"iso_8859_15":              "iso8859_15",
	"iso_8859_16":              "iso8859_16",
	"iso_8859_16_2001":         "iso8859_16",
	"iso_8859_1_1987":          "latin_1",
	"iso_8859_2":               "iso8859_2",
	"iso_8859_2_1987":          "iso8859_2",
	"iso_8859_3":               "iso8859_3",
	"iso_8859_3_1988":          "iso8859_3",
	"iso_8859_4":               "iso8859_4",
	"iso_8859_4_1988":          "iso8859_4",
	"iso_8859_5":               "iso8859_5",
	"iso_8859_5_1988":          "iso8859_5",
	"iso_8859_6":               "iso8859_6",
	"iso_8859_6_1987":          "iso8859_6",
	"iso_8859_7":               "iso8859_7",
	"iso_8859_7_1987":          "iso8859_7",
	"iso_8859_8":               "iso8859_8",
	"iso_8859_8_1988":          "iso8859_8",
	"iso_8859_8_e":             "iso8859_8",
	"iso_8859_8_i":             "iso8859_8",
	"iso_8859_9":               "iso8859_9",
	"iso_8859_9_1989":          "iso8859_9",
	"iso_celtic":               "iso8859_14",
	"iso_ir_100":               "latin_1",
	"iso_ir_101":               "iso8859_2",
	"iso_ir_109":               "iso8859_3",
	"iso_ir_110":               "iso8859_4",
	"iso_ir_126":               "iso8859_7",
	"iso_ir_127":               "iso8859_6",
	"iso_ir_138":               "iso8859_8",
	"iso_ir_144":               "iso8859_5",
	"iso_ir_148":               "iso8859_9",
	"iso_ir_149":               "cp949",
	"iso_ir_157":               "iso8859_10",
	"iso_ir_166":               "tis_620",
	"iso_ir_199":               "iso8859_14",
	"iso_ir_226":               "iso8859_16",
	"iso_ir_58":                "gb2312",
	"iso_ir_6":                 "ascii",
	"jisx0213":                 "euc_jis_2004",
	"korean":                   "cp949",
	"ks_c_5601":                "cp949",
	"ks_c_5601_1987":           "cp949",
	"ks_c_5601_1989":           "cp949",
	"ks_x_1001":                "cp949",
	"ksc5601":                  "cp949",
	"ksc_5601":                 "cp949",
	"ksx1001":                  "cp949",
	"kz_1048":                  "kz1048",
	"l1":                       "latin_1",
	"l10":                      "iso8859_16",
	"l2":                       "iso8859_2",
	"l3":                       "iso8859_3",
	"l4":                       "iso8859_4",
	"l5":                       "iso8859_9",
	"l6":                       "iso8859_10",
	"l7":                       "iso8859_13",
	"l8":                       "iso8859_14",
	"l9":                       "iso8859_15",
	"latin":                    "latin_1",
	"latin1":                   "latin_1",
	"latin10":                  "iso8859_16",
	"latin2":                   "iso8859_2",
	"latin3":                   "iso8859_3",
	"latin4":                   "iso8859_4",
	"latin5":                   "iso8859_9",
	"latin6":                   "iso8859_10",
	"latin7":                   "iso8859_13",
	"latin8":                   "iso8859_14",
	"latin9":                   "iso8859_15",
	"latin_10":                 "iso8859_16",
	"latin_2":                  "iso8859_2",
	"latin_3":                  "iso8859_3",
	"latin_4":                  "iso8859_4",
	"latin_5":                  "iso8859_9",
	"latin_6":                  "iso8859_10",
	"latin_7":                  "iso8859_13",
	"latin_8":                  "iso8859_14",
	"latin_9":                  "iso8859_15",
	"mac":                      "mac_roman",
	"mac_centeuro":             "mac_latin2",
	"maccentraleurope":         "mac_latin2",
	"maccyrillic":              "mac_cyrillic",
	"macgreek":                 "mac_greek",
	"maciceland":               "mac_iceland",
	"macintosh":                "mac_roman",
	"maclatin2":                "mac_latin2",
	"macroman":                 "mac_roman",
	"macturkish":               "mac_turkish",
	"ms1361":                   "johab",
	"ms874":                    "cp874",
	"ms932":                    "cp932",
	"ms936":                    "gbk",
	"ms949":                    "cp949",
	"ms950":                    "cp950",
	"ms_kanji":                 "cp932",
	"mskanji":                  "cp932",
	"pc_multilingual_850_euro": "cp858",
	"pt154":                    "ptcp154",
	"quopri":                   "quopri_codec",
	"quoted_printable":         "quopri_codec",
	"quotedprintable":          "quopri_codec",
	"r8":                       "hp_roman8",
	"rk1048":                   "kz1048",
	"roman8":                   "hp_roman8",
	"rot13":                    "rot_13",
	"ruscii":                   "cp1125",
	"s_jis":                    "shift_jis",
	"s_jis_2004":               "shift_jis_2004",
	"s_jisx0213":               "shift_jisx0213",
	"shiftjis":                 "shift_jis",
	"shiftjis2004":             "shift_jis_2004",
	"shiftjisx0213":            "shift_jisx0213",
	"sjis":                     "shift_jis",
	"sjis_2004":                "shift_jis_2004",
	"sjisx0213":                "shift_jisx0213",
	"strk1048_2002":            "kz1048",
	"thai":                     "iso8859_11",
	"tis620":                   "tis_620",
	"tis_620_0":                "tis_620",
	"tis_620_2529_0":           "tis_620",
	"tis_620_2529_1":           "tis_620",
	"u16":                      "utf_16",
	"u32":                      "utf_32",
	"u7":                       "utf_7",
	"u8":                       "utf_8",
	"u_jis":                    "euc_jp",
	"uhc":                      "cp949",
	"ujis":                     "euc_jp",
	"unicode_1_1_utf_7":        "utf_7",
	"unicodebigunmarked":       "utf_16_be",
	"unicodelittleunmarked":    "utf_16_le",
	"us":                       "ascii",
	"us_ascii":                 "ascii",
	"utf":                      "utf_8",
	"utf16":                    "utf_16",
	"utf32":                    "utf_32",
	"utf7":                     "utf_7",
	"utf8":                     "utf_8",
	"utf8_sig":                 "utf_8_sig",
	"utf8_ucs2":                "utf_8",
	"utf8_ucs4":                "utf_8",
	"utf_16be":                 "utf_16_be",
	"utf_16le":                 "utf_16_le",
	"utf_32be":                 "utf_32_be",
	"utf_32le":                 "utf_32_le",
	"uu":                       "uu_codec",
	"windows_1250":             "cp1250",
	"windows_1251":             "cp1251",
	"windows_1252":             "cp1252",
	"windows_1253":             "cp1253",
	"windows_1254":             "cp1254",
	"windows_1255":             "cp1255",
	"windows_1256":             "cp1256",
	"windows_1257":             "cp1257",
	"windows_1258":             "cp1258",
	"windows_31j":              "cp932",
	"windows_874":              "cp874",
	"windows_936":              "gbk",
	"x_mac_japanese":           "shift_jis",
	"x_mac_korean":             "euc_kr",
	"x_mac_simp_chinese":       "gb2312",
	"x_mac_trad_chinese":       "big5",
	"zip":                      "zlib_codec",
	"zlib":                     "zlib_codec",
}

// createEncodingsAliasesModule builds the encodings.aliases submodule.
func (e *Engine) createEncodingsAliasesModule() val.Value {
	modVal := val.NewModuleVal("encodings.aliases", "")
	mod := modVal.AsModule()
	d := val.NewDictVal(len(encodingsAliasTable))
	dd := d.AsDict()
	for k, v := range encodingsAliasTable {
		dd.Set(val.InternString(k), val.InternString(v))
	}
	mod.Dict.Set(val.InternString("aliases"), d)
	return modVal
}

// normalizeEncodingName mirrors encodings.normalize_encoding: alphanumerics and
// '.' are kept (ASCII only), any other run collapses to a single underscore.
func normalizeEncodingName(encoding string) string {
	chars := make([]rune, 0, len(encoding))
	punct := false
	for _, c := range encoding {
		if unicode.IsLetter(c) || unicode.IsDigit(c) || c == '.' {
			if punct && len(chars) > 0 {
				chars = append(chars, '_')
			}
			if c < 128 {
				chars = append(chars, c)
			}
			punct = false
		} else {
			punct = true
		}
	}
	return string(chars)
}

// resolveEncodingAlias maps a normalized alias to its canonical codec name.
func resolveEncodingAlias(norm string) string {
	if canon, ok := encodingsAliasTable[norm]; ok {
		return canon
	}
	if canon, ok := encodingsAliasTable[strings.ReplaceAll(norm, ".", "_")]; ok {
		return canon
	}
	return norm
}

// createEncodingsModule builds the top-level encodings package.
func (e *Engine) createEncodingsModule() val.Value {
	modVal := val.NewModuleVal("encodings", "")
	mod := modVal.AsModule()
	mod.Dict.Set(val.InternString("__path__"), val.NewListVal())

	mod.Dict.Set(val.InternString("normalize_encoding"), val.NewModuleFuncVal("normalize_encoding", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "normalize_encoding() takes 1 argument"))
			return val.NoneVal()
		}
		if args[0].IsBytes() {
			return val.NewStringVal(normalizeEncodingName(string(args[0].AsBytes().Data)))
		}
		if !args[0].IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "normalize_encoding() argument must be str or bytes"))
			return val.NoneVal()
		}
		return val.NewStringVal(normalizeEncodingName(args[0].AsString()))
	}))

	mod.Dict.Set(val.InternString("search_function"), val.NewModuleFuncVal("search_function", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsAnyString() {
			return val.NoneVal()
		}
		norm := normalizeEncodingName(args[0].AsString())
		canon := resolveEncodingAlias(norm)
		if modName, codecInfoName, ok := val.CanonicalCodecName(canon); ok {
			return makeCodecInfoForName(modName, codecInfoName)
		}
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("aliases"), e.createEncodingsAliasesModule())
	return modVal
}

// createDynamicEncodingSubmodule builds an encodings.<leaf> native submodule
// on demand for any supported codec without shipping .py stdlib overlays.
func (e *Engine) createDynamicEncodingSubmodule(leaf string) (val.Value, bool) {
	modName, codecInfoName, ok := val.CanonicalCodecName(leaf)
	if !ok {
		return val.NoneVal(), false
	}
	fullName := "encodings." + leaf
	modVal := val.NewModuleVal(fullName, "")
	mod := modVal.AsModule()
	mod.Package = "encodings"
	mod.Dict.Set(val.InternString("__package__"), val.InternString("encodings"))

	ci := makeCodecInfoForName(modName, codecInfoName)
	ciInst := ci.AsInstance()
	encFn, _ := ciInst.GetAttr(val.InternString("encode"))
	decFn, _ := ciInst.GetAttr(val.InternString("decode"))
	incEnc, _ := ciInst.GetAttr(val.InternString("incrementalencoder"))
	incDec, _ := ciInst.GetAttr(val.InternString("incrementaldecoder"))

	codecCls := val.MustNewType("Codec", []*val.PyType{val.ObjectType}, nil)
	codecCls.Dict.Set(val.InternString("encode"), val.NewBuiltinFuncVal("Codec.encode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			return ctx.Call(encFn, args, kwnames)
		}
		return ctx.Call(encFn, args[1:], kwnames)
	}))
	codecCls.Dict.Set(val.InternString("decode"), val.NewBuiltinFuncVal("Codec.decode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			return ctx.Call(decFn, args, kwnames)
		}
		return ctx.Call(decFn, args[1:], kwnames)
	}))
	codecCls.InvalidateVersion()

	mod.Dict.Set(val.InternString("Codec"), val.TypeVal(codecCls))
	mod.Dict.Set(val.InternString("IncrementalEncoder"), incEnc)
	mod.Dict.Set(val.InternString("IncrementalDecoder"), incDec)
	mod.Dict.Set(val.InternString("StreamWriter"), val.TypeVal(codecCls))
	mod.Dict.Set(val.InternString("StreamReader"), val.TypeVal(codecCls))
	mod.Dict.Set(val.InternString("getregentry"), val.NewModuleFuncVal("getregentry", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return ci
	}))
	if tbl, hasTbl := val.CharmapDecodingTable(modName); hasTbl {
		mod.Dict.Set(val.InternString("decoding_table"), val.NewStringVal(tbl))
	}
	return modVal, true
}
