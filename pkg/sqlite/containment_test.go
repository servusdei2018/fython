package sqlite

import (
	"strings"
	"testing"
	"time"
)

func TestMalformedNoPanic(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	cases := []string{
		"select count( from t",
		`create table " (a)`,
		"insert into t values",
		"select '",
		"CREATE",
		"DROP",
		"CREATE TABLE",
		"DROP TABLE",
		"INSERT INTO t",
		"CREATE TABLE t",
		"select count(",
		"select sum(",
	}
	for _, q := range cases {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panic for %q: %v", q, r)
				}
			}()
			_, _ = db.Execute(q, nil, nil)
		}()
	}
}

func TestGlobLinear(t *testing.T) {
	if matchLike("aaaaaaaaaaaaaaaaaaaa", strings.Repeat("%", 18)+"Q") {
		t.Fatal("expected no match")
	}
	start := time.Now()
	for range 20 {
		if matchLike("aaaaaaaaaaaaaaaaaaaa", strings.Repeat("%", 18)+"Q") {
			t.Fatal("expected no match")
		}
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("globMatch too slow, likely exponential")
	}
	if !matchLike("hello", "h%o") {
		t.Fatal("expected match h percent o")
	}
	if !matchLike("hello", "h_llo") {
		t.Fatal("expected match h_llo")
	}
}
