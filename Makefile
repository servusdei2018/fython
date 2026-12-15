.PHONY: all build build-cvm build-cvm-pgo test-cvm test-cvm-asan pgo-profile build-pgo test lint format clean shim test-extensions loop-metrics loop-metrics-bin loop-metrics-pgo

export GOTOOLCHAIN ?= go1.27.0

BIN_DIR := bin
BINARY := $(BIN_DIR)/fython
PGO_PROFILE ?= $(BIN_DIR)/default.pgo
SRC := ./cmd/fython
SHIM_SRC := shim/fython_abi3_shim.c
SHIM_OUT := shim/libfython_abi3.so
SHIM_DYLIB := shim/libfython_abi3.dylib
SHIM_DLL := shim/python315.dll
TEST_EXT_SRC := testdata/capi/fython_testext.c
TEST_EXT_MULTI_SRC := testdata/capi/fython_testext_multi.c
EXT_DIR := testdata/capi/build
# Compute CPython extension suffix for the host (e.g. .cpython-315-x86_64-linux-gnu.so)
EXT_SUFFIX := $(shell python3-config --extension-suffix 2>/dev/null || echo .so)

# Go's build cache hashes the files directly in pkg/cvm but not the
# pkg/cvm/cvm_src/*.c unity sources included by pkg/cvm/cvm_unity.c, so an
# edit there can silently reuse a stale C object. Fold a content hash of all
# CVM inputs into CGO_CPPFLAGS: the define is part of the pkg/cvm action ID,
# so a unity-source edit recompiles only pkg/cvm and keeps the stdlib cached.
CVM_SRCS := $(wildcard pkg/cvm/*.go pkg/cvm/*.h pkg/cvm/*.c pkg/cvm/cvm_src/*.c)
CVM_UNITY_HASH := $(shell cat $(CVM_SRCS) 2>/dev/null | (sha256sum 2>/dev/null || shasum -a 256) | awk '{print $$1}')
ifeq ($(CVM_UNITY_HASH),)
$(error CVM_UNITY_HASH is empty: sha256sum or shasum is required)
endif

all: lint test build

build:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -o $(BINARY) $(SRC)

build-cvm:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=1 CC=clang CGO_CFLAGS="-march=native" CGO_CPPFLAGS="-DCVM_UNITY_HASH=$(CVM_UNITY_HASH)" GOTOOLCHAIN=go1.27.0 go build -tags cvm -o $(BIN_DIR)/fython-cvm $(SRC)

build-cvm-pgo:
	@mkdir -p $(BIN_DIR) /tmp/fython-cvm-pgo
	@rm -f /tmp/fython-cvm-pgo/*.profraw /tmp/fython-cvm-pgo/cvm.profdata
	CGO_ENABLED=1 CC=clang CGO_CFLAGS="-march=native -fprofile-instr-generate -DCVM_PGO_GEN" CGO_CPPFLAGS="-DCVM_UNITY_HASH=$(CVM_UNITY_HASH)" CGO_LDFLAGS="-fprofile-instr-generate" GOTOOLCHAIN=go1.27.0 go build -tags cvm -o /tmp/fython-cvm-pgo/fython-cvm-gen $(SRC)
	@SITE_PKGS=$$(echo benchmarks/.venv/lib/python*/site-packages); \
	for spec in "benchmarks/bench_jinja.py 3" "benchmarks/bench_web_asgi.py 3" "benchmarks/bench_etl_validation.py 5" "benchmarks/bench_rich_lex.py 3" "benchmarks/bench_packaging_resolve.py 2" "benchmarks/bench_nqueens.py 10" "benchmarks/bench_binary.py 10"; do \
		set -- $$spec; s="$$1"; n="$$2"; \
		i=0; while [ $$i -lt $$n ]; do \
			PYTHONHASHSEED=0 PYTHONDONTWRITEBYTECODE=1 PYTHONPATH="$$SITE_PKGS" LLVM_PROFILE_FILE="/tmp/fython-cvm-pgo/cvm-%p-%m.profraw" /tmp/fython-cvm-pgo/fython-cvm-gen "$$s" > /dev/null; \
			i=$$((i + 1)); \
		done; \
	done; \
	i=0; while [ $$i -lt 3 ]; do \
		PYTHONHASHSEED=0 PYTHONDONTWRITEBYTECODE=1 PYTHONPATH="$$SITE_PKGS" LLVM_PROFILE_FILE="/tmp/fython-cvm-pgo/cvm-%p-%m.profraw" /tmp/fython-cvm-pgo/fython-cvm-gen -c "import jinja2, rich, packaging"; \
		i=$$((i + 1)); \
	done
	llvm-profdata merge -output=/tmp/fython-cvm-pgo/cvm.profdata /tmp/fython-cvm-pgo/*.profraw
	CGO_ENABLED=1 CC=clang CGO_CFLAGS="-march=native -fprofile-instr-use=/tmp/fython-cvm-pgo/cvm.profdata -Wno-profile-instr-unprofiled -Wno-profile-instr-out-of-date" CGO_CPPFLAGS="-DCVM_UNITY_HASH=$(CVM_UNITY_HASH)" GOTOOLCHAIN=go1.27.0 go build -tags cvm -o $(BIN_DIR)/fython-cvm-pgo $(SRC)
	@rm -rf /tmp/fython-cvm-pgo

test-cvm:
	CGO_ENABLED=1 CC=clang GOTOOLCHAIN=go1.27.0 CGO_CPPFLAGS="-DCVM_UNITY_HASH=$(CVM_UNITY_HASH)" go test -tags cvm -count=1 ./pkg/cvm

test-cvm-asan:
	@mkdir -p /tmp/fython-cvm-asan-test
	clang -std=c23 -O1 -g -Wall -Wextra -Werror -DCVM_ASAN_MALLOC -fsanitize=address,undefined -fno-sanitize-recover=all pkg/cvm/cvm_unity.c pkg/cvm/testdata/cvm_c_test.c -lm -o /tmp/fython-cvm-asan-test/cvm_san_asanmalloc
	@rc=0; ASAN_OPTIONS=detect_leaks=1 UBSAN_OPTIONS=halt_on_error=1 /tmp/fython-cvm-asan-test/cvm_san_asanmalloc || rc=$$?; rm -f /tmp/fython-cvm-asan-test/cvm_san_asanmalloc; exit $$rc

pgo-profile: build
	python3 benchmarks/gen_pgo.py --binary $(BINARY) --output $(PGO_PROFILE)

build-pgo: pgo-profile
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -pgo=$(PGO_PROFILE) -o $(BINARY) $(SRC)

test:
	go test ./...

lint:
	golangci-lint run ./...

format:
	go fmt ./...
	@go tool goimports -local github.com/servusdei2018/fython -w cmd internal pkg

# Shim is pure C (no Python.h needed) — built separately so `go build ./...`
# stays CGO_ENABLED=0. fython loads it at runtime via purego when present.
shim: $(SHIM_OUT)

$(SHIM_OUT): $(SHIM_SRC)
	cc -fPIC -shared -o $@ $(SHIM_SRC)

shim-darwin: $(SHIM_DYLIB)

$(SHIM_DYLIB): $(SHIM_SRC)
	cc -fPIC -shared -o $@ $(SHIM_SRC)

shim-windows: $(SHIM_DLL)

$(SHIM_DLL): $(SHIM_SRC)
	cc -shared -o $@ $(SHIM_SRC)

# Test extensions built with system python3-devel (optional; tests skip if missing).
test-extensions: shim $(EXT_DIR)/fython_testext$(EXT_SUFFIX) $(EXT_DIR)/fython_testext_multi$(EXT_SUFFIX) $(EXT_DIR)/fython_testext.abi3.so

$(EXT_DIR)/fython_testext$(EXT_SUFFIX): $(TEST_EXT_SRC)
	@mkdir -p $(EXT_DIR)
	cc -fPIC -shared $$(python3-config --includes 2>/dev/null || echo -I/usr/include/python3.15) -o $@ $(TEST_EXT_SRC)

$(EXT_DIR)/fython_testext_multi$(EXT_SUFFIX): $(TEST_EXT_MULTI_SRC)
	@mkdir -p $(EXT_DIR)
	cc -fPIC -shared $$(python3-config --includes 2>/dev/null || echo -I/usr/include/python3.15) -o $@ $(TEST_EXT_MULTI_SRC)

$(EXT_DIR)/fython_testext.abi3.so: $(TEST_EXT_SRC)
	@mkdir -p $(EXT_DIR)
	cc -fPIC -shared -DPy_LIMITED_API=0x030A0000 $$(python3-config --includes 2>/dev/null || echo -I/usr/include/python3.15) -o $@ $(TEST_EXT_SRC)

clean:
	rm -rf $(BIN_DIR) $(SHIM_OUT) $(SHIM_DYLIB) $(SHIM_DLL) $(EXT_DIR)
	rm -f libfython_abi3.so

loop-metrics-bin:
	@go tool objdump -s 'VM..runLoopWithGlobals$$' $(BINARY) > /tmp/fython_loop.asm
	@grep -m1 'SUBQ' /tmp/fython_loop.asm || true
	@printf "gcWriteBarrier sites: "; grep -c 'runtime.gcWriteBarrier' /tmp/fython_loop.asm || true
	@python3 -c 'import re; addrs=[int(m,16) for m in re.findall(r"\t0x([0-9a-f]+)\t", open("/tmp/fython_loop.asm").read())]; print(f"code bytes: {addrs[-1]-addrs[0]}" if addrs else "code bytes: 0")'
	@rm -f /tmp/fython_loop.asm

loop-metrics: build loop-metrics-bin

loop-metrics-pgo: build-pgo loop-metrics-bin
