package vm

import "bytes"

// NormalizePythonSource exposes the source normalization pass to other
// frontends (for example the CVM import/compile bridge) that share the
// protected compiler lexer.
func NormalizePythonSource(src []byte) []byte {
	return normalizePythonSource(src)
}

// normalizePythonSource rewrites float literals that have no fractional digits
// before an exponent (for example "1.e-5") into their equivalent "1.0e-5" form.
// The compiler lexer treats "1." followed by an identifier character as an
// integer attribute access, so normalizing here keeps source parsing general
// without changing the lexer itself.
func normalizePythonSource(src []byte) []byte {
	if !bytes.Contains(src, []byte(".e")) && !bytes.Contains(src, []byte(".E")) {
		return src
	}
	n := len(src)
	out := make([]byte, 0, n+8)
	isIdent := func(b byte) bool {
		return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
	}
	isHex := func(b byte) bool {
		return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
	}
	for i := 0; i < n; {
		c := src[i]
		if c == '#' {
			j := i + 1
			for j < n && src[j] != '\n' {
				j++
			}
			out = append(out, src[i:j]...)
			i = j
			continue
		}
		if c == '\'' || c == '"' {
			q := c
			triple := i+2 < n && src[i+1] == q && src[i+2] == q
			j := i + 1
			if triple {
				j = i + 3
				for j < n {
					if src[j] == '\\' {
						j += 2
						continue
					}
					if j+2 < n && src[j] == q && src[j+1] == q && src[j+2] == q {
						j += 3
						break
					}
					j++
				}
				if j > n {
					j = n
				}
			} else {
				for j < n {
					if src[j] == '\\' {
						j += 2
						continue
					}
					if src[j] == q {
						j++
						break
					}
					if src[j] == '\n' {
						break
					}
					j++
				}
				if j > n {
					j = n
				}
			}
			out = append(out, src[i:j]...)
			i = j
			continue
		}
		if c >= '0' && c <= '9' && (i == 0 || (!isIdent(src[i-1]) && src[i-1] != '.')) {
			j := i
			if c == '0' && j+1 < n && (src[j+1] == 'x' || src[j+1] == 'X' || src[j+1] == 'b' || src[j+1] == 'B' || src[j+1] == 'o' || src[j+1] == 'O') {
				j += 2
				for j < n && (isHex(src[j]) || src[j] == '_') {
					j++
				}
				out = append(out, src[i:j]...)
				i = j
				continue
			}
			for j < n && ((src[j] >= '0' && src[j] <= '9') || src[j] == '_') {
				j++
			}
			if j < n && src[j] == '.' && j+1 < n && (src[j+1] == 'e' || src[j+1] == 'E') {
				m := j + 2
				if m < n && (src[m] == '+' || src[m] == '-') {
					m++
				}
				if m < n && src[m] >= '0' && src[m] <= '9' {
					out = append(out, src[i:j+1]...)
					out = append(out, '0')
					i = j + 1
					continue
				}
			}
			out = append(out, src[i:j]...)
			i = j
			continue
		}
		out = append(out, c)
		i++
	}
	return out
}
