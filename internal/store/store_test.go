package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"qingdb/internal/model"
)

func TestConnectionCredentials(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	original := model.ConnectionConfig{
		Name: "测试连接", Type: model.MySQL, Host: "localhost", User: "tester",
		Password: "original-db-password",
		SSH: model.SSHConfig{
			Enabled: true, Password: "original-ssh-password", Passphrase: "original-ssh-passphrase",
		},
	}
	saved, err := st.SaveConnection(model.ConnectionDTO{ConnectionConfig: original})
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID == "" {
		t.Fatal("saved connection has no ID")
	}
	assertRedacted := func(dto model.ConnectionDTO) {
		t.Helper()
		if !dto.HasPassword || !dto.HasSSHPassword || !dto.HasSSHPassphrase ||
			dto.Password != "" || dto.SSH.Password != "" || dto.SSH.Passphrase != "" {
			t.Fatal("connection DTO did not redact all stored credentials")
		}
	}
	assertRedacted(saved)

	path := filepath.Join(dir, "connections.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("connections.json permissions = %04o, want 0600", info.Mode().Perm())
	}
	checkDisk := func(cleartext ...string) {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range cleartext {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatal("found a plaintext credential in connections.json")
			}
		}
		var configs []model.ConnectionConfig
		if err := json.Unmarshal(raw, &configs); err != nil {
			t.Fatal(err)
		}
		if len(configs) == 0 {
			t.Fatal("no connections persisted")
		}
		for _, c := range configs {
			for _, field := range []string{c.Password, c.SSH.Password, c.SSH.Passphrase} {
				if !strings.HasPrefix(field, "enc:v1:") || len(field) == len("enc:v1:") {
					t.Fatal("expected each credential to contain enc:v1 ciphertext")
				}
			}
		}
	}
	checkDisk(original.Password, original.SSH.Password, original.SSH.Passphrase)

	st, err = NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	checkCredentials := func(c model.ConnectionConfig, password string) {
		t.Helper()
		if c.Password != password || c.SSH.Password != original.SSH.Password || c.SSH.Passphrase != original.SSH.Passphrase {
			t.Fatal("decrypted credentials differ from saved values")
		}
	}
	get := func(id string) model.ConnectionConfig {
		t.Helper()
		c, err := st.GetConnection(id)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	checkCredentials(get(saved.ID), original.Password)

	saved.Name = "已编辑"
	saved.KeepPassword, saved.KeepSSHPassword, saved.KeepSSHPassphrase = true, true, true
	resolved, err := st.ResolveConnection(saved)
	if err != nil {
		t.Fatal(err)
	}
	checkCredentials(resolved, original.Password)
	if resolved.Name != saved.Name {
		t.Fatal("resolving retained credentials discarded a draft edit")
	}
	if _, err := st.SaveConnection(saved); err != nil {
		t.Fatal(err)
	}
	edited := get(saved.ID)
	checkCredentials(edited, original.Password)
	if edited.Name != saved.Name || !edited.CreatedAt.Equal(saved.CreatedAt) {
		t.Fatal("connection edit did not retain identity or save the new name")
	}

	saved.KeepPassword, saved.Password = false, "new"
	if _, err := st.SaveConnection(saved); err != nil {
		t.Fatal(err)
	}
	checkCredentials(get(saved.ID), "new")

	duplicate, err := st.DuplicateConnection(saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate.ID == "" || duplicate.ID == saved.ID || duplicate.Name != saved.Name+" (copy)" {
		t.Fatalf("unexpected duplicate ID/name: %q, %q", duplicate.ID, duplicate.Name)
	}
	assertRedacted(duplicate)
	checkCredentials(get(duplicate.ID), "new")
	checkDisk(original.Password, original.SSH.Password, original.SSH.Passphrase, `"new"`)

	if err := st.DeleteConnection(saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetConnection(saved.ID); !errors.Is(err, ErrConnectionNotFound) {
		t.Fatalf("GetConnection after delete: %v, want ErrConnectionNotFound", err)
	}
	list, err := st.ListConnections()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != duplicate.ID {
		t.Fatalf("expected only the duplicate, got %d connections", len(list))
	}
	assertRedacted(list[0])
}

func TestHistoryKeepsNewest500AndClears(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 505 {
		if err := st.AppendHistory(model.HistoryItem{SQL: "SELECT " + strconv.Itoa(i)}); err != nil {
			t.Fatalf("append history item %d: %v", i, err)
		}
	}
	items, err := st.ListHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 500 {
		t.Fatalf("history length = %d, want 500", len(items))
	}
	for i, item := range items {
		if want := "SELECT " + strconv.Itoa(504-i); item.SQL != want || item.ID == "" || item.ExecutedAt == "" {
			t.Fatalf("history item %d = %+v, want %q with ID and timestamp", i, item, want)
		}
	}
	if err := st.ClearHistory(); err != nil {
		t.Fatal(err)
	}
	st, err = NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	items, err = st.ListHistory()
	if err != nil || len(items) != 0 {
		t.Fatalf("history after clearing and reopening: %d items, err = %v", len(items), err)
	}
}
