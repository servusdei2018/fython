package compiler

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/vm"
)

func TestClosureSiblingCaptureFycVersion(t *testing.T) {
	if vm.FycVersion != 14 {
		t.Fatalf("FycVersion = %d, want 14", vm.FycVersion)
	}
}

func TestClosureSiblingCapture(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "sibling shares inner freevar",
			src: `
def outer(flag=True, extra=None):
    def mid(self):
        def sib():
            return self
        def inner():
            if flag:
                return self
            return extra
        return sib(), inner()
    return mid

assert outer(True, 42)("ok") == ("ok", "ok")
assert outer(False, 42)("ok") == ("ok", 42)
RESULT = "ok"
`,
		},
		{
			name: "sibling inside comprehension shares inner freevar",
			src: `
def outer(flag=True, extra=None):
    def mid(self):
        sibs = [lambda: self for _ in (1,)]
        def inner():
            if flag:
                return self
            return extra
        return sibs[0](), inner()
    return mid

assert outer(True, 99)("val") == ("val", "val")
assert outer(False, 99)("val") == ("val", 99)
RESULT = "ok"
`,
		},
		{
			name: "three-level nested sibling capture with multiple outer vars",
			src: `
def outer(a, b, flag):
    def mid(x, y):
        def sib():
            return (x, y)
        def inner():
            if flag:
                return (a, x)
            return (b, y)
        return sib(), inner()
    return mid

assert outer(1, 2, True)(10, 20) == ((10, 20), (1, 10))
assert outer(1, 2, False)(10, 20) == ((10, 20), (2, 20))
RESULT = "ok"
`,
		},
		{
			name: "deep comprehension sibling capture",
			src: `
def outer(flag, fallback):
    def mid(item):
        makers = [(lambda i=i: (i, item)) for i in range(2)]
        def inner():
            return item if flag else fallback
        return [m() for m in makers], inner()
    return mid

assert outer(True, "fb")("it") == ([(0, "it"), (1, "it")], "it")
assert outer(False, "fb")("it") == ([(0, "it"), (1, "it")], "fb")
RESULT = "ok"
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runScopeCaptureCase(t, tc.src)
		})
	}
}
