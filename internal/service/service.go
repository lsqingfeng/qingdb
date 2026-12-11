package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"qingdb/internal/driver"
	"qingdb/internal/model"
	"qingdb/internal/store"
	"qingdb/internal/tunnel"
)

const (
	connectTimeout  = 10 * time.Second
	queryTimeout    = 60 * time.Second
	defaultMaxRows  = 1000
	defaultPageSize = 100
)

type Service struct {
	store   *store.Store
	tunnels *tunnel.Manager
	ctx     context.Context
	stop    context.CancelFunc

	lifecycle chan struct{}
	mu        sync.RWMutex
	pools     map[string]*pool
	queries   map[string]runningQuery
}

type pool struct {
	db      *sql.DB
	dialect driver.Dialect
	config  model.ConnectionConfig
	redis   *redisSession
}

func (p *pool) close() error {
	if p.redis != nil {
		return p.redis.close()
	}
	return p.db.Close()
}

type runningQuery struct {
	connID string
	cancel context.CancelFunc
}

func NewService(st *store.Store) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		store: st, tunnels: tunnel.NewManager(), ctx: ctx, stop: cancel,
		lifecycle: make(chan struct{}, 1), pools: make(map[string]*pool), queries: make(map[string]runningQuery),
	}
}

func (s *Service) Connect(id string) error {
	return s.ConnectContext(s.ctx, id)
}

func (s *Service) ConnectContext(parent context.Context, id string) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	select {
	case s.lifecycle <- struct{}{}:
		defer func() { <-s.lifecycle }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.IsConnected(id) {
		return nil
	}
	config, err := s.store.GetConnection(id)
	if err != nil {
		return err
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, connectionTimeout(config))
	defer cancelDial()
	p, err := s.open(dialCtx, id, config)
	if err != nil {
		return err
	}
	if err := dialCtx.Err(); err != nil {
		_ = p.close()
		s.tunnels.CloseTunnel(id)
		return err
	}
	s.mu.Lock()
	s.pools[id] = p
	s.mu.Unlock()
	return nil
}

func (s *Service) open(ctx context.Context, tunnelID string, config model.ConnectionConfig) (*pool, error) {
	if config.Type == model.Redis {
		session, err := s.openRedis(ctx, tunnelID, config)
		if err != nil {
			s.tunnels.CloseTunnel(tunnelID)
			return nil, credentialSafeError(err, config)
		}
		return &pool{config: config, redis: session}, nil
	}
	d, err := driver.GetDialect(config.Type)
	if err != nil {
		return nil, err
	}
	target := config
	if config.Type != model.SQLite && config.SSH.Enabled {
		port := config.Port
		if port == 0 {
			port = d.DefaultPort()
		}
		host := strings.TrimSuffix(strings.TrimPrefix(config.Host, "["), "]")
		if host == "" || port < 1 || port > 65535 {
			return nil, errors.New("invalid database host or port")
		}
		target.Host, target.Port, err = s.tunnels.EnsureTunnel(ctx, tunnelID, config.SSH, host, port)
		if err != nil {
			return nil, err
		}
	}
	db, err := d.Open(target)
	if err != nil {
		s.tunnels.CloseTunnel(tunnelID)
		return nil, credentialSafeError(err, config)
	}
	if config.Type == model.SQLite {
		// In-memory databases, temp tables and ATTACH are connection-local.
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
	} else {
		db.SetMaxOpenConns(5)
		db.SetMaxIdleConns(2)
		db.SetConnMaxIdleTime(5 * time.Minute)
	}
	var probe int
	if err := db.QueryRowContext(ctx, d.PingSQL()).Scan(&probe); err != nil {
		_ = db.Close()
		s.tunnels.CloseTunnel(tunnelID)
		return nil, credentialSafeError(err, config)
	}
	return &pool{db: db, dialect: d, config: config}, nil
}

func credentialSafeError(err error, c model.ConnectionConfig) error {
	message := err.Error()
	for _, secret := range []string{c.Password, c.SSH.Password, c.SSH.Passphrase} {
		if secret != "" && strings.Contains(message, secret) {
			message = strings.ReplaceAll(message, secret, "[redacted]")
		}
	}
	if message == err.Error() {
		return err
	}
	return errors.New(message)
}

func (s *Service) TestConnection(config model.ConnectionConfig) model.TestConnectionResult {
	start := time.Now()
	result := model.TestConnectionResult{}
	ctx, cancel := context.WithTimeout(s.ctx, connectionTimeout(config))
	defer cancel()
	id := "test:" + uuid.NewString()
	defer s.tunnels.CloseTunnel(id)
	p, err := s.open(ctx, id, config)
	if err != nil {
		result.LatencyMs = time.Since(start).Milliseconds()
		result.Message = err.Error()
		return result
	}
	defer p.close()
	result.LatencyMs = time.Since(start).Milliseconds()
	result.Success = true
	result.Message = "Connection successful"
	if p.redis != nil {
		result.ServerVersion = p.redis.serverVersion(ctx)
		if result.ServerVersion == "" {
			result.Message = "Connection successful; server version unavailable"
		}
		result.LatencyMs = time.Since(start).Milliseconds()
		return result
	}
	if err := p.db.QueryRowContext(ctx, p.dialect.VersionSQL()).Scan(&result.ServerVersion); err != nil {
		result.Message = "Connection successful; server version unavailable"
	}
	return result
}

func (s *Service) Disconnect(id string) error {
	s.lifecycle <- struct{}{}
	defer func() { <-s.lifecycle }()

	s.mu.Lock()
	p := s.pools[id]
	delete(s.pools, id)
	for _, query := range s.queries {
		if query.connID == id {
			query.cancel()
		}
	}
	s.mu.Unlock()

	s.tunnels.CloseTunnel(id)
	if p == nil {
		return nil
	}
	return p.close()
}

func (s *Service) IsConnected(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.pools[id] != nil
}

func (s *Service) ListConnectedIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]string, 0, len(s.pools))
	for id := range s.pools {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (s *Service) Close() error {
	s.stop()
	s.lifecycle <- struct{}{}
	defer func() { <-s.lifecycle }()

	s.mu.Lock()
	pools := s.pools
	s.pools = make(map[string]*pool)
	s.mu.Unlock()

	s.tunnels.CloseAll()
	var err error
	for _, p := range pools {
		err = errors.Join(err, p.close())
	}
	return err
}

func (s *Service) poolFor(id string) (*pool, error) {
	p, err := s.connectedPool(id)
	if err == nil && p.redis != nil {
		return nil, errors.New("SQL operations are unavailable for Redis connections")
	}
	return p, err
}

func (s *Service) connectedPool(id string) (*pool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.pools[id]
	if p == nil {
		return nil, fmt.Errorf("connection %q is not connected", id)
	}
	return p, nil
}

func withConnection[T any](s *Service, id string, fn func(context.Context, *pool, *sql.Conn) (T, error)) (T, error) {
	return withConnectionContext(s.ctx, s, id, fn)
}

func withConnectionContext[T any](parent context.Context, s *Service, id string, fn func(context.Context, *pool, *sql.Conn) (T, error)) (T, error) {
	var zero T
	p, err := s.poolFor(id)
	if err != nil {
		return zero, err
	}
	ctx, cancel := context.WithTimeout(parent, queryTimeout)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	conn, err := p.db.Conn(ctx)
	if err != nil {
		return zero, err
	}
	defer conn.Close()
	return fn(ctx, p, conn)
}

func schemaName(ctx context.Context, d driver.Dialect, db driver.Queryer, name string) (string, error) {
	if name != "" {
		return name, nil
	}
	var current sql.NullString
	if err := db.QueryRowContext(ctx, d.DefaultSchemaSQL()).Scan(&current); err != nil {
		return "", err
	}
	if current.String == "" {
		return "", errors.New("select a schema first")
	}
	return current.String, nil
}
