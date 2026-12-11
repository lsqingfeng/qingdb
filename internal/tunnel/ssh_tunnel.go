package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"qingdb/internal/model"
)

const dialTimeout = 8 * time.Second

type Manager struct {
	mu      sync.Mutex
	tunnels map[string]*forwarder
	hostKey ssh.HostKeyCallback
}

func NewManager() *Manager {
	return &Manager{tunnels: make(map[string]*forwarder)}
}

// EnsureTunnel returns the loopback endpoint for this connection profile.
func (m *Manager) EnsureTunnel(ctx context.Context, id string, config model.SSHConfig, remoteHost string, remotePort int) (string, int, error) {
	if !config.Enabled {
		return remoteHost, remotePort, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	remote := net.JoinHostPort(remoteHost, strconv.Itoa(remotePort))
	if f := m.tunnels[id]; f != nil {
		if f.remote == remote && f.config == config && !f.closed() {
			return localEndpoint(f)
		}
		f.close()
		delete(m.tunnels, id)
	}
	f, err := start(ctx, config, remote, m.hostKey)
	if err != nil {
		return "", 0, err
	}
	if m.tunnels == nil {
		m.tunnels = make(map[string]*forwarder)
	}
	m.tunnels[id] = f
	return localEndpoint(f)
}

func localEndpoint(f *forwarder) (string, int, error) {
	return "127.0.0.1", f.listener.Addr().(*net.TCPAddr).Port, nil
}

func (m *Manager) CloseTunnel(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f := m.tunnels[id]; f != nil {
		f.close()
		delete(m.tunnels, id)
	}
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.tunnels {
		f.close()
	}
	clear(m.tunnels)
}

type forwarder struct {
	config   model.SSHConfig
	remote   string
	client   *ssh.Client
	listener net.Listener
	done     chan struct{}
	once     sync.Once

	mu     sync.Mutex
	locals map[net.Conn]struct{}
}

func start(ctx context.Context, config model.SSHConfig, remote string, hostKey ssh.HostKeyCallback) (*forwarder, error) {
	auth, err := authMethod(config)
	if err != nil {
		return nil, err
	}
	if hostKey == nil {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		hostKey, err = knownhosts.New(filepath.Join(home, ".ssh", "known_hosts"))
		if err != nil {
			return nil, fmt.Errorf("read SSH known_hosts: %w", err)
		}
	}
	port := config.Port
	if port == 0 {
		port = 22
	}
	if config.Host == "" || config.User == "" || port < 1 || port > 65535 {
		return nil, errors.New("invalid SSH endpoint or username")
	}
	address := net.JoinHostPort(strings.TrimSuffix(strings.TrimPrefix(config.Host, "["), "]"), strconv.Itoa(port))
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var dialer net.Dialer
	raw, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("dial SSH server: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	conn, channels, requests, err := ssh.NewClientConn(raw, address, &ssh.ClientConfig{
		User: config.User, Auth: []ssh.AuthMethod{auth}, HostKeyCallback: hostKey,
	})
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("SSH handshake: %w", err)
	}
	client := ssh.NewClient(conn, channels, requests)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	f := &forwarder{
		config: config, remote: remote, client: client, listener: listener,
		done: make(chan struct{}), locals: make(map[net.Conn]struct{}),
	}
	go f.accept()
	go func() {
		_ = client.Wait()
		f.close()
	}()
	return f, nil
}

func authMethod(config model.SSHConfig) (ssh.AuthMethod, error) {
	switch config.AuthType {
	case "password":
		return ssh.Password(config.Password), nil
	case "key":
		path := config.PrivateKeyPath
		if relative, ok := strings.CutPrefix(path, "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			path = filepath.Join(home, relative)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read SSH private key: %w", err)
		}
		var signer ssh.Signer
		if config.Passphrase == "" {
			signer, err = ssh.ParsePrivateKey(data)
		} else {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(config.Passphrase))
		}
		if err != nil {
			return nil, fmt.Errorf("parse SSH private key: %w", err)
		}
		return ssh.PublicKeys(signer), nil
	default:
		return nil, errors.New("SSH authType must be password or key")
	}
}

func (f *forwarder) closed() bool {
	select {
	case <-f.done:
		return true
	default:
		return false
	}
}

func (f *forwarder) close() {
	f.once.Do(func() {
		close(f.done)
		_ = f.listener.Close()
		_ = f.client.Close()
		f.mu.Lock()
		defer f.mu.Unlock()
		for local := range f.locals {
			_ = local.Close()
		}
	})
}

func (f *forwarder) accept() {
	defer f.close()
	for {
		local, err := f.listener.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		if f.closed() {
			f.mu.Unlock()
			_ = local.Close()
			return
		}
		f.locals[local] = struct{}{}
		f.mu.Unlock()
		go f.forward(local)
	}
}

func (f *forwarder) forward(local net.Conn) {
	defer func() {
		_ = local.Close()
		f.mu.Lock()
		delete(f.locals, local)
		f.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	remote, err := f.client.DialContext(ctx, "tcp", f.remote)
	cancel()
	if err != nil {
		return
	}
	defer remote.Close()

	done := make(chan struct{})
	go func() {
		relay(remote, local)
		close(done)
	}()
	relay(local, remote)
	<-done
}

func relay(dst, src net.Conn) {
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = src.Close()
		return
	}
	if half, ok := dst.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
}
