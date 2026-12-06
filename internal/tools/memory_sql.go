package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/alex0esc/ceres/internal/agentdb"
	"github.com/alex0esc/ceres/pkg/config"
	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/alex0esc/ceres/pkg/tool"
)

const memorySQLTimeout = 5 * time.Second

// catalogTable is the only predefined table. It cannot be dropped or altered.
const catalogTable = "table_catalog"

const defaultSchema = `
CREATE TABLE IF NOT EXISTS table_catalog (
	table_name  TEXT PRIMARY KEY COLLATE NOCASE,
	description TEXT NOT NULL,
	updated_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
INSERT OR IGNORE INTO table_catalog(table_name, description)
VALUES ('table_catalog', 'Inhaltsverzeichnis: listet alle Tabellen dieser Datenbank mit einer kurzen Beschreibung ihres Zwecks.');
`

const (
	// Optional quote characters around identifiers: " ` [ ]
	sqlQuoteOpen  = `["` + "`" + `\[]?`
	sqlQuoteClose = `(?:["` + "`" + `\]]|\b)`
)

var (
	// Matches '...' string literals (with '' as escaped quote), so that keywords
	// inside stored text (e.g. "please attach the file") do not trigger the checks.
	memorySQLStringLiteral = regexp.MustCompile(`'(?:[^']|'')*'`)

	// Statements that could reach outside of the agent's own database file.
	// \b does not match inside pragma_table_info(), so that function stays usable in SELECTs.
	memorySQLForbidden = regexp.MustCompile(`(?i)\b(attach|detach|pragma|load_extension|vacuum)\b`)

	// DROP TABLE / ALTER TABLE (incl. RENAME) on the protected catalog table.
	// Handles IF EXISTS, an optional "main." prefix and identifier quoting.
	memorySQLProtectCatalog = regexp.MustCompile(
		`(?i)\b(?:drop|alter)\s+table\s+(?:if\s+exists\s+)?` +
			`(?:` + sqlQuoteOpen + `main` + sqlQuoteClose + `\s*\.\s*)?` +
			sqlQuoteOpen + catalogTable + sqlQuoteClose)
)

type MemorySQLTool struct{}

// NewMemorySQLTool constructs a MemorySQLTool. The result limits are configured
// per agent and read in the handler.
func NewMemorySQLTool() MemorySQLTool {
	return MemorySQLTool{}
}

func (MemorySQLTool) Name() string {
	return "memory_sql"
}

func (MemorySQLTool) Description() string {
	return "Your persistent memory: a private SQLite database that belongs only to you. " +
		"You may pass multiple SQL statements separated by ';'; they are executed in order and the result of each statement is returned. " +
		"The only predefined table is 'table_catalog' (table_name, description, updated_at), which acts as a table of contents: " +
		"it lists every table you create, along with a short description of what it's for. " +
		"table_catalog cannot be dropped, renamed or altered. " +
		"All other tables are up to you: create, alter and drop them freely and choose their names, columns and structure as you see fit. " +
		"updated_at is stored as an ISO8601 UTC string (e.g. '2026-09-22T14:30:00Z'), not a unix timestamp - " +
		"use strftime('%Y-%m-%dT%H:%M:%SZ', 'now') as the default for any timestamp column you add to your own tables too. " +
		"IMPORTANT: Whenever you CREATE a new table, you MUST also INSERT a row into table_catalog describing its purpose. " +
		"Whenever you DROP one of your tables, you MUST also DELETE its corresponding row from table_catalog. " +
		"This is NOT enforced by the tool - keeping table_catalog accurate and up to date is entirely your responsibility. " +
		"Escape single quotes in strings by doubling them (it''s). Never use double quotes for string literals. " +
		"ATTACH, DETACH, PRAGMA, VACUUM and LOAD_EXTENSION statements are forbidden. "
}

func (MemorySQLTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"sql": map[string]any{
				"type":        "string",
				"description": "The SQL command to execute (e.g., SELECT, INSERT, CREATE TABLE).",
			},
		},
		"required":             []string{"sql"},
		"additionalProperties": false,
	}
}

func (MemorySQLTool) Handler() tool.ToolHandler {
	return func(ctx context.Context, argumentsJSON string, handle handles.AgentHandle) (string, error) {
		agentName := strings.TrimSpace(handle.Name())
		if agentName == "" {
			return "", fmt.Errorf("memory_sql: agent handle returned empty name")
		}

		maxRows := config.ReadEntry(handle.Config(), "tool_settings.memory_sql.max_rows", 100)
		maxColumns := config.ReadEntry(handle.Config(), "tool_settings.memory_sql.max_columns", 50)

		var args struct {
			SQL string `json:"sql"`
		}
		if argumentsJSON != "" {
			if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
				return "", fmt.Errorf("memory_sql: invalid arguments: %w", err)
			}
		}

		if err := memorySQLCheck(args.SQL); err != nil {
			return "", err
		}

		ctx, cancel := context.WithTimeout(ctx, memorySQLTimeout)
		defer cancel()

		db, err := openMemoryDB(ctx, agentName)
		if err != nil {
			return "", fmt.Errorf("memory_sql: %w", err)
		}

		return memorySQLExecute(ctx, db, args.SQL, maxRows, maxColumns)
	}
}

// ---------------------------------------------------------------------------
// Database handling
// ---------------------------------------------------------------------------

type memoryDB struct {
	rw *sql.DB // read/write connection
	ro *sql.DB // connection with query_only, used for queries
}

// schemaMu guards the per-agent schema initialisation. Connections are owned
// by agentdb and reused across tool calls; this only creates the base table.
var (
	schemaMu sync.Mutex
	schemas  = make(map[string]bool)
)

func openMemoryDB(ctx context.Context, agentName string) (*memoryDB, error) {
	dbs, err := agentdb.Open(agentName)
	if err != nil {
		return nil, fmt.Errorf("could not open agent databases: %w", err)
	}

	schemaMu.Lock()
	defer schemaMu.Unlock()
	if !schemas[agentName] {
		// Creates the file on first use and makes sure the base table exists.
		if _, err := dbs.MemoryRW.ExecContext(ctx, defaultSchema); err != nil {
			return nil, fmt.Errorf("could not initialise database: %w", err)
		}
		schemas[agentName] = true
	}

	return &memoryDB{rw: dbs.MemoryRW, ro: dbs.MemoryRO}, nil
}

// memorySQLCheck rejects empty statements, statements that could leave the agent's
// own database, and statements that would drop or alter the protected table_catalog.
func memorySQLCheck(stmt string) error {
	if strings.TrimSpace(stmt) == "" {
		return fmt.Errorf("memory_sql: 'sql' is required")
	}

	// Remove string literals so that stored text cannot trigger the checks.
	stripped := memorySQLStringLiteral.ReplaceAllString(stmt, "''")

	if kw := memorySQLForbidden.FindString(stripped); kw != "" {
		return fmt.Errorf("memory_sql: keyword %q is not allowed", strings.ToUpper(kw))
	}
	if memorySQLProtectCatalog.MatchString(stripped) {
		return fmt.Errorf("memory_sql: table_catalog is a protected table and cannot be dropped, renamed or altered")
	}
	return nil
}

// ---------------------------------------------------------------------------
// Result handling
// ---------------------------------------------------------------------------

type memorySQLResult struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

func memorySQLSelect(ctx context.Context, db *sql.DB, maxRows, maxCols int, query string, args ...any) (*memorySQLResult, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	if len(cols) > maxCols {
		return nil, fmt.Errorf("query returned %d columns, which exceeds the configured max_columns limit (%d)", len(cols), maxCols)
	}

	res := &memorySQLResult{
		Columns: cols,
		Rows:    [][]any{},
	}

	for rows.Next() {
		if len(res.Rows) >= maxRows {
			return nil, fmt.Errorf("query returned more than %d rows, which exceeds the configured max_rows limit (%d)", maxRows, maxRows)
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = fmt.Sprintf("<blob, %d bytes>", len(b))
			}
		}
		res.Rows = append(res.Rows, vals)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// Execution
// ---------------------------------------------------------------------------

// splitSQLStatements splits an SQL string into individual statements on
// semicolons, while ignoring semicolons inside quoted strings, identifiers,
// and comments.
func splitSQLStatements(input string) []string {
	var stmts []string
	start := 0
	inSingle := false
	inDouble := false
	inBacktick := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < len(input); i++ {
		ch := input[i]
		var next byte
		if i+1 < len(input) {
			next = input[i+1]
		}

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && next == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				if next == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		if inDouble {
			if ch == '"' {
				if next == '"' {
					i++
					continue
				}
				inDouble = false
			}
			continue
		}
		if inBacktick {
			if ch == '`' {
				inBacktick = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				inBracket = false
			}
			continue
		}

		switch {
		case ch == '-' && next == '-':
			inLineComment = true
			i++
		case ch == '/' && next == '*':
			inBlockComment = true
			i++
		case ch == '\'':
			inSingle = true
		case ch == '"':
			inDouble = true
		case ch == '`':
			inBacktick = true
		case ch == '[':
			inBracket = true
		case ch == ';':
			stmt := strings.TrimSpace(input[start:i])
			if stmt != "" {
				stmts = append(stmts, stmt)
			}
			start = i + 1
		}
	}

	if tail := strings.TrimSpace(input[start:]); tail != "" {
		stmts = append(stmts, tail)
	}
	return stmts
}

// isSelectQuery checks if the statement is a read-only query to route it to the ro connection.
func isSelectQuery(sql string) bool {
	s := strings.ToUpper(strings.TrimSpace(sql))
	return strings.HasPrefix(s, "SELECT") ||
		strings.HasPrefix(s, "WITH") ||
		strings.HasPrefix(s, "VALUES") ||
		strings.HasPrefix(s, "EXPLAIN")
}

func memorySQLExecuteOne(ctx context.Context, db *memoryDB, query string, maxRows, maxColumns int) (any, error) {
	if isSelectQuery(query) {
		res, err := memorySQLSelect(ctx, db.ro, maxRows, maxColumns, query)
		if err != nil {
			return nil, fmt.Errorf("memory_sql: query failed: %w", err)
		}
		return res, nil
	}

	// For non-SELECT queries (INSERT, UPDATE, CREATE, etc.), use the read/write connection.
	res, err := db.rw.ExecContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("memory_sql: exec failed: %w", err)
	}

	affected, _ := res.RowsAffected()
	var lastID int64
	if id, err := res.LastInsertId(); err == nil {
		lastID = id
	}

	return struct {
		OK           bool  `json:"ok"`
		RowsAffected int64 `json:"rows_affected"`
		LastInsertID int64 `json:"last_insert_id,omitempty"`
	}{true, affected, lastID}, nil
}

func memorySQLExecute(ctx context.Context, db *memoryDB, query string, maxRows, maxColumns int) (string, error) {
	stmts := splitSQLStatements(query)
	if len(stmts) == 0 {
		return "", fmt.Errorf("memory_sql: 'sql' is required")
	}

	if len(stmts) == 1 {
		res, err := memorySQLExecuteOne(ctx, db, stmts[0], maxRows, maxColumns)
		if err != nil {
			return "", err
		}
		return marshalResult("memory_sql", res)
	}

	type statementResult struct {
		SQL    string `json:"sql"`
		Result any    `json:"result"`
	}

	results := make([]statementResult, 0, len(stmts))
	for i, stmt := range stmts {
		res, err := memorySQLExecuteOne(ctx, db, stmt, maxRows, maxColumns)
		if err != nil {
			return "", fmt.Errorf("statement %d failed: %w", i+1, err)
		}
		results = append(results, statementResult{SQL: stmt, Result: res})
	}

	return marshalResult("memory_sql", struct {
		Results []statementResult `json:"results"`
	}{Results: results})
}
