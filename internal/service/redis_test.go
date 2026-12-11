package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"qingdb/internal/model"
	"qingdb/internal/store"
)

func redisTestConfig(t *testing.T, m *miniredis.Miniredis) model.ConnectionConfig {
	t.Helper()
	host, port, err := net.SplitHostPort(m.Addr())
	if err != nil {
		t.Fatal(err)
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return model.ConnectionConfig{Name: "Fictional Redis", Type: model.Redis, Host: host, Port: number}
}

func newRedisTestService(t *testing.T, config model.ConnectionConfig) (*Service, *store.Store, string) {
	t.Helper()
	st, err := store.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	saved, err := st.SaveConnection(model.ConnectionDTO{ConnectionConfig: config})
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(st)
	t.Cleanup(func() { requireRedisOK(t, s.Close()) })
	return s, st, saved.ID
}

func requireRedisOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func requireRedisError(t *testing.T, err error, message string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), message) {
		t.Fatalf("error = %v, want %q", err, message)
	}
}

func TestRedisLifecycleAndSchemas(t *testing.T) {
	m := miniredis.RunT(t)
	m.RequireUserAuth("fictional-acl-user", "fictional-acl-password")
	config := redisTestConfig(t, m)
	config.User, config.Password, config.Database = "fictional-acl-user", "fictional-acl-password", "db3"
	s, _, id := newRedisTestService(t, config)

	var databases atomic.Int32
	databases.Store(80)
	m.Server().SetPreHook(func(peer *server.Peer, cmd string, args ...string) bool {
		switch {
		case cmd == "INFO" && slices.Equal(args, []string{"server"}):
			peer.WriteBulk("# Server\r\nredis_version:7.4.2\r\nother:value\r\n")
		case cmd == "INFO" && slices.Equal(args, []string{"keyspace"}):
			peer.WriteBulk("# Keyspace\r\ndb0:keys=12,expires=1\r\ndb3:keys=2,expires=0\r\ndb64:keys=9\r\n")
		case cmd == "CONFIG" && slices.Equal(args, []string{"get", "databases"}):
			if n := databases.Load(); n >= 0 {
				peer.WriteStrings([]string{"databases", strconv.Itoa(int(n))})
			} else {
				peer.WriteError("NOPERM CONFIG disabled")
			}
		default:
			return false
		}
		return true
	})
	probe := s.TestConnection(config)
	if !probe.Success || probe.ServerVersion != "7.4.2" || probe.LatencyMs < 0 || probe.Message != "Connection successful" {
		t.Fatalf("unexpected probe: %+v", probe)
	}
	bad := config
	bad.Password = "fictional-wrong-password"
	if probe := s.TestConnection(bad); probe.Success || probe.Message == "" || strings.Contains(probe.Message, bad.Password) {
		t.Fatalf("unexpected probe with wrong credentials: %+v", probe)
	}
	if len(s.ListConnectedIDs()) != 0 {
		t.Fatal("test connection registered a live session")
	}
	requireRedisOK(t, s.Connect(id))
	p, err := s.redisPool(id)
	requireRedisOK(t, err)
	requireRedisOK(t, s.Connect(id))
	if current, _ := s.redisPool(id); current != p || !s.IsConnected(id) || !slices.Equal(s.ListConnectedIDs(), []string{id}) {
		t.Fatal("Redis session was replaced or omitted")
	}
	schemas, err := s.ListSchemas(id)
	requireRedisOK(t, err)
	if len(schemas) != 64 || schemas[0].KeyCount != 12 || schemas[3] != (model.SchemaInfo{Name: "db3", KeyCount: 2, IsDefault: true}) ||
		schemas[63].Name != "db63" {
		t.Fatalf("unexpected schemas: %+v", schemas)
	}
	databases.Store(0)
	schemas, err = s.ListSchemas(id)
	requireRedisOK(t, err)
	if len(schemas) != 1 {
		t.Fatalf("lower database limit = %d", len(schemas))
	}
	databases.Store(-1)
	schemas, err = s.ListSchemas(id)
	requireRedisOK(t, err)
	if len(schemas) != 16 || !schemas[3].IsDefault {
		t.Fatalf("unexpected CONFIG fallback: %+v", schemas)
	}
	tables, err := s.ListTables(id, "db3")
	requireRedisOK(t, err)
	if tables == nil || len(tables) != 0 {
		t.Fatalf("Redis tables = %v, want empty slice", tables)
	}
	_, err = s.ExecuteQuery(id, "db3", "SELECT 1", 10)
	requireRedisError(t, err, "unavailable for Redis")

	requireRedisOK(t, m.DB(3).Set("example", "default-db"))
	requireRedisOK(t, m.DB(0).Set("example", "db-zero"))
	value, err := s.GetRedisKey(nil, id, "", "example")
	requireRedisOK(t, err)
	if value.StringValue != "default-db" {
		t.Fatalf("default DB value = %q", value.StringValue)
	}
	value, err = s.GetRedisKey(t.Context(), id, "0", "example")
	requireRedisOK(t, err)
	if value.StringValue != "db-zero" {
		t.Fatalf("db0 value = %q", value.StringValue)
	}
	_, err = s.GetRedisKey(t.Context(), id, "db-1", "example")
	requireRedisError(t, err, "invalid Redis database")
	client0, err := p.redis.client(0)
	requireRedisOK(t, err)
	client3, err := p.redis.client(3)
	requireRedisOK(t, err)
	if client0 == client3 {
		t.Fatal("clients for different databases share a pool")
	}
	if current, _ := p.redis.client(0); current != client0 {
		t.Fatal("db0 client was not cached")
	}
	requireRedisOK(t, s.Disconnect(id))
	for _, client := range []*redis.Client{client0, client3} {
		requireRedisError(t, client.Ping(t.Context()).Err(), "closed")
	}
	if s.IsConnected(id) || len(s.ListConnectedIDs()) != 0 {
		t.Fatal("Disconnect kept the Redis session")
	}
	_, err = s.ListSchemas(id)
	requireRedisError(t, err, "not connected")
	requireRedisOK(t, s.Connect(id))
	requireRedisOK(t, s.Close())
	if s.IsConnected(id) || !errors.Is(s.Connect(id), context.Canceled) {
		t.Fatal("Close did not shut down Redis connections")
	}
}

func TestRedisPasswordAndUnavailableInfo(t *testing.T) {
	const password = "fictional-legacy-secret"
	m := miniredis.RunT(t)
	m.RequireAuth(password)
	config := redisTestConfig(t, m)
	config.Password = password
	config.Params = map[string]string{"connectTimeout": "1250"}
	s, _, id := newRedisTestService(t, config)
	if result := s.TestConnection(config); !result.Success || result.ServerVersion != "" || !strings.Contains(result.Message, "version unavailable") {
		t.Fatalf("probe with unavailable version: %+v", result)
	}
	requireRedisOK(t, s.Connect(id))
	schemas, err := s.ListSchemas(id)
	requireRedisOK(t, err)
	if len(schemas) != 16 || !schemas[0].IsDefault {
		t.Fatalf("unexpected unavailable INFO fallback: %+v", schemas)
	}
	config.Host, config.Port = "[::1]", 0
	opts, err := s.redisOptions(t.Context(), "options", config)
	requireRedisOK(t, err)
	if opts.Addr != "[::1]:6379" || opts.DialTimeout != 1250*time.Millisecond || opts.TLSConfig != nil {
		t.Fatalf("unexpected defaults address=%q timeout=%s tls=%v", opts.Addr, opts.DialTimeout, opts.TLSConfig != nil)
	}
	m.Server().SetPreHook(func(peer *server.Peer, cmd string, _ ...string) bool {
		if cmd != "PING" {
			return false
		}
		peer.WriteError("ERR test credential " + password)
		return true
	})
	config = redisTestConfig(t, m)
	config.Password = password
	if result := s.TestConnection(config); result.Success || strings.Contains(result.Message, config.Password) ||
		!strings.Contains(result.Message, "[redacted]") {
		t.Fatalf("unexpected redaction: %+v", result)
	}
}

func TestRedisScanPagination(t *testing.T) {
	m := miniredis.RunT(t)
	s, _, id := newRedisTestService(t, redisTestConfig(t, m))
	requireRedisOK(t, s.Connect(id))
	requireRedisOK(t, m.Set("fixture:one", "value"))
	requireRedisOK(t, m.Set("fixture:two", "value"))
	m.SetTTL("fixture:two", 30*time.Second)
	m.HSet("fixture:three", "field", "value")
	requireRedisOK(t, m.Set("unmatched", "value"))

	var mode atomic.Int32
	var batches atomic.Int32
	m.Server().SetPreHook(func(peer *server.Peer, cmd string, args ...string) bool {
		if cmd == "KEYS" {
			peer.WriteError("ERR KEYS must not be used")
			return true
		}
		if cmd != "SCAN" || mode.Load() == 0 {
			return false
		}
		batches.Add(1)
		hasType := slices.Contains(args, "type")
		if mode.Load() == 2 && hasType {
			peer.WriteError("ERR syntax error")
			return true
		}
		want := []string{args[0], "match", "fixture:*", "count", "1"}
		if hasType {
			want = append(want, "type", "string")
		}
		if !slices.Equal(args, want) {
			peer.WriteError(fmt.Sprintf("ERR unexpected SCAN args %v", args))
			return true
		}
		cursor, key := "0", "fixture:two"
		switch args[0] {
		case "0":
			cursor, key = "17", "fixture:three"
			if hasType {
				key = ""
			}
		case "17":
			cursor, key = "42", "fixture:one"
		}
		if mode.Load() == 3 {
			cursor, key = "17", ""
		}
		peer.WriteLen(2)
		peer.WriteBulk(cursor)
		if key == "" {
			peer.WriteLen(0)
		} else {
			peer.WriteStrings([]string{key})
		}
		return true
	})
	req := model.RedisKeyListRequest{ConnID: id, Schema: "db0", Pattern: "fixture:*", Count: 1}
	full, err := s.ListRedisKeys(t.Context(), req)
	requireRedisOK(t, err)
	if len(full.Keys) != 3 || full.HasMore || full.TotalHint != 4 {
		t.Fatalf("SCAN COUNT hint lost results: %+v", full)
	}
	for _, modeValue := range []int32{1, 2} {
		mode.Store(modeValue)
		req.Cursor, req.TypeFilter = 0, "string"
		first, err := s.ListRedisKeys(t.Context(), req)
		requireRedisOK(t, err)
		if first.Cursor != 42 || !first.HasMore || first.TotalHint != 4 ||
			!slices.Equal(first.Keys, []model.RedisKeyItem{{Key: "fixture:one", Type: "string", TTL: -1}}) {
			t.Fatalf("mode %d first filtered page: %+v", modeValue, first)
		}
		req.Cursor = first.Cursor
		last, err := s.ListRedisKeys(t.Context(), req)
		requireRedisOK(t, err)
		if last.Cursor != 0 || last.HasMore ||
			!slices.Equal(last.Keys, []model.RedisKeyItem{{Key: "fixture:two", Type: "string", TTL: 30}}) {
			t.Fatalf("mode %d last filtered page: %+v", modeValue, last)
		}
	}
	mode.Store(3)
	batches.Store(0)
	req.Cursor = 0
	result, err := s.ListRedisKeys(t.Context(), req)
	requireRedisOK(t, err)
	if batches.Load() != 15 || len(result.Keys) != 0 || !result.HasMore || result.Cursor != 17 {
		t.Fatalf("SCAN batch bound violated: %+v, batches %d", result, batches.Load())
	}
}

func TestRedisKeyCRUD(t *testing.T) {
	m := miniredis.RunT(t)
	s, _, id := newRedisTestService(t, redisTestConfig(t, m))
	requireRedisOK(t, s.Connect(id))
	ctx := t.Context()
	tests := []struct {
		req  model.RedisSaveKeyRequest
		want model.RedisKeyDetail
	}{
		{model.RedisSaveKeyRequest{Type: "string", StringValue: "值"}, model.RedisKeyDetail{StringValue: "值", Length: 3}},
		{model.RedisSaveKeyRequest{Type: "hash", HashEntries: []model.RedisHashEntry{{Field: "z", Value: "last"}, {Field: "a", Value: "first"}}},
			model.RedisKeyDetail{HashEntries: []model.RedisHashEntry{{Field: "a", Value: "first"}, {Field: "z", Value: "last"}}, Length: 2}},
		{model.RedisSaveKeyRequest{Type: "list", ListItems: []string{"b", "a", "b"}},
			model.RedisKeyDetail{ListItems: []string{"b", "a", "b"}, Length: 3}},
		{model.RedisSaveKeyRequest{Type: "set", SetMembers: []string{"b", "a", "b"}},
			model.RedisKeyDetail{SetMembers: []string{"a", "b"}, Length: 2}},
		{model.RedisSaveKeyRequest{Type: "zset", ZSetMembers: []model.RedisZSetMember{{Member: "low", Score: -1}, {Member: "high", Score: 3.5}}},
			model.RedisKeyDetail{ZSetMembers: []model.RedisZSetMember{{Member: "low", Score: -1}, {Member: "high", Score: 3.5}}, Length: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.req.Type, func(t *testing.T) {
			req := tt.req
			req.ConnID, req.Schema, req.Key, req.TTL, req.CreateOnly = id, "2", "fixture", 60, true
			requireRedisOK(t, s.SaveRedisKey(ctx, req))
			requireRedisError(t, s.SaveRedisKey(ctx, req), "already exists")
			want := tt.want
			want.Key, want.Type, want.TTL = req.Key, req.Type, 60
			got, err := s.GetRedisKey(ctx, id, "db2", req.Key)
			requireRedisOK(t, err)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("detail = %+v, want %+v", got, want)
			}
			_, err = s.GetRedisKey(ctx, id, "db0", req.Key)
			requireRedisError(t, err, "not found")
			requireRedisOK(t, s.SetRedisTTL(ctx, id, "db2", req.Key, -1))
			// A second PERSIST on an existing persistent key is a successful no-op.
			requireRedisOK(t, s.SetRedisTTL(ctx, id, "db2", req.Key, -1))
			got, err = s.GetRedisKey(ctx, id, "db2", req.Key)
			requireRedisOK(t, err)
			if got.TTL != -1 {
				t.Fatalf("PERSIST TTL = %d", got.TTL)
			}
			requireRedisOK(t, s.SetRedisTTL(ctx, id, "db2", req.Key, 15))
			requireRedisOK(t, s.RenameRedisKey(ctx, id, "db2", req.Key, "renamed"))
			got, err = s.GetRedisKey(ctx, id, "db2", "renamed")
			requireRedisOK(t, err)
			if got.Type != req.Type || got.TTL != 15 {
				t.Fatalf("rename did not preserve type and TTL: %+v", got)
			}
			_, err = s.GetRedisKey(ctx, id, "db2", req.Key)
			requireRedisError(t, err, "not found")
			req.Key, req.TTL, req.CreateOnly = "renamed", -1, false
			switch req.Type {
			case "string":
				req.StringValue = ""
			case "hash":
				req.HashEntries = []model.RedisHashEntry{{Field: "replacement", Value: "value"}}
			case "list":
				req.ListItems = []string{"replacement"}
			case "set":
				req.SetMembers = []string{"replacement"}
			case "zset":
				req.ZSetMembers = []model.RedisZSetMember{{Member: "replacement", Score: 1}}
			}
			requireRedisOK(t, s.SaveRedisKey(ctx, req))
			got, err = s.GetRedisKey(ctx, id, "db2", "renamed")
			requireRedisOK(t, err)
			if got.TTL != -1 || got.Length > 1 || got.Type != req.Type {
				t.Fatalf("replacement kept stale contents or TTL: %+v", got)
			}
			requireRedisOK(t, s.SaveRedisKey(ctx, model.RedisSaveKeyRequest{ConnID: id, Schema: "2", Key: "occupied", Type: "string", TTL: -1}))
			requireRedisError(t, s.RenameRedisKey(ctx, id, "2", "renamed", "occupied"), "already exists")
			requireRedisError(t, s.RenameRedisKey(ctx, id, "2", "missing", "unused"), "not found")
			n, err := s.DeleteRedisKeys(ctx, id, "2", []string{"renamed", "occupied", "missing"})
			requireRedisOK(t, err)
			if n != 2 {
				t.Fatalf("deleted %d, want 2", n)
			}
		})
	}
	for _, kind := range []string{"hash", "list", "set", "zset"} {
		requireRedisError(t, s.SaveRedisKey(ctx, model.RedisSaveKeyRequest{ConnID: id, Key: "empty", Type: kind, TTL: -1}), "require at least one entry")
	}
	requireRedisError(t, s.SaveRedisKey(ctx, model.RedisSaveKeyRequest{ConnID: id, Type: "string", TTL: -1}), "key is required")
	requireRedisError(t, s.SaveRedisKey(ctx, model.RedisSaveKeyRequest{ConnID: id, Key: "events", Type: "stream", TTL: -1}), "unsupported")
	for _, ttl := range []int64{-2, 0, 1 << 62} {
		requireRedisError(t, s.SetRedisTTL(ctx, id, "2", "fixture", ttl), "TTL must be")
		requireRedisError(t, s.SaveRedisKey(ctx, model.RedisSaveKeyRequest{ConnID: id, Key: "fixture", Type: "string", TTL: ttl}), "TTL must be")
	}
	n, err := s.DeleteRedisKeys(ctx, id, "2", nil)
	requireRedisOK(t, err)
	if n != 0 {
		t.Fatalf("empty delete removed %d keys", n)
	}
	requireRedisError(t, s.SetRedisTTL(ctx, id, "2", "missing", 10), "not found")
	requireRedisOK(t, s.SaveRedisKey(ctx, model.RedisSaveKeyRequest{ConnID: id, Key: "expiring", Type: "string", TTL: 1}))
	m.FastForward(time.Second)
	_, err = s.GetRedisKey(ctx, id, "0", "expiring")
	requireRedisError(t, err, "not found")
}

func TestRedisKeyLargeCollectionsAndStream(t *testing.T) {
	m := miniredis.RunT(t)
	s, _, id := newRedisTestService(t, redisTestConfig(t, m))
	requireRedisOK(t, s.Connect(id))
	ctx := t.Context()
	req := model.RedisSaveKeyRequest{ConnID: id, Type: "list", Key: "large-list", TTL: -1, ListItems: make([]string, 1001)}
	requireRedisOK(t, s.SaveRedisKey(ctx, req))
	req.Type, req.Key = "zset", "large-zset"
	for i := range 1001 {
		req.ZSetMembers = append(req.ZSetMembers, model.RedisZSetMember{Member: strconv.Itoa(i), Score: float64(i)})
	}
	requireRedisOK(t, s.SaveRedisKey(ctx, req))
	for i := 1; i <= 201; i++ {
		_, err := m.XAdd("stream", fmt.Sprintf("%d-0", i), []string{"event", "fictional"})
		requireRedisOK(t, err)
	}
	for key, want := range map[string][2]int{"large-list": {1001, 1000}, "large-zset": {1001, 1000}, "stream": {201, 200}} {
		got, err := s.GetRedisKey(ctx, id, "0", key)
		requireRedisOK(t, err)
		count := len(got.StreamEntries) + len(got.ListItems) + len(got.ZSetMembers)
		if got.TTL != -1 || got.Length != int64(want[0]) || count != want[1] {
			t.Errorf("%s: length=%d, details=%d, TTL=%d", key, got.Length, count, got.TTL)
		}
		if got.Type == "stream" && (got.StreamEntries[0].ID != "1-0" || got.StreamEntries[0].Fields["event"] != "fictional") {
			t.Errorf("unexpected stream item: %+v", got.StreamEntries[0])
		}
	}
}

func TestRedisCreateOnlyConcurrent(t *testing.T) {
	m := miniredis.RunT(t)
	s, _, id := newRedisTestService(t, redisTestConfig(t, m))
	requireRedisOK(t, s.Connect(id))
	errs := make(chan error, 2)
	for _, value := range []string{"one", "two"} {
		go func() {
			errs <- s.SaveRedisKey(t.Context(), model.RedisSaveKeyRequest{
				ConnID: id, Key: "unique", Type: "list", ListItems: []string{value}, TTL: -1, CreateOnly: true,
			})
		}()
	}
	success := 0
	for range 2 {
		if err := <-errs; err == nil {
			success++
		} else {
			requireRedisError(t, err, "already exists")
		}
	}
	if success != 1 {
		t.Fatalf("concurrent CreateOnly produced %d successful writes", success)
	}
	detail, err := s.GetRedisKey(t.Context(), id, "", "unique")
	requireRedisOK(t, err)
	if detail.Length != 1 {
		t.Fatalf("unexpected concurrent write result: %+v", detail)
	}
}

func TestRedisCommandsAndHistory(t *testing.T) {
	m := miniredis.RunT(t)
	config := redisTestConfig(t, m)
	config.Password = "fictional-console-secret"
	m.RequireAuth(config.Password)
	s, st, id := newRedisTestService(t, config)
	requireRedisOK(t, s.Connect(id))
	m.Server().SetPreHook(func(peer *server.Peer, cmd string, _ ...string) bool {
		if cmd != "EXAMPLEERROR" {
			return false
		}
		peer.WriteError("ERR hidden: " + config.Password)
		return true
	})
	const commands = `  # leading comment
  // another comment

SET 'fixture key' "hello \"quoted\"\nworld"
GET fixture\ key
SET empty ""
MGET 'fixture key' missing empty
GET missing
INCR counter
HSET inventory label 'fictional item'
HGETALL inventory
SELECT 4
SET elsewhere example\ 
EXAMPLEERROR
PING`
	results, err := s.ExecuteRedisCommand(nil, id, "db1", commands)
	requireRedisOK(t, err)
	if len(results) != 12 {
		t.Fatalf("results = %+v", results)
	}
	wantTypes := []string{"status", "string", "status", "array", "null", "integer", "integer", "map", "status", "status", "error", "status"}
	for i, result := range results {
		if result.Type != wantTypes[i] || result.Command == "" || result.DurationMs < 0 {
			t.Errorf("result %d = %+v, want type %q", i, result, wantTypes[i])
		}
	}
	if results[1].Output != "hello \"quoted\"\nworld" || !strings.Contains(results[3].Output, "null") ||
		results[4].Output != "(nil)" || results[5].Output != "1" ||
		!strings.Contains(results[7].Output, `"label": "fictional item"`) ||
		!strings.Contains(results[10].Error, "[redacted]") || strings.Contains(results[10].Error, config.Password) ||
		results[11].Output != "PONG" {
		t.Fatalf("unexpected formatted results: %+v", results)
	}
	got, err := s.GetRedisKey(nil, id, "db4", "elsewhere")
	requireRedisOK(t, err)
	if got.StringValue != "example " {
		t.Fatalf("escaped space lost: %q", got.StringValue)
	}
	_, err = s.GetRedisKey(nil, id, "db1", "elsewhere")
	requireRedisError(t, err, "not found")

	history, err := st.ListHistory()
	requireRedisOK(t, err)
	if len(history) != 1 || history[0].SQL != commands || history[0].DBType != model.Redis || history[0].ConnID != id ||
		history[0].ConnName != config.Name || history[0].Status != "error" || history[0].ExecutedAt == "" ||
		history[0].DurationMs < 0 || history[0].Error != results[10].Error {
		t.Fatalf("unexpected history: %+v", history)
	}
	_, err = s.ExecuteRedisCommand(t.Context(), id, "1", "SET must-not-run value\nSET broken 'open")
	requireRedisError(t, err, "line 2: unterminated quote")
	_, err = s.GetRedisKey(t.Context(), id, "1", "must-not-run")
	requireRedisError(t, err, "not found")
	_, err = s.ExecuteRedisCommand(t.Context(), id, "1", "GET x\\")
	requireRedisError(t, err, "trailing escape")
	results, err = s.ExecuteRedisCommand(t.Context(), id, "1", " # comment only\n")
	requireRedisOK(t, err)
	if results == nil || len(results) != 0 {
		t.Fatalf("comments executed as commands: %v", results)
	}
	_, err = s.ExecuteRedisCommand(t.Context(), id, "1", "PING")
	requireRedisOK(t, err)
	history, err = st.ListHistory()
	requireRedisOK(t, err)
	if len(history) != 2 || history[0].Status != "success" || history[0].SQL != "PING" {
		t.Fatalf("unexpected successful history: %+v", history)
	}
}

func TestRedisTLSOverSSH(t *testing.T) {
	const redisHost = "redis.fixture.invalid"
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	requireRedisOK(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{redisHost},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	requireRedisOK(t, err)
	var serverName atomic.Value
	m, err := miniredis.RunTLS(&tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			serverName.Store(hello.ServerName)
			return nil, nil
		},
		MinVersion: tls.VersionTLS12,
	})
	requireRedisOK(t, err)
	t.Cleanup(m.Close)

	config := redisTestConfig(t, m)
	config.Host = redisHost
	config.Params = map[string]string{"tls": "skip-verify", "connectTimeout": "3000"}
	config.SSH = startRedisTestSSH(t, m.Addr(), redisHost, config.Port)
	s, _, id := newRedisTestService(t, config)
	if result := s.TestConnection(config); !result.Success {
		t.Fatalf("TLS + SSH test connection failed: %+v", result)
	}
	strict := config
	strict.Params = map[string]string{"tls": "true"}
	if result := s.TestConnection(strict); result.Success || !strings.Contains(result.Message, "unknown authority") {
		t.Fatalf("strict TLS accepted the fictional self-signed server: %+v", result)
	}
	requireRedisOK(t, s.Connect(id))
	p, err := s.redisPool(id)
	requireRedisOK(t, err)
	if p.redis.opts.Dialer == nil || p.redis.opts.TLSConfig.ServerName != redisHost ||
		p.redis.opts.TLSConfig.MinVersion != tls.VersionTLS12 || serverName.Load() != redisHost {
		t.Fatalf("unexpected TLS/SSH settings or SNI %v", serverName.Load())
	}
	requireRedisOK(t, s.SaveRedisKey(t.Context(), model.RedisSaveKeyRequest{
		ConnID: id, Schema: "db2", Type: "string", Key: "tunneled", StringValue: "fictional", TTL: -1,
	}))
	requireRedisOK(t, s.Disconnect(id))
	dialCtx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	conn, err := p.redis.opts.Dialer(dialCtx, "tcp", p.redis.opts.Addr)
	if err == nil {
		conn.Close()
		t.Fatal("Disconnect left SSH tunnel open")
	}
}

func startRedisTestSSH(t *testing.T, backend, remoteHost string, remotePort int) model.SSHConfig {
	t.Helper()
	const user, password = "fictional-ssh-user", "fictional-ssh-secret"
	_, key, err := ed25519.GenerateKey(rand.Reader)
	requireRedisOK(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	requireRedisOK(t, err)
	config := &ssh.ServerConfig{PasswordCallback: func(meta ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if meta.User() != user || string(pw) != password {
			return nil, errors.New("invalid fixture credentials")
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	requireRedisOK(t, err)
	t.Cleanup(func() { listener.Close() })
	host := t.TempDir()
	t.Setenv("HOME", host)
	requireRedisOK(t, os.Mkdir(filepath.Join(host, ".ssh"), 0700))
	entry := knownhosts.Line([]string{knownhosts.Normalize(listener.Addr().String())}, signer.PublicKey())
	requireRedisOK(t, os.WriteFile(filepath.Join(host, ".ssh", "known_hosts"), []byte(entry+"\n"), 0600))
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			go serveRedisTestSSH(raw, config, backend, remoteHost, remotePort)
		}
	}()
	addr := listener.Addr().(*net.TCPAddr)
	return model.SSHConfig{Enabled: true, Host: addr.IP.String(), Port: addr.Port, User: user, Password: password, AuthType: "password"}
}

func serveRedisTestSSH(raw net.Conn, config *ssh.ServerConfig, backend, remoteHost string, remotePort int) {
	defer raw.Close()
	conn, channels, requests, err := ssh.NewServerConn(raw, config)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(requests)
	for incoming := range channels {
		var target struct {
			Host       string
			Port       uint32
			OriginHost string
			OriginPort uint32
		}
		if incoming.ChannelType() != "direct-tcpip" || ssh.Unmarshal(incoming.ExtraData(), &target) != nil ||
			target.Host != remoteHost || int(target.Port) != remotePort {
			_ = incoming.Reject(ssh.Prohibited, "unexpected test target")
			continue
		}
		outgoing, err := net.DialTimeout("tcp", backend, time.Second)
		if err != nil {
			_ = incoming.Reject(ssh.ConnectionFailed, "test backend unavailable")
			continue
		}
		channel, requests, err := incoming.Accept()
		if err != nil {
			outgoing.Close()
			continue
		}
		go ssh.DiscardRequests(requests)
		go func() {
			defer channel.Close()
			defer outgoing.Close()
			go func() {
				_, _ = io.Copy(outgoing, channel)
				_ = outgoing.(*net.TCPConn).CloseWrite()
			}()
			_, _ = io.Copy(channel, outgoing)
		}()
	}
}
