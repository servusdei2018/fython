//go:build cvm && cgo

package cvm

import (
	"embed"
	"path/filepath"
)

// Precompiled .fyc v14 bytecode for the upstream CPython 3.15 re package.
// Every load validates the on-disk source size and SHA-256 against the fyc
// header and falls back to normal source compilation on any mismatch.
//
//go:embed cvm_re_cache/*.fyc
var embeddedReCacheFS embed.FS

func embeddedReCacheBytes(filePath string) ([]byte, bool) {
	if filepath.Base(filepath.Dir(filePath)) != "re" {
		return nil, false
	}
	base := filepath.Base(filePath)
	if base != "__init__.py" && base != "_constants.py" && base != "_casefix.py" &&
		base != "_compiler.py" && base != "_parser.py" {
		return nil, false
	}
	data, err := embeddedReCacheFS.ReadFile("cvm_re_cache/" + base[:len(base)-3] + ".fyc")
	if err != nil {
		return nil, false
	}
	return data, true
}
