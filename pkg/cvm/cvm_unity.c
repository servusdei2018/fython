//go:build cvm && cgo

/*
 * Unity translation unit for the C23 VM backend.
 * Compiling all CVM modules together enables cross-module inlining and
 * whole-VM Clang PGO while keeping individual source files cleanly organized
 * under pkg/cvm/cvm_src/.
 */

#include "cvm_src/cvm_alloc.c"
#include "cvm_src/cvm_gc.c"
#include "cvm_src/cvm_dict.c"
#include "cvm_src/cvm_shape.c"
#include "cvm_src/cvm_bigint.c"
#include "cvm_src/cvm_bytes.c"
#include "cvm_src/cvm_str.c"
#include "cvm_src/cvm_seq.c"
#include "cvm_src/cvm_exc.c"
#include "cvm_src/cvm_code.c"
#include "cvm_src/cvm_module.c"
#include "cvm_src/cvm_type.c"
#include "cvm_src/cvm_gen.c"
#include "cvm_src/cvm_async.c"
#include "cvm_src/cvm_builtins.c"
#include "cvm_src/cvm_bridge.c"
#include "cvm_src/cvm_json.c"
#include "cvm_src/cvm_sre.c"
#include "cvm_src/cvm_operator.c"
#include "cvm_src/cvm_datetime.c"
#include "cvm_src/cvm_functools.c"
#include "cvm_src/cvm_typing.c"
#include "cvm_src/cvm_ast.c"
#include "cvm_src/cvm_ffi.c"
#include "cvm_src/cvm_io.c"
#include "cvm_src/cvm_vm.c"
#include "cvm_src/cvm_jit_x64.c"
