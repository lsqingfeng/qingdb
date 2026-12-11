package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

type toolStub struct {
	ToolExecutor
	list func(context.Context) ([]ConnectionSummary, error)
	run  func(context.Context, string, string, string, int) (ReadOnlySQLResult, error)
	open func(context.Context, WorkspaceAction) (WorkspaceAction, error)
}

func (s toolStub) ListConnections(ctx context.Context) ([]ConnectionSummary, error) {
	return s.list(ctx)
}

func (s toolStub) RunReadOnlySQL(ctx context.Context, id, schema, sql string, limit int) (ReadOnlySQLResult, error) {
	return s.run(ctx, id, schema, sql, limit)
}

func (s toolStub) OpenWorkspace(ctx context.Context, action WorkspaceAction) (WorkspaceAction, error) {
	return s.open(ctx, action)
}

func TestOpenTablePreview(t *testing.T) {
	for _, tt := range []struct {
		name, args, mode string
	}{
		{"default data", `{"connection_id":"saved","schema":"main","table":"items"}`, "data"},
		{"explicit data", `{"connection_id":"saved","schema":"main","table":"items","mode":"data"}`, "data"},
		{"structure", `{"connection_id":"saved","schema":"main","table":"items","mode":"structure"}`, "structure"},
		{"invalid mode", `{"connection_id":"saved","schema":"main","table":"items","mode":"other"}`, ""},
		{"no connection", `{"schema":"main","table":"items"}`, ""},
		{"no schema", `{"connection_id":"saved","schema":" ","table":"items"}`, ""},
		{"no table", `{"connection_id":"saved","schema":"main"}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stub := toolStub{open: func(ctx context.Context, action WorkspaceAction) (WorkspaceAction, error) {
				if tt.mode == "" || action.Action != "open_table" || action.ConnID != "saved" ||
					action.Schema != "main" || action.Table != "items" || action.Mode != tt.mode {
					t.Fatalf("unexpected workspace action: %+v", action)
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("workspace action has no tool deadline")
				}
				return action, nil
			}}
			result, meta, err := ExecuteToolCall(t.Context(), stub, "open_table_preview", tt.args)
			if tt.mode == "" {
				if err == nil {
					t.Fatalf("expected validation error, got %s", result)
				}
				return
			}
			if err != nil || meta.Mode != tt.mode || !strings.Contains(result, "已在主工作区打开表") {
				t.Fatalf("incorrect preview receipt: %s %+v %v", result, meta, err)
			}
		})
	}
}

func TestOpenQueryInWorkspaceRisk(t *testing.T) {
	for _, tt := range []struct {
		sql, risk             string
		requested, auto, hold bool
	}{
		{"SELECT ';' AS value;", RiskRead, true, true, false},
		{"SELECT 1", RiskRead, false, false, false},
		{"UPDATE items SET id=2", "write", true, false, true},
		{"CREATE TABLE items (id int)", "ddl", true, false, true},
		{"DROP TABLE items", "destructive", true, false, true},
		{"SELECT 1; SELECT 2", "multiple_statements", true, false, true},
		{"SELECT 1; DELETE FROM items", "destructive", true, false, true},
		{"WITH x AS (DELETE FROM items RETURNING id) SELECT * FROM x", "destructive", true, false, true},
		{"-- comment only", RiskRead, true, false, true},
	} {
		t.Run(tt.sql, func(t *testing.T) {
			stub := toolStub{open: func(_ context.Context, action WorkspaceAction) (WorkspaceAction, error) {
				if action.Action != "open_query" || action.ConnID != "saved" || action.Schema != "main" ||
					action.Title != "明细" || action.SQL != tt.sql || action.AutoExecute == nil || *action.AutoExecute != tt.auto ||
					action.RiskLevel != tt.risk || (action.Reason != "") != tt.hold {
					t.Fatalf("unexpected workspace action: %+v", action)
				}
				return action, nil
			}}
			args, _ := json.Marshal(toolArgs{ConnectionID: "saved", Schema: "main", Title: "明细", SQL: tt.sql, AutoExecute: tt.requested})
			result, meta, err := ExecuteToolCall(t.Context(), stub, "open_query_in_workspace", string(args))
			var receipt WorkspaceAction
			if err != nil || json.Unmarshal([]byte(result), &receipt) != nil || receipt.AutoExecute == nil || *receipt.AutoExecute != tt.auto ||
				receipt.RiskLevel != tt.risk || (receipt.Reason != "") != tt.hold || meta.SQL != tt.sql {
				t.Fatalf("incorrect query receipt: %s %+v %v", result, meta, err)
			}
		})
	}
	for _, args := range []string{`{"sql":"SELECT 1"}`, `{"connection_id":"saved","sql":" "}`} {
		if _, _, err := ExecuteToolCall(t.Context(), toolStub{}, "open_query_in_workspace", args); err == nil {
			t.Fatalf("invalid workspace query was accepted: %s", args)
		}
	}
}

func TestExecuteReadOnlyToolRefusesBeforeCallingExecutor(t *testing.T) {
	for _, query := range []string{
		"UPDATE items SET count = 1", "CREATE TABLE items (id int)", "DROP TABLE items",
		"DELETE FROM items", "SELECT 1; SELECT 2", "SELECT 1; DELETE FROM items",
		"WITH x AS (DELETE FROM items RETURNING id) SELECT * FROM x",
		"SELECT 1 INTO OUTFILE '/tmp/items'", "  ",
	} {
		t.Run(query, func(t *testing.T) {
			args, _ := json.Marshal(toolArgs{ConnID: "offline", SQL: query})
			result, _, err := ExecuteToolCall(context.Background(), toolStub{}, "run_readonly_sql", string(args))
			if err == nil || !json.Valid([]byte(result)) || !strings.Contains(result, "code block for manual user confirmation") {
				t.Fatalf("expected refusal, got %s, %v", result, err)
			}
		})
	}
}

func TestReadOnlyToolBoundsRowsAndDeadline(t *testing.T) {
	stub := toolStub{run: func(ctx context.Context, id, schema, sql string, limit int) (ReadOnlySQLResult, error) {
		deadline, ok := ctx.Deadline()
		if remaining := time.Until(deadline); !ok || remaining > 15*time.Second || remaining < 14*time.Second {
			t.Errorf("tool deadline was %v away", remaining)
		}
		if id != "saved" || schema != "main" || sql != "SELECT id FROM items" || limit != 100 {
			t.Errorf("unexpected query arguments: %s %s %s %d", id, schema, sql, limit)
		}
		return ReadOnlySQLResult{Schema: schema, Rows: make([][]any, 125)}, nil
	}}
	data, meta, err := ExecuteToolCall(context.Background(), stub, "run_readonly_sql",
		`{"connId":"saved","schema":"main","sql":"SELECT id FROM items"}`)
	var result ReadOnlySQLResult
	if decodeErr := json.Unmarshal([]byte(data), &result); err != nil || decodeErr != nil || len(result.Rows) != 100 ||
		!result.Truncated || meta.ConnID != "saved" || meta.Schema != "main" || !strings.Contains(meta.Summary, "100 行") {
		t.Fatalf("unexpected result: %s, %+v, %v, %v", data, meta, err, decodeErr)
	}
}

func writeDelta(w http.ResponseWriter, delta string) {
	fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s}]}\n\n", delta)
}

func writeDone(w http.ResponseWriter) {
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func TestStreamChatAssemblesToolCallsAcrossRounds(t *testing.T) {
	var requests []completionRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request completionRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests = append(requests, request)
		switch len(requests) {
		case 1:
			writeDelta(w, `{"tool_calls":[{"index":1,"id":"query-","type":"function","function":{"name":"run_","arguments":"{\"connId\":\"saved\","}},{"index":0,"id":"directory","type":"function","function":{"name":"list_connections","arguments":"{}"}}]}`)
			writeDelta(w, `{"tool_calls":[{"index":1,"id":"one","function":{"name":"readonly_sql","arguments":"\"sql\":\"SELECT 1\"}"}}]}`)
		case 2:
			writeDelta(w, `{"tool_calls":[{"index":0,"id":"query-two","type":"function","function":{"name":"run_readonly_sql","arguments":"{\"connId\":\"saved\",\"schema\":\"app_demo\",\"sql\":\"SELECT 2\"}"}}]}`)
		case 3:
			writeDelta(w, `{"content":"查询完成"}`)
		default:
			t.Error("unexpected completion request")
		}
		writeDone(w)
	}))
	defer server.Close()

	stub := toolStub{
		list: func(context.Context) ([]ConnectionSummary, error) {
			return []ConnectionSummary{{ID: "saved"}}, nil
		},
		run: func(_ context.Context, id, schema, query string, _ int) (ReadOnlySQLResult, error) {
			if id != "saved" || (query != "SELECT 1" && query != "SELECT 2") {
				t.Errorf("tool arguments not reassembled: %q %q %q", id, schema, query)
			}
			return ReadOnlySQLResult{ConnectionID: id, Schema: schema, Rows: [][]any{{1}}}, nil
		},
	}
	var content string
	var events []ToolEvent
	var target ChatCompletion
	err := StreamChatWithTools(t.Context(), Config{BaseURL: server.URL, Model: "test-model"},
		[]ChatMessage{{Role: "user", Content: "inspect"}}, stub, StreamCallbacks{
			OnChunk:    func(chunk string) { content += chunk },
			OnTool:     func(event ToolEvent) { events = append(events, event) },
			OnComplete: func(completion ChatCompletion) { target = completion },
		})
	if err != nil || len(requests) != 3 || content != "查询完成" || target != (ChatCompletion{"saved", "app_demo"}) {
		t.Fatalf("requests=%d content=%q target=%+v error=%v", len(requests), content, target, err)
	}
	for _, request := range requests {
		if len(request.Tools) != 7 || request.ToolChoice != "auto" {
			t.Fatalf("missing tool definitions: %+v", request.Tools)
		}
	}
	messages := requests[1].Messages
	if len(messages) != 4 || messages[1].Role != "assistant" || messages[2].Role != "tool" ||
		messages[2].ToolCallID != "directory" || !strings.Contains(messages[2].Content, "saved") ||
		messages[3].ToolCallID != "query-one" || !strings.Contains(messages[3].Content, "[[1]]") ||
		!reflect.DeepEqual(messages[1].ToolCalls, []wireToolCall{
			{ID: "directory", Type: "function", Function: wireToolFunction{"list_connections", "{}"}},
			{ID: "query-one", Type: "function", Function: wireToolFunction{"run_readonly_sql", `{"connId":"saved","sql":"SELECT 1"}`}},
		}) {
		t.Fatalf("wrong assistant/tool messages: %+v", messages)
	}
	if len(events) != 6 {
		t.Fatalf("unexpected tool events: %+v", events)
	}
	for i := 0; i < len(events); i += 2 {
		start, end := events[i], events[i+1]
		if start.Step != end.Step || start.Status != "running" || end.Status != "done" || start.Summary == "" || end.Summary == "" {
			t.Fatalf("unexpected step: %+v %+v", start, end)
		}
	}
}

func TestStreamChatFallsBackOnInitialToolRejection(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnprocessableEntity} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				var fields map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
					t.Error(err)
				}
				if requests == 1 {
					if fields["tools"] == nil || fields["tool_choice"] == nil {
						t.Error("initial request did not advertise tools")
					}
					w.WriteHeader(status)
					return
				}
				if fields["tools"] != nil || fields["tool_choice"] != nil {
					t.Error("fallback still advertises tools")
				}
				writeDelta(w, `{"content":"plain reply"}`)
				writeDone(w)
			}))
			defer server.Close()
			var content string
			err := StreamChatWithTools(t.Context(), Config{BaseURL: server.URL, Model: "test-model"}, nil,
				toolStub{}, StreamCallbacks{OnChunk: func(chunk string) { content += chunk }})
			if err != nil || content != "plain reply" || requests != 2 {
				t.Fatalf("content=%q requests=%d error=%v", content, requests, err)
			}
		})
	}
}

func TestStreamChatStopsAfterSixToolRounds(t *testing.T) {
	requests, calls := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var request completionRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if requests <= 6 {
			if len(request.Tools) == 0 {
				t.Error("tools removed before round limit")
			}
			writeDelta(w, fmt.Sprintf(`{"tool_calls":[{"index":0,"id":"call-%d","type":"function","function":{"name":"list_connections","arguments":"{}"}}]}`, requests))
		} else {
			if requests != 7 || len(request.Tools) != 0 || request.ToolChoice != "" || len(request.Messages) != 13 {
				t.Errorf("invalid final request, number=%d messages=%d tools=%d", requests, len(request.Messages), len(request.Tools))
			}
			writeDelta(w, `{"content":"final reply"}`)
		}
		writeDone(w)
	}))
	defer server.Close()
	stub := toolStub{list: func(context.Context) ([]ConnectionSummary, error) {
		calls++
		return []ConnectionSummary{}, nil
	}}
	err := StreamChatWithTools(t.Context(), Config{BaseURL: server.URL, Model: "test-model"},
		[]ChatMessage{{Role: "user", Content: "inspect"}}, stub, StreamCallbacks{})
	if err != nil || requests != 7 || calls != 6 {
		t.Fatalf("requests=%d tool executions=%d error=%v", requests, calls, err)
	}
}
