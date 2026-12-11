package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"qingdb/internal/ai"
	"qingdb/internal/model"
	"qingdb/internal/service"
	"qingdb/internal/store"
)

type testAIEvent struct {
	name    string
	payload map[string]any
}

func TestAIAppBindings(t *testing.T) {
	const key = "app-test-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("stored key was not sent to provider")
		}
		if r.URL.Path == "/v1/models" && r.Method == http.MethodGet {
			fmt.Fprint(w, "{}")
			return
		}
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var input struct {
			Messages []ai.ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Messages) != 2 ||
			input.Messages[0].Role != "system" || !strings.Contains(input.Messages[0].Content, "SQLite") {
			t.Errorf("unexpected messages: %+v, %v", input.Messages, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch input.Messages[1].Content {
		case "fail":
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, key)
		default:
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"query\"}}]}\n\n")
			w.(http.Flusher).Flush()
			if input.Messages[1].Content == "hold" {
				<-r.Context().Done()
				return
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
		}
	}))
	defer server.Close()

	st, err := store.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp()
	app.ctx, app.store, app.service = context.Background(), st, service.NewService(st)
	events := make(chan testAIEvent, 16)
	app.aiEmit = func(name string, payload map[string]any) {
		events <- testAIEvent{name, payload}
	}
	close(app.ready)
	defer app.shutdown(app.ctx)

	defaults, err := app.GetAIConfig()
	if err != nil || defaults.Model != "deepseek-flash" {
		t.Fatalf("unexpected default AI model: %q, %v", defaults.Model, err)
	}
	saved, err := app.SaveAIConfig(ai.ConfigDTO{Provider: "custom", BaseURL: server.URL + "/v1", APIKey: key, Model: "deepseek-flash", MaxTokens: 2048})
	if err != nil || saved.APIKey != "" || !saved.HasAPIKey {
		t.Fatalf("save failed or exposed stored key: %v", err)
	}
	cfg, err := app.GetAIConfig()
	if err != nil || cfg.APIKey != "" || !cfg.HasAPIKey {
		t.Fatalf("get failed or exposed stored key: %v", err)
	}
	cfg.KeepAPIKey, cfg.Model = true, "deepseek-v4-pro"
	if result := app.TestAIConnection(cfg); !result.Success {
		t.Fatalf("test connection failed: %+v", result)
	}
	if stored, err := app.GetAIConfig(); err != nil || stored.Model != saved.Model {
		t.Fatalf("test connection changed stored settings: %v", err)
	}
	if got := app.ClassifySQL("SELECT 1; DELETE FROM records"); got.Risk != "destructive" {
		t.Fatalf("ClassifySQL returned %+v", got)
	}

	request := func(id, content string) ai.ChatRequest {
		return ai.ChatRequest{StreamID: id, DBType: "sqlite", Messages: []ai.ChatMessage{{Role: "user", Content: content}}}
	}
	expect := func(name, id string) map[string]any {
		t.Helper()
		select {
		case event := <-events:
			if event.name != name || event.payload["streamId"] != id {
				t.Fatalf("got event %+v, want %s for %s", event, name, id)
			}
			return event.payload
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s for %s", name, id)
			return nil
		}
	}

	id, err := app.StartAIChat(request("", "complete"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := uuid.Parse(id); err != nil {
		t.Fatalf("generated stream ID is not a UUID: %v", err)
	}
	if payload := expect("ai:chunk", id); payload["content"] != "query" {
		t.Fatalf("unexpected chunk payload: %+v", payload)
	}
	expect("ai:done", id)

	if id, err := app.StartAIChat(request("error-stream", "fail")); err != nil || id != "error-stream" {
		t.Fatalf("could not start named stream: %q, %v", id, err)
	}
	if message := fmt.Sprint(expect("ai:error", "error-stream")["error"]); !strings.Contains(message, "401") || strings.Contains(message, key) {
		t.Fatalf("unexpected error event: %s", message)
	}

	if _, err := app.StartAIChat(request("cancel-stream", "hold")); err != nil {
		t.Fatal(err)
	}
	expect("ai:chunk", "cancel-stream")
	if _, err := app.StartAIChat(request("cancel-stream", "hold")); err == nil {
		t.Fatal("accepted a duplicate active stream ID")
	}
	if app.CancelAIChat("missing-stream") || !app.CancelAIChat("cancel-stream") {
		t.Fatal("cancel did not distinguish missing and active streams")
	}
	expect("ai:done", "cancel-stream")

	if _, err := app.StartAIChat(request("shutdown-stream", "hold")); err != nil {
		t.Fatal(err)
	}
	expect("ai:chunk", "shutdown-stream")
	app.shutdown(app.ctx)
	expect("ai:done", "shutdown-stream")
	if app.CancelAIChat("shutdown-stream") {
		t.Fatal("shutdown stream remained registered")
	}
	if _, err := app.StartAIChat(request("", "complete")); err == nil {
		t.Fatal("accepted an AI chat after shutdown")
	}
}

func TestFetchAIModelsKeepsSavedAPIKey(t *testing.T) {
	const key = "saved-model-list-key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("stored key was not sent to provider")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"qwen-plus"},{"id":"deepseek-v4-pro"}]}`)
	}))
	defer server.Close()

	st, err := store.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp()
	app.store = st
	close(app.ready)

	saved, err := app.SaveAIConfig(ai.ConfigDTO{BaseURL: server.URL + "/v1", Model: "qwen-plus", APIKey: key})
	if err != nil || !saved.HasAPIKey || saved.APIKey != "" {
		t.Fatalf("could not save and mask credentials: %v", err)
	}
	saved.KeepAPIKey, saved.Model = true, ""
	got, err := app.FetchAIModels(saved)
	if err != nil || !slices.Equal(got, []string{"deepseek-v4-pro", "qwen-plus"}) {
		t.Fatalf("FetchAIModels = %v, %v", got, err)
	}
	stored, err := app.GetAIConfig()
	if err != nil || stored.Model != "qwen-plus" || !stored.HasAPIKey {
		t.Fatalf("fetch changed stored configuration: %v", err)
	}
}

func TestAIAppToolsConnectSQLiteOnDemand(t *testing.T) {
	st, err := store.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(t.TempDir(), "private-sqlite-path.db")
	db, err := sql.Open("sqlite", filePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE items (id integer PRIMARY KEY);
		WITH RECURSIVE n(id) AS (VALUES(1) UNION ALL SELECT id + 1 FROM n WHERE id < 120)
		INSERT INTO items SELECT id FROM n;`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	saved, err := st.SaveConnection(model.ConnectionDTO{ConnectionConfig: model.ConnectionConfig{
		Name: "DemoMySQL", Type: model.SQLite, FilePath: filePath,
	}})
	if err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	app.ctx, app.store, app.service = context.Background(), st, service.NewService(st)
	events := make(chan testAIEvent, 24)
	app.aiEmit = func(name string, payload map[string]any) { events <- testAIEvent{name, payload} }
	close(app.ready)
	defer app.shutdown(app.ctx)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []ai.ChatMessage  `json:"messages"`
			Tools    []json.RawMessage `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) < 2 {
			t.Errorf("bad request: %+v %v", request, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wantTools := 7
		if len(request.Messages) == 14 {
			wantTools = 0
		}
		if len(request.Tools) != wantTools {
			t.Errorf("got %d tools, want %d", len(request.Tools), wantTools)
		}
		prompt := request.Messages[0].Content
		for _, want := range []string{saved.ID, "DemoMySQL", `"connected":false`, `"schemas":["main"]`} {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt is missing %q: %s", want, prompt)
			}
		}
		for _, private := range []string{filePath, "spoofed-name", "spoofed-id", "spoofed-database", "spoofed-type"} {
			if strings.Contains(prompt, private) {
				t.Errorf("prompt contains untrusted or private data %q", private)
			}
		}

		emitTool := func(name string, args map[string]string) {
			encoded, _ := json.Marshal(args)
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"tool-%d\",\"type\":\"function\",\"function\":{\"name\":%q,\"arguments\":%q}}]}}]}\n\n",
				len(request.Messages), name, string(encoded))
		}
		last := request.Messages[len(request.Messages)-1]
		switch len(request.Messages) {
		case 2:
			emitTool("run_readonly_sql", map[string]string{"connId": saved.ID, "sql": "DELETE FROM items"})
		case 4:
			if app.service.IsConnected(saved.ID) || last.Role != "tool" || !strings.Contains(last.Content, "manual user confirmation") {
				t.Errorf("write request connected or was not refused: %+v", last)
			}
			emitTool("list_tables", map[string]string{"connId": saved.ID})
		case 6:
			if !app.service.IsConnected(saved.ID) || !strings.Contains(last.Content, `"schema":"main"`) ||
				!strings.Contains(last.Content, `"countsByType":{"TABLE":1}`) || !strings.Contains(last.Content, `"name":"items"`) {
				t.Errorf("on-demand table inspection failed: %+v", last)
			}
			emitTool("get_table_schema", map[string]string{"connId": saved.ID, "schema": "main", "table": "items"})
		case 8:
			if !strings.Contains(last.Content, `"columns":[{"name":"id"`) ||
				!strings.Contains(last.Content, `"ddlSummary":"CREATE TABLE items`) {
				t.Errorf("table structure was missing: %+v", last)
			}
			emitTool("run_readonly_sql", map[string]string{"connId": saved.ID, "schema": "main", "sql": "PRAGMA journal_mode"})
		case 10:
			if !strings.Contains(last.Content, "read-only query failed") {
				t.Errorf("SQLite authorizer permitted a non-allowlisted PRAGMA: %+v", last)
			}
			emitTool("run_readonly_sql", map[string]string{"connId": saved.ID, "schema": "main", "sql": "SELECT id FROM items ORDER BY id"})
		case 12:
			var result ai.ReadOnlySQLResult
			if err := json.Unmarshal([]byte(last.Content), &result); err != nil ||
				len(result.Rows) != 100 || !result.Truncated || result.ConnectionID != saved.ID || result.Schema != "main" {
				t.Errorf("unexpected read-only result: %+v, %v, body=%s", result, err, last.Content)
			}
			emitTool("open_table_preview", map[string]string{"connection_id": saved.ID, "schema": "main", "table": "items"})
		case 14:
			if !strings.Contains(last.Content, "已在主工作区打开表数据") {
				t.Errorf("missing preview receipt: %+v", last)
			}
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"查询完成\"}}]}\n\n")
		default:
			t.Errorf("unexpected request with %d messages", len(request.Messages))
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	if _, err := app.SaveAIConfig(ai.ConfigDTO{Provider: "custom", BaseURL: server.URL, Model: "test-model"}); err != nil {
		t.Fatal(err)
	}

	id, err := app.StartAIChat(ai.ChatRequest{
		StreamID: "sqlite-tools", Messages: []ai.ChatMessage{{Role: "user", Content: "查看 DemoMySQL 的 items"}},
		Connections: []ai.ConnectionSummary{
			{ID: saved.ID, Name: "spoofed-name", Type: "spoofed-type", Database: "spoofed-database", Connected: true, Schemas: []string{"main"}},
			{ID: "spoofed-id"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var received []string
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-timeout.C:
			t.Fatalf("timed out after events %v", received)
		case event := <-events:
			if event.payload["streamId"] != id {
				t.Fatalf("wrong stream ID: %+v", event)
			}
			switch event.name {
			case "ai:tool":
				step := fmt.Sprint(event.payload["tool"], ":", event.payload["status"])
				received = append(received, step)
				if event.payload["status"] == "done" && (event.payload["connId"] != saved.ID || event.payload["schema"] != "main") {
					t.Fatalf("missing tool target: %+v", event)
				}
				switch step {
				case "get_table_schema:done":
					if event.payload["table"] != "items" {
						t.Fatalf("missing table metadata: %+v", event)
					}
				case "run_readonly_sql:done":
					if event.payload["sql"] != "SELECT id FROM items ORDER BY id" || event.payload["riskLevel"] != ai.RiskRead {
						t.Fatalf("missing SQL metadata: %+v", event)
					}
				case "open_table_preview:done":
					if event.payload["mode"] != "data" || event.payload["table"] != "items" {
						t.Fatalf("missing preview metadata: %+v", event)
					}
				}
			case "ai:ui_action":
				want := map[string]any{"action": "open_table", "connId": saved.ID, "schema": "main", "table": "items", "mode": "data"}
				for key, value := range want {
					if event.payload[key] != value {
						t.Fatalf("incorrect workspace event: %+v", event)
					}
				}
				received = append(received, event.name)
			case "ai:connected":
				if event.payload["connId"] != saved.ID || event.payload["connected"] != "true" {
					t.Fatalf("unexpected connection event: %+v", event)
				}
				received = append(received, event.name)
			case "ai:error":
				t.Fatalf("AI tool stream failed: %+v", event)
			case "ai:done":
				want := []string{"run_readonly_sql:running", "run_readonly_sql:error", "list_tables:running", "ai:connected",
					"list_tables:done", "get_table_schema:running", "get_table_schema:done",
					"run_readonly_sql:running", "run_readonly_sql:error", "run_readonly_sql:running", "run_readonly_sql:done",
					"open_table_preview:running", "ai:ui_action", "open_table_preview:done"}
				if !slices.Equal(received, want) || event.payload["connId"] != saved.ID || event.payload["schema"] != "main" {
					t.Fatalf("wrong events or completion target: %v %+v", received, event)
				}
				query, err := app.service.ExecuteQuery(saved.ID, "main", "INSERT INTO items VALUES(121)", 1)
				if err != nil || len(query) != 1 || query[0].Error != "" || query[0].AffectedRows != 1 {
					t.Fatalf("manual editor lost write access after AI query: %+v, %v", query, err)
				}
				return
			}
		}
	}
}

func TestAIWorkspaceQueryEventsAndReadOnlyBinding(t *testing.T) {
	st, err := store.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	saved, err := st.SaveConnection(model.ConnectionDTO{ConnectionConfig: model.ConnectionConfig{
		Name: "Workspace", Type: model.SQLite, FilePath: filepath.Join(t.TempDir(), "workspace.db"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp()
	app.ctx, app.store, app.service = t.Context(), st, service.NewService(st)
	close(app.ready)
	defer app.shutdown(app.ctx)
	var events []testAIEvent
	app.aiEmit = func(name string, payload map[string]any) { events = append(events, testAIEvent{name, payload}) }
	executor := appAITools{app: app, streamID: "workspace-stream"}
	for _, tt := range []struct {
		sql, risk string
		auto      bool
	}{
		{"SELECT 42 AS answer", ai.RiskRead, true},
		{"UPDATE items SET id=2", "write", false},
		{"CREATE TABLE items (id int)", "ddl", false},
		{"SELECT 1; SELECT 2", "multiple_statements", false},
	} {
		args, _ := json.Marshal(map[string]any{
			"connection_id": saved.ID, "schema": "main", "sql": tt.sql, "title": "查询明细", "auto_execute": true,
		})
		if _, _, err := ai.ExecuteToolCall(t.Context(), executor, "open_query_in_workspace", string(args)); err != nil {
			t.Fatal(err)
		}
		event := events[len(events)-1]
		want := map[string]any{
			"streamId": "workspace-stream", "action": "open_query", "connId": saved.ID, "schema": "main",
			"sql": tt.sql, "title": "查询明细", "autoExecute": tt.auto, "riskLevel": tt.risk,
		}
		if event.name != "ai:ui_action" || (!tt.auto && event.payload["reason"] == nil) {
			t.Fatalf("incorrect workspace event: %+v", event)
		}
		for key, value := range want {
			if event.payload[key] != value {
				t.Fatalf("incorrect workspace event key %s: %+v", key, event)
			}
		}
		if !tt.auto {
			if _, err := app.ExecuteReadOnlyQuery("unsafe", saved.ID, "main", tt.sql, 10); err == nil {
				t.Fatalf("read-only binding accepted %q", tt.sql)
			}
		}
	}
	if len(events) != 5 || events[0].name != "ai:connected" || !app.service.IsConnected(saved.ID) {
		t.Fatalf("query workspace tool did not connect on demand: %+v", events)
	}
	results, err := app.ExecuteReadOnlyQuery("safe", saved.ID, "main", "SELECT 42 AS answer", 10)
	if err != nil || len(results) != 1 || !results[0].IsSelect || results[0].Error != "" ||
		results[0].QueryID != "safe" || !slices.Equal(results[0].Columns, []string{"answer"}) ||
		len(results[0].Rows) != 1 || results[0].Rows[0][0] != int64(42) {
		t.Fatalf("read-only workspace result: %+v, %v", results, err)
	}
	results, err = app.ExecuteReadOnlyQuery("pragma", saved.ID, "main", "PRAGMA journal_mode", 10)
	if err != nil || len(results) != 1 || results[0].Error == "" {
		t.Fatalf("workspace bypassed the SQLite read-only authorizer: %+v, %v", results, err)
	}
}
