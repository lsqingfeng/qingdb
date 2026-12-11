package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"qingdb/internal/ai"
	"qingdb/internal/model"
	"qingdb/internal/ncx"
	"qingdb/internal/service"
	"qingdb/internal/store"
)

type App struct {
	ready       chan struct{}
	ctx         context.Context
	store       *store.Store
	service     *service.Service
	connections sync.Mutex
	aiStreamsMu sync.Mutex
	aiStreams   map[string]context.CancelFunc
	aiStopping  bool
	aiWorkers   sync.WaitGroup
	aiEmit      func(string, map[string]any)
}

func NewApp() *App {
	return &App{ready: make(chan struct{}), aiStreams: make(map[string]context.CancelFunc)}
}

func (a *App) startup(ctx context.Context) {
	defer close(a.ready)
	a.ctx = ctx
	a.aiEmit = func(name string, payload map[string]any) {
		wailsruntime.EventsEmit(ctx, name, payload)
	}
	st, err := store.NewStore("")
	if err != nil {
		log.Fatalf("initialize QingDB store: %v", err)
	}
	a.store = st
	a.service = service.NewService(st)
}

func (a *App) shutdown(ctx context.Context) {
	service := a.databaseService()
	a.aiStreamsMu.Lock()
	a.aiStopping = true
	for _, cancel := range a.aiStreams {
		cancel()
	}
	a.aiStreamsMu.Unlock()
	a.aiWorkers.Wait()
	if err := service.Close(); err != nil {
		wailsruntime.LogError(ctx, err.Error())
	}
}

// Wails runs startup asynchronously, so bindings wait until initialization completes.
func (a *App) connectionStore() *store.Store {
	<-a.ready
	return a.store
}

func (a *App) databaseService() *service.Service {
	<-a.ready
	return a.service
}

// Greet serves the starter Vue screen.
func (a *App) Greet(name string) string { return fmt.Sprintf("Hello %s, welcome to QingDB.", name) }

func (a *App) GetAIConfig() (ai.ConfigDTO, error) {
	return ai.GetConfigDTO(a.connectionStore())
}

func (a *App) SaveAIConfig(input ai.ConfigDTO) (ai.ConfigDTO, error) {
	return ai.SaveConfig(a.connectionStore(), input)
}

func (a *App) FetchAIModels(input ai.ConfigDTO) ([]string, error) {
	cfg, err := ai.ResolveConfig(a.connectionStore(), input)
	if err != nil {
		return nil, err
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return ai.FetchModels(ctx, cfg)
}

func (a *App) TestAIConnection(input ai.ConfigDTO) ai.TestResult {
	cfg, err := ai.ResolveConfig(a.connectionStore(), input)
	if err != nil {
		return ai.TestResult{Message: err.Error()}
	}
	return ai.TestConnection(a.ctx, cfg)
}

func (a *App) StartAIChat(req ai.ChatRequest) (string, error) {
	cfg, err := ai.LoadConfig(a.connectionStore())
	if err != nil {
		return "", err
	}
	if a.ctx == nil || a.aiEmit == nil {
		return "", errors.New("desktop runtime is unavailable")
	}
	id := req.StreamID
	if id == "" {
		id = uuid.NewString()
	}
	executor := appAITools{app: a, streamID: id, knownSchemas: make(map[string][]string)}
	for _, connection := range req.Connections {
		executor.knownSchemas[connection.ID] = connection.Schemas
	}
	req.Connections, err = executor.ListConnections(a.ctx)
	if err != nil {
		return "", err
	}
	messages := ai.BuildMessages(req)

	a.aiStreamsMu.Lock()
	defer a.aiStreamsMu.Unlock()
	if a.aiStopping {
		return "", errors.New("AI chat is shutting down")
	}
	if _, active := a.aiStreams[id]; active {
		return "", errors.New("AI stream ID is already active")
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.aiStreams[id] = cancel
	a.aiWorkers.Add(1)
	go a.runAIChat(ctx, id, cfg, messages, executor)
	return id, nil
}

func (a *App) runAIChat(ctx context.Context, id string, cfg ai.Config, messages []ai.ChatMessage, executor ai.ToolExecutor) {
	defer a.aiWorkers.Done()
	var target ai.ChatCompletion
	err := ai.StreamChatWithTools(ctx, cfg, messages, executor, ai.StreamCallbacks{
		OnChunk: func(chunk string) {
			if ctx.Err() == nil {
				a.aiEmit("ai:chunk", map[string]any{"streamId": id, "content": chunk})
			}
		},
		OnTool: func(event ai.ToolEvent) {
			if ctx.Err() == nil {
				payload := aiToolPayload(id, event.ToolEventMeta)
				payload["step"], payload["tool"], payload["status"] = strconv.Itoa(event.Step), event.Tool, event.Status
				if event.ConnID != "" {
					payload["connected"] = strconv.FormatBool(a.databaseService().IsConnected(event.ConnID))
				}
				a.aiEmit("ai:tool", payload)
			}
		},
		OnComplete: func(completion ai.ChatCompletion) { target = completion },
	})
	a.aiStreamsMu.Lock()
	cancel := a.aiStreams[id]
	wasCancelled := ctx.Err() != nil
	delete(a.aiStreams, id)
	cancel()
	a.aiStreamsMu.Unlock()

	if err != nil && !wasCancelled {
		a.aiEmit("ai:error", map[string]any{"streamId": id, "error": err.Error()})
		return
	}
	payload := map[string]any{"streamId": id}
	if target.TargetConnID != "" {
		payload["connId"], payload["schema"] = target.TargetConnID, target.TargetSchema
	}
	a.aiEmit("ai:done", payload)
}

func aiToolPayload(streamID string, meta ai.ToolEventMeta) map[string]any {
	payload := map[string]any{"streamId": streamID, "summary": meta.Summary, "schema": meta.Schema}
	for key, value := range map[string]string{
		"connId": meta.ConnID, "table": meta.Table, "sql": meta.SQL, "mode": meta.Mode,
		"title": meta.Title, "riskLevel": meta.RiskLevel, "reason": meta.Reason,
	} {
		if value != "" {
			payload[key] = value
		}
	}
	if meta.AutoExecute != nil {
		payload["autoExecute"] = *meta.AutoExecute
	}
	return payload
}

type appAITools struct {
	app          *App
	streamID     string
	knownSchemas map[string][]string
}

func (t appAITools) ListConnections(ctx context.Context) ([]ai.ConnectionSummary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	saved, err := t.app.connectionStore().ListConnections()
	if err != nil {
		return nil, errors.New("could not list saved connections")
	}
	online := t.app.databaseService().ListConnectedIDs()
	directory := make([]ai.ConnectionSummary, 0, len(saved))
	for _, conn := range saved {
		schemas := t.knownSchemas[conn.ID]
		if len(schemas) == 0 && conn.Schema != "" {
			schemas = []string{conn.Schema}
		}
		directory = append(directory, ai.ConnectionSummary{
			ID: conn.ID, Name: conn.Name, Type: string(conn.Type), Database: conn.Database,
			Connected: slices.Contains(online, conn.ID), Schemas: schemas,
		})
	}
	return directory, nil
}

func (t appAITools) ensureConnected(ctx context.Context, id string) error {
	db := t.app.databaseService()
	if db.IsConnected(id) {
		return ctx.Err()
	}
	if err := db.ConnectContext(ctx, id); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("could not connect to the saved connection. Check that the connection ID and saved settings are valid")
	}
	t.app.aiEmit("ai:connected", map[string]any{"streamId": t.streamID, "connId": id, "connected": "true"})
	return nil
}

func (t appAITools) ListSchemas(ctx context.Context, id string) ([]string, error) {
	if err := t.ensureConnected(ctx, id); err != nil {
		return nil, err
	}
	items, err := t.app.databaseService().ListSchemasContext(ctx, id)
	if err != nil {
		return nil, aiDatabaseError(ctx, "could not list schemas for this connection")
	}
	schemas := make([]string, 0, len(items))
	for _, item := range items {
		schemas = append(schemas, item.Name)
	}
	t.knownSchemas[id] = schemas
	return schemas, nil
}

func (t appAITools) ListTables(ctx context.Context, id, schema string) (ai.TableListResult, error) {
	if err := t.ensureConnected(ctx, id); err != nil {
		return ai.TableListResult{}, err
	}
	items, schema, err := t.app.databaseService().ListTablesContext(ctx, id, schema)
	if err != nil {
		return ai.TableListResult{}, aiDatabaseError(ctx, "could not list tables. Check the schema name and permissions")
	}
	result := ai.TableListResult{
		ConnectionID: id, Schema: schema, TotalCount: len(items),
		CountsByType: map[string]int{}, Tables: make([]ai.TableBrief, 0, len(items)),
	}
	for _, item := range items {
		result.CountsByType[item.Type]++
		result.Tables = append(result.Tables, ai.TableBrief{Name: item.Name, Type: item.Type})
	}
	return result, nil
}

func (t appAITools) GetTableSchema(ctx context.Context, id, schema, table string) (ai.TableSchemaDetail, error) {
	if err := t.ensureConnected(ctx, id); err != nil {
		return ai.TableSchemaDetail{}, err
	}
	meta, err := t.app.databaseService().GetTableMetaContext(ctx, id, schema, table)
	if err != nil {
		return ai.TableSchemaDetail{}, aiDatabaseError(ctx, "could not inspect the table. Check the schema, table name, and permissions")
	}
	return ai.TableSchemaDetail{
		ConnectionID: id, Schema: meta.Schema, Table: meta.Table,
		Columns: meta.Columns, Indexes: meta.Indexes, DDLSummary: meta.DDL,
	}, nil
}

func (t appAITools) RunReadOnlySQL(ctx context.Context, id, schema, query string, limit int) (ai.ReadOnlySQLResult, error) {
	if err := t.ensureConnected(ctx, id); err != nil {
		return ai.ReadOnlySQLResult{}, err
	}
	result, schema, err := t.app.databaseService().RunReadOnlyQuery(ctx, id, schema, query, limit)
	if err != nil {
		return ai.ReadOnlySQLResult{}, aiDatabaseError(ctx, "read-only query failed. Check the dialect, schema and read-only session permissions, or present the SQL in a code block for manual user confirmation")
	}
	return ai.ReadOnlySQLResult{
		ConnectionID: id, Schema: schema, Columns: result.Columns, Rows: result.Rows, Truncated: result.Truncated,
	}, nil
}

func (t appAITools) OpenWorkspace(ctx context.Context, action ai.WorkspaceAction) (ai.WorkspaceAction, error) {
	conn, err := t.app.connectionStore().GetConnection(action.ConnID)
	if err != nil {
		return action, errors.New("the saved connection is unavailable")
	}
	if conn.Type == model.Redis {
		return action, errors.New("workspace table previews and SQL tabs require a SQL connection")
	}
	if action.Action == "open_table" {
		table, err := t.GetTableSchema(ctx, action.ConnID, action.Schema, action.Table)
		if err != nil {
			return action, err
		}
		action.Schema, action.Table = table.Schema, table.Table
	} else if err := t.ensureConnected(ctx, action.ConnID); err != nil {
		return action, err
	}
	if err := ctx.Err(); err != nil {
		return action, err
	}
	payload := aiToolPayload(t.streamID, action.ToolEventMeta)
	payload["action"] = action.Action
	t.app.aiEmit("ai:ui_action", payload)
	return action, nil
}

func aiDatabaseError(ctx context.Context, message string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New(message)
}

func (a *App) CancelAIChat(streamId string) bool {
	a.aiStreamsMu.Lock()
	defer a.aiStreamsMu.Unlock()
	cancel, active := a.aiStreams[streamId]
	if active {
		cancel()
	}
	return active
}

func (a *App) ClassifySQL(sqlText string) ai.SQLRiskResult {
	return ai.ClassifySQLRisk(sqlText)
}

func (a *App) ListConnections() ([]model.ConnectionDTO, error) {
	return a.connectionStore().ListConnections()
}

func (a *App) GetConnection(id string) (model.ConnectionDTO, error) {
	config, err := a.connectionStore().GetConnection(id)
	return config.DTO(), err
}

func (a *App) SaveConnection(input model.ConnectionDTO) (model.ConnectionDTO, error) {
	a.connections.Lock()
	defer a.connections.Unlock()

	saved, err := a.connectionStore().SaveConnection(input)
	if err != nil {
		return model.ConnectionDTO{}, err
	}
	if err := a.databaseService().Disconnect(saved.ID); err != nil && a.ctx != nil {
		wailsruntime.LogError(a.ctx, err.Error())
	}
	return saved, nil
}

func (a *App) DeleteConnection(id string) error {
	a.connections.Lock()
	defer a.connections.Unlock()

	if err := a.connectionStore().DeleteConnection(id); err != nil {
		return err
	}
	if err := a.databaseService().Disconnect(id); err != nil && a.ctx != nil {
		wailsruntime.LogError(a.ctx, err.Error())
	}
	return nil
}

func (a *App) DuplicateConnection(id string) (model.ConnectionDTO, error) {
	a.connections.Lock()
	defer a.connections.Unlock()
	return a.connectionStore().DuplicateConnection(id)
}

func (a *App) TestConnection(input model.ConnectionDTO) model.TestConnectionResult {
	config, err := a.connectionStore().ResolveConnection(input)
	if err != nil {
		return model.TestConnectionResult{Message: err.Error()}
	}
	return a.databaseService().TestConnection(config)
}

func (a *App) Connect(id string) error {
	a.connections.Lock()
	defer a.connections.Unlock()
	return a.databaseService().Connect(id)
}

func (a *App) Disconnect(id string) error { return a.databaseService().Disconnect(id) }
func (a *App) IsConnected(id string) bool { return a.databaseService().IsConnected(id) }
func (a *App) ListConnectedIDs() []string { return a.databaseService().ListConnectedIDs() }

func (a *App) ListSchemas(connID string) ([]model.SchemaInfo, error) {
	return a.databaseService().ListSchemas(connID)
}

func (a *App) ListTables(connID, schema string) ([]model.TableItem, error) {
	return a.databaseService().ListTables(connID, schema)
}

func (a *App) ListRedisKeys(req model.RedisKeyListRequest) (model.RedisKeyListResult, error) {
	return a.databaseService().ListRedisKeys(a.ctx, req)
}

func (a *App) GetRedisKey(connID, schema, key string) (model.RedisKeyDetail, error) {
	return a.databaseService().GetRedisKey(a.ctx, connID, schema, key)
}

func (a *App) SaveRedisKey(req model.RedisSaveKeyRequest) error {
	return a.databaseService().SaveRedisKey(a.ctx, req)
}

func (a *App) DeleteRedisKeys(connID, schema string, keys []string) (int64, error) {
	return a.databaseService().DeleteRedisKeys(a.ctx, connID, schema, keys)
}

func (a *App) RenameRedisKey(connID, schema, oldKey, newKey string) error {
	return a.databaseService().RenameRedisKey(a.ctx, connID, schema, oldKey, newKey)
}

func (a *App) SetRedisTTL(connID, schema, key string, ttlSeconds int64) error {
	return a.databaseService().SetRedisTTL(a.ctx, connID, schema, key, ttlSeconds)
}

func (a *App) ExecuteRedisCommand(connID, schema, commandText string) ([]model.RedisCommandResult, error) {
	return a.databaseService().ExecuteRedisCommand(a.ctx, connID, schema, commandText)
}

func (a *App) GetTableMeta(connID, schema, table string) (model.TableMeta, error) {
	return a.databaseService().GetTableMeta(connID, schema, table)
}

func (a *App) GetTableData(req model.TableDataRequest) (model.TableDataResult, error) {
	return a.databaseService().GetTableData(a.ctx, req)
}

func (a *App) ApplyTableChanges(connID, schema, table string, batch model.TableChangeBatch) (model.TableChangeResult, error) {
	return a.databaseService().ApplyTableChanges(a.ctx, connID, schema, table, batch)
}

func (a *App) ExecuteQuery(queryID, connID, schema, sqlText string, maxRows int) ([]model.QueryResult, error) {
	return a.databaseService().ExecuteQueryWithID(queryID, connID, schema, sqlText, maxRows)
}

func (a *App) ExecuteReadOnlyQuery(queryID, connID, schema, sqlText string, maxRows int) ([]model.QueryResult, error) {
	if !ai.ClassifySQLRisk(sqlText).IsSingleRead() {
		return nil, errors.New("automatic execution requires exactly one read-only SQL statement")
	}
	return a.databaseService().ExecuteReadOnlyQueryWithID(queryID, connID, schema, sqlText, maxRows)
}

func (a *App) CancelQuery(queryID string) bool           { return a.databaseService().CancelQuery(queryID) }
func (a *App) ListRunningQueryIDs() []string             { return a.databaseService().ListRunningQueryIDs() }
func (a *App) ListHistory() ([]model.HistoryItem, error) { return a.connectionStore().ListHistory() }
func (a *App) ClearHistory() error                       { return a.connectionStore().ClearHistory() }

func (a *App) PickSQLiteFile() (string, error) {
	return a.openFileDialog("Select SQLite database", []wailsruntime.FileFilter{
		{DisplayName: "SQLite databases", Pattern: "*.db;*.sqlite;*.sqlite3"},
		{DisplayName: "All files", Pattern: "*"},
	})
}

func (a *App) PickKeyFile() (string, error) {
	return a.openFileDialog("Select SSH private key", []wailsruntime.FileFilter{
		{DisplayName: "All files", Pattern: "*"},
	})
}

func (a *App) openFileDialog(title string, filters []wailsruntime.FileFilter) (string, error) {
	<-a.ready
	if a.ctx == nil {
		return "", errors.New("desktop runtime is unavailable")
	}
	return wailsruntime.OpenFileDialog(a.ctx, wailsruntime.OpenDialogOptions{Title: title, Filters: filters, ShowHiddenFiles: true})
}

func (a *App) PickAndPreviewNavicatNCX() (ncx.PreviewResult, error) {
	path, err := a.openFileDialog("导入 Navicat 连接", []wailsruntime.FileFilter{
		{DisplayName: "Navicat 连接文件", Pattern: "*.ncx;*.xml"},
		{DisplayName: "所有文件", Pattern: "*"},
	})
	if err != nil {
		return ncx.PreviewResult{}, err
	}
	if path == "" {
		return ncx.PreviewResult{Canceled: true}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ncx.PreviewResult{}, err
	}
	parsed, err := ncx.ParseNCX(data)
	if err != nil {
		return ncx.PreviewResult{}, err
	}
	existing, err := a.connectionStore().ListConnections()
	if err != nil {
		return ncx.PreviewResult{}, err
	}
	return parsed.Preview(path, existing), nil
}

func (a *App) ImportNavicatNCX(filePath string, selectedNames []string, conflictMode string) (ncx.ImportResult, error) {
	a.connections.Lock()
	defer a.connections.Unlock()

	data, err := os.ReadFile(filePath)
	if err != nil {
		return ncx.ImportResult{}, err
	}
	result, err := ncx.ImportFromBytes(a.connectionStore(), data, selectedNames, conflictMode)
	for _, id := range result.OverwrittenIDs {
		if disconnectErr := a.databaseService().Disconnect(id); disconnectErr != nil && a.ctx != nil {
			wailsruntime.LogError(a.ctx, disconnectErr.Error())
		}
	}
	if err != nil && result.Imported+result.Overwritten > 0 {
		err = fmt.Errorf("已新增 %d 个、覆盖 %d 个连接，后续导入失败: %w", result.Imported, result.Overwritten, err)
	}
	return result, err
}

func (a *App) ExportNavicatNCX(connIDs []string, includePasswords bool) (string, error) {
	<-a.ready
	if a.ctx == nil {
		return "", errors.New("desktop runtime is unavailable")
	}
	path, err := wailsruntime.SaveFileDialog(a.ctx, wailsruntime.SaveDialogOptions{
		Title: "导出 Navicat 连接", DefaultFilename: "qingdb-connections.ncx",
		Filters: []wailsruntime.FileFilter{{DisplayName: "Navicat 连接文件", Pattern: "*.ncx"}},
	})
	if err != nil || path == "" {
		return "", err
	}
	configs, err := a.ncxExportConnections(connIDs)
	if err != nil {
		return "", err
	}
	data, err := ncx.ExportNCX(configs, includePasswords)
	if err != nil {
		return "", err
	}
	if err := writeNCXFile(path, data); err != nil {
		return "", err
	}
	return path, nil
}

func (a *App) ncxExportConnections(ids []string) ([]model.ConnectionConfig, error) {
	a.connections.Lock()
	defer a.connections.Unlock()

	st := a.connectionStore()
	if len(ids) == 0 {
		saved, err := st.ListConnections()
		if err != nil {
			return nil, err
		}
		ids = make([]string, 0, len(saved))
		for _, connection := range saved {
			ids = append(ids, connection.ID)
		}
	}
	configs := make([]model.ConnectionConfig, 0, len(ids))
	for _, id := range ids {
		config, err := st.GetConnection(id)
		if err != nil {
			return nil, err
		}
		configs = append(configs, config)
	}
	return configs, nil
}

func writeNCXFile(path string, data []byte) error {
	// CreateTemp uses mode 0600. Replacing the target also applies it to existing files.
	file, err := os.CreateTemp(filepath.Dir(path), ".qingdb-ncx-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (a *App) ExportQueryCSV(defaultName string, columns []string, rows [][]any) (string, error) {
	return a.exportDialog(defaultName, "csv", func(path string) error { return a.databaseService().ExportRowsToCSV(columns, rows, path) })
}

func (a *App) ExportQueryJSON(defaultName string, columns []string, rows [][]any) (string, error) {
	return a.exportDialog(defaultName, "json", func(path string) error { return a.databaseService().ExportRowsToJSON(columns, rows, path) })
}

func (a *App) ExportTableDataDialog(req model.TableDataRequest, format string) (string, error) {
	return a.exportDialog("", format, func(path string) error { return a.databaseService().ExportTableData(req, format, path) })
}

func (a *App) exportDialog(defaultName, format string, export func(string) error) (string, error) {
	format = strings.ToLower(format)
	if format != "csv" && format != "json" {
		return "", fmt.Errorf("unsupported export format %q", format)
	}
	<-a.ready
	if a.ctx == nil {
		return "", errors.New("desktop runtime is unavailable")
	}
	if defaultName == "" {
		defaultName = "qingdb-export." + format
	}
	path, err := wailsruntime.SaveFileDialog(a.ctx, wailsruntime.SaveDialogOptions{
		Title: "Export results", DefaultFilename: defaultName,
		Filters: []wailsruntime.FileFilter{{DisplayName: strings.ToUpper(format), Pattern: "*." + format}},
	})
	if err != nil || path == "" {
		return "", err
	}
	if err := export(path); err != nil {
		return "", err
	}
	return path, nil
}
