package vm_test

import "testing"

// TestExceptionTableFusionTracebackParity warms functions that contain a
// try/except (so they carry a non-empty ExceptionTable) until Tier-1 runtime
// fusion kicks in, then verifies:
//   - the fused happy/exception paths still return the right values,
//   - a raise on a fused instruction inside the try reports the exact CPython
//     line/offset (tb_lineno / f_lineno),
//   - a raise outside the try range is not swallowed by that try's handler.
//
// Before the tier2.go gate was removed, these code objects were never handed
// to OptimizeCodeObject, so none of the runtime-only fusions below
// (OP_LOAD_FAST_CONST, OP_LOAD_GLOBAL_FAST) were exercised inside try/except.
func TestExceptionTableFusionTracebackParity(t *testing.T) {
	eng, v := runPySource(t, `
TABLE = {"a": 1, "b": 2}

def lookup(d):
    try:
        # LOAD_FAST + LOAD_CONST fuses to OP_LOAD_FAST_CONST inside the try.
        return d["a"]
    except KeyError:
        return "inner"

def lookup_multi(d, key):
    try:
        # LOAD_GLOBAL + LOAD_FAST fuses to OP_LOAD_GLOBAL_FAST across the
        # global table load and the parameter load.
        return TABLE[key]
    except (KeyError, NameError):
        return "miss"

# Raise from inside a try, then re-raise so the caller observes the traceback.
def boom(d):
    try:
        return d["missing"]
    except KeyError:
        raise

def global_boom(x):
    try:
        return UNDEFINED_NAME_QZX + x
    except NameError:
        raise

def boundary(d, propagate):
    try:
        return d["a"]
    except KeyError:
        if propagate:
            raise
        return "inner"

# Warm past tier2HotnessThreshold so the runtime fuser runs for these
# exception-carrying code objects.
for _ in range(40):
    assert lookup({"a": 10}) == 10
    assert lookup({}) == "inner"
    assert lookup_multi({"a": 1, "b": 2}, "a") == 1
    assert lookup_multi({"a": 1, "b": 2}, "z") == "miss"

    try:
        boom({})
    except KeyError as e:
        tb = e.__traceback__
        while tb.tb_next is not None:
            tb = tb.tb_next
        assert tb.tb_lineno == boom.__code__.co_firstlineno + 2, tb.tb_lineno
        assert tb.tb_frame.f_lineno == tb.tb_lineno
        assert isinstance(tb.tb_lasti, int) and tb.tb_lasti >= 0
    else:
        raise AssertionError("boom did not raise")

    try:
        global_boom(3)
    except NameError as e:
        tb = e.__traceback__
        while tb.tb_next is not None:
            tb = tb.tb_next
        assert tb.tb_lineno == global_boom.__code__.co_firstlineno + 2, tb.tb_lineno
        assert tb.tb_frame.f_lineno == tb.tb_lineno
    else:
        raise AssertionError("global_boom did not raise")

# A raise outside the protected range must propagate to the caller.
escaped = 0
for _ in range(40):
    assert boundary({"a": 5}, False) == 5
    assert boundary({}, False) == "inner"
    try:
        boundary({}, True)
    except KeyError:
        escaped += 1
    else:
        raise AssertionError("KeyError outside try escaped to the wrong handler")
assert escaped == 40, escaped
`)
	eng.ReleaseVM(v)
}
