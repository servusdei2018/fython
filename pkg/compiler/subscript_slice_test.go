package compiler

import "testing"

func TestTupleSliceSubscriptParse(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"single_slice", "a[:]"},
		{"trailing_comma_slice", "a[:,]"},
		{"trailing_comma_int", "a[0,]"},
		{"two_dim_slice", "a[:, ::2]"},
		{"ellipsis_slice", "a[1:2, ..., ::-1]"},
		{"starred_slice", "a[*idx, :]"},
		{"store_subscr_tuple_slice", "a[0, :] = v"},
		{"del_subscr_tuple_slice", "del a[:, 1]"},
		{"empty_middle_step", "a[1::, :2:, ::]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			arena := NewASTArena(len(src))
			if _, err := Compile(src, arena); err != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.src, err)
			}
		})
	}
}
