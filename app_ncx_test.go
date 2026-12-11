package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"qingdb/internal/model"
	"qingdb/internal/ncx"
	"qingdb/internal/service"
	"qingdb/internal/store"
)

func TestImportNavicatNCXDisconnectsOverwrittenSession(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp()
	app.store, app.service = st, service.NewService(st)
	close(app.ready)
	t.Cleanup(func() { _ = app.service.Close() })
	input := model.ConnectionConfig{Name: "demo-sqlite", Type: model.SQLite, FilePath: filepath.Join(dir, "old-demo.db")}
	saved, err := app.SaveConnection(model.ConnectionDTO{ConnectionConfig: input})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Connect(saved.ID); err != nil {
		t.Fatal(err)
	}
	if !app.IsConnected(saved.ID) {
		t.Fatal("expected an open SQLite session before import")
	}
	input.FilePath = filepath.Join(dir, "new-demo.db")
	data, err := ncx.ExportNCX([]model.ConnectionConfig{input}, false)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "demo.ncx")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := app.ImportNavicatNCX(path, []string{input.Name}, "overwrite")
	if err != nil || result.Overwritten != 1 || !slices.Equal(result.OverwrittenIDs, []string{saved.ID}) {
		t.Fatalf("overwrite result: %+v, %v", result, err)
	}
	if app.IsConnected(saved.ID) {
		t.Fatal("overwritten SQLite session was left connected")
	}
	got, err := st.GetConnection(saved.ID)
	if err != nil || got.FilePath != input.FilePath {
		t.Fatalf("saved connection: %+v, %v", got, err)
	}
}

func TestWriteNCXFileReplacesTargetWithPrivatePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo.ncx")
	if err := os.WriteFile(path, []byte("demo old data"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	data, err := ncx.ExportNCX([]model.ConnectionConfig{{Name: "demo-sqlite", Type: model.SQLite}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeNCXFile(path, data); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("file did not contain the new export: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0600 {
			t.Fatalf("NCX permissions = %o, want 600", mode)
		}
	}
}
