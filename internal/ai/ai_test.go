package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"qingdb/internal/store"
)

const testKey = "test-secret-key-with-distinct-markers"

func TestConfigEncryptionAndRetention(t *testing.T) {
	st, err := store.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := GetConfigDTO(st)
	if err != nil || defaults.Provider != "deepseek" || defaults.BaseURL != "https://api.deepseek.com/v1" ||
		defaults.Model != "deepseek-flash" || defaults.Temperature != 0.2 || defaults.MaxTokens != 2048 ||
		defaults.APIKey != "" || defaults.HasAPIKey {
		t.Fatalf("unexpected defaults: %+v, %v", defaults, err)
	}
	wantPresets := []ProviderPreset{
		{"deepseek", "DeepSeek", "https://api.deepseek.com/v1", []string{"deepseek-flash", "deepseek-v4-pro"}, true},
		{"qwen3", "通义千问 Qwen3", "https://dashscope.aliyuncs.com/compatible-mode/v1", []string{"qwen-plus", "qwen3-coder-plus", "qwen3-max"}, true},
		{"ollama", "本地 Ollama", "http://127.0.0.1:11434/v1", []string{"qwen3:8b", "deepseek-r1:8b"}, false},
		{"custom", "OpenAI Compatible 自定义", "", []string{}, true},
	}
	if !reflect.DeepEqual(defaults.Presets, wantPresets) {
		t.Fatalf("unexpected presets: %+v", defaults.Presets)
	}
	defaults.APIKey = testKey
	saved, err := SaveConfig(st, defaults)
	if err != nil || !saved.HasAPIKey || saved.APIKey != "" {
		t.Fatalf("save failed or returned an unmasked key: %v", err)
	}

	path := filepath.Join(st.Dir(), "ai_config.json")
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte(testKey)) {
		t.Fatalf("could not read encrypted configuration or found plaintext: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("config permissions = %o, want 600", info.Mode().Perm())
	}
	var encrypted Config
	if err := json.Unmarshal(data, &encrypted); err != nil {
		t.Fatal(err)
	}
	ciphertext, ok := strings.CutPrefix(encrypted.APIKey, "enc:v1:")
	if !ok {
		t.Fatal("missing Store encryption marker")
	}
	payload, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil || len(payload) != 12+len(testKey)+16 {
		t.Fatalf("unexpected GCM payload length: %d, err %v", len(payload), err)
	}
	payload[len(payload)-1] ^= 1
	if _, err := st.DecryptSecret("enc:v1:" + base64.StdEncoding.EncodeToString(payload)); err == nil {
		t.Fatal("GCM accepted modified ciphertext")
	}
	reopened, err := store.NewStore(st.Dir())
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(reopened)
	if err != nil || loaded.APIKey != testKey {
		t.Fatalf("could not decrypt persisted key: %v", err)
	}
	masked, err := GetConfigDTO(reopened)
	if err != nil || masked.APIKey != "" || !masked.HasAPIKey {
		t.Fatalf("get failed or returned an unmasked key: %v", err)
	}
	masked.KeepAPIKey, masked.Model = true, "deepseek-v4-pro"
	draft, err := ResolveConfig(reopened, masked)
	if err != nil || draft.APIKey != testKey || draft.Model != masked.Model {
		t.Fatalf("failed to resolve draft credentials: %v", err)
	}
	unchanged, err := LoadConfig(reopened)
	if err != nil || unchanged.Model != defaults.Model {
		t.Fatalf("draft unexpectedly changed the saved model: %v", err)
	}
	if _, err := SaveConfig(reopened, masked); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadConfig(reopened)
	if err != nil || loaded.APIKey != testKey || loaded.Model != masked.Model {
		t.Fatalf("failed to keep credentials when saving: %v", err)
	}
	masked.APIKey = "replacement-key"
	if _, err := SaveConfig(reopened, masked); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadConfig(reopened)
	if err != nil || loaded.APIKey != masked.APIKey {
		t.Fatalf("explicit key did not replace retained key: %v", err)
	}
	masked.APIKey, masked.KeepAPIKey = "", false
	cleared, err := SaveConfig(reopened, masked)
	if err != nil || cleared.APIKey != "" || cleared.HasAPIKey {
		t.Fatalf("failed to clear saved key: %v", err)
	}
}

func TestClassifySQLRisk(t *testing.T) {
	tests := []struct {
		sql, risk  string
		statements int
	}{
		{"SELECT 1", "readonly", 1},
		{"WITH x AS (SELECT 1) SELECT * FROM x", "readonly", 1},
		{"WITH RECURSIVE x(n) AS (VALUES (1)), y AS (SELECT * FROM x) SELECT * FROM y", "readonly", 1},
		{"WITH x AS (SELECT 1) UPDATE t SET x=1", "write", 1},
		{"WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x", "destructive", 1},
		{"SHOW TABLES; DESC t; DESCRIBE t; VALUES (1)", "readonly", 4},
		{"EXPLAIN SELECT * FROM t; EXPLAIN UPDATE t SET x=1", "readonly", 2},
		{"EXPLAIN ANALYZE UPDATE t SET x=1", "write", 1},
		{"EXPLAIN (ANALYZE TRUE, VERBOSE) DELETE FROM t", "destructive", 1},
		{"EXPLAIN (ANALYZE FALSE) DELETE FROM t", "readonly", 1},
		{"PRAGMA table_info(t); PRAGMA main.journal_mode", "readonly", 2},
		{"PRAGMA journal_mode=WAL; PRAGMA foreign_keys(ON)", "write", 2},
		{"INSERT INTO t VALUES (1); REPLACE INTO t VALUES (1)", "write", 2},
		{"UPDATE t SET x=1", "write", 1},
		{"DELETE FROM t WHERE id=1", "write", 1},
		{"DELETE FROM t /* WHERE */", "destructive", 1},
		{"DELETE FROM t USING (SELECT 1 WHERE 1=1) AS x", "destructive", 1},
		{"DROP TABLE t; TRUNCATE TABLE x", "destructive", 2},
		{"ALTER TABLE t ADD c INT; CREATE TABLE x (id INT)", "ddl", 2},
		{"SELECT 1; DROP TABLE users", "destructive", 2},
		{"/* comment */ DROP TABLE x", "destructive", 1},
		{"/*!50000 DELETE FROM x */", "destructive", 1},
		{"/*!50000 DELETE FROM x WHERE id = 1 */", "write", 1},
		{"SELECT 1; /*! DROP TABLE t; SELECT 2 */", "destructive", 3},
		{"-- comment ;\n# comment ;\nSELECT 'x;''y', \"a;b\", `a;b`, $$x;y$$, $tag$x;y$tag$; SELECT 2", "readonly", 2},
		{"SELECT 1 /* nested /* ; */ ; */; SELECT 2", "readonly", 2},
		{"SELECT 'unfinished", "write", 1},
		{"; -- only comments\n /* more */", "readonly", 0},
	}
	for _, tt := range tests {
		t.Run(tt.sql, func(t *testing.T) {
			got := ClassifySQLRisk(tt.sql)
			if got.Risk != tt.risk || got.ReadOnly != (tt.risk == "readonly") || len(got.Statements) != tt.statements || got.Reason == "" {
				t.Fatalf("got %+v, want risk %s and %d statements", got, tt.risk, tt.statements)
			}
		})
	}
}

func TestBuildMessages(t *testing.T) {
	for db, want := range map[string]string{"dm": "DM8", "mysql": "MySQL", "tidb": "TiDB", "postgres": "PostgreSQL", "sqlite": "SQLite", "redis": "Redis commands"} {
		if got := BuildMessages(ChatRequest{DBType: db})[0].Content; !strings.Contains(got, want) {
			t.Errorf("prompt for %s did not mention %s", db, want)
		}
	}
	req := ChatRequest{
		DBType: "postgres", ConnName: " internal-connection ", Schema: " private-schema ",
		CurrentSQL: " editor-sql ", LastError: " error-output ",
		Tables:   []TableSummary{{Name: " private-table ", Type: "view", Comment: " description ", Columns: []string{" email TEXT "}, Indexes: []string{" email_idx "}}},
		Messages: []ChatMessage{{Role: "user", Content: "Help with this query"}},
	}
	groups := [][]string{
		{"internal-connection", "private-schema", "private-table (view)", "description", "email TEXT", "email_idx"},
		{"editor-sql"},
		{"error-output"},
	}
	for mask := 0; mask < 8; mask++ {
		req.IncludeSchema, req.IncludeSQL, req.IncludeError = mask&1 != 0, mask&2 != 0, mask&4 != 0
		messages := BuildMessages(req)
		if len(messages) != 2 || messages[0].Role != "system" || messages[1] != req.Messages[0] {
			t.Fatalf("messages did not preserve the conversation: %+v", messages)
		}
		for bit, group := range groups {
			for _, value := range group {
				if got, want := strings.Contains(messages[0].Content, value), mask&(1<<bit) != 0; got != want {
					t.Errorf("toggle mask %d: presence of %q = %v, want %v", mask, value, got, want)
				}
			}
		}
	}

	req.Tables = nil
	for i := 1; i <= 45; i++ {
		req.Tables = append(req.Tables, TableSummary{Name: fmt.Sprintf("entry-%02d", i)})
	}
	summary := schemaContext(req)
	if !strings.Contains(summary, "entry-40") || strings.Contains(summary, "entry-41") || !strings.Contains(summary, "[truncated]") {
		t.Fatal("schema context did not enforce the table-count limit")
	}
	req.Tables[0].Columns = []string{strings.Repeat("字段", maxSchemaBytes)}
	req.CurrentSQL = strings.Repeat("语句", maxSQLBytes)
	req.LastError = strings.Repeat("错误", maxErrorBytes)
	summary = schemaContext(req)
	prompt := BuildMessages(req)[0].Content
	if len(summary) > maxSchemaBytes || !utf8.ValidString(prompt) || strings.Count(prompt, "[truncated]") != 3 {
		t.Fatalf("prompt limits or UTF-8 handling failed: schema bytes %d, prompt bytes %d", len(summary), len(prompt))
	}
}

func TestBuildMessagesWorkspaceGuidance(t *testing.T) {
	prompt := BuildMessages(ChatRequest{})[0].Content
	for _, guidance := range []string{
		"open a table preview, or inspect detail rows, proactively call open_table_preview or open_query_in_workspace with auto_execute: true",
		"display them in the main workspace",
		"open_table_preview with mode: structure",
		"Keep the right chat panel to concise overviews, statistics, and insights",
		"Do not dump long Markdown tables of detail rows in chat",
	} {
		if !strings.Contains(prompt, guidance) {
			t.Errorf("system prompt is missing %q", guidance)
		}
	}
}

func TestConnectionEndpoints(t *testing.T) {
	for _, status := range []int{200, 404, 405, 401, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			fallback := make(chan completionRequest, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+testKey {
					t.Error("missing authorization")
				}
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
					w.WriteHeader(status)
					if status == http.StatusOK {
						fmt.Fprint(w, "{}")
					} else {
						fmt.Fprint(w, testKey)
					}
				case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
					var payload completionRequest
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
					}
					fallback <- payload
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			result := TestConnection(context.Background(), Config{BaseURL: srv.URL + "/v1/", APIKey: testKey, Model: deepSeekModel})
			if result.Success != (status == 200 || status == 404 || status == 405) || strings.Contains(result.Message, testKey) ||
				(!result.Success && !strings.Contains(result.Message, fmt.Sprint(status))) {
				t.Fatalf("unexpected test connection result: %+v", result)
			}
			select {
			case payload := <-fallback:
				if (status != 404 && status != 405) || payload.MaxTokens != 1 || payload.Stream || payload.Model != deepSeekModel || len(payload.Messages) != 1 {
					t.Fatalf("unexpected fallback payload: %+v", payload)
				}
			default:
				if status == 404 || status == 405 {
					t.Fatal("missing fallback request")
				}
			}
		})
	}
}

func TestFetchModels(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantModels []string
		wantError  string
	}{
		{
			name: "normalize model IDs", status: http.StatusOK,
			body:       `{"data":[{"id":" z-model "},{"id":"a-model"},{"id":"a-model "},{"id":""},{"id":"  "},{}]}`,
			wantModels: []string{"a-model", "z-model"},
		},
		{name: "empty list", status: http.StatusOK, body: `{"data":[]}`, wantModels: []string{}},
		{
			name: "redacted provider error", status: http.StatusUnauthorized,
			body:      `{"error":{"message":"Invalid key: ` + testKey + `"}}`,
			wantError: "AI provider returned HTTP 401: Invalid key: [REDACTED]",
		},
		{
			name: "invalid JSON", status: http.StatusOK, body: `{"data":[`,
			wantError: "invalid JSON in AI provider model list",
		},
		{
			name: "oversized JSON", status: http.StatusOK, body: "{}" + strings.Repeat(" ", 1<<20),
			wantError: "AI provider model list exceeds 1 MiB",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stubProvider(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/models" ||
					r.Header.Get("Authorization") != "Bearer "+testKey {
					t.Error("unexpected model list request")
				}
				if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > 10*time.Second {
					t.Error("model list request does not have a bounded timeout")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})

			got, err := FetchModels(context.Background(), Config{BaseURL: "https://provider.test/v1/", APIKey: testKey})
			if tc.wantError != "" {
				if err == nil || err.Error() != tc.wantError {
					t.Fatalf("FetchModels error = %v, want %q", err, tc.wantError)
				}
			} else if err != nil || !reflect.DeepEqual(got, tc.wantModels) {
				t.Fatalf("FetchModels = %v, %v, want %v", got, err, tc.wantModels)
			}
		})
	}

	for _, baseURL := range []string{"ftp://example.test", "https:///v1", "https://" + testKey + "@example.test"} {
		if _, err := FetchModels(context.Background(), Config{BaseURL: baseURL}); err == nil ||
			err.Error() != "AI base URL must be an HTTP or HTTPS URL without credentials" {
			t.Fatalf("unexpected base URL validation result: %v", err)
		}
	}
}

type providerTestTransport func(*http.Request) (*http.Response, error)

func (f providerTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func stubProvider(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	previous := providerHTTP.Transport
	providerHTTP.Transport = providerTestTransport(func(r *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, r)
		return recorder.Result(), nil
	})
	t.Cleanup(func() { providerHTTP.Transport = previous })
}

func TestStatusError(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{
			"nested message",
			`{"error":{"message":"   Invalid\n\t key  ` + testKey + `, repeated ` + testKey + ` "},"message":"other"}`,
			"Invalid key [REDACTED], repeated [REDACTED]",
		},
		{"string error", `{"error":"Rate limit exceeded","message":"other"}`, "Rate limit exceeded"},
		{"top-level message", `{"error":{"code":"invalid_request"},"message":"Try again"}`, "Try again"},
		{"rune truncation", `{"error":{"message":"` + strings.Repeat("错", 201) + `"}}`, strings.Repeat("错", 200) + "..."},
		{"plain text", "Unauthorized: " + testKey, ""},
		{"body limit", strings.Repeat(" ", 4096) + `{"message":"too far"}`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(tc.body))}
			defer resp.Body.Close()
			want := "AI provider returned HTTP 400"
			if tc.want != "" {
				want += ": " + tc.want
			}
			if err := statusError(resp, testKey); err == nil || err.Error() != want || !utf8.ValidString(err.Error()) {
				t.Fatalf("statusError = %v, want %q", err, want)
			}
		})
	}
	if err := statusError(&http.Response{StatusCode: http.StatusNoContent}, testKey); err != nil {
		t.Fatalf("statusError returned %v for a successful response", err)
	}
}

func TestConnectionChecksConfiguredModel(t *testing.T) {
	tests := []struct {
		name, models             string
		modelsStatus, chatStatus int
		wantMessage              string
	}{
		{"matching model", `{"data":[{"id":" deepseek-flash "}]}`, http.StatusOK, 0, "Connected to AI provider."},
		{"empty model list", `{"data":[]}`, http.StatusOK, 0, "Connected to AI provider."},
		{"missing model with successful chat", `{"data":[{"id":"deepseek-v4-pro"}]}`, http.StatusOK, http.StatusOK, "Connected to AI provider."},
		{"missing model with failed chat", `{"data":[{"id":"deepseek-v4-pro"}]}`, http.StatusOK, http.StatusNotFound, "AI provider returned HTTP 404: Model unavailable"},
		{"failed model list", `{"error":{"message":"Access denied"}}`, http.StatusForbidden, 0, "AI provider returned HTTP 403: Access denied"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var chatRequests []completionRequest
			stubProvider(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
					w.WriteHeader(tc.modelsStatus)
					fmt.Fprint(w, tc.models)
				case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions" && tc.chatStatus != 0:
					var payload completionRequest
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
					}
					chatRequests = append(chatRequests, payload)
					w.WriteHeader(tc.chatStatus)
					if tc.chatStatus == http.StatusNotFound {
						fmt.Fprint(w, `{"error":{"message":"Model unavailable"}}`)
					}
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			})

			result := TestConnection(context.Background(), Config{BaseURL: "https://provider.test/v1", Model: " " + deepSeekModel + " "})
			wantSuccess := tc.modelsStatus == http.StatusOK && (tc.chatStatus == 0 || tc.chatStatus == http.StatusOK)
			if result.Success != wantSuccess || result.Message != tc.wantMessage {
				t.Fatalf("TestConnection = %+v, want success=%v and message=%q", result, wantSuccess, tc.wantMessage)
			}
			if tc.chatStatus != 0 {
				want := []completionRequest{{Model: deepSeekModel, MaxTokens: 1, Messages: []wireMessage{{Role: "user", Content: "Hi"}}}}
				if !reflect.DeepEqual(chatRequests, want) {
					t.Fatalf("unexpected fallback requests: %+v", chatRequests)
				}
			}
		})
	}
}

func TestConnectionValidation(t *testing.T) {
	for _, cfg := range []Config{
		{BaseURL: "ftp://example.test", Model: deepSeekModel},
		{BaseURL: "http://" + testKey + "@example.test", Model: deepSeekModel},
		{BaseURL: "http://example.test", Model: " "},
	} {
		cfg.APIKey = testKey
		got := TestConnection(context.Background(), cfg)
		if got.Success || got.Message == "" || strings.Contains(got.Message, testKey) {
			t.Fatalf("unexpected validation result: %+v", got)
		}
	}
}

func TestStreamChat(t *testing.T) {
	large := strings.Repeat("x", 90*1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer "+testKey || r.Header.Get("Accept") != "text/event-stream" {
			t.Error("invalid chat request")
		}
		var payload completionRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || !payload.Stream || payload.Model != deepSeekModel ||
			payload.Temperature == nil || *payload.Temperature != 0 || payload.MaxTokens != 2048 || len(payload.Messages) != 1 {
			t.Errorf("invalid completion payload: %+v, %v", payload, err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": keepalive\r\n\r\ndata: \r\n\r\ndata: {\"choices\":[]}\r\n\r\n")
		fmt.Fprintf(w, "data:{\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", large)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"}}]}\n\ndata: [DONE]\n\ndata: malformed\n")
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var chunks []string
	err := StreamChat(ctx, Config{BaseURL: srv.URL + "/v1", APIKey: testKey, Model: deepSeekModel, MaxTokens: 2048},
		[]ChatMessage{{Role: "user", Content: "Hello"}}, func(chunk string) { chunks = append(chunks, chunk) })
	if err != nil || !reflect.DeepEqual(chunks, []string{large, "done"}) {
		t.Fatalf("got %d chunks or streaming error: %v", len(chunks), err)
	}
}

func TestStreamChatCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	gotChunk := false
	err := StreamChat(ctx, Config{BaseURL: srv.URL, Model: deepSeekModel}, nil, func(string) {
		gotChunk = true
		cancel()
	})
	if !gotChunk || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation after first chunk returned %v (got chunk %v)", err, gotChunk)
	}
}

func TestReadChatStream(t *testing.T) {
	large := strings.Repeat("字", 30*1024)
	body := fmt.Sprintf(":keepalive\r\ndata: \r\ndata:{\"choices\":[{\"delta\":{\"content\":%q}}]}\n"+
		"data:{\"choices\":[{\"delta\":{\"content\":\"tail\"}}]}\n"+
		"data: [DONE]\ndata: %s", large, testKey)
	var chunks []string
	_, err := readCompletion(context.Background(), strings.NewReader(body), func(chunk string) {
		chunks = append(chunks, chunk)
	})
	if err != nil || !reflect.DeepEqual(chunks, []string{large, "tail"}) {
		t.Fatalf("got %d chunks or streaming error: %v", len(chunks), err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	chunks = nil
	_, err = readCompletion(ctx, strings.NewReader(body), func(chunk string) {
		chunks = append(chunks, chunk)
		cancel()
	})
	if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(chunks, []string{large}) {
		t.Fatalf("cancellation returned %v with %d chunks", err, len(chunks))
	}
	_, err = readCompletion(context.Background(), strings.NewReader("data: "+testKey), nil)
	if err == nil || !strings.Contains(err.Error(), "JSON") || strings.Contains(err.Error(), testKey) {
		t.Fatalf("unexpected malformed stream error: %v", err)
	}
}

func TestStreamChatRedactsErrors(t *testing.T) {
	for _, tt := range []struct {
		status int
		body   string
		want   string
	}{
		{401, testKey, "401"},
		{500, testKey, "500"},
		{200, "data: " + testKey, "JSON"},
		{200, fmt.Sprintf("data: {\"error\":{\"message\":%q}}", testKey), "streaming error"},
		{200, "data: {\"choices\":[]}", "closed before completion"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				fmt.Fprintln(w, tt.body)
			}))
			defer srv.Close()
			err := StreamChat(context.Background(), Config{BaseURL: srv.URL, Model: deepSeekModel, APIKey: testKey}, nil, nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), testKey) {
				t.Fatalf("unexpected stream error: %v", err)
			}
		})
	}
}

func TestStatusErrorRedactsExtractedProviderMessage(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader(`{"message":"outer detail","error":{"message":"invalid ` + "sk" + `-ABC_123 token bEaReR\tAb.C_~+/=- and stored-key!"}}`)),
	}
	err := statusError(resp, "stored-key!")
	const want = "AI provider returned HTTP 400: invalid [REDACTED] token Bearer [REDACTED] and [REDACTED]"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestBuildMessagesNormalizesTurnsAndDirectory(t *testing.T) {
	var conn ConnectionSummary
	if err := json.Unmarshal([]byte(`{
		"id":"saved","name":"DemoMySQL","type":"mysql","database":"testdb","connected":true,"schemas":["app_demo"],
		"host":"secret-host","port":12345,"user":"secret-user","password":"secret-password","filePath":"secret-path","params":{"k":"secret-param"},"ssh":{"host":"secret-ssh"}
	}`), &conn); err != nil {
		t.Fatal(err)
	}
	req := ChatRequest{
		Connections: []ConnectionSummary{conn},
		Messages: []ChatMessage{
			{Role: "assistant", Content: "stray reply"},
			{Role: "system", Content: "stray instruction"},
			{Role: "user", Content: " \n "},
			{Role: "user", Content: "first"},
			{Role: "tool", Content: "stray tool"},
			{Role: "user", Content: "retry"},
			{Role: "assistant", Content: "reply"},
			{Role: "assistant", Content: "\t"},
			{Role: "assistant", Content: "continuation"},
			{Role: "user", Content: "next"},
		},
	}
	messages := BuildMessages(req)
	want := []ChatMessage{
		{Role: "user", Content: "first\n\nretry"},
		{Role: "assistant", Content: "reply\n\ncontinuation"},
		{Role: "user", Content: "next"},
	}
	if !reflect.DeepEqual(messages[1:], want) {
		t.Fatalf("got %#v, want %#v", messages[1:], want)
	}
	encoded, err := json.Marshal(conn)
	const safe = `{"id":"saved","name":"DemoMySQL","type":"mysql","database":"testdb","connected":true,"schemas":["app_demo"]}`
	if err != nil || string(encoded) != safe || !strings.Contains(messages[0].Content, safe) ||
		!strings.Contains(messages[0].Content, "Saved connections directory") {
		t.Fatalf("bad directory serialization or prompt: %s, %s, %v", encoded, messages[0].Content, err)
	}
	for range 100 {
		req.Connections = append(req.Connections, conn)
	}
	directory := connectionDirectory(req.Connections)
	if len(directory) > 6000 || !strings.HasSuffix(directory, "[truncated]") || !utf8.ValidString(directory) {
		t.Fatalf("directory was not bounded: %d bytes", len(directory))
	}
}
