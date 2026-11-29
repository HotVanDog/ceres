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
		"IMPORTANT: If you pass multiple statements separated by ';', ALL of them are executed, " +
		"but the output and 'rows_affected' will ONLY show the result of the VERY LAST statement. " +
		"The only predefined table is 'table_catalog' (table_name, description, updated_at), which acts as a table of contents: " +
		"it lists every table you create, along with a short description of what it's for. " +
		"table_catalog cannot be dropped, renamed or altered. " +
		"All other tables are up to you: create, alter and drop them freely and choose their names, columns and structure as you see fit. " +
		"updated_at is stored as an ISO8601 UTC string (e.g. '2026-09-22T14:30:00Z'), not a unix timestamp — " +
		"use strftime('%Y-%m-%dT%H:%M:%SZ', 'now') as the default for any timestamp column you add to your own tables too. " +
		"Discover the schema with: SELECT * FROM table_catalog; or SELECT name, sql FROM sqlite_master WHERE type='table'; " +
		"or SELECT * FROM pragma_table_info('table_name');. " +
		"IMPORTANT: Whenever you CREATE a new table, you MUST also INSERT a row into table_catalog describing its purpose. " +
		"Whenever you DROP one of your tables, you MUST also DELETE its corresponding row from table_catalog. " +
		"This is NOT enforced by the tool — keeping table_catalog accurate and up to date is entirely your responsibility. " +
		"Upsert a catalog entry with: INSERT INTO table_catalog(table_name, description) VALUES ('my_table', 'what it stores and why') " +
		"ON CONFLICT(table_name) DO UPDATE SET description = excluded.description, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now'). " +
		"Escape single quotes in strings by doubling them (it''s). Never use double quotes for string literals. " +
		"ATTACH, DETACH, PRAGMA, VACUUM and LOAD_EXTENSION statements are forbidden. " +
		"Result sets are truncated based on per-agent limits (tool_settings.memory_sql.max_rows, tool_settings.memory_sql.max_columns)."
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
	Columns          []string `json:"columns"`
	Rows             [][]any  `json:"rows"`
	Truncated        bool     `json:"truncated,omitempty"`
	ColumnsTruncated bool     `json:"columns_truncated,omitempty"`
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

	columnsTruncated := false
	if len(cols) > maxCols {
		cols = cols[:maxCols]
		columnsTruncated = true
	}

	res := &memorySQLResult{
		Columns:          cols,
		Rows:             [][]any{},
		ColumnsTruncated: columnsTruncated,
	}

	for rows.Next() {
		if len(res.Rows) >= maxRows {
			res.Truncated = true
			break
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

func memorySQLMarshal(v any) (string, error) {
	return marshalResult("memory_sql", v)
}

// ---------------------------------------------------------------------------
// Execution
// ---------------------------------------------------------------------------

// isSelectQuery checks if the statement is a read-only query to route it to the ro connection.
func isSelectQuery(sql string) bool {
	s := strings.ToUpper(strings.TrimSpace(sql))
	return strings.HasPrefix(s, "SELECT") ||
		strings.HasPrefix(s, "WITH") ||
		strings.HasPrefix(s, "VALUES") ||
		strings.HasPrefix(s, "EXPLAIN")
}

func memorySQLExecute(ctx context.Context, db *memoryDB, query string, maxRows, maxColumns int) (string, error) {
	if isSelectQuery(query) {
		res, err := memorySQLSelect(ctx, db.ro, maxRows, maxColumns, query)
		if err != nil {
			return "", fmt.Errorf("memory_sql: query failed: %w", err)
		}
		return memorySQLMarshal(res)
	}

	// For non-SELECT queries (INSERT, UPDATE, CREATE, etc.), use the read/write connection.
	res, err := db.rw.ExecContext(ctx, query)
	if err != nil {
		return "", fmt.Errorf("memory_sql: exec failed: %w", err)
	}

	affected, _ := res.RowsAffected()
	var lastID int64
	if id, err := res.LastInsertId(); err == nil {
		lastID = id
	}

	return memorySQLMarshal(struct {
		OK           bool  `json:"ok"`
		RowsAffected int64 `json:"rows_affected"`
		LastInsertID int64 `json:"last_insert_id,omitempty"`
	}{true, affected, lastID})
}
