package sqlite

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// stmtCacheCap bounds the parsed statement cache to avoid unbounded growth.
const stmtCacheCap = 128

// whereOperandKind classifies a compiled predicate operand.
type whereOperandKind uint8

const (
	whereKindLit whereOperandKind = iota
	whereKindCol
	whereKindPosParam
	whereKindNamedParam
)

// whereOperand is a pre-resolved predicate operand: column index, positional
// placeholder ordinal within WHERE, named placeholder, or literal.
type whereOperand struct {
	kind   whereOperandKind
	colIdx int
	posIdx int
	name   string
	lit    Value
}

// whereAtom is a single compiled comparison.
type whereAtom struct {
	left  whereOperand
	right whereOperand
	op    string
}

// compiledPred is a pre-parsed WHERE clause. ok==false means fallback to
// evalWhere (mixed AND/OR, unsupported shapes like IN).
type compiledPred struct {
	atoms []whereAtom
	ops   []string
	ok    bool
}

// stmtPlan caches tokenization, binding counts, and compiled WHERE/ORDER BY.
type stmtPlan struct {
	tokens     []string
	kind       string
	tblLower   string
	numCols    int
	where      compiledPred
	whereBase  int
	orderIdx   int
	orderDesc  bool
	hasOrder   bool
	orderCol   string
	qCount     int
	namedNames []string
}

// Execute parses and runs a single SQL statement with optional positional and named parameters.
func (db *DB) Execute(sql string, params []Value, named map[string]Value) (*Result, error) {
	db.mu.Lock()
	defer db.mu.Unlock()

	// executemany-style multi-statement scripts are rejected here;
	// executescript is the only entry point that allows them.
	nonEmpty := 0
	var single string
	for _, stmt := range splitStatements(sql) {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		nonEmpty++
		single = stmt
	}
	if nonEmpty == 0 {
		return &Result{}, nil
	}
	if nonEmpty > 1 {
		return nil, fmt.Errorf("ProgrammingError: You can only execute one statement at a time%s", ".")
	}

	trimmed := strings.TrimSpace(single)
	if trimmed == "" {
		return &Result{}, nil
	}

	// Fast path: bounded statement cache for repeated parameterized statements.
	if plan := db.getStmtPlan(trimmed); plan != nil {
		if tbl, ok := db.tables[plan.tblLower]; !ok || len(tbl.Columns) != plan.numCols {
			delete(db.stmtCache, trimmed)
		} else {
			if err := checkBindingsCached(plan.qCount, plan.namedNames, params, named); err != nil {
				return nil, err
			}
			switch plan.kind {
			case "SELECT":
				if _, ok := db.tables[plan.tblLower]; ok {
					return db.execSelectPlan(plan, params, named)
				}
			case "UPDATE":
				return db.execUpdatePlan(plan, params, named)
			case "DELETE":
				return db.execDeletePlan(plan, params, named)
			case "INSERT":
				return db.execInsert(plan.tokens, params, named)
			}
		}
	}

	// Transaction control statements
	tokens := tokenize(trimmed)
	if len(tokens) == 0 {
		return &Result{}, nil
	}
	switch strings.ToUpper(tokens[0]) {
	case "BEGIN":
		if db.inTx {
			return nil, errors.New("OperationalError: cannot start a transaction within a transaction")
		}
		db.snapshot = db.cloneTables()
		db.snapLastInsertID = db.lastInsertID
		db.snapRowsAffected = db.rowsAffected
		db.inTx = true
		db.txExplicit = true
		db.txSaveRoot = false
		return &Result{}, nil
	case "COMMIT", "END":
		if db.inTx {
			db.snapshot = nil
			db.savepoints = nil
			db.inTx = false
			db.txExplicit = false
			db.txSaveRoot = false
			if db.path != "" && db.path != ":memory:" {
				_ = db.saveFile()
			}
		}
		return &Result{}, nil
	case "ROLLBACK":
		if len(tokens) >= 3 && strings.ToUpper(tokens[1]) == "TO" {
			name := savepointName(tokens[2:])
			if err := db.RollbackTo(name); err != nil {
				return nil, err
			}
			return &Result{}, nil
		}
		if db.inTx {
			if db.snapshot != nil {
				db.tables = db.snapshot
				db.snapshot = nil
			}
			db.savepoints = nil
			db.inTx = false
			db.txExplicit = false
			db.txSaveRoot = false
			db.lastInsertID = db.snapLastInsertID
			db.rowsAffected = db.snapRowsAffected
			db.clearStmtCache()
		}
		return &Result{}, nil
	case "SAVEPOINT":
		if len(tokens) < 2 {
			return nil, errors.New("OperationalError: missing savepoint name")
		}
		db.Savepoint(savepointName(tokens[1:]))
		return &Result{}, nil
	case "RELEASE":
		if len(tokens) < 2 {
			return nil, errors.New("OperationalError: missing savepoint name")
		}
		start := 1
		if strings.ToUpper(tokens[1]) == "SAVEPOINT" {
			start = 2
		}
		if start >= len(tokens) {
			return nil, errors.New("OperationalError: missing savepoint name")
		}
		if err := db.Release(savepointName(tokens[start:])); err != nil {
			return nil, err
		}
		return &Result{}, nil
	case "PRAGMA":
		return db.execPragma(tokens)
	}

	first := strings.ToUpper(tokens[0])
	switch first {
	case "CREATE":
		res, err := db.execCreateTable(tokens)
		if err == nil {
			db.clearStmtCache()
		}
		return res, err
	case "DROP":
		res, err := db.execDropTable(tokens)
		if err == nil {
			db.clearStmtCache()
		}
		return res, err
	case "INSERT":
		res, err := db.execInsert(tokens, params, named)
		if err == nil {
			db.cacheInsertPlan(trimmed, tokens)
		}
		return res, err
	case "SELECT":
		res, err := db.execSelect(tokens, params, named)
		if err == nil {
			db.cacheSelectPlan(trimmed, tokens)
		}
		return res, err
	case "UPDATE":
		res, err := db.execUpdate(tokens, params, named)
		if err == nil {
			db.cacheUpdatePlan(trimmed, tokens)
		}
		return res, err
	case "DELETE":
		res, err := db.execDelete(tokens, params, named)
		if err == nil {
			db.cacheDeletePlan(trimmed, tokens)
		}
		return res, err
	default:
		return nil, fmt.Errorf("OperationalError: near %q: syntax error", tokens[0])
	}
}

// ExecuteScript executes multiple SQL statements separated by semicolons.
// Any pending transaction is committed first and the script itself runs in
// autocommit mode, matching CPython. Callers must not hold db.mu.
func (db *DB) ExecuteScript(script string) error {
	db.mu.Lock()
	if db.inTx {
		db.snapshot = nil
		db.savepoints = nil
		db.inTx = false
		db.txExplicit = false
		db.txSaveRoot = false
	}
	db.scriptMode = true
	db.mu.Unlock()

	for _, stmt := range splitStatements(script) {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if _, err := db.Execute(stmt, nil, nil); err != nil {
			db.mu.Lock()
			db.scriptMode = false
			db.mu.Unlock()
			return err
		}
	}

	db.mu.Lock()
	db.scriptMode = false
	if db.path != "" && db.path != ":memory:" {
		err := db.saveFile()
		db.mu.Unlock()
		return err
	}
	db.mu.Unlock()
	return nil
}

func splitStatements(script string) []string {
	var stmts []string
	var current strings.Builder
	inQuote := false
	quoteChar := byte(0)

	for i := 0; i < len(script); i++ {
		ch := script[i]
		if inQuote {
			current.WriteByte(ch)
			if ch == quoteChar {
				if i+1 < len(script) && script[i+1] == quoteChar {
					current.WriteByte(script[i+1])
					i++
				} else {
					inQuote = false
				}
			}
		} else {
			switch ch {
			case '\'', '"':
				inQuote = true
				quoteChar = ch
				current.WriteByte(ch)
			case ';':
				stmts = append(stmts, current.String())
				current.Reset()
			default:
				current.WriteByte(ch)
			}
		}
	}
	if current.Len() > 0 {
		stmts = append(stmts, current.String())
	}
	return stmts
}

func tokenize(sql string) []string {
	var tokens []string
	var cur strings.Builder
	inQuote := false
	quoteChar := byte(0)

	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}

	for i := 0; i < len(sql); i++ {
		ch := sql[i]
		if inQuote {
			cur.WriteByte(ch)
			if ch == quoteChar {
				if i+1 < len(sql) && sql[i+1] == quoteChar {
					cur.WriteByte(sql[i+1])
					i++
				} else {
					inQuote = false
					flush()
				}
			}
			continue
		}

		if unicode.IsSpace(rune(ch)) {
			flush()
			continue
		}

		if ch == '\'' || ch == '"' || ch == '`' {
			flush()
			inQuote = true
			quoteChar = ch
			cur.WriteByte(ch)
			continue
		}

		if ch == '(' || ch == ')' || ch == ',' || ch == ';' {
			flush()
			tokens = append(tokens, string(ch))
			continue
		}

		if ch == '=' || ch == '<' || ch == '>' || ch == '!' {
			flush()
			if i+1 < len(sql) {
				next := sql[i+1]
				if (ch == '<' && (next == '=' || next == '>')) ||
					(ch == '>' && next == '=') ||
					(ch == '!' && next == '=') ||
					(ch == '=' && next == '=') {
					tokens = append(tokens, string([]byte{ch, next}))
					i++
					continue
				}
			}
			tokens = append(tokens, string(ch))
			continue
		}

		cur.WriteByte(ch)
	}
	flush()
	return tokens
}

func cleanIdentifier(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (strings.HasPrefix(s, "\"") && strings.HasSuffix(s, "\"")) ||
			(strings.HasPrefix(s, "`") && strings.HasSuffix(s, "`")) ||
			(strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]")) {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func errNearToken(tok string) error {
	return fmt.Errorf("OperationalError: near %q: syntax error", tok)
}

func errNearGeneric() error {
	return errors.New("OperationalError: near \"\": syntax error")
}

func innerFuncArg(item string, prefixLen int) (string, bool) {
	if len(item) < prefixLen+2 {
		return "", false
	}
	if !strings.HasSuffix(item, ")") {
		return "", false
	}
	return strings.TrimSpace(item[prefixLen : len(item)-1]), true
}

// CREATE TABLE [IF NOT EXISTS] name (col1 type, col2 type ...)
func (db *DB) execCreateTable(tokens []string) (*Result, error) {
	if len(tokens) < 2 || strings.ToUpper(tokens[1]) != "TABLE" {
		if len(tokens) >= 2 {
			return nil, fmt.Errorf("OperationalError: near %q: syntax error", tokens[1])
		}
		if len(tokens) == 1 {
			return nil, fmt.Errorf("OperationalError: near %q: syntax error", tokens[0])
		}
		return nil, errNearGeneric()
	}
	idx := 2
	ifNotExists := false
	if idx+2 < len(tokens) && strings.ToUpper(tokens[idx]) == "IF" && strings.ToUpper(tokens[idx+1]) == "NOT" && strings.ToUpper(tokens[idx+2]) == "EXISTS" {
		ifNotExists = true
		idx += 3
	}

	if idx >= len(tokens) {
		return nil, errors.New("OperationalError: missing table name in CREATE TABLE")
	}
	tableName := cleanIdentifier(tokens[idx])
	lowerName := strings.ToLower(tableName)
	idx++

	if _, exists := db.tables[lowerName]; exists {
		if ifNotExists {
			return &Result{}, nil
		}
		return nil, fmt.Errorf("OperationalError: table %s already exists", tableName)
	}

	if idx >= len(tokens) || tokens[idx] != "(" {
		if idx < len(tokens) {
			return nil, fmt.Errorf("OperationalError: near %q: syntax error", tokens[idx])
		}
		return nil, errors.New("OperationalError: near \"(\": syntax error")
	}
	idx++

	// Parse column definitions
	var cols []Column
	colIdx := make(map[string]int)

	for idx < len(tokens) && tokens[idx] != ")" {
		if tokens[idx] == "," {
			idx++
			continue
		}
		// Table-level PRIMARY KEY (col, ...) constraint: mark the columns.
		if strings.ToUpper(tokens[idx]) == "PRIMARY" && idx+1 < len(tokens) && strings.ToUpper(tokens[idx+1]) == "KEY" {
			idx += 2
			var pkCols []int
			if idx < len(tokens) && tokens[idx] == "(" {
				idx++
				for idx < len(tokens) && tokens[idx] != ")" {
					if tokens[idx] == "," {
						idx++
						continue
					}
					pName := cleanIdentifier(tokens[idx])
					idx++
					if ci, ok := colIdx[strings.ToLower(pName)]; ok {
						cols[ci].PrimaryKey = true
						pkCols = append(pkCols, ci)
					}
				}
				if idx < len(tokens) && tokens[idx] == ")" {
					idx++
				}
			}
			if len(pkCols) == 1 && strings.Contains(strings.ToUpper(cols[pkCols[0]].Type), "INT") {
				cols[pkCols[0]].AutoInc = true
			}
			continue
		}
		// Table-level UNIQUE (col, ...) constraint: mark the columns.
		if strings.ToUpper(tokens[idx]) == "UNIQUE" {
			idx++
			if idx < len(tokens) && tokens[idx] == "(" {
				idx++
				for idx < len(tokens) && tokens[idx] != ")" {
					if tokens[idx] == "," {
						idx++
						continue
					}
					uName := cleanIdentifier(tokens[idx])
					idx++
					if ci, ok := colIdx[strings.ToLower(uName)]; ok {
						cols[ci].Unique = true
					}
				}
				if idx < len(tokens) && tokens[idx] == ")" {
					idx++
				}
			}
			continue
		}
		cName := cleanIdentifier(tokens[idx])
		idx++
		cType := "TEXT"
		pk := false
		autoInc := false
		unique := false

		for idx < len(tokens) && tokens[idx] != "," && tokens[idx] != ")" {
			u := strings.ToUpper(tokens[idx])
			switch {
			case u == "PRIMARY" && idx+1 < len(tokens) && strings.ToUpper(tokens[idx+1]) == "KEY":
				pk = true
				idx += 2
			case u == "AUTOINCREMENT":
				autoInc = true
				idx++
			case u == "UNIQUE":
				unique = true
				idx++
			case u == "NOT" && idx+1 < len(tokens) && strings.ToUpper(tokens[idx+1]) == "NULL":
				idx += 2
			case tokens[idx] == "(":
				depth := 1
				idx++
				for idx < len(tokens) && depth > 0 {
					switch tokens[idx] {
					case "(":
						depth++
					case ")":
						depth--
					}
					idx++
				}
			default:
				cType = u
				idx++
			}
		}

		if pk && strings.Contains(strings.ToUpper(cType), "INT") {
			autoInc = true
		}

		colIdx[strings.ToLower(cName)] = len(cols)
		cols = append(cols, Column{
			Name:       cName,
			Type:       cType,
			PrimaryKey: pk,
			AutoInc:    autoInc,
			Unique:     unique,
		})
	}

	db.tables[lowerName] = &Table{
		Name:        tableName,
		Columns:     cols,
		ColIndex:    colIdx,
		Rows:        nil,
		NextAutoInc: 1,
		PKCol:       -1,
	}
	db.tables[lowerName].initIndices()

	return &Result{}, nil
}

// DROP TABLE [IF EXISTS] name
func (db *DB) execDropTable(tokens []string) (*Result, error) {
	if len(tokens) < 2 || strings.ToUpper(tokens[1]) != "TABLE" {
		if len(tokens) >= 2 {
			return nil, fmt.Errorf("OperationalError: near %q: syntax error", tokens[1])
		}
		if len(tokens) == 1 {
			return nil, fmt.Errorf("OperationalError: near %q: syntax error", tokens[0])
		}
		return nil, errNearGeneric()
	}
	idx := 2
	ifExists := false
	if idx+1 < len(tokens) && strings.ToUpper(tokens[idx]) == "IF" && strings.ToUpper(tokens[idx+1]) == "EXISTS" {
		ifExists = true
		idx += 2
	}
	if idx >= len(tokens) {
		return nil, errors.New("OperationalError: missing table name in DROP TABLE")
	}
	tblName := cleanIdentifier(tokens[idx])
	lowerName := strings.ToLower(tblName)

	if _, ok := db.tables[lowerName]; !ok {
		if ifExists {
			return &Result{}, nil
		}
		return nil, fmt.Errorf("OperationalError: no such table: %s", tblName)
	}

	delete(db.tables, lowerName)
	return &Result{}, nil
}

// INSERT INTO table [(col1, ...)] VALUES (val1, ...)
func (db *DB) execInsert(tokens []string, params []Value, named map[string]Value) (*Result, error) {
	idx := 1
	if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "INTO" {
		idx++
	}
	if idx >= len(tokens) {
		return nil, errors.New("OperationalError: near INSERT: syntax error")
	}

	tblName := cleanIdentifier(tokens[idx])
	lowerName := strings.ToLower(tblName)
	tbl, ok := db.tables[lowerName]
	if !ok {
		return nil, fmt.Errorf("OperationalError: no such table: %s", tblName)
	}
	idx++

	var colNames []string
	if idx < len(tokens) && tokens[idx] == "(" {
		idx++
		for idx < len(tokens) && tokens[idx] != ")" {
			if tokens[idx] == "," {
				idx++
				continue
			}
			colNames = append(colNames, cleanIdentifier(tokens[idx]))
			idx++
		}
		if idx < len(tokens) && tokens[idx] == ")" {
			idx++
		}
	} else {
		for _, c := range tbl.Columns {
			colNames = append(colNames, c.Name)
		}
	}

	if idx >= len(tokens) || strings.ToUpper(tokens[idx]) != "VALUES" {
		if idx < len(tokens) {
			return nil, fmt.Errorf("OperationalError: near %q: syntax error", tokens[idx])
		}
		return nil, errors.New("OperationalError: incomplete input")
	}
	idx++

	if idx >= len(tokens) || tokens[idx] != "(" {
		if idx < len(tokens) {
			return nil, fmt.Errorf("OperationalError: near %q: syntax error", tokens[idx])
		}
		return nil, errors.New("OperationalError: incomplete input")
	}
	idx++

	if err := checkBindings(tokens, params, named); err != nil {
		return nil, err
	}

	paramIdx := 0
	var allRows [][]Value
	for {
		var valTokens []string
		for idx < len(tokens) && tokens[idx] != ")" {
			if tokens[idx] == "," {
				idx++
				continue
			}
			valTokens = append(valTokens, tokens[idx])
			idx++
		}
		if idx < len(tokens) && tokens[idx] == ")" {
			idx++
		}

		rowVals := make([]Value, len(tbl.Columns))
		for i, cName := range colNames {
			targetColIdx, found := tbl.ColIndex[strings.ToLower(cName)]
			if !found {
				return nil, fmt.Errorf("OperationalError: table %s has no column named %s", tblName, cName)
			}
			if i >= len(valTokens) {
				break
			}
			val, err := resolveValue(valTokens[i], params, named, &paramIdx)
			if err != nil {
				return nil, err
			}
			rowVals[targetColIdx] = val
		}
		allRows = append(allRows, rowVals)

		if idx+1 < len(tokens) && tokens[idx] == "," && tokens[idx+1] == "(" {
			idx += 2
			continue
		}
		break
	}

	var retTokens []string
	if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "RETURNING" {
		retTokens = tokens[idx+1:]
	}

	var lastID int64
	db.ensureImplicitTx()
	for _, rowVals := range allRows {
		idAssigned := false
		for i, c := range tbl.Columns {
			if c.AutoInc {
				if rowVals[i] == nil {
					rowVals[i] = tbl.NextAutoInc
					lastID = tbl.NextAutoInc
					tbl.NextAutoInc++
				} else if id, ok := toInt64(rowVals[i]); ok {
					lastID = id
					if id >= tbl.NextAutoInc {
						tbl.NextAutoInc = id + 1
					}
				}
				idAssigned = true
			}
		}
		if !idAssigned {
			lastID = int64(len(tbl.Rows) + 1)
		}
		if err := checkUnique(tbl, -1, rowVals); err != nil {
			return nil, err
		}
		tbl.Rows = append(tbl.Rows, rowVals)
		tbl.addRowToIndices(len(tbl.Rows)-1, rowVals)
		db.lastInsertID = lastID
		db.rowsAffected = int64(len(allRows))
		db.totalChanges++
	}

	if len(retTokens) > 0 {
		retItems := splitProjection(retTokens)
		retCols, retIndices, isStar := resolveProjections(retItems, tbl)
		retRows := make([][]Value, 0, len(allRows))
		for _, r := range allRows {
			if isStar {
				retRows = append(retRows, append([]Value(nil), r...))
				continue
			}
			out := make([]Value, len(retIndices))
			for i, ci := range retIndices {
				if ci >= 0 && ci < len(r) {
					out[i] = r[ci]
				}
			}
			retRows = append(retRows, out)
		}
		return &Result{
			Columns:      retCols,
			Rows:         retRows,
			LastInsertID: lastID,
			RowsAffected: int64(len(allRows)),
			IsSelect:     true,
			IsInsert:     true,
			IsDML:        true,
		}, nil
	}

	return &Result{
		LastInsertID: lastID,
		RowsAffected: int64(len(allRows)),
		IsInsert:     true,
		IsDML:        true,
	}, nil
}

// checkUnique enforces PRIMARY KEY and UNIQUE constraints by scanning for
// duplicate non-NULL values. skipRow skips the row being updated (-1 to skip
// nothing). Index probes accelerate the common case; scans remain as fallback
// for BLOB keys, NULLs, and numeric cross-type equality. Callers must hold db.mu.
//
//go:noinline
func checkUnique(tbl *Table, skipRow int, rowVals []Value) error {
	for i, c := range tbl.Columns {
		if !c.PrimaryKey && !c.Unique {
			continue
		}
		v := rowVals[i]
		if v == nil {
			continue
		}
		k, indexable := indexableKey(v)
		var idxMap map[Value]int
		if c.PrimaryKey && tbl.PKCol == i && tbl.PKIndex != nil {
			idxMap = tbl.PKIndex
		} else if tbl.UniqueIndices != nil {
			if m, ok := tbl.UniqueIndices[i]; ok {
				idxMap = m
			}
		}
		if indexable && idxMap != nil {
			if ri, exists := idxMap[k]; exists && ri != skipRow {
				return fmt.Errorf("IntegrityError: UNIQUE constraint failed: %s.%s", tbl.Name, c.Name)
			}
			// Numeric cross-type: int 5 vs float 5.0 compare equal.
			if ik, isInt := k.(int64); isInt {
				if ri, exists := idxMap[float64(ik)]; exists && ri != skipRow {
					return fmt.Errorf("IntegrityError: UNIQUE constraint failed: %s.%s", tbl.Name, c.Name)
				}
			} else if fk, isFloat := k.(float64); isFloat {
				if float64(int64(fk)) == fk {
					if ri, exists := idxMap[int64(fk)]; exists && ri != skipRow {
						return fmt.Errorf("IntegrityError: UNIQUE constraint failed: %s.%s", tbl.Name, c.Name)
					}
				}
			}
			// Index hit covers exact matches; miss needs a scan only when the
			// table may hold non-indexable or cross-type twins. BLOB rows can
			// never equal an indexable scalar via compareValues except via
			// stringified fallback, which is vanishingly rare; still scan when
			// the indexed map is smaller than the row count to stay exact.
			needsScan := false
			if len(idxMap) < len(tbl.Rows) {
				// Some rows hold NULL/BLOB and are not indexed; a scan is
				// required only if a stringified collision is possible.
				// For int/float/string keys an exact map miss plus the
				// cross-type check above is sufficient unless BLOBs exist.
				// Conservatively scan when any BLOB exists in this column.
				for ri, existing := range tbl.Rows {
					if ri == skipRow {
						continue
					}
					if _, ok := existing[i].([]byte); ok {
						needsScan = true
						break
					}
				}
			}
			if !needsScan {
				continue
			}
		}
		for ri, existing := range tbl.Rows {
			if ri == skipRow {
				continue
			}
			ev := existing[i]
			if ev == nil {
				continue
			}
			if compareValues(v, ev) == 0 {
				return fmt.Errorf("IntegrityError: UNIQUE constraint failed: %s.%s", tbl.Name, c.Name)
			}
		}
	}
	return nil
}

// SELECT [DISTINCT] cols FROM table [WHERE ...] [ORDER BY ...] [LIMIT n] [OFFSET m]
func (db *DB) execSelect(tokens []string, params []Value, named map[string]Value) (*Result, error) {
	if err := checkBindings(tokens, params, named); err != nil {
		return nil, err
	}
	idx := 1
	distinct := false
	if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "DISTINCT" {
		distinct = true
		idx++
	}

	// Parse projection expressions up to FROM
	var projTokens []string
	for idx < len(tokens) && strings.ToUpper(tokens[idx]) != "FROM" {
		projTokens = append(projTokens, tokens[idx])
		idx++
	}

	if idx >= len(tokens) {
		// SELECT without FROM (e.g. SELECT 1)
		return db.evalSelectExprs(projTokens, params, named)
	}
	idx++ // skip FROM

	if idx >= len(tokens) {
		return nil, errors.New("OperationalError: missing table in FROM")
	}
	tblName := cleanIdentifier(tokens[idx])
	lowerName := strings.ToLower(tblName)
	tbl, ok := db.tables[lowerName]
	if !ok {
		return nil, fmt.Errorf("OperationalError: no such table: %s", tblName)
	}
	idx++

	// Optional WHERE
	var whereTokens []string
	if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "WHERE" {
		idx++
		for idx < len(tokens) &&
			strings.ToUpper(tokens[idx]) != "ORDER" &&
			strings.ToUpper(tokens[idx]) != "LIMIT" &&
			strings.ToUpper(tokens[idx]) != "GROUP" {
			whereTokens = append(whereTokens, tokens[idx])
			idx++
		}
	}

	// Optional ORDER BY
	var orderCol string
	orderDesc := false
	if idx+1 < len(tokens) && strings.ToUpper(tokens[idx]) == "ORDER" && strings.ToUpper(tokens[idx+1]) == "BY" {
		idx += 2
		if idx < len(tokens) {
			orderCol = cleanIdentifier(tokens[idx])
			idx++
		}
		if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "DESC" {
			orderDesc = true
			idx++
		} else if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "ASC" {
			idx++
		}
	}

	// Optional LIMIT and OFFSET
	limit := -1
	offset := 0
	if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "LIMIT" {
		idx++
		if idx < len(tokens) {
			if n, err := strconv.Atoi(tokens[idx]); err == nil {
				limit = n
			}
			idx++
		}
		if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "OFFSET" {
			idx++
			if idx < len(tokens) {
				if n, err := strconv.Atoi(tokens[idx]); err == nil {
					offset = n
				}
			}
		}
	}

	// Filter rows by WHERE clause
	var filtered [][]Value
	pred := compileWhere(whereTokens, tbl)
	pkHit := false
	if pred.ok && len(pred.atoms) == 1 {
		if row, hit := lookupPKRow(tbl, pred, params, named, 0); hit {
			filtered = append(filtered, row)
			pkHit = true
		}
	}
	if !pkHit {
		if pred.ok {
			for _, row := range tbl.Rows {
				if len(whereTokens) > 0 {
					match, err := evalCompiledPred(pred, row, params, named, 0)
					if err != nil {
						return nil, err
					}
					if !match {
						continue
					}
				}
				filtered = append(filtered, row)
			}
		} else {
			paramIdx := 0
			for _, row := range tbl.Rows {
				if len(whereTokens) > 0 {
					pIdxCopy := paramIdx
					match, err := evalWhere(whereTokens, tbl, row, params, named, &pIdxCopy)
					if err != nil {
						return nil, err
					}
					if !match {
						continue
					}
				}
				filtered = append(filtered, row)
			}
		}
	}

	// Sort by ORDER BY
	if orderCol != "" {
		cIdx, found := lookupColIndex(tbl, orderCol)
		if found {
			filtered = sortRows(filtered, cIdx, orderDesc)
		}
	}

	// Check for aggregate functions
	projItems := splitProjection(projTokens)
	isAggregate := false
	for _, item := range projItems {
		u := strings.ToUpper(item)
		if strings.HasPrefix(u, "COUNT(") || strings.HasPrefix(u, "SUM(") ||
			strings.HasPrefix(u, "AVG(") || strings.HasPrefix(u, "MIN(") || strings.HasPrefix(u, "MAX(") {
			isAggregate = true
			break
		}
	}

	if isAggregate {
		return db.evalAggregates(projItems, tbl, filtered)
	}

	// Check whether any projection item is a registered scalar UDF.
	hasUDFProj := false
	for _, item := range projItems {
		if fnName, fnArgs, ok := parseFuncCallExpr(item); ok {
			if _, found := db.lookupUDF(fnName, len(fnArgs)); found {
				hasUDFProj = true
				break
			}
		}
	}

	// Project columns
	colHeaders, projColIndices, isStar := resolveProjections(projItems, tbl)
	var resultRows [][]Value

	for i, row := range filtered {
		if i < offset {
			continue
		}
		if limit >= 0 && len(resultRows) >= limit {
			break
		}
		var outRow []Value
		switch {
		case isStar:
			outRow = append([]Value(nil), row...)
		case hasUDFProj:
			for pi, item := range projItems {
				pIdx := 0
				if uVal, handled, err := db.evalScalarUDF(item, tbl, row, params, named, &pIdx); handled {
					if err != nil {
						return nil, err
					}
					outRow = append(outRow, uVal)
					continue
				}
				ci := projColIndices[pi]
				if ci >= 0 && ci < len(row) {
					outRow = append(outRow, row[ci])
				} else {
					outRow = append(outRow, nil)
				}
			}
		default:
			for _, ci := range projColIndices {
				if ci >= 0 && ci < len(row) {
					outRow = append(outRow, row[ci])
				} else {
					outRow = append(outRow, nil)
				}
			}
		}
		if distinct && containsRow(resultRows, outRow) {
			continue
		}
		resultRows = append(resultRows, outRow)
	}

	return &Result{
		Columns:  colHeaders,
		Rows:     resultRows,
		IsSelect: true,
	}, nil
}

func (db *DB) evalSelectExprs(tokens []string, params []Value, named map[string]Value) (*Result, error) {
	if err := checkBindings(tokens, params, named); err != nil {
		return nil, err
	}
	items := splitProjection(tokens)
	var cols []string
	var vals []Value
	pIdx := 0
	for _, it := range items {
		if val, handled, err := db.evalScalarUDF(it, nil, nil, params, named, &pIdx); handled {
			if err != nil {
				return nil, err
			}
			cols = append(cols, it)
			vals = append(vals, val)
			continue
		}
		if fnName, _, isCall := parseFuncCallExpr(it); isCall {
			return nil, fmt.Errorf("OperationalError: no such function: %s", fnName)
		}
		val, err := resolveValue(it, params, named, &pIdx)
		if err != nil {
			return nil, err
		}
		cols = append(cols, it)
		vals = append(vals, val)
	}
	return &Result{
		Columns:  cols,
		Rows:     [][]Value{vals},
		IsSelect: true,
	}, nil
}

func (db *DB) evalAggregates(projItems []string, tbl *Table, rows [][]Value) (*Result, error) {
	var cols []string
	var outRow []Value

	for _, item := range projItems {
		u := strings.ToUpper(item)
		cols = append(cols, item)

		switch {
		case strings.HasPrefix(u, "COUNT("):
			inner, ok := innerFuncArg(item, 6)
			if !ok {
				return nil, errNearToken(item)
			}
			inner = strings.TrimSpace(inner)
			if inner == "*" {
				outRow = append(outRow, int64(len(rows)))
			} else {
				cIdx, found := tbl.ColIndex[strings.ToLower(inner)]
				if !found {
					outRow = append(outRow, int64(0))
				} else {
					var cnt int64
					for _, r := range rows {
						if r[cIdx] != nil {
							cnt++
						}
					}
					outRow = append(outRow, cnt)
				}
			}
		case strings.HasPrefix(u, "SUM("):
			raw, ok := innerFuncArg(item, 4)
			if !ok {
				return nil, errNearToken(item)
			}
			inner := cleanIdentifier(strings.TrimSpace(raw))
			cIdx, found := tbl.ColIndex[strings.ToLower(inner)]
			if !found || len(rows) == 0 {
				outRow = append(outRow, nil)
			} else {
				var sum float64
				hasVal := false
				for _, r := range rows {
					if v := r[cIdx]; v != nil {
						hasVal = true
						sum += toFloat(v)
					}
				}
				if hasVal {
					outRow = append(outRow, sum)
				} else {
					outRow = append(outRow, nil)
				}
			}
		case strings.HasPrefix(u, "AVG("):
			raw, ok := innerFuncArg(item, 4)
			if !ok {
				return nil, errNearToken(item)
			}
			inner := cleanIdentifier(strings.TrimSpace(raw))
			cIdx, found := tbl.ColIndex[strings.ToLower(inner)]
			if !found || len(rows) == 0 {
				outRow = append(outRow, nil)
			} else {
				var sum float64
				var cnt int64
				for _, r := range rows {
					if v := r[cIdx]; v != nil {
						cnt++
						sum += toFloat(v)
					}
				}
				if cnt > 0 {
					outRow = append(outRow, sum/float64(cnt))
				} else {
					outRow = append(outRow, nil)
				}
			}
		case strings.HasPrefix(u, "MIN("):
			raw, ok := innerFuncArg(item, 4)
			if !ok {
				return nil, errNearToken(item)
			}
			inner := cleanIdentifier(strings.TrimSpace(raw))
			cIdx, found := tbl.ColIndex[strings.ToLower(inner)]
			if !found || len(rows) == 0 {
				outRow = append(outRow, nil)
			} else {
				minVal := rows[0][cIdx]
				for _, r := range rows[1:] {
					if compareValues(r[cIdx], minVal) < 0 {
						minVal = r[cIdx]
					}
				}
				outRow = append(outRow, minVal)
			}
		case strings.HasPrefix(u, "MAX("):
			raw, ok := innerFuncArg(item, 4)
			if !ok {
				return nil, errNearToken(item)
			}
			inner := cleanIdentifier(strings.TrimSpace(raw))
			cIdx, found := tbl.ColIndex[strings.ToLower(inner)]
			if !found || len(rows) == 0 {
				outRow = append(outRow, nil)
			} else {
				maxVal := rows[0][cIdx]
				for _, r := range rows[1:] {
					if compareValues(r[cIdx], maxVal) > 0 {
						maxVal = r[cIdx]
					}
				}
				outRow = append(outRow, maxVal)
			}
		default:
			outRow = append(outRow, nil)
		}
	}

	return &Result{
		Columns:  cols,
		Rows:     [][]Value{outRow},
		IsSelect: true,
	}, nil
}

// UPDATE table SET col1 = val1, ... [WHERE ...]
func (db *DB) execUpdate(tokens []string, params []Value, named map[string]Value) (*Result, error) {
	if len(tokens) < 4 {
		return nil, errors.New("OperationalError: syntax error near UPDATE")
	}
	tblName := cleanIdentifier(tokens[1])
	lowerName := strings.ToLower(tblName)
	tbl, ok := db.tables[lowerName]
	if !ok {
		return nil, fmt.Errorf("OperationalError: no such table: %s", tblName)
	}

	if strings.ToUpper(tokens[2]) != "SET" {
		return nil, fmt.Errorf("OperationalError: syntax error near %s", tokens[2])
	}
	idx := 3

	if err := checkBindings(tokens, params, named); err != nil {
		return nil, err
	}

	// Parse assignments
	type assign struct {
		colIdx int
		val    Value
	}
	var assigns []assign
	paramIdx := 0

	for idx < len(tokens) && strings.ToUpper(tokens[idx]) != "WHERE" {
		if tokens[idx] == "," {
			idx++
			continue
		}
		cName := cleanIdentifier(tokens[idx])
		ci, found := tbl.ColIndex[strings.ToLower(cName)]
		if !found {
			return nil, fmt.Errorf("OperationalError: table %s has no column named %s", tblName, cName)
		}
		idx++
		if idx >= len(tokens) || tokens[idx] != "=" {
			return nil, fmt.Errorf("OperationalError: syntax error near %s", cName)
		}
		idx++
		if idx >= len(tokens) {
			return nil, errors.New("OperationalError: syntax error near =")
		}
		val, err := resolveValue(tokens[idx], params, named, &paramIdx)
		if err != nil {
			return nil, err
		}
		assigns = append(assigns, assign{colIdx: ci, val: val})
		idx++
	}

	var whereTokens []string
	if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "WHERE" {
		whereTokens = tokens[idx+1:]
	}

	db.ensureImplicitTx()
	pred := compileWhere(whereTokens, tbl)
	touchesIndex := false
	for _, a := range assigns {
		if a.colIdx == tbl.PKCol {
			touchesIndex = true
			break
		}
		if _, ok := tbl.UniqueIndices[a.colIdx]; ok {
			touchesIndex = true
			break
		}
	}
	var affected int64
	if pred.ok {
		for ri, row := range tbl.Rows {
			if len(whereTokens) > 0 {
				match, err := evalCompiledPred(pred, row, params, named, paramIdx)
				if err != nil {
					return nil, err
				}
				if !match {
					continue
				}
			}
			candidate := append([]Value(nil), row...)
			for _, a := range assigns {
				candidate[a.colIdx] = a.val
			}
			if err := checkUnique(tbl, ri, candidate); err != nil {
				return nil, err
			}
			for _, a := range assigns {
				row[a.colIdx] = a.val
			}
			affected++
		}
	} else {
		for ri, row := range tbl.Rows {
			if len(whereTokens) > 0 {
				pCopy := paramIdx
				match, err := evalWhere(whereTokens, tbl, row, params, named, &pCopy)
				if err != nil {
					return nil, err
				}
				if !match {
					continue
				}
			}
			candidate := append([]Value(nil), row...)
			for _, a := range assigns {
				candidate[a.colIdx] = a.val
			}
			if err := checkUnique(tbl, ri, candidate); err != nil {
				return nil, err
			}
			for _, a := range assigns {
				row[a.colIdx] = a.val
			}
			affected++
		}
	}
	if touchesIndex {
		tbl.rebuildIndices()
	}

	db.rowsAffected = affected
	db.totalChanges += affected
	return &Result{RowsAffected: affected, IsDML: true}, nil
}

// DELETE FROM table [WHERE ...]
func (db *DB) execDelete(tokens []string, params []Value, named map[string]Value) (*Result, error) {
	idx := 1
	if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "FROM" {
		idx++
	}
	if idx >= len(tokens) {
		return nil, errors.New("OperationalError: syntax error near DELETE")
	}
	tblName := cleanIdentifier(tokens[idx])
	lowerName := strings.ToLower(tblName)
	tbl, ok := db.tables[lowerName]
	if !ok {
		return nil, fmt.Errorf("OperationalError: no such table: %s", tblName)
	}
	idx++

	var whereTokens []string
	if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "WHERE" {
		whereTokens = tokens[idx+1:]
	}

	if err := checkBindings(tokens, params, named); err != nil {
		return nil, err
	}

	var remaining [][]Value
	var affected int64
	paramIdx := 0
	pred := compileWhere(whereTokens, tbl)

	if pred.ok {
		for _, row := range tbl.Rows {
			if len(whereTokens) > 0 {
				match, err := evalCompiledPred(pred, row, params, named, paramIdx)
				if err != nil {
					return nil, err
				}
				if match {
					affected++
					continue
				}
			} else {
				affected++
				continue
			}
			remaining = append(remaining, row)
		}
	} else {
		for _, row := range tbl.Rows {
			if len(whereTokens) > 0 {
				pCopy := paramIdx
				match, err := evalWhere(whereTokens, tbl, row, params, named, &pCopy)
				if err != nil {
					return nil, err
				}
				if match {
					affected++
					continue
				}
			} else {
				affected++
				continue
			}
			remaining = append(remaining, row)
		}
	}

	db.ensureImplicitTx()
	tbl.Rows = remaining
	tbl.rebuildIndices()
	db.rowsAffected = affected
	db.totalChanges += affected
	return &Result{RowsAffected: affected, IsDML: true}, nil
}

func splitProjection(tokens []string) []string {
	var items []string
	var cur strings.Builder
	depth := 0

	for _, t := range tokens {
		switch {
		case t == "(":
			depth++
			cur.WriteString(t)
		case t == ")":
			depth--
			cur.WriteString(t)
		case t == "," && depth == 0:
			items = append(items, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			if cur.Len() > 0 && !strings.HasSuffix(cur.String(), "(") {
				cur.WriteString(" ")
			}
			cur.WriteString(t)
		}
	}
	if cur.Len() > 0 {
		items = append(items, strings.TrimSpace(cur.String()))
	}
	return items
}

func lookupColIndex(tbl *Table, name string) (int, bool) {
	if tbl == nil {
		return -1, false
	}
	clean := cleanIdentifier(name)
	if ci, ok := tbl.ColIndex[strings.ToLower(clean)]; ok {
		return ci, true
	}
	if dot := strings.LastIndexByte(clean, '.'); dot >= 0 {
		prefix := cleanIdentifier(clean[:dot])
		if strings.EqualFold(prefix, tbl.Name) {
			suffix := cleanIdentifier(clean[dot+1:])
			if ci, ok := tbl.ColIndex[strings.ToLower(suffix)]; ok {
				return ci, true
			}
		}
	}
	return -1, false
}

func resolveProjections(items []string, tbl *Table) ([]string, []int, bool) {
	if len(items) == 1 && items[0] == "*" {
		var cols []string
		var indices []int
		for i, c := range tbl.Columns {
			cols = append(cols, c.Name)
			indices = append(indices, i)
		}
		return cols, indices, true
	}

	var cols []string
	var indices []int
	for _, it := range items {
		alias := ""
		parts := strings.Fields(it)
		if len(parts) >= 3 && strings.ToUpper(parts[len(parts)-2]) == "AS" {
			alias = parts[len(parts)-1]
			it = strings.Join(parts[:len(parts)-2], " ")
		}
		it = cleanIdentifier(it)
		cIdx, found := tbl.ColIndex[strings.ToLower(it)]
		if !found {
			if dot := strings.LastIndexByte(it, '.'); dot >= 0 {
				it = cleanIdentifier(it[dot+1:])
				cIdx, found = tbl.ColIndex[strings.ToLower(it)]
			}
		}
		if !found {
			cIdx = -1
		}
		if alias != "" {
			cols = append(cols, cleanIdentifier(alias))
		} else {
			cols = append(cols, it)
		}
		indices = append(indices, cIdx)
	}
	return cols, indices, false
}

func parseFuncCallExpr(expr string) (name string, args []string, ok bool) {
	s := strings.TrimSpace(expr)
	openIdx := strings.IndexByte(s, '(')
	if openIdx <= 0 || !strings.HasSuffix(s, ")") {
		return "", nil, false
	}
	name = strings.TrimSpace(s[:openIdx])
	if name == "" {
		return "", nil, false
	}
	for i := range len(name) {
		c := name[i]
		isAlpha := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if i == 0 && !isAlpha {
			return "", nil, false
		}
		if !isAlpha && (c < '0' || c > '9') {
			return "", nil, false
		}
	}
	inner := strings.TrimSpace(s[openIdx+1 : len(s)-1])
	if inner == "" {
		return name, nil, true
	}
	// Split top-level comma-separated arguments respecting parens and quotes.
	depth := 0
	var quote byte
	start := 0
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if quote != 0 {
			if c == quote {
				if i+1 < len(inner) && inner[i+1] == quote {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return "", nil, false
			}
			depth--
		case ',':
			if depth == 0 {
				args = append(args, strings.TrimSpace(inner[start:i]))
				start = i + 1
			}
		}
	}
	if depth != 0 || quote != 0 {
		return "", nil, false
	}
	args = append(args, strings.TrimSpace(inner[start:]))
	return name, args, true
}

func (db *DB) evalScalarUDF(expr string, tbl *Table, row []Value, params []Value, named map[string]Value, paramIdx *int) (Value, bool, error) {
	fnName, argExprs, ok := parseFuncCallExpr(expr)
	if !ok {
		return nil, false, nil
	}
	entry, found := db.lookupUDF(fnName, len(argExprs))
	if !found {
		return nil, false, nil
	}
	evalArgs := make([]Value, len(argExprs))
	for i, ae := range argExprs {
		if v, handled, err := db.evalScalarUDF(ae, tbl, row, params, named, paramIdx); handled {
			if err != nil {
				return nil, true, err
			}
			evalArgs[i] = v
			continue
		}
		if tbl != nil && row != nil {
			if ci, colOk := tbl.ColIndex[strings.ToLower(cleanIdentifier(ae))]; colOk && ci >= 0 && ci < len(row) {
				evalArgs[i] = row[ci]
				continue
			}
		}
		v, err := resolveValue(ae, params, named, paramIdx)
		if err != nil {
			return nil, true, err
		}
		evalArgs[i] = v
	}
	res, err := entry.fn(evalArgs)
	if err != nil {
		return nil, true, errors.New("OperationalError: user-defined function raised exception")
	}
	return res, true, nil
}

func resolveValue(tok string, params []Value, named map[string]Value, paramIdx *int) (Value, error) {
	tok = strings.TrimSpace(tok)
	if tok == "?" {
		if *paramIdx >= len(params) {
			return nil, fmt.Errorf("ProgrammingError: Incorrect number of bindings supplied. The current statement uses %d, and there are %d supplied", *paramIdx+1, len(params))
		}
		v := params[*paramIdx]
		*paramIdx++
		return v, nil
	}
	if strings.HasPrefix(tok, ":") || strings.HasPrefix(tok, "@") || strings.HasPrefix(tok, "$") {
		name := tok[1:]
		if named != nil {
			if v, ok := named[name]; ok {
				return v, nil
			}
			// Fallback: check with prefix in map
			if v, ok := named[tok]; ok {
				return v, nil
			}
		}
		return nil, fmt.Errorf("ProgrammingError: You did not supply a value for binding %s", tok)
	}
	u := strings.ToUpper(tok)
	if u == "NULL" {
		return nil, nil
	}
	if u == "TRUE" {
		return int64(1), nil
	}
	if u == "FALSE" {
		return int64(0), nil
	}
	if (strings.HasPrefix(tok, "'") && strings.HasSuffix(tok, "'")) ||
		(strings.HasPrefix(tok, "\"") && strings.HasSuffix(tok, "\"")) {
		if len(tok) < 2 {
			return nil, fmt.Errorf("OperationalError: unrecognized token: %q", tok)
		}
		s := tok[1 : len(tok)-1]
		s = strings.ReplaceAll(s, "''", "'")
		return s, nil
	}
	if len(tok) == 1 && (tok[0] == '\'' || tok[0] == '"') {
		return nil, fmt.Errorf("OperationalError: unrecognized token: %q", tok)
	}
	if i, err := strconv.ParseInt(tok, 10, 64); err == nil {
		return i, nil
	}
	if f, err := strconv.ParseFloat(tok, 64); err == nil {
		return f, nil
	}
	return tok, nil
}

func evalWhere(tokens []string, tbl *Table, row []Value, params []Value, named map[string]Value, paramIdx *int) (bool, error) {
	if len(tokens) == 0 {
		return true, nil
	}

	// Split by AND / OR
	var clauses [][]string
	var ops []string
	var current []string

	for _, t := range tokens {
		u := strings.ToUpper(t)
		if u == "AND" || u == "OR" {
			clauses = append(clauses, current)
			ops = append(ops, u)
			current = nil
		} else {
			current = append(current, t)
		}
	}
	if len(current) > 0 {
		clauses = append(clauses, current)
	}

	result := true
	for i, c := range clauses {
		m, err := evalSingleCondition(c, tbl, row, params, named, paramIdx)
		if err != nil {
			return false, err
		}
		if i == 0 {
			result = m
		} else {
			op := ops[i-1]
			switch op {
			case "AND":
				result = result && m
			case "OR":
				result = result || m
			}
		}
	}
	return result, nil
}

func evalSingleCondition(tokens []string, tbl *Table, row []Value, params []Value, named map[string]Value, paramIdx *int) (bool, error) {
	if len(tokens) < 3 {
		return false, errors.New("OperationalError: incomplete condition")
	}

	// Check for IS NULL / IS NOT NULL
	if len(tokens) >= 3 && strings.ToUpper(tokens[1]) == "IS" {
		colName := cleanIdentifier(tokens[0])
		ci, found := tbl.ColIndex[strings.ToLower(colName)]
		if !found {
			return false, fmt.Errorf("OperationalError: no such column: %s", colName)
		}
		colVal := row[ci]
		if strings.ToUpper(tokens[2]) == "NULL" {
			return colVal == nil, nil
		}
		if len(tokens) >= 4 && strings.ToUpper(tokens[2]) == "NOT" && strings.ToUpper(tokens[3]) == "NULL" {
			return colVal != nil, nil
		}
	}

	leftTok := tokens[0]
	op := tokens[1]
	rightTok := tokens[2]

	var leftVal Value
	colName := cleanIdentifier(leftTok)
	if ci, found := lookupColIndex(tbl, colName); found {
		leftVal = row[ci]
	} else {
		var err error
		leftVal, err = resolveValue(leftTok, params, named, paramIdx)
		if err != nil {
			return false, err
		}
	}

	var rightVal Value
	rightColName := cleanIdentifier(rightTok)
	if ci, found := lookupColIndex(tbl, rightColName); found {
		rightVal = row[ci]
	} else {
		var err error
		rightVal, err = resolveValue(rightTok, params, named, paramIdx)
		if err != nil {
			return false, err
		}
	}

	cmp := compareValues(leftVal, rightVal)
	switch op {
	case "=", "==":
		return cmp == 0, nil
	case "!=", "<>":
		return cmp != 0, nil
	case "<":
		return cmp < 0, nil
	case "<=":
		return cmp <= 0, nil
	case ">":
		return cmp > 0, nil
	case ">=":
		return cmp >= 0, nil
	case "LIKE", "like":
		sLeft := fmt.Sprint(leftVal)
		pattern := fmt.Sprint(rightVal)
		return matchLike(sLeft, pattern), nil
	default:
		return false, fmt.Errorf("OperationalError: unsupported operator: %s", op)
	}
}

func matchLike(text, pattern string) bool {
	tLower := strings.ToLower(text)
	pLower := strings.ToLower(pattern)
	pLower = strings.ReplaceAll(pLower, "%", "*")
	pLower = strings.ReplaceAll(pLower, "_", "?")
	return globMatch(tLower, pLower)
}

func globMatch(str, pattern string) bool {
	si, pi := 0, 0
	star := -1
	sTmp := 0
	for si < len(str) {
		if pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == str[si]) {
			si++
			pi++
			continue
		}
		if pi < len(pattern) && pattern[pi] == '*' {
			for pi+1 < len(pattern) && pattern[pi+1] == '*' {
				pi++
			}
			star = pi
			sTmp = si
			pi++
			continue
		}
		if star != -1 {
			sTmp++
			si = sTmp
			pi = star + 1
			continue
		}
		return false
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

func compareValues(a, b Value) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return -1
	}
	if b == nil {
		return 1
	}

	// Fast paths for identical primitive types: avoid fmt.Sprint and ParseFloat.
	switch av := a.(type) {
	case int64:
		switch bv := b.(type) {
		case int64:
			switch {
			case av == bv:
				return 0
			case av < bv:
				return -1
			default:
				return 1
			}
		case int:
			b64 := int64(bv)
			switch {
			case av == b64:
				return 0
			case av < b64:
				return -1
			default:
				return 1
			}
		case int32:
			b64 := int64(bv)
			switch {
			case av == b64:
				return 0
			case av < b64:
				return -1
			default:
				return 1
			}
		case float64:
			fa := float64(av)
			if math.Abs(fa-bv) < 1e-9 {
				return 0
			}
			if fa < bv {
				return -1
			}
			return 1
		case float32:
			fa := float64(av)
			fb := float64(bv)
			if math.Abs(fa-fb) < 1e-9 {
				return 0
			}
			if fa < fb {
				return -1
			}
			return 1
		case string:
			// Mixed int vs numeric-string must still compare numerically to
			// preserve legacy semantics; skip ParseFloat for non-numeric text.
			if looksNumeric(bv) {
				if fb, err := strconv.ParseFloat(bv, 64); err == nil {
					fa := float64(av)
					if math.Abs(fa-fb) < 1e-9 {
						return 0
					}
					if fa < fb {
						return -1
					}
					return 1
				}
			}
			sa := strconv.FormatInt(av, 10)
			return strings.Compare(sa, bv)
		}
	case float64:
		switch bv := b.(type) {
		case float64:
			if math.Abs(av-bv) < 1e-9 {
				return 0
			}
			if av < bv {
				return -1
			}
			return 1
		case float32:
			fb := float64(bv)
			if math.Abs(av-fb) < 1e-9 {
				return 0
			}
			if av < fb {
				return -1
			}
			return 1
		case int64:
			fb := float64(bv)
			if math.Abs(av-fb) < 1e-9 {
				return 0
			}
			if av < fb {
				return -1
			}
			return 1
		case int:
			fb := float64(bv)
			if math.Abs(av-fb) < 1e-9 {
				return 0
			}
			if av < fb {
				return -1
			}
			return 1
		case int32:
			fb := float64(bv)
			if math.Abs(av-fb) < 1e-9 {
				return 0
			}
			if av < fb {
				return -1
			}
			return 1
		case string:
			if looksNumeric(bv) {
				if fb, err := strconv.ParseFloat(bv, 64); err == nil {
					if math.Abs(av-fb) < 1e-9 {
						return 0
					}
					if av < fb {
						return -1
					}
					return 1
				}
			}
			sa := strconv.FormatFloat(av, 'g', -1, 64)
			return strings.Compare(sa, bv)
		}
	case string:
		switch bv := b.(type) {
		case string:
			// Both strings: numeric pair compares numerically, otherwise lexicographic.
			// Avoid ParseFloat allocs for clearly non-numeric text.
			if looksNumeric(av) && looksNumeric(bv) {
				fa, errA := strconv.ParseFloat(av, 64)
				if errA == nil {
					fb, errB := strconv.ParseFloat(bv, 64)
					if errB == nil {
						if math.Abs(fa-fb) < 1e-9 {
							return 0
						}
						if fa < fb {
							return -1
						}
						return 1
					}
				}
			}
			return strings.Compare(av, bv)
		case int64:
			if looksNumeric(av) {
				if fa, err := strconv.ParseFloat(av, 64); err == nil {
					fb := float64(bv)
					if math.Abs(fa-fb) < 1e-9 {
						return 0
					}
					if fa < fb {
						return -1
					}
					return 1
				}
			}
			sb := strconv.FormatInt(bv, 10)
			return strings.Compare(av, sb)
		case float64:
			if looksNumeric(av) {
				if fa, err := strconv.ParseFloat(av, 64); err == nil {
					if math.Abs(fa-bv) < 1e-9 {
						return 0
					}
					if fa < bv {
						return -1
					}
					return 1
				}
			}
			sb := strconv.FormatFloat(bv, 'g', -1, 64)
			return strings.Compare(av, sb)
		}
	case []byte:
		if bv, ok := b.([]byte); ok {
			return bytes.Compare(av, bv)
		}
	case bool:
		if bv, ok := b.(bool); ok {
			switch {
			case av == bv:
				return 0
			case !av && bv:
				return -1
			default:
				return 1
			}
		}
	}

	// Try numeric comparison
	fa, okA := toFloatVal(a)
	fb, okB := toFloatVal(b)
	if okA && okB {
		if math.Abs(fa-fb) < 1e-9 {
			return 0
		}
		if fa < fb {
			return -1
		}
		return 1
	}

	sa := stringifyForCompare(a)
	sb := stringifyForCompare(b)
	return strings.Compare(sa, sb)
}

// looksNumeric reports whether s could parse as a float without allocating.
// It gates strconv.ParseFloat so plain text like "x00001" never triggers a
// syntaxError allocation in hot sort/filter loops.
func looksNumeric(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[0] == '+' || s[0] == '-' {
		i = 1
		if i >= len(s) {
			return false
		}
	}
	digits := false
	dot := false
	for ; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			digits = true
		case c == '.' && !dot:
			dot = true
		case (c == 'e' || c == 'E') && digits:
			// Exponent: rest must be [+-]?digits, checked by ParseFloat.
			// Accept as maybe-numeric to preserve semantics.
			return true
		default:
			return false
		}
	}
	return digits
}

// stringifyForCompare formats common scalars without fmt.Sprint.
func stringifyForCompare(v Value) string {
	switch t := v.(type) {
	case string:
		return t
	case int64:
		return strconv.FormatInt(t, 10)
	case int:
		return strconv.FormatInt(int64(t), 10)
	case int32:
		return strconv.FormatInt(int64(t), 10)
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(t), 'g', -1, 32)
	case []byte:
		return string(t)
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(v)
	}
}

func toFloatVal(v Value) (float64, bool) {
	switch val := v.(type) {
	case int:
		return float64(val), true
	case int64:
		return float64(val), true
	case int32:
		return float64(val), true
	case float64:
		return val, true
	case float32:
		return float64(val), true
	case string:
		if f, err := strconv.ParseFloat(val, 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

func toFloat(v Value) float64 {
	f, _ := toFloatVal(v)
	return f
}

func toInt64(v Value) (int64, bool) {
	switch val := v.(type) {
	case int:
		return int64(val), true
	case int64:
		return val, true
	case int32:
		return int64(val), true
	case bool:
		if val {
			return 1, true
		}
		return 0, true
	case float64:
		return int64(val), true
	case string:
		if i, err := strconv.ParseInt(val, 10, 64); err == nil {
			return i, true
		}
	}
	return 0, false
}

func sortRows(rows [][]Value, colIdx int, desc bool) [][]Value {
	sorted := append([][]Value(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		cmp := compareValues(sorted[i][colIdx], sorted[j][colIdx])
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
	return sorted
}

func containsRow(rows [][]Value, row []Value) bool {
	for _, r := range rows {
		if len(r) != len(row) {
			continue
		}
		match := true
		for i := range r {
			if compareValues(r[i], row[i]) != 0 {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// operandFromToken resolves a single WHERE operand token without allocating
// per-row state. "?" consumes the next positional slot, ":name" binds by name,
// a known column becomes a column reference, otherwise the token is parsed as
// a literal using the same rules as resolveValue.
func operandFromToken(tok string, tbl *Table, posCounter *int) (whereOperand, bool) {
	if tok == "?" {
		idx := *posCounter
		*posCounter++
		return whereOperand{kind: whereKindPosParam, posIdx: idx}, true
	}
	if len(tok) > 1 && (tok[0] == ':' || tok[0] == '@' || tok[0] == '$') {
		return whereOperand{kind: whereKindNamedParam, name: tok[1:]}, true
	}
	if ci, ok := lookupColIndex(tbl, tok); ok {
		// Distinguish "col" from a string literal that happens to match a
		// column name only when the raw token is the bare identifier.
		if cleanIdentifier(tok) != "" && strings.EqualFold(cleanIdentifier(tok), tok) {
			// Bare identifier that resolves to a column.
			return whereOperand{kind: whereKindCol, colIdx: ci}, true
		}
		// Quoted or otherwise decorated token that still resolves: treat as column.
		return whereOperand{kind: whereKindCol, colIdx: ci}, true
	}
	// Literal: mirror resolveValue without params.
	u := strings.ToUpper(tok)
	switch u {
	case "NULL":
		return whereOperand{kind: whereKindLit, lit: nil}, true
	case "TRUE":
		return whereOperand{kind: whereKindLit, lit: int64(1)}, true
	case "FALSE":
		return whereOperand{kind: whereKindLit, lit: int64(0)}, true
	}
	if len(tok) >= 2 && ((tok[0] == '\'' && tok[len(tok)-1] == '\'') || (tok[0] == '"' && tok[len(tok)-1] == '"')) {
		s := tok[1 : len(tok)-1]
		s = strings.ReplaceAll(s, "''", "'")
		return whereOperand{kind: whereKindLit, lit: s}, true
	}
	if i, err := strconv.ParseInt(tok, 10, 64); err == nil {
		return whereOperand{kind: whereKindLit, lit: i}, true
	}
	if looksNumeric(tok) {
		if f, err := strconv.ParseFloat(tok, 64); err == nil {
			return whereOperand{kind: whereKindLit, lit: f}, true
		}
	}
	return whereOperand{kind: whereKindLit, lit: tok}, true
}

// compileSingleClause compiles a 3-4 token clause without per-row ToUpper.
func compileSingleClause(clause []string, tbl *Table, posCounter *int) (whereAtom, bool) {
	if len(clause) >= 3 && strings.EqualFold(clause[1], "IS") {
		left, ok := operandFromToken(clause[0], tbl, posCounter)
		if !ok || left.kind != whereKindCol {
			return whereAtom{}, false
		}
		if len(clause) == 3 && strings.EqualFold(clause[2], "NULL") {
			return whereAtom{left: left, op: "ISNULL"}, true
		}
		if len(clause) == 4 && strings.EqualFold(clause[2], "NOT") && strings.EqualFold(clause[3], "NULL") {
			return whereAtom{left: left, op: "ISNOTNULL"}, true
		}
		return whereAtom{}, false
	}
	if len(clause) != 3 {
		return whereAtom{}, false
	}
	opUpper := strings.ToUpper(clause[1])
	switch opUpper {
	case "=", "==", "!=", "<>", "<", "<=", ">", ">=", "LIKE":
	default:
		return whereAtom{}, false
	}
	// LIKE keyword is case-insensitive; normalize to LIKE.
	op := opUpper
	if op == "==" {
		op = "="
	}
	left, ok := operandFromToken(clause[0], tbl, posCounter)
	if !ok {
		return whereAtom{}, false
	}
	right, ok := operandFromToken(clause[2], tbl, posCounter)
	if !ok {
		return whereAtom{}, false
	}
	return whereAtom{left: left, right: right, op: op}, true
}

// compileWhere pre-parses WHERE tokens into column indices and placeholder
// ordinals. Mixed AND/OR falls back (ok==false) to preserve legacy
// left-to-right evalWhere semantics; pure AND or pure OR chains compile.
func compileWhere(whereTokens []string, tbl *Table) compiledPred {
	if len(whereTokens) == 0 {
		return compiledPred{ok: true}
	}
	var clauses [][]string
	var ops []string
	var cur []string
	for _, t := range whereTokens {
		u := strings.ToUpper(t)
		if u == "AND" || u == "OR" {
			clauses = append(clauses, cur)
			ops = append(ops, u)
			cur = nil
		} else {
			cur = append(cur, t)
		}
	}
	clauses = append(clauses, cur)
	if len(ops) > 0 {
		first := ops[0]
		for _, o := range ops[1:] {
			if o != first {
				return compiledPred{ok: false}
			}
		}
	}
	pos := 0
	atoms := make([]whereAtom, 0, len(clauses))
	for _, c := range clauses {
		a, ok := compileSingleClause(c, tbl, &pos)
		if !ok {
			return compiledPred{ok: false}
		}
		atoms = append(atoms, a)
	}
	return compiledPred{atoms: atoms, ops: ops, ok: true}
}

// resolveCompiledOperand fetches a compiled operand value without allocation.
func resolveCompiledOperand(o whereOperand, row []Value, params []Value, named map[string]Value, base int) Value {
	switch o.kind {
	case whereKindCol:
		if o.colIdx >= 0 && o.colIdx < len(row) {
			return row[o.colIdx]
		}
		return nil
	case whereKindPosParam:
		if base+o.posIdx < len(params) {
			return params[base+o.posIdx]
		}
		return nil
	case whereKindNamedParam:
		if named != nil {
			if v, ok := named[o.name]; ok {
				return v
			}
		}
		return nil
	default:
		return o.lit
	}
}

// evalCompiledPred evaluates a compiled predicate with zero per-row allocs.
func evalCompiledPred(pred compiledPred, row []Value, params []Value, named map[string]Value, base int) (bool, error) {
	if len(pred.atoms) == 0 {
		return true, nil
	}
	results := make([]bool, len(pred.atoms))
	for i, a := range pred.atoms {
		switch a.op {
		case "ISNULL":
			v := resolveCompiledOperand(a.left, row, params, named, base)
			results[i] = v == nil
		case "ISNOTNULL":
			v := resolveCompiledOperand(a.left, row, params, named, base)
			results[i] = v != nil
		default:
			lv := resolveCompiledOperand(a.left, row, params, named, base)
			rv := resolveCompiledOperand(a.right, row, params, named, base)
			cmp := compareValues(lv, rv)
			switch a.op {
			case "=":
				results[i] = cmp == 0
			case "!=":
				results[i] = cmp != 0
			case "<>":
				results[i] = cmp != 0
			case "<":
				results[i] = cmp < 0
			case "<=":
				results[i] = cmp <= 0
			case ">":
				results[i] = cmp > 0
			case ">=":
				results[i] = cmp >= 0
			case "LIKE":
				results[i] = matchLike(fmt.Sprint(lv), fmt.Sprint(rv))
			default:
				return false, fmt.Errorf("OperationalError: unsupported operator: %s", a.op)
			}
		}
	}
	res := results[0]
	for i, op := range pred.ops {
		if op == "AND" {
			res = res && results[i+1]
		} else {
			res = res || results[i+1]
		}
	}
	return res, nil
}

// lookupPKRow tries an O(1) primary-key point lookup for single-equality
// compiled predicates. Returns hit==false to fall back to a full scan (miss,
// non-indexable key, or cross-type risk).
func lookupPKRow(tbl *Table, pred compiledPred, params []Value, named map[string]Value, base int) ([]Value, bool) {
	if !pred.ok || len(pred.atoms) != 1 || tbl.PKCol < 0 || tbl.PKIndex == nil {
		return nil, false
	}
	a := pred.atoms[0]
	if a.op != "=" {
		return nil, false
	}
	var keyVal Value
	switch {
	case a.left.kind == whereKindCol && a.left.colIdx == tbl.PKCol:
		keyVal = resolveCompiledOperand(a.right, nil, params, named, base)
	case a.right.kind == whereKindCol && a.right.colIdx == tbl.PKCol:
		keyVal = resolveCompiledOperand(a.left, nil, params, named, base)
	default:
		return nil, false
	}
	// Column-vs-column or literal-column without params still works via key.
	if a.left.kind == whereKindCol && a.right.kind == whereKindCol {
		return nil, false
	}
	k, ok := indexableKey(keyVal)
	if !ok {
		return nil, false
	}
	ri, exists := tbl.PKIndex[k]
	if !exists {
		// Numeric cross-type (int 5 vs float 5.0) would miss; fall back to scan.
		if _, isInt := k.(int64); isInt {
			if ri2, ok2 := tbl.PKIndex[float64(k.(int64))]; ok2 {
				ri, exists = ri2, true
			}
		}
		if !exists {
			if f, isFloat := k.(float64); isFloat {
				if float64(int64(f)) == f {
					if ri2, ok2 := tbl.PKIndex[int64(f)]; ok2 {
						ri, exists = ri2, true
					}
				}
			}
		}
	}
	if !exists || ri < 0 || ri >= len(tbl.Rows) {
		return nil, false
	}
	return tbl.Rows[ri], true
}

// checkBindingsCached validates bindings from cached counts without recounting.
func checkBindingsCached(qCount int, namedNames []string, params []Value, named map[string]Value) error {
	if qCount == 0 && len(namedNames) == 0 {
		if supplied := len(params) + len(named); supplied > 0 {
			return fmt.Errorf("ProgrammingError: Incorrect number of bindings supplied. The current statement uses 0, and there are %d supplied", supplied)
		}
		return nil
	}
	if qCount > 0 && len(namedNames) == 0 {
		n := len(params)
		if n == 0 && len(named) > 0 {
			n = len(named)
		}
		if n != qCount {
			return fmt.Errorf("ProgrammingError: Incorrect number of bindings supplied. The current statement uses %d, and there are %d supplied", qCount, n)
		}
		return nil
	}
	if qCount == 0 && len(namedNames) > 0 {
		if named != nil {
			for _, ph := range namedNames {
				name := ph
				if len(name) > 0 && (name[0] == ':' || name[0] == '@' || name[0] == '$') {
					name = name[1:]
				}
				if _, ok := named[name]; ok {
					continue
				}
				if _, ok := named[ph]; ok {
					continue
				}
				return fmt.Errorf("ProgrammingError: You did not supply a value for binding parameter %s%s", ph, ".")
			}
			if len(named) != len(namedNames) || len(params) > 0 {
				return fmt.Errorf("ProgrammingError: Incorrect number of bindings supplied. The current statement uses %d, and there are %d supplied", len(namedNames), len(params)+len(named))
			}
			return nil
		}
		if len(params) != len(namedNames) {
			return fmt.Errorf("ProgrammingError: Incorrect number of bindings supplied. The current statement uses %d, and there are %d supplied", len(namedNames), len(params))
		}
		return nil
	}
	if named != nil {
		for _, ph := range namedNames {
			name := ph
			if len(name) > 0 && (name[0] == ':' || name[0] == '@' || name[0] == '$') {
				name = name[1:]
			}
			if _, ok := named[name]; ok {
				continue
			}
			if _, ok := named[ph]; ok {
				continue
			}
			return fmt.Errorf("ProgrammingError: You did not supply a value for binding parameter %s%s", ph, ".")
		}
	}
	expected := qCount + len(namedNames)
	if supplied := len(params) + len(named); supplied != expected {
		return fmt.Errorf("ProgrammingError: Incorrect number of bindings supplied. The current statement uses %d, and there are %d supplied", expected, supplied)
	}
	return nil
}

// countPlaceholders counts positional (?) and named (:name/@name/$name)
// placeholders in a tokenized statement. Quoted tokens are single tokens so
// a "?" inside a string literal is never counted.
//
//go:noinline
func countPlaceholders(tokens []string) (positional int, named []string) {
	for _, t := range tokens {
		if t == "?" {
			positional++
			continue
		}
		if len(t) > 1 && (t[0] == ':' || t[0] == '@' || t[0] == '$') {
			named = append(named, t)
		}
	}
	return positional, named
}

// checkBindings enforces exact binding counts before execution, mirroring
// CPython's ProgrammingError messages. Callers must hold db.mu.
//
//go:noinline
func checkBindings(tokens []string, params []Value, named map[string]Value) error {
	qCount, namedNames := countPlaceholders(tokens)
	if qCount == 0 && len(namedNames) == 0 {
		if supplied := len(params) + len(named); supplied > 0 {
			return fmt.Errorf("ProgrammingError: Incorrect number of bindings supplied. The current statement uses 0, and there are %d supplied", supplied)
		}
		return nil
	}
	if qCount > 0 && len(namedNames) == 0 {
		n := len(params)
		if n == 0 && len(named) > 0 {
			n = len(named)
		}
		if n != qCount {
			return fmt.Errorf("ProgrammingError: Incorrect number of bindings supplied. The current statement uses %d, and there are %d supplied", qCount, n)
		}
		return nil
	}
	if qCount == 0 && len(namedNames) > 0 {
		if named != nil {
			for _, ph := range namedNames {
				if _, ok := named[ph[1:]]; ok {
					continue
				}
				if _, ok := named[ph]; ok {
					continue
				}
				return fmt.Errorf("ProgrammingError: You did not supply a value for binding parameter %s%s", ph, ".")
			}
			if len(named) != len(namedNames) || len(params) > 0 {
				return fmt.Errorf("ProgrammingError: Incorrect number of bindings supplied. The current statement uses %d, and there are %d supplied", len(namedNames), len(params)+len(named))
			}
			return nil
		}
		if len(params) != len(namedNames) {
			return fmt.Errorf("ProgrammingError: Incorrect number of bindings supplied. The current statement uses %d, and there are %d supplied", len(namedNames), len(params))
		}
		return nil
	}
	if named != nil {
		for _, ph := range namedNames {
			if _, ok := named[ph[1:]]; ok {
				continue
			}
			if _, ok := named[ph]; ok {
				continue
			}
			return fmt.Errorf("ProgrammingError: You did not supply a value for binding parameter %s%s", ph, ".")
		}
	}
	expected := qCount + len(namedNames)
	if supplied := len(params) + len(named); supplied != expected {
		return fmt.Errorf("ProgrammingError: Incorrect number of bindings supplied. The current statement uses %d, and there are %d supplied", expected, supplied)
	}
	return nil
}

// parseSelectPlan extracts table, WHERE tokens, and ORDER BY from SELECT tokens.
func parseSelectPlan(tokens []string) (tblLower string, whereTokens []string, orderIdx int, orderDesc bool, hasOrder bool, orderCol string, ok bool) {
	idx := 1
	if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "DISTINCT" {
		idx++
	}
	for idx < len(tokens) && strings.ToUpper(tokens[idx]) != "FROM" {
		idx++
	}
	if idx >= len(tokens) {
		return "", nil, 0, false, false, "", false
	}
	idx++
	if idx >= len(tokens) {
		return "", nil, 0, false, false, "", false
	}
	tblLower = strings.ToLower(cleanIdentifier(tokens[idx]))
	idx++
	if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "WHERE" {
		idx++
		for idx < len(tokens) &&
			strings.ToUpper(tokens[idx]) != "ORDER" &&
			strings.ToUpper(tokens[idx]) != "LIMIT" &&
			strings.ToUpper(tokens[idx]) != "GROUP" {
			whereTokens = append(whereTokens, tokens[idx])
			idx++
		}
	}
	if idx+1 < len(tokens) && strings.ToUpper(tokens[idx]) == "ORDER" && strings.ToUpper(tokens[idx+1]) == "BY" {
		idx += 2
		if idx < len(tokens) {
			orderCol = cleanIdentifier(tokens[idx])
			idx++
		}
		if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "DESC" {
			orderDesc = true
		}
		// Note: ASC is default; hasOrder true even without direction.
		hasOrder = orderCol != ""
		// orderIdx resolved by caller against live table.
	}
	return tblLower, whereTokens, orderIdx, orderDesc, hasOrder, orderCol, true
}

// cacheSelectPlan builds and caches a SELECT plan for trimmed SQL.
func (db *DB) cacheSelectPlan(trimmed string, tokens []string) {
	if db.getStmtPlan(trimmed) != nil {
		return
	}
	qCount, namedNames := countPlaceholders(tokens)
	tblLower, whereTokens, _, orderDesc, hasOrder, orderCol, ok := parseSelectPlan(tokens)
	if !ok {
		toks := append([]string(nil), tokens...)
		db.putStmtPlan(trimmed, &stmtPlan{kind: "SELECT", tokens: toks, qCount: qCount, namedNames: append([]string(nil), namedNames...)})
		return
	}
	tbl, exists := db.tables[tblLower]
	if !exists {
		return
	}
	pred := compileWhere(whereTokens, tbl)
	orderIdx := -1
	if hasOrder {
		if ci, found := tbl.ColIndex[strings.ToLower(orderCol)]; found {
			orderIdx = ci
		} else {
			hasOrder = false
		}
	}
	toks := append([]string(nil), tokens...)
	db.putStmtPlan(trimmed, &stmtPlan{
		kind: "SELECT", tokens: toks, tblLower: tblLower, numCols: len(tbl.Columns),
		where: pred, whereBase: 0, orderIdx: orderIdx, orderDesc: orderDesc,
		hasOrder: hasOrder, orderCol: strings.ToLower(orderCol),
		qCount: qCount, namedNames: append([]string(nil), namedNames...),
	})
}

// cacheInsertPlan caches INSERT tokenization and binding counts.
func (db *DB) cacheInsertPlan(trimmed string, tokens []string) {
	if db.getStmtPlan(trimmed) != nil {
		return
	}
	qCount, namedNames := countPlaceholders(tokens)
	db.putStmtPlan(trimmed, &stmtPlan{
		kind: "INSERT", tokens: append([]string(nil), tokens...),
		qCount: qCount, namedNames: append([]string(nil), namedNames...),
	})
}

// cacheUpdatePlan builds and caches an UPDATE plan.
func (db *DB) cacheUpdatePlan(trimmed string, tokens []string) {
	if db.getStmtPlan(trimmed) != nil {
		return
	}
	qCount, namedNames := countPlaceholders(tokens)
	if len(tokens) < 2 {
		return
	}
	tblLower := strings.ToLower(cleanIdentifier(tokens[1]))
	tbl, exists := db.tables[tblLower]
	if !exists {
		return
	}
	// Locate WHERE and count positional placeholders before it for base.
	whereAt := -1
	for i, t := range tokens {
		if strings.ToUpper(t) == "WHERE" {
			whereAt = i
			break
		}
	}
	var whereTokens []string
	base := 0
	if whereAt >= 0 {
		whereTokens = append([]string(nil), tokens[whereAt+1:]...)
		for _, t := range tokens[:whereAt] {
			if t == "?" {
				base++
			}
		}
		// Subtract placeholders in "UPDATE <table> SET" prefix? Actually tokens[:whereAt]
		// includes UPDATE, table, SET, assignments. Assignments are the only "?" before
		// WHERE, so counting them is exactly base. The UPDATE/table/SET keywords are
		// never "?", so no adjustment needed.
	}
	pred := compileWhere(whereTokens, tbl)
	db.putStmtPlan(trimmed, &stmtPlan{
		kind: "UPDATE", tokens: append([]string(nil), tokens...),
		tblLower: tblLower, numCols: len(tbl.Columns),
		where: pred, whereBase: base,
		qCount: qCount, namedNames: append([]string(nil), namedNames...),
	})
}

// cacheDeletePlan builds and caches a DELETE plan.
func (db *DB) cacheDeletePlan(trimmed string, tokens []string) {
	if db.getStmtPlan(trimmed) != nil {
		return
	}
	qCount, namedNames := countPlaceholders(tokens)
	tblLower := ""
	for i, t := range tokens {
		if strings.ToUpper(t) == "FROM" && i+1 < len(tokens) {
			tblLower = strings.ToLower(cleanIdentifier(tokens[i+1]))
			break
		}
		if i == 0 {
			continue
		}
		if i == 1 && strings.ToUpper(tokens[0]) == "DELETE" && strings.ToUpper(t) != "FROM" {
			tblLower = strings.ToLower(cleanIdentifier(t))
			break
		}
	}
	if tblLower == "" {
		return
	}
	tbl, exists := db.tables[tblLower]
	if !exists {
		return
	}
	whereAt := -1
	for i, t := range tokens {
		if strings.ToUpper(t) == "WHERE" {
			whereAt = i
			break
		}
	}
	var whereTokens []string
	if whereAt >= 0 {
		whereTokens = append([]string(nil), tokens[whereAt+1:]...)
	}
	pred := compileWhere(whereTokens, tbl)
	db.putStmtPlan(trimmed, &stmtPlan{
		kind: "DELETE", tokens: append([]string(nil), tokens...),
		tblLower: tblLower, numCols: len(tbl.Columns),
		where: pred, whereBase: 0,
		qCount: qCount, namedNames: append([]string(nil), namedNames...),
	})
}

// execSelectPlan runs a cached SELECT plan with precompiled WHERE/ORDER.
func (db *DB) execSelectPlan(plan *stmtPlan, params []Value, named map[string]Value) (*Result, error) {
	tbl, ok := db.tables[plan.tblLower]
	if !ok {
		return nil, fmt.Errorf("OperationalError: no such table: %s", plan.tblLower)
	}
	// Re-resolve tokens-driven clauses that affect projection/aggregates via
	// the cached token stream to avoid re-tokenizing.
	return db.execSelectWithCompiled(plan.tokens, tbl, plan.where, plan.whereBase, plan.orderIdx, plan.orderDesc, plan.hasOrder, params, named)
}

// execSelectWithCompiled is execSelect with precompiled WHERE and ORDER.
func (db *DB) execSelectWithCompiled(tokens []string, tbl *Table, pred compiledPred, base, orderIdx int, orderDesc, hasOrder bool, params []Value, named map[string]Value) (*Result, error) {
	idx := 1
	distinct := false
	if idx < len(tokens) && strings.ToUpper(tokens[idx]) == "DISTINCT" {
		distinct = true
		idx++
	}
	var projTokens []string
	for idx < len(tokens) && strings.ToUpper(tokens[idx]) != "FROM" {
		projTokens = append(projTokens, tokens[idx])
		idx++
	}
	if idx >= len(tokens) {
		return db.evalSelectExprs(projTokens, params, named)
	}
	idx++
	if idx >= len(tokens) {
		return nil, errors.New("OperationalError: missing table in FROM")
	}
	// Skip WHERE/ORDER/LIMIT parsing for row filtering; use compiled pred.
	// Re-parse LIMIT/OFFSET from tokens (cheap, few tokens).
	limit := -1
	offset := 0
	for i := range tokens {
		if strings.ToUpper(tokens[i]) == "LIMIT" {
			if i+1 < len(tokens) {
				if n, err := strconv.Atoi(tokens[i+1]); err == nil {
					limit = n
				}
			}
			if i+2 < len(tokens) && strings.ToUpper(tokens[i+2]) == "OFFSET" {
				if i+3 < len(tokens) {
					if n, err := strconv.Atoi(tokens[i+3]); err == nil {
						offset = n
					}
				}
			}
			break
		}
	}
	var filtered [][]Value
	useCompiled := pred.ok
	// PK point-lookup fast path: single equality on PK.
	if useCompiled && len(pred.atoms) == 1 {
		if row, hit := lookupPKRow(tbl, pred, params, named, base); hit {
			filtered = append(filtered, row)
			useCompiled = false
		}
	}
	if filtered == nil {
		if useCompiled {
			for _, row := range tbl.Rows {
				match, err := evalCompiledPred(pred, row, params, named, base)
				if err != nil {
					return nil, err
				}
				if !match {
					continue
				}
				filtered = append(filtered, row)
			}
		} else {
			// Fallback: extract where tokens and use legacy eval.
			var whereTokens []string
			wi := -1
			for i, t := range tokens {
				if strings.ToUpper(t) == "WHERE" {
					wi = i
					break
				}
			}
			if wi >= 0 {
				for _, t := range tokens[wi+1:] {
					u := strings.ToUpper(t)
					if u == "ORDER" || u == "LIMIT" || u == "GROUP" {
						break
					}
					whereTokens = append(whereTokens, t)
				}
			}
			for _, row := range tbl.Rows {
				if len(whereTokens) > 0 {
					pCopy := base
					match, err := evalWhere(whereTokens, tbl, row, params, named, &pCopy)
					if err != nil {
						return nil, err
					}
					if !match {
						continue
					}
				}
				filtered = append(filtered, row)
			}
		}
	}
	if hasOrder {
		if orderIdx >= 0 && orderIdx < len(tbl.Columns) {
			filtered = sortRows(filtered, orderIdx, orderDesc)
		}
	}
	projItems := splitProjection(projTokens)
	isAggregate := false
	for _, item := range projItems {
		u := strings.ToUpper(item)
		if strings.HasPrefix(u, "COUNT(") || strings.HasPrefix(u, "SUM(") ||
			strings.HasPrefix(u, "AVG(") || strings.HasPrefix(u, "MIN(") || strings.HasPrefix(u, "MAX(") {
			isAggregate = true
			break
		}
	}
	if isAggregate {
		return db.evalAggregates(projItems, tbl, filtered)
	}
	colHeaders, projColIndices, isStar := resolveProjections(projItems, tbl)
	var resultRows [][]Value
	for i, row := range filtered {
		if i < offset {
			continue
		}
		if limit >= 0 && len(resultRows) >= limit {
			break
		}
		var outRow []Value
		if isStar {
			outRow = append([]Value(nil), row...)
		} else {
			for _, ci := range projColIndices {
				if ci >= 0 && ci < len(row) {
					outRow = append(outRow, row[ci])
				} else {
					outRow = append(outRow, nil)
				}
			}
		}
		if distinct && containsRow(resultRows, outRow) {
			continue
		}
		resultRows = append(resultRows, outRow)
	}
	return &Result{Columns: colHeaders, Rows: resultRows, IsSelect: true}, nil
}

// execUpdatePlan runs a cached UPDATE plan.
func (db *DB) execUpdatePlan(plan *stmtPlan, params []Value, named map[string]Value) (*Result, error) {
	return db.execUpdate(plan.tokens, params, named)
}

// execDeletePlan runs a cached DELETE plan with compiled filter when possible.
func (db *DB) execDeletePlan(plan *stmtPlan, params []Value, named map[string]Value) (*Result, error) {
	tbl, ok := db.tables[plan.tblLower]
	if !ok {
		return nil, fmt.Errorf("OperationalError: no such table: %s", plan.tblLower)
	}
	if !plan.where.ok {
		return db.execDelete(plan.tokens, params, named)
	}
	var remaining [][]Value
	var affected int64
	useCompiled := true
	_ = useCompiled
	for _, row := range tbl.Rows {
		match, err := evalCompiledPred(plan.where, row, params, named, plan.whereBase)
		if err != nil {
			return nil, err
		}
		if match {
			affected++
			continue
		}
		remaining = append(remaining, row)
	}
	db.ensureImplicitTx()
	tbl.Rows = remaining
	tbl.rebuildIndices()
	db.rowsAffected = affected
	db.totalChanges += affected
	return &Result{RowsAffected: affected, IsDML: true}, nil
}

// savepointName cleans an optional SAVEPOINT-prefixed name token sequence.
//
//go:noinline
func savepointName(tokens []string) string {
	if len(tokens) >= 2 && strings.ToUpper(tokens[0]) == "SAVEPOINT" {
		tokens = tokens[1:]
	}
	if len(tokens) == 0 {
		return ""
	}
	return cleanIdentifier(tokens[0])
}

// execPragma implements PRAGMA table_info(name), table_list and journal_mode.
// Unknown pragmas yield an empty result, matching CPython. Callers must hold db.mu.
//
//go:noinline
func (db *DB) execPragma(tokens []string) (*Result, error) {
	if len(tokens) < 2 {
		return &Result{}, nil
	}
	name := strings.ToLower(tokens[1])
	arg := ""
	if len(tokens) >= 5 && tokens[2] == "(" {
		arg = cleanIdentifier(tokens[3])
	}
	switch name {
	case "table_info":
		tbl, ok := db.tables[strings.ToLower(arg)]
		if !ok {
			return &Result{IsSelect: true}, nil
		}
		var rows [][]Value
		for i, c := range tbl.Columns {
			var notnull int64
			if c.PrimaryKey {
				notnull = 1
			}
			var pk int64
			if c.PrimaryKey {
				pk = 1
			}
			rows = append(rows, []Value{int64(i), c.Name, c.Type, notnull, nil, pk})
		}
		return &Result{
			Columns:  []string{"cid", "name", "type", "notnull", "dflt_value", "pk"},
			Rows:     rows,
			IsSelect: true,
		}, nil
	case "table_list":
		var rows [][]Value
		for _, tbl := range db.tables {
			rows = append(rows, []Value{"main", tbl.Name, "table", int64(len(tbl.Columns)), int64(0), int64(0)})
		}
		return &Result{
			Columns:  []string{"schema", "name", "type", "ncol", "wr", "strict"},
			Rows:     rows,
			IsSelect: true,
		}, nil
	case "journal_mode":
		mode := "memory"
		if db.path != "" && db.path != ":memory:" {
			mode = "delete"
		}
		return &Result{
			Columns:  []string{"journal_mode"},
			Rows:     [][]Value{{mode}},
			IsSelect: true,
		}, nil
	default:
		return &Result{}, nil
	}
}
