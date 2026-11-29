package vm_test

import (
	"testing"
)

// Commit 4: sqlite3 integrity, transactions, iteration, bindings, metadata.
// Verified against benchmarks/.venv/bin/python 3.15.2.
func TestSqlite3Parity(t *testing.T) {
	runSnippet(t, `
import sqlite3

# S6: UNIQUE / PRIMARY KEY enforcement
con = sqlite3.connect(":memory:")
cur = con.cursor()
cur.execute("CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT UNIQUE, v INT)")
cur.execute("INSERT INTO t VALUES (1, 'a', 1)")
try:
    cur.execute("INSERT INTO t VALUES (1, 'b', 2)")
    assert False, "expected IntegrityError for duplicate PK"
except sqlite3.IntegrityError as e:
    assert str(e) == "UNIQUE constraint failed: t.id", str(e)
try:
    cur.execute("INSERT INTO t VALUES (2, 'a', 3)")
    assert False, "expected IntegrityError for duplicate UNIQUE"
except sqlite3.IntegrityError as e:
    assert str(e) == "UNIQUE constraint failed: t.name", str(e)
cur.execute("INSERT INTO t VALUES (2, 'b', 3)")
try:
    cur.execute("UPDATE t SET name='a' WHERE id=2")
    assert False, "expected IntegrityError for duplicate UPDATE"
except sqlite3.IntegrityError as e:
    assert str(e) == "UNIQUE constraint failed: t.name", str(e)
cur.execute("UPDATE t SET name='b' WHERE id=2")
cur.execute("UPDATE t SET v=9 WHERE id=2")
cur.execute("CREATE TABLE n (x UNIQUE)")
cur.execute("INSERT INTO n VALUES (NULL)")
cur.execute("INSERT INTO n VALUES (NULL)")
assert cur.execute("SELECT COUNT(*) FROM n").fetchone() == (2,)
assert cur.execute("SELECT COUNT(*) FROM t").fetchone() == (2,)

# S7: transactions, isolation_level, autocommit, in_transaction, with
con = sqlite3.connect(":memory:")
assert con.isolation_level == ""
assert con.in_transaction is False
cur = con.cursor()
cur.execute("CREATE TABLE a (x)")
assert con.in_transaction is False
cur.execute("INSERT INTO a VALUES (1)")
assert con.in_transaction is True
con.commit()
assert con.in_transaction is False
cur.execute("INSERT INTO a VALUES (2)")
assert con.in_transaction is True
con.rollback()
assert con.in_transaction is False
assert cur.execute("SELECT x FROM a ORDER BY x").fetchall() == [(1,)]
with con:
    con.execute("INSERT INTO a VALUES (10)")
assert (10,) in cur.execute("SELECT x FROM a").fetchall()
try:
    with con:
        con.execute("INSERT INTO a VALUES (99)")
        raise ValueError("boom")
except ValueError:
    pass
assert (99,) not in cur.execute("SELECT x FROM a").fetchall()
con.execute("BEGIN")
assert con.in_transaction is True
con.execute("INSERT INTO a VALUES (20)")
con.execute("COMMIT")
assert (20,) in cur.execute("SELECT x FROM a").fetchall()
try:
    con.execute("BEGIN")
    con.execute("BEGIN")
    assert False, "expected OperationalError for nested BEGIN"
except sqlite3.OperationalError:
    pass
con.execute("ROLLBACK")
con2 = sqlite3.connect(":memory:", isolation_level=None)
assert con2.isolation_level is None
con2.execute("CREATE TABLE b (x)")
con2.execute("INSERT INTO b VALUES (1)")
assert con2.in_transaction is False
con2.isolation_level = "DEFERRED"
assert con2.isolation_level == "DEFERRED"
con2.execute("INSERT INTO b VALUES (2)")
assert con2.in_transaction is True
con2.rollback()
try:
    con2.isolation_level = 5
    assert False, "expected TypeError for bad isolation_level"
except TypeError as e:
    assert str(e) == "isolation_level must be str or None", str(e)
con3 = sqlite3.connect(":memory:")
assert con3.autocommit == -1
assert sqlite3.LEGACY_TRANSACTION_CONTROL == -1
con3.autocommit = True
assert con3.autocommit is True
con3.execute("CREATE TABLE c (x)")
con3.execute("INSERT INTO c VALUES (1)")
assert con3.in_transaction is False
con3.autocommit = False
con3.execute("INSERT INTO c VALUES (2)")
assert con3.in_transaction is True
con3.rollback()
try:
    con3.autocommit = "x"
    assert False, "expected ValueError for bad autocommit"
except ValueError as e:
    assert str(e) == "autocommit must be True, False, or sqlite3.LEGACY_TRANSACTION_CONTROL", str(e)

# S8: cursor iteration protocol
con = sqlite3.connect(":memory:")
con.row_factory = sqlite3.Row
cur = con.cursor()
cur.execute("CREATE TABLE t (a, b, c)")
cur.execute("INSERT INTO t VALUES (1, 'x', 2.5)")
cur.execute("INSERT INTO t VALUES (2, 'y', 3.5)")
seen = []
for r in cur.execute("SELECT a FROM t ORDER BY a"):
    seen.append(tuple(r))
assert seen == [(1,), (2,)], seen
it = iter(cur.execute("SELECT a FROM t ORDER BY a"))
assert tuple(next(it)) == (1,)
assert tuple(next(it)) == (2,)
try:
    next(it)
    assert False, "expected StopIteration"
except StopIteration:
    pass

# S10: Row equality, hashing, slicing, repr
r1 = cur.execute("SELECT * FROM t ORDER BY a").fetchone()
r2 = cur.execute("SELECT * FROM t ORDER BY a").fetchone()
assert (r1 == r2) is True
assert (r1 != r2) is False
assert (r1 == (1, 'x', 2.5)) is False
assert ((1, 'x', 2.5) == r1) is False
assert (r1 != (1, 'x', 2.5)) is True
assert (r1 == "foo") is False
assert hash(r1) == hash(r2)
d = {r1: "v"}
assert d[r2] == "v"
assert r1[0:2] == (1, 'x')
assert isinstance(r1[0:2], tuple)
assert r1[:] == (1, 'x', 2.5)
assert r1[::2] == (1, 2.5)
assert len(r1) == 3
assert r1.keys() == ['a', 'b', 'c']
assert r1['b'] == 'x'
assert repr(r1).startswith("<sqlite3.Row object at 0x"), repr(r1)

# S9: connect() validation
try:
    sqlite3.connect(None)
    assert False, "expected TypeError for None"
except TypeError as e:
    assert str(e) == "expected str, bytes or os.PathLike object, not NoneType", str(e)
try:
    sqlite3.connect(123)
    assert False, "expected TypeError for int"
except TypeError as e:
    assert str(e) == "expected str, bytes or os.PathLike object, not int", str(e)
try:
    sqlite3.connect(":memory:", "x", "y", "z", "a", "b", "c", "d")
    assert False, "expected TypeError for positionals"
except TypeError as e:
    assert "at most 1 positional" in str(e)
try:
    sqlite3.connect(":memory:", foo=1)
    assert False, "expected TypeError for bad kwarg"
except TypeError as e:
    assert "unexpected keyword argument 'foo'" in str(e)
try:
    sqlite3.connect()
    assert False, "expected TypeError for missing"
except TypeError:
    pass

# S11: exact binding counts and supported types
con = sqlite3.connect(":memory:")
cur = con.cursor()
try:
    cur.execute("SELECT ?", (1, 2))
    assert False
except sqlite3.ProgrammingError as e:
    assert "uses 1, and there are 2 supplied" in str(e)
try:
    cur.execute("SELECT ?", ())
    assert False
except sqlite3.ProgrammingError as e:
    assert "uses 1, and there are 0 supplied" in str(e)
try:
    cur.execute("SELECT 1", (1, 2))
    assert False
except sqlite3.ProgrammingError as e:
    assert "uses 0, and there are 2 supplied" in str(e)
try:
    cur.execute("SELECT :x")
    assert False
except sqlite3.ProgrammingError as e:
    assert "uses 1, and there are 0 supplied" in str(e)
try:
    cur.execute("SELECT :x", {})
    assert False
except sqlite3.ProgrammingError as e:
    assert str(e) == "You did not supply a value for binding parameter :x.", repr(str(e))
try:
    cur.execute("SELECT ?", (object(),))
    assert False
except sqlite3.ProgrammingError as e:
    assert "type 'object' is not supported" in str(e)
try:
    cur.execute("SELECT ?", 1)
    assert False
except sqlite3.ProgrammingError as e:
    assert "parameters are of unsupported type" in str(e)
con.execute("CREATE TABLE b2 (data BLOB)")
con.execute("INSERT INTO b2 VALUES (?)", (b"hi",))
assert con.execute("SELECT * FROM b2").fetchall() == [(b"hi",)]
con.execute("CREATE TABLE c2 (v)")
con.execute("INSERT INTO c2 VALUES (?)", (True,))
assert con.execute("SELECT * FROM c2").fetchall() == [(1,)]

# S12: cumulative total_changes, rowcount -1 for SELECT, lastrowid preserved
con = sqlite3.connect(":memory:")
cur = con.cursor()
cur.execute("CREATE TABLE t (a)")
assert cur.rowcount == -1
assert cur.lastrowid == 0
assert cur.description is None
cur.execute("INSERT INTO t VALUES (1)")
cur.execute("INSERT INTO t VALUES (2)")
assert con.total_changes == 2
cur.execute("UPDATE t SET a = 5")
assert con.total_changes == 4
assert cur.rowcount == 2
assert cur.lastrowid == 2
cur.execute("SELECT * FROM t")
assert cur.rowcount == -1
assert cur.lastrowid == 2
assert con.total_changes == 4
con.rollback()
assert con.total_changes == 4
assert con.in_transaction is False
cur.execute("DELETE FROM t WHERE a = 5")
assert cur.rowcount == 0
cur.execute("INSERT INTO t VALUES (7)")
assert cur.execute("SELECT * FROM t").fetchall() == [(7,)]
cur.execute("DELETE FROM t")
assert cur.rowcount == 1
assert con.total_changes == 6

# S13: single-statement execute, multi-statement executescript
try:
    cur.execute("SELECT 1; SELECT 2")
    assert False, "expected ProgrammingError for multi-statement"
except sqlite3.ProgrammingError as e:
    assert str(e) == "You can only execute one statement at a time.", repr(str(e))
cur.execute("SELECT 1;")
assert cur.fetchall() == [(1,)]
cur.executescript("CREATE TABLE s (x); INSERT INTO s VALUES (1); INSERT INTO s VALUES (2);")
assert cur.execute("SELECT x FROM s ORDER BY x").fetchall() == [(1,), (2,)]

# S14: PRAGMA, SAVEPOINT, arraysize, cursor row_factory
cur.execute("CREATE TABLE p (a INT, b TEXT)")
assert [dd[0] for dd in cur.execute("PRAGMA table_info(p)").description] == ['cid', 'name', 'type', 'notnull', 'dflt_value', 'pk']
assert [tuple(rr) for rr in cur.execute("PRAGMA table_info(p)").fetchall()] == [(0, 'a', 'INT', 0, None, 0), (1, 'b', 'TEXT', 0, None, 0)]
assert [dd[0] for dd in cur.execute("PRAGMA table_list").description] == ['schema', 'name', 'type', 'ncol', 'wr', 'strict']
assert 'p' in [rr[1] for rr in cur.execute("PRAGMA table_list").fetchall()]
assert cur.execute("PRAGMA table_info(p)").rowcount == -1
con.execute("CREATE TABLE a2 (x)")
con.execute("INSERT INTO a2 VALUES (1)")
con.execute("SAVEPOINT sp1")
con.execute("INSERT INTO a2 VALUES (2)")
con.execute("ROLLBACK TO sp1")
assert cur.execute("SELECT x FROM a2 ORDER BY x").fetchall() == [(1,)]
con.execute("INSERT INTO a2 VALUES (3)")
con.execute("RELEASE sp1")
assert con.in_transaction is True
assert cur.execute("SELECT x FROM a2 ORDER BY x").fetchall() == [(1,), (3,)]
con.rollback()
assert cur.execute("SELECT x FROM a2 ORDER BY x").fetchall() == []
con.execute("SAVEPOINT sp2")
con.execute("INSERT INTO a2 VALUES (10)")
con.execute("RELEASE sp2")
assert con.in_transaction is False
assert cur.execute("SELECT x FROM a2 ORDER BY x").fetchall() == [(10,)]
try:
    con.execute("ROLLBACK TO nosuch")
    assert False
except sqlite3.OperationalError as e:
    assert "no such savepoint" in str(e)
try:
    con.execute("RELEASE nosuch")
    assert False
except sqlite3.OperationalError as e:
    assert "no such savepoint" in str(e)
c2 = con.cursor()
assert c2.arraysize == 1
c2.arraysize = 5
assert c2.arraysize == 5
c2.execute("CREATE TABLE IF NOT EXISTS f (x)")
c2.execute("INSERT INTO f VALUES (1)")
c2.execute("INSERT INTO f VALUES (2)")
c2.execute("INSERT INTO f VALUES (3)")
c2.execute("SELECT x FROM f ORDER BY x")
assert c2.fetchmany(2) == [(1,), (2,)]
assert c2.fetchmany(2) == [(3,)]
try:
    c2.arraysize = "x"
    assert False
except TypeError:
    pass
con.row_factory = sqlite3.Row
c3 = con.cursor()
assert c3.row_factory is sqlite3.Row
assert c2.row_factory is None
c2.row_factory = tuple
assert c2.row_factory is tuple
assert c3.row_factory is sqlite3.Row
`)
}
