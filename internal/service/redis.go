package service

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"qingdb/internal/model"
)

type redisSession struct {
	ctx    context.Context
	cancel context.CancelFunc
	opts   redis.Options

	mu      sync.Mutex
	clients map[int]*redis.Client
}

func connectionTimeout(config model.ConnectionConfig) time.Duration {
	if config.Type == model.Redis {
		ms, err := strconv.ParseInt(strings.TrimSpace(config.Params["connectTimeout"]), 10, 64)
		if err == nil && ms > 0 && ms <= math.MaxInt64/int64(time.Millisecond) {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return connectTimeout
}

func redisDBIndex(schema string) (int, error) {
	schema = strings.TrimSpace(schema)
	if schema == "" {
		return 0, nil
	}
	index, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(schema), "db"), 10, 31)
	if err != nil {
		return 0, fmt.Errorf("invalid Redis database %q (expected dbN or N)", schema)
	}
	return int(index), nil
}

func (s *Service) redisOptions(ctx context.Context, id string, config model.ConnectionConfig) (redis.Options, error) {
	db, err := redisDBIndex(config.Database)
	if err != nil {
		return redis.Options{}, err
	}
	host := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(config.Host), "["), "]")
	port := config.Port
	if port == 0 {
		port = 6379
	}
	if host == "" || port < 1 || port > 65535 {
		return redis.Options{}, errors.New("invalid Redis host or port")
	}
	opts := redis.Options{
		Addr: net.JoinHostPort(host, strconv.Itoa(port)), DB: db,
		Username: config.User, Password: config.Password, DialTimeout: connectionTimeout(config),
		ContextTimeoutEnabled: true, MaxRetries: -1,
	}
	switch mode := strings.ToLower(strings.TrimSpace(config.Params["tls"])); mode {
	case "true", "skip-verify":
		opts.TLSConfig = &tls.Config{
			ServerName: host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: mode == "skip-verify",
		}
	}
	if config.SSH.Enabled {
		localHost, localPort, err := s.tunnels.EnsureTunnel(ctx, id, config.SSH, host, port)
		if err != nil {
			return redis.Options{}, err
		}
		loopback := net.JoinHostPort(localHost, strconv.Itoa(localPort))
		dialOpts := opts
		dial := redis.NewDialer(&dialOpts)
		opts.Dialer = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dial(ctx, network, loopback)
		}
	}
	return opts, nil
}

func (s *Service) openRedis(ctx context.Context, id string, config model.ConnectionConfig) (*redisSession, error) {
	opts, err := s.redisOptions(ctx, id, config)
	if err != nil {
		return nil, err
	}
	client := redis.NewClient(&opts)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, err
	}
	sessionCtx, cancel := context.WithCancel(s.ctx)
	return &redisSession{
		ctx: sessionCtx, cancel: cancel, opts: opts, clients: map[int]*redis.Client{opts.DB: client},
	}, nil
}

func (r *redisSession) client(index int) (*redis.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	if r.clients[index] == nil {
		opts := r.opts
		opts.DB = index
		r.clients[index] = redis.NewClient(&opts)
	}
	return r.clients[index], nil
}

func (r *redisSession) close() error {
	r.cancel()
	r.mu.Lock()
	defer r.mu.Unlock()
	var err error
	for _, client := range r.clients {
		err = errors.Join(err, client.Close())
	}
	clear(r.clients)
	return err
}

func (r *redisSession) serverVersion(ctx context.Context) string {
	client, err := r.client(r.opts.DB)
	if err != nil {
		return ""
	}
	info, err := client.Info(ctx, "server").Result()
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(info, "\n") {
		if version, ok := strings.CutPrefix(strings.TrimSpace(line), "redis_version:"); ok {
			return strings.TrimSpace(version)
		}
	}
	return ""
}

func redisOperationContext(parent context.Context, r *redisSession) (context.Context, func()) {
	if parent == nil {
		parent = r.ctx
	}
	ctx, cancel := context.WithTimeout(parent, queryTimeout)
	stop := context.AfterFunc(r.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func redisSchemas(parent context.Context, p *pool) ([]model.SchemaInfo, error) {
	ctx, done := redisOperationContext(parent, p.redis)
	defer done()
	client, err := p.redis.client(p.redis.opts.DB)
	if err != nil {
		return nil, err
	}
	count := 16
	if config, err := client.ConfigGet(ctx, "databases").Result(); err == nil {
		if n, err := strconv.Atoi(config["databases"]); err == nil {
			count = min(64, max(1, n))
		}
	}
	schemas := make([]model.SchemaInfo, count)
	for i := range schemas {
		schemas[i] = model.SchemaInfo{Name: "db" + strconv.Itoa(i), IsDefault: i == p.redis.opts.DB}
	}
	// INFO may also be disabled by ACL. Database names are still available.
	if info, err := client.Info(ctx, "keyspace").Result(); err == nil {
		for line := range strings.SplitSeq(info, "\n") {
			name, stats, ok := strings.Cut(strings.TrimSpace(line), ":")
			if !ok || !strings.HasPrefix(name, "db") {
				continue
			}
			index, err := redisDBIndex(name)
			if err != nil || index >= count {
				continue
			}
			for stat := range strings.SplitSeq(stats, ",") {
				if keys, ok := strings.CutPrefix(stat, "keys="); ok {
					schemas[index].KeyCount, _ = strconv.ParseInt(keys, 10, 64)
					break
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return schemas, nil
}

func (s *Service) redisPool(id string) (*pool, error) {
	p, err := s.connectedPool(id)
	if err == nil && p.redis == nil {
		return nil, errors.New("connection is not a Redis connection")
	}
	return p, err
}

func (r *redisSession) schemaIndex(schema string) (int, error) {
	if strings.TrimSpace(schema) == "" {
		return r.opts.DB, nil
	}
	return redisDBIndex(schema)
}

func withRedis[T any](parent context.Context, s *Service, id, schema string, fn func(context.Context, *redis.Client) (T, error)) (T, error) {
	var zero T
	p, err := s.redisPool(id)
	if err != nil {
		return zero, err
	}
	index, err := p.redis.schemaIndex(schema)
	if err != nil {
		return zero, credentialSafeError(err, p.config)
	}
	client, err := p.redis.client(index)
	if err != nil {
		return zero, err
	}
	ctx, done := redisOperationContext(parent, p.redis)
	defer done()
	value, err := fn(ctx, client)
	if err != nil {
		return value, credentialSafeError(err, p.config)
	}
	return value, nil
}

func redisTTLSeconds(ttl time.Duration) int64 {
	// go-redis preserves the Redis sentinel values as raw durations.
	if ttl < 0 {
		return int64(ttl)
	}
	return int64(ttl / time.Second)
}

func (s *Service) ListRedisKeys(ctx context.Context, req model.RedisKeyListRequest) (model.RedisKeyListResult, error) {
	return withRedis(ctx, s, req.ConnID, req.Schema, func(ctx context.Context, client *redis.Client) (model.RedisKeyListResult, error) {
		count := req.Count
		if count == 0 {
			count = 200
		}
		count = min(1000, max(1, count))
		pattern := req.Pattern
		if pattern == "" {
			pattern = "*"
		}
		filter := strings.ToLower(strings.TrimSpace(req.TypeFilter))
		if filter == "all" {
			filter = ""
		}
		result := model.RedisKeyListResult{Cursor: req.Cursor, Keys: []model.RedisKeyItem{}}
		seen := make(map[string]bool)
		useScanType := filter != ""
		for range 15 {
			var keys []string
			var next uint64
			var err error
			if useScanType {
				keys, next, err = client.ScanType(ctx, result.Cursor, pattern, count, filter).Result()
				// Redis before 6.0 accepts SCAN but rejects its TYPE option.
				if err != nil && strings.HasPrefix(err.Error(), "ERR syntax error") {
					useScanType = false
				}
			}
			if !useScanType {
				keys, next, err = client.Scan(ctx, result.Cursor, pattern, count).Result()
			}
			if err != nil {
				return model.RedisKeyListResult{}, err
			}
			items, err := scanKeyMetadata(ctx, client, keys, filter)
			if err != nil {
				return model.RedisKeyListResult{}, err
			}
			for _, item := range items {
				if !seen[item.Key] {
					result.Keys = append(result.Keys, item)
					seen[item.Key] = true
				}
			}
			// COUNT is a hint. Keep the complete batch so none of the keys
			// behind the returned server cursor are lost.
			result.Cursor = next
			if filter == "" || next == 0 || int64(len(result.Keys)) >= count {
				break
			}
		}
		result.HasMore = result.Cursor != 0
		total, err := client.DBSize(ctx).Result()
		result.TotalHint = total
		return result, err
	})
}

func scanKeyMetadata(ctx context.Context, client *redis.Client, keys []string, filter string) ([]model.RedisKeyItem, error) {
	pipe := client.Pipeline()
	types := make([]*redis.StatusCmd, len(keys))
	ttls := make([]*redis.DurationCmd, len(keys))
	for i, key := range keys {
		types[i] = pipe.Type(ctx, key)
		ttls[i] = pipe.TTL(ctx, key)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	items := make([]model.RedisKeyItem, 0, len(keys))
	for i, key := range keys {
		kind, ttl := types[i].Val(), redisTTLSeconds(ttls[i].Val())
		if kind != "none" && ttl != -2 && (filter == "" || kind == filter) {
			items = append(items, model.RedisKeyItem{Key: key, Type: kind, TTL: ttl})
		}
	}
	return items, nil
}

func redisKeyNotFound(key string) error {
	return fmt.Errorf("Redis key %q not found", key)
}

func (s *Service) GetRedisKey(ctx context.Context, connID, schema, key string) (model.RedisKeyDetail, error) {
	return withRedis(ctx, s, connID, schema, func(ctx context.Context, client *redis.Client) (model.RedisKeyDetail, error) {
		pipe := client.Pipeline()
		kind, ttl := pipe.Type(ctx, key), pipe.TTL(ctx, key)
		if _, err := pipe.Exec(ctx); err != nil {
			return model.RedisKeyDetail{}, err
		}
		detail := model.RedisKeyDetail{Key: key, Type: kind.Val(), TTL: redisTTLSeconds(ttl.Val())}
		if detail.Type == "none" || detail.TTL == -2 {
			return model.RedisKeyDetail{}, redisKeyNotFound(key)
		}
		if err := readRedisKeyValue(ctx, client, &detail); err != nil {
			return model.RedisKeyDetail{}, err
		}
		return detail, nil
	})
}

func readRedisKeyValue(ctx context.Context, client *redis.Client, detail *model.RedisKeyDetail) error {
	key := detail.Key
	if detail.Type == "string" {
		value, err := client.Get(ctx, key).Result()
		if errors.Is(err, redis.Nil) {
			return redisKeyNotFound(key)
		}
		detail.StringValue, detail.Length = value, int64(len(value))
		return err
	}
	pipe := client.Pipeline()
	var length *redis.IntCmd
	var populate func()
	switch detail.Type {
	case "hash":
		values := pipe.HGetAll(ctx, key)
		length = pipe.HLen(ctx, key)
		populate = func() {
			detail.HashEntries = make([]model.RedisHashEntry, 0, len(values.Val()))
			for field, value := range values.Val() {
				detail.HashEntries = append(detail.HashEntries, model.RedisHashEntry{Field: field, Value: value})
			}
			slices.SortFunc(detail.HashEntries, func(a, b model.RedisHashEntry) int {
				return strings.Compare(a.Field, b.Field)
			})
		}
	case "list":
		values := pipe.LRange(ctx, key, 0, 999)
		length = pipe.LLen(ctx, key)
		populate = func() { detail.ListItems = values.Val() }
	case "set":
		values := pipe.SMembers(ctx, key)
		length = pipe.SCard(ctx, key)
		populate = func() {
			detail.SetMembers = values.Val()
			slices.Sort(detail.SetMembers)
		}
	case "zset":
		values := pipe.ZRangeWithScores(ctx, key, 0, 999)
		length = pipe.ZCard(ctx, key)
		populate = func() {
			detail.ZSetMembers = make([]model.RedisZSetMember, 0, len(values.Val()))
			for _, item := range values.Val() {
				detail.ZSetMembers = append(detail.ZSetMembers, model.RedisZSetMember{Member: fmt.Sprint(item.Member), Score: item.Score})
			}
		}
	case "stream":
		values := pipe.XRangeN(ctx, key, "-", "+", 200)
		length = pipe.XLen(ctx, key)
		populate = func() {
			detail.StreamEntries = make([]model.RedisStreamEntry, 0, len(values.Val()))
			for _, message := range values.Val() {
				entry := model.RedisStreamEntry{ID: message.ID, Fields: make(map[string]string, len(message.Values))}
				for field, value := range message.Values {
					entry.Fields[field] = fmt.Sprint(value)
				}
				detail.StreamEntries = append(detail.StreamEntries, entry)
			}
		}
	default:
		return fmt.Errorf("unsupported Redis key type %q", detail.Type)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	detail.Length = length.Val()
	if detail.Length == 0 {
		exists, err := client.Exists(ctx, key).Result()
		if err != nil {
			return err
		}
		if exists == 0 {
			return redisKeyNotFound(key)
		}
	}
	populate()
	return nil
}

func validateRedisTTL(ttl int64) error {
	if ttl != -1 && (ttl <= 0 || ttl > math.MaxInt64/int64(time.Second)) {
		return errors.New("Redis TTL must be -1 (persistent) or a positive number of seconds within the supported range")
	}
	return nil
}

func validateRedisSave(req model.RedisSaveKeyRequest) error {
	if req.Key == "" {
		return errors.New("Redis key is required")
	}
	if err := validateRedisTTL(req.TTL); err != nil {
		return err
	}
	var size int
	switch req.Type {
	case "string":
		return nil
	case "hash":
		size = len(req.HashEntries)
	case "list":
		size = len(req.ListItems)
	case "set":
		size = len(req.SetMembers)
	case "zset":
		size = len(req.ZSetMembers)
		for _, member := range req.ZSetMembers {
			if math.IsNaN(member.Score) {
				return errors.New("Redis zset score cannot be NaN")
			}
		}
	default:
		return fmt.Errorf("unsupported Redis key type %q for saving", req.Type)
	}
	if size == 0 {
		return fmt.Errorf("Redis %s keys require at least one entry", req.Type)
	}
	return nil
}

func applyRedisTTL(ctx context.Context, cmd redis.Cmdable, key string, ttl int64) *redis.BoolCmd {
	if ttl == -1 {
		return cmd.Persist(ctx, key)
	}
	return cmd.Expire(ctx, key, time.Duration(ttl)*time.Second)
}

func writeRedisKey(ctx context.Context, pipe redis.Pipeliner, req model.RedisSaveKeyRequest, replace bool) error {
	key := req.Key
	if replace && req.Type != "string" {
		pipe.Del(ctx, key)
	}
	switch req.Type {
	case "string":
		pipe.Set(ctx, key, req.StringValue, 0)
	case "hash":
		fields := make([]string, 0, 2*len(req.HashEntries))
		for _, entry := range req.HashEntries {
			fields = append(fields, entry.Field, entry.Value)
		}
		pipe.HSet(ctx, key, fields)
	case "list":
		pipe.RPush(ctx, key, req.ListItems)
	case "set":
		pipe.SAdd(ctx, key, req.SetMembers)
	case "zset":
		members := make([]redis.Z, 0, len(req.ZSetMembers))
		for _, member := range req.ZSetMembers {
			members = append(members, redis.Z{Member: member.Member, Score: member.Score})
		}
		pipe.ZAdd(ctx, key, members...)
	}
	applyRedisTTL(ctx, pipe, key, req.TTL)
	_, err := pipe.Exec(ctx)
	return err
}

func (s *Service) SaveRedisKey(ctx context.Context, req model.RedisSaveKeyRequest) error {
	_, err := withRedis(ctx, s, req.ConnID, req.Schema, func(ctx context.Context, client *redis.Client) (struct{}, error) {
		if err := validateRedisSave(req); err != nil {
			return struct{}{}, err
		}
		if !req.CreateOnly {
			return struct{}{}, writeRedisKey(ctx, client.TxPipeline(), req, true)
		}
		// WATCH protects the EXISTS check from a concurrent creator up to EXEC.
		for range 5 {
			err := client.Watch(ctx, func(tx *redis.Tx) error {
				exists, err := tx.Exists(ctx, req.Key).Result()
				if err != nil {
					return err
				}
				if exists != 0 {
					return fmt.Errorf("key %q already exists", req.Key)
				}
				return writeRedisKey(ctx, tx.TxPipeline(), req, false)
			}, req.Key)
			if !errors.Is(err, redis.TxFailedErr) {
				return struct{}{}, err
			}
		}
		return struct{}{}, fmt.Errorf("key %q changed while saving; retry the operation", req.Key)
	})
	return err
}

func (s *Service) DeleteRedisKeys(ctx context.Context, connID, schema string, keys []string) (int64, error) {
	return withRedis(ctx, s, connID, schema, func(ctx context.Context, client *redis.Client) (int64, error) {
		if len(keys) == 0 {
			return 0, nil
		}
		return client.Del(ctx, keys...).Result()
	})
}

func (s *Service) RenameRedisKey(ctx context.Context, connID, schema, oldKey, newKey string) error {
	_, err := withRedis(ctx, s, connID, schema, func(ctx context.Context, client *redis.Client) (struct{}, error) {
		if newKey == "" {
			return struct{}{}, errors.New("new Redis key is required")
		}
		if oldKey == newKey {
			exists, err := client.Exists(ctx, oldKey).Result()
			if err != nil {
				return struct{}{}, err
			}
			if exists == 0 {
				return struct{}{}, redisKeyNotFound(oldKey)
			}
			return struct{}{}, fmt.Errorf("key %q already exists", newKey)
		}
		renamed, err := client.RenameNX(ctx, oldKey, newKey).Result()
		switch {
		case err != nil && (errors.Is(err, redis.Nil) || err.Error() == "ERR no such key"):
			return struct{}{}, redisKeyNotFound(oldKey)
		case err != nil:
			return struct{}{}, err
		case !renamed:
			return struct{}{}, fmt.Errorf("key %q already exists", newKey)
		default:
			return struct{}{}, nil
		}
	})
	return err
}

func (s *Service) SetRedisTTL(ctx context.Context, connID, schema, key string, ttlSeconds int64) error {
	_, err := withRedis(ctx, s, connID, schema, func(ctx context.Context, client *redis.Client) (struct{}, error) {
		if err := validateRedisTTL(ttlSeconds); err != nil {
			return struct{}{}, err
		}
		exists, err := client.Exists(ctx, key).Result()
		if err != nil {
			return struct{}{}, err
		}
		if exists == 0 {
			return struct{}{}, redisKeyNotFound(key)
		}
		changed, err := applyRedisTTL(ctx, client, key, ttlSeconds).Result()
		if err == nil && !changed && ttlSeconds > 0 {
			err = redisKeyNotFound(key)
		}
		return struct{}{}, err
	})
	return err
}

type redisCommand struct {
	line string
	args []any
}

func parseRedisArgs(line string) ([]any, error) {
	var args []any
	var arg strings.Builder
	var quote rune
	started, escaped := false, false
	for _, char := range line {
		switch {
		case escaped:
			if quote == '"' {
				switch char {
				case 'n':
					char = '\n'
				case 'r':
					char = '\r'
				case 't':
					char = '\t'
				}
			}
			arg.WriteRune(char)
			escaped = false
		case char == '\\' && quote != '\'':
			started, escaped = true, true
		case quote != 0:
			if char == quote {
				quote = 0
			} else {
				arg.WriteRune(char)
			}
		case char == '\'' || char == '"':
			started, quote = true, char
		case unicode.IsSpace(char):
			if started {
				args = append(args, arg.String())
				arg.Reset()
				started = false
			}
		default:
			started = true
			arg.WriteRune(char)
		}
	}
	if escaped {
		return nil, errors.New("trailing escape")
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if started {
		args = append(args, arg.String())
	}
	return args, nil
}

func parseRedisCommands(text string) ([]redisCommand, error) {
	var commands []redisCommand
	lineNumber := 0
	for line := range strings.SplitSeq(text, "\n") {
		lineNumber++
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
			continue
		}
		args, err := parseRedisArgs(line)
		if err != nil {
			return nil, fmt.Errorf("Redis command on line %d: %w", lineNumber, err)
		}
		if args[0] == "" {
			return nil, fmt.Errorf("Redis command on line %d is empty", lineNumber)
		}
		commands = append(commands, redisCommand{line: strings.TrimLeftFunc(line, unicode.IsSpace), args: args})
	}
	return commands, nil
}

func formatRedisReply(args []any, value any) (string, string) {
	switch v := value.(type) {
	case nil:
		return "null", "(nil)"
	case string:
		// go-redis Do decodes both RESP simple strings and bulk strings as Go strings.
		switch strings.ToUpper(args[0].(string)) {
		case "AUTH", "BGSAVE", "BGREWRITEAOF", "DISCARD", "FLUSHALL", "FLUSHDB", "HMSET",
			"LSET", "LTRIM", "MULTI", "MSET", "PSETEX", "QUIT", "RENAME", "RESTORE", "SAVE",
			"SELECT", "SETEX", "SWAPDB", "TYPE", "WATCH", "UNWATCH":
			return "status", v
		case "PING":
			if len(args) == 1 {
				return "status", v
			}
		case "SET":
			for _, option := range args[min(3, len(args)):] {
				if strings.EqualFold(option.(string), "GET") {
					return "string", v
				}
			}
			return "status", v
		}
		return "string", v
	case int64:
		return "integer", strconv.FormatInt(v, 10)
	case bool:
		return "boolean", strconv.FormatBool(v)
	case float64:
		return "double", strconv.FormatFloat(v, 'g', -1, 64)
	default:
		kind := reflect.TypeOf(value).Kind()
		if kind == reflect.Map || kind == reflect.Slice || kind == reflect.Array {
			resultType := "array"
			if kind == reflect.Map {
				resultType = "map"
			}
			if data, err := json.MarshalIndent(redisJSONValue(value), "", "  "); err == nil {
				return resultType, string(data)
			}
			return resultType, fmt.Sprint(value)
		}
		return "string", fmt.Sprint(value)
	}
}

func redisJSONValue(value any) any {
	switch value := value.(type) {
	case []any:
		items := make([]any, len(value))
		for i, item := range value {
			items[i] = redisJSONValue(item)
		}
		return items
	case map[any]any:
		fields := make(map[string]any, len(value))
		for key, item := range value {
			fields[fmt.Sprint(key)] = redisJSONValue(item)
		}
		return fields
	case error:
		return value.Error()
	case float64:
		if math.IsInf(value, 0) || math.IsNaN(value) {
			return strconv.FormatFloat(value, 'g', -1, 64)
		}
	}
	return value
}

func (s *Service) ExecuteRedisCommand(parent context.Context, connID, schema, commandText string) ([]model.RedisCommandResult, error) {
	p, err := s.redisPool(connID)
	if err != nil {
		return nil, err
	}
	index, err := p.redis.schemaIndex(schema)
	if err != nil {
		return nil, credentialSafeError(err, p.config)
	}
	commands, err := parseRedisCommands(commandText)
	if err != nil {
		return nil, err
	}
	results := make([]model.RedisCommandResult, 0, len(commands))
	if len(commands) == 0 {
		return results, nil
	}
	ctx, done := redisOperationContext(parent, p.redis)
	defer done()

	// Commands such as SELECT and MULTI change connection-local state. Keep
	// each console batch on its own client, separate from cached CRUD clients.
	opts := p.redis.opts
	opts.DB, opts.PoolSize, opts.MaxActiveConns = index, 1, 1
	client := redis.NewClient(&opts)
	closeClient := sync.OnceFunc(func() { _ = client.Close() })
	defer closeClient()
	stopClose := context.AfterFunc(ctx, closeClient)
	defer stopClose()

	start := time.Now()
	history := model.HistoryItem{
		ID: uuid.NewString(), ConnID: connID, ConnName: p.config.Name, DBType: model.Redis,
		SQL: commandText, Status: "success", ExecutedAt: start.UTC().Format(time.RFC3339Nano),
	}
	for _, command := range commands {
		commandStart := time.Now()
		value, err := client.Do(ctx, command.args...).Result()
		result := model.RedisCommandResult{Command: command.line, DurationMs: time.Since(commandStart).Milliseconds()}
		if err == nil || errors.Is(err, redis.Nil) {
			result.Type, result.Output = formatRedisReply(command.args, value)
		} else {
			result.Type, result.Error = "error", queryError(ctx, err, p.config)
			history.Status, history.Error = "error", result.Error
		}
		results = append(results, result)
		if ctx.Err() != nil {
			history.Status = "cancelled"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				history.Status = "timeout"
			}
			history.Error = ctx.Err().Error()
			break
		}
	}
	history.DurationMs = time.Since(start).Milliseconds()
	if err := s.store.AppendHistory(history); err != nil {
		return results, credentialSafeError(fmt.Errorf("save Redis command history: %w", err), p.config)
	}
	return results, nil
}
