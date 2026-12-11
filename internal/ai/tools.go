package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"qingdb/internal/model"
)

const (
	maxRows         = 100
	toolTimeout     = 15 * time.Second
	maxToolResult   = 64 * 1024
	maxListedTables = 200
)

type ToolExecutor interface {
	ListConnections(ctx context.Context) ([]ConnectionSummary, error)
	ListSchemas(ctx context.Context, connID string) ([]string, error)
	ListTables(ctx context.Context, connID, schema string) (TableListResult, error)
	GetTableSchema(ctx context.Context, connID, schema, table string) (TableSchemaDetail, error)
	RunReadOnlySQL(ctx context.Context, connID, schema, query string, maxRows int) (ReadOnlySQLResult, error)
	OpenWorkspace(ctx context.Context, action WorkspaceAction) (WorkspaceAction, error)
}

type TableBrief struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type TableListResult struct {
	ConnectionID string         `json:"connectionId"`
	Schema       string         `json:"schema"`
	TotalCount   int            `json:"totalCount"`
	CountsByType map[string]int `json:"countsByType"`
	Tables       []TableBrief   `json:"tables"`
	Truncated    bool           `json:"truncated,omitempty"`
}

type TableSchemaDetail struct {
	ConnectionID string             `json:"connectionId"`
	Schema       string             `json:"schema"`
	Table        string             `json:"table"`
	Columns      []model.ColumnInfo `json:"columns"`
	Indexes      []model.IndexInfo  `json:"indexes"`
	DDLSummary   string             `json:"ddlSummary"`
}

type ReadOnlySQLResult struct {
	ConnectionID string   `json:"connectionId"`
	Schema       string   `json:"schema"`
	Columns      []string `json:"columns"`
	Rows         [][]any  `json:"rows"`
	Truncated    bool     `json:"truncated,omitempty"`
}

type ToolEventMeta struct {
	ConnID      string `json:"connId,omitempty"`
	Schema      string `json:"schema,omitempty"`
	Summary     string `json:"summary"`
	Table       string `json:"table,omitempty"`
	SQL         string `json:"sql,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Title       string `json:"title,omitempty"`
	AutoExecute *bool  `json:"autoExecute,omitempty"`
	RiskLevel   string `json:"riskLevel,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

type WorkspaceAction struct {
	Action string `json:"action"`
	ToolEventMeta
}

type ToolEvent struct {
	ToolEventMeta
	Step   int    `json:"step"`
	Tool   string `json:"tool"`
	Status string `json:"status"`
}

type StreamCallbacks struct {
	OnChunk    func(string)
	OnTool     func(ToolEvent)
	OnComplete func(ChatCompletion)
}

type ChatCompletion struct {
	TargetConnID string
	TargetSchema string
}

type toolDefinition struct {
	Type     string       `json:"type"`
	Function toolFunction `json:"function"`
}

type toolFunction struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Parameters  toolParams `json:"parameters"`
}

type toolParams struct {
	Type                 string                  `json:"type"`
	Properties           map[string]toolProperty `json:"properties"`
	Required             []string                `json:"required"`
	AdditionalProperties bool                    `json:"additionalProperties"`
}

type toolProperty struct {
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Enum        []string `json:"enum,omitempty"`
}

func defineTool(name, description string, required ...string) toolDefinition {
	params := toolParams{Type: "object", Properties: map[string]toolProperty{}, Required: append([]string{}, required...)}
	for _, key := range required {
		params.Properties[key] = toolProperty{Type: "string"}
	}
	switch name {
	case "list_tables", "get_table_schema", "run_readonly_sql", "open_query_in_workspace":
		params.Properties["schema"] = toolProperty{Type: "string", Description: "Schema name. Omit for the default schema."}
	}
	switch name {
	case "open_table_preview":
		params.Properties["mode"] = toolProperty{Type: "string", Description: "Preview mode. Defaults to data.", Enum: []string{"data", "structure"}}
	case "open_query_in_workspace":
		params.Properties["title"] = toolProperty{Type: "string", Description: "Optional SQL tab title."}
		params.Properties["auto_execute"] = toolProperty{Type: "boolean", Description: "Run a single read-only SQL statement in the workspace. Defaults to false."}
	}
	return toolDefinition{Type: "function", Function: toolFunction{Name: name, Description: description, Parameters: params}}
}

var chatTools = []toolDefinition{
	defineTool("list_connections", "List saved database connections and their IDs without credentials."),
	defineTool("list_schemas", "List schemas on a saved connection.", "connId"),
	defineTool("list_tables", "List tables and views in a schema, with counts by type.", "connId"),
	defineTool("get_table_schema", "Get columns, indexes, and a DDL summary for a table or view.", "connId", "table"),
	defineTool("run_readonly_sql", "Run a single read-only SQL statement on a saved SQL connection. Returns up to 100 rows.", "connId", "sql"),
	defineTool("open_table_preview", "Open a table's data or structure tab in the main workspace.", "connection_id", "schema", "table"),
	defineTool("open_query_in_workspace", "Open a SQL tab in the main workspace and optionally run a single read-only statement there. Returns a status, not rows.", "connection_id", "sql"),
}

type toolArgs struct {
	ConnID       string `json:"connId"`
	ConnectionID string `json:"connection_id"`
	Schema       string `json:"schema"`
	Table        string `json:"table"`
	SQL          string `json:"sql"`
	Mode         string `json:"mode"`
	Title        string `json:"title"`
	AutoExecute  bool   `json:"auto_execute"`
}

func ExecuteToolCall(ctx context.Context, exec ToolExecutor, name, argsJSON string) (string, ToolEventMeta, error) {
	return executeToolCall(ctx, exec, name, argsJSON, nil)
}

func executeToolCall(ctx context.Context, exec ToolExecutor, name, argsJSON string, onStart func(ToolEventMeta)) (string, ToolEventMeta, error) {
	args := &toolArgs{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || args == nil {
		return toolFailure(ToolEventMeta{Summary: "工具参数无效"}, errors.New("tool arguments must be a JSON object"))
	}
	if args.ConnectionID != "" {
		args.ConnID = args.ConnectionID
	}
	meta := ToolEventMeta{ConnID: args.ConnID, Schema: args.Schema}
	switch name {
	case "list_connections":
		meta = ToolEventMeta{Summary: "查找连接列表"}
	case "list_schemas":
		meta.Schema = ""
		meta.Summary = fmt.Sprintf("读取连接 %s 的 Schema 列表", clipText(args.ConnID, 80))
	case "list_tables":
		meta.Summary = fmt.Sprintf("读取 %s 表清单", schemaLabel(args.Schema))
	case "get_table_schema":
		meta.Table = args.Table
		meta.Summary = fmt.Sprintf("读取表 %s 结构", clipText(args.Table, 80))
	case "run_readonly_sql":
		meta.SQL = args.SQL
		meta.Summary = "执行只读查询"
	case "open_table_preview":
		meta.Table, meta.Mode = args.Table, args.Mode
		if meta.Mode == "" {
			meta.Mode = "data"
		}
		meta.Summary = fmt.Sprintf("打开表 %s 预览", clipText(args.Table, 80))
	case "open_query_in_workspace":
		meta.SQL, meta.Title = args.SQL, clipText(strings.TrimSpace(args.Title), 80)
		meta.Summary = "在主工作区打开 SQL"
		risk := ClassifySQLRisk(args.SQL)
		meta.RiskLevel = risk.Risk
		autoExecute := args.AutoExecute && risk.IsSingleRead()
		meta.AutoExecute = &autoExecute
		switch {
		case len(risk.Statements) > 1:
			if risk.ReadOnly {
				meta.RiskLevel = "multiple_statements"
			}
			meta.Reason = "Automatic execution requires exactly one read-only SQL statement. " + risk.Reason
		case !risk.IsSingleRead():
			meta.Reason = risk.Reason
		}
	default:
		return toolFailure(ToolEventMeta{Summary: "未知工具"}, errors.New("unknown database tool"))
	}
	if onStart != nil {
		onStart(meta)
	}
	if name == "run_readonly_sql" {
		risk := ClassifySQLRisk(args.SQL)
		if !risk.IsSingleRead() {
			return toolFailure(meta, errors.New("refused: exactly one read-only SQL statement is required. Present the SQL in a code block for manual user confirmation"))
		}
		meta.RiskLevel = risk.Risk
	}
	if name != "list_connections" && strings.TrimSpace(args.ConnID) == "" {
		return toolFailure(meta, errors.New("a saved connection ID is required"))
	}
	if (name == "get_table_schema" || name == "open_table_preview") && strings.TrimSpace(args.Table) == "" {
		return toolFailure(meta, errors.New("a table name is required"))
	}
	if name == "open_table_preview" {
		if strings.TrimSpace(args.Schema) == "" {
			return toolFailure(meta, errors.New("a schema name is required"))
		}
		if meta.Mode != "data" && meta.Mode != "structure" {
			return toolFailure(meta, errors.New("mode must be data or structure"))
		}
	}
	if name == "open_query_in_workspace" && strings.TrimSpace(args.SQL) == "" {
		return toolFailure(meta, errors.New("SQL is required"))
	}
	if exec == nil {
		return toolFailure(meta, errors.New("database tools are unavailable"))
	}
	ctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return toolFailure(meta, err)
	}

	var result any
	var err error
	switch name {
	case "list_connections":
		result, err = exec.ListConnections(ctx)
	case "list_schemas":
		var schemas []string
		schemas, err = exec.ListSchemas(ctx, args.ConnID)
		result = struct {
			ConnectionID string   `json:"connectionId"`
			Schemas      []string `json:"schemas"`
		}{args.ConnID, schemas}
	case "list_tables":
		var tables TableListResult
		tables, err = exec.ListTables(ctx, args.ConnID, args.Schema)
		if err == nil {
			meta.Schema = tables.Schema
			meta.Summary = fmt.Sprintf("读取 %s 表清单（共 %d 张）", schemaLabel(tables.Schema), tables.TotalCount)
			if len(tables.Tables) > maxListedTables {
				tables.Tables, tables.Truncated = tables.Tables[:maxListedTables], true
			}
			result = tables
		}
	case "get_table_schema":
		var table TableSchemaDetail
		table, err = exec.GetTableSchema(ctx, args.ConnID, args.Schema, args.Table)
		if err == nil {
			meta.Schema = table.Schema
			table.DDLSummary = clipText(table.DDLSummary, 4000)
			result = table
		}
	case "run_readonly_sql":
		var query ReadOnlySQLResult
		query, err = exec.RunReadOnlySQL(ctx, args.ConnID, args.Schema, args.SQL, maxRows)
		if err == nil {
			meta.Schema = query.Schema
			if len(query.Rows) > maxRows {
				query.Rows, query.Truncated = query.Rows[:maxRows], true
			}
			header := query
			header.Rows = nil
			header.Truncated = true
			encodedHeader, _ := json.Marshal(header)
			remaining := maxToolResult - len(encodedHeader)
			for index, row := range query.Rows {
				data, marshalErr := json.Marshal(row)
				if marshalErr != nil || len(data)+1 > remaining {
					query.Rows, query.Truncated = query.Rows[:index], true
					break
				}
				remaining -= len(data) + 1
			}
			result = query
			meta.Summary = fmt.Sprintf("执行只读查询（返回 %d 行）", len(query.Rows))
		}
	case "open_table_preview", "open_query_in_workspace":
		action := WorkspaceAction{Action: "open_query", ToolEventMeta: meta}
		if name == "open_table_preview" {
			action.Action = "open_table"
			action.Summary = "已在主工作区打开表数据"
			if meta.Mode == "structure" {
				action.Summary = "已在主工作区打开表结构"
			}
		} else if *meta.AutoExecute {
			action.Summary = "已在主工作区打开 SQL 并请求自动执行"
		} else {
			action.Summary = "已将 SQL 填入主工作区编辑器，等待用户执行"
		}
		var opened WorkspaceAction
		opened, err = exec.OpenWorkspace(ctx, action)
		if err == nil {
			meta = opened.ToolEventMeta
			opened.SQL = "" // The model already supplied the SQL.
			result = opened
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return toolFailure(meta, err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		return toolFailure(meta, errors.New("could not encode database tool result"))
	}
	if len(data) > maxToolResult {
		return toolFailure(meta, errors.New("database tool result is too large. Request fewer rows or columns or narrow the schema"))
	}
	return string(data), meta, nil
}

func schemaLabel(schema string) string {
	if schema == "" {
		return "默认 Schema"
	}
	return clipText(schema, 80)
}

func toolFailure(meta ToolEventMeta, err error) (string, ToolEventMeta, error) {
	meta.Summary += "失败"
	data, _ := json.Marshal(map[string]string{"error": clipText(err.Error(), 500)})
	return string(data), meta, err
}
