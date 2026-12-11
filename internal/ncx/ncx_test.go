package ncx

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"qingdb/internal/model"
	"qingdb/internal/store"
)

func encrypted(t *testing.T, plain string) string {
	t.Helper()
	value, err := EncryptPassword(plain)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestNavicatPassword(t *testing.T) {
	const known = "A2A6BAB0BD0F30478FCD62B34D4B4A0B"
	if got := encrypted(t, "demo-db-secret"); got != known {
		t.Fatalf("AES-CBC vector = %s, want %s", got, known)
	}
	for _, plain := range []string{"", "a", "0123456789abcdef", "虚构密码-多块测试"} {
		value := encrypted(t, plain)
		if value != strings.ToUpper(value) || (plain == "") != (value == "") {
			t.Fatalf("unexpected ciphertext format: %q", value)
		}
		got, err := DecryptPassword(strings.ToLower(value))
		if err != nil || got != plain {
			t.Fatalf("round trip = %q, %v, want %q", got, err, plain)
		}
	}

	block, err := aes.NewCipher([]byte(navicatKey))
	if err != nil {
		t.Fatal(err)
	}
	for name, suffix := range map[string][]byte{
		"zero padding": {0}, "large padding": {17}, "inconsistent padding": {3, 2},
	} {
		t.Run(name, func(t *testing.T) {
			data := make([]byte, aes.BlockSize)
			copy(data[len(data)-len(suffix):], suffix)
			cipher.NewCBCEncrypter(block, []byte(navicatIV)).CryptBlocks(data, data)
			if got, err := DecryptPassword(hex.EncodeToString(data)); got != "" || err == nil {
				t.Fatalf("invalid padding returned %q, %v", got, err)
			}
		})
	}
	for _, malformed := range []string{"not-hex", "a", "00", known[:len(known)-2]} {
		if got, err := DecryptPassword(malformed); got != "" || err == nil {
			t.Fatalf("invalid hex or block length returned %q, %v", got, err)
		}
	}
}

func ncxFixture(version, entries string) []byte {
	return []byte(xmlHeader + "<Connections Ver=\"" + version + "\">" + entries + "</Connections>")
}

const xmlHeader = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n"

func TestParseNCXVersions(t *testing.T) {
	for _, version := range []string{"1.5", "1.1"} {
		t.Run(version, func(t *testing.T) {
			data := ncxFixture(version, fmt.Sprintf(`
  <Connection ConnectionName="demo-mysql" ConnType="MariaDB" Host="127.0.0.1" Port="-1" UserName="demo_user" Database="demo_db"
      Password="%s" SSL="TrUe" SSH="1" SSH_Host="jump.example.internal" SSH_Port="bad" SSH_UserName="demo_ssh" SSH_Password="%s"/>
  <Connection ConnType="PGSQL" Host="db.example.internal" Port="5544" Password="broken-hex" SSL="1"
      SSH="TRUE" SSH_AuthenMethod="PUBLICKEY" SSH_PrivateKey="/demo/keys/id_demo" SSH_Passphrase="%s"
      SSH_Password="invalid-ssh-hex" ConnectionTimeoutMS="2200"/>
  <Connection ConnType="sqlite3" DatabaseFileName="/demo/example.db" Database="ignored.db"/>
  <Connection ConnType="SQLITE" Database="/demo/fallback.db"/>
  <Connection ConnectionName="demo-dm" ConnType="DM8" Port="0" UseConnectionTimeout="TRUE" ConnectionTimeoutSeconds="9"/>
  <Connection ConnectionName="demo-dm-alt" ConnType="DAMENG" ConnectionTimeoutMS="1500" ConnectionTimeoutSeconds="5"/>
  <Connection ConnectionName="demo-tidb" ConnType="TIDB" Port="none" SSL="1" SSH="false" SSH_Password="ignored"/>
  <Connection ConnectionName="demo-pg" ConnType="POSTGRESQL" ConnectionTimeoutSeconds="4" ConnectionTimeoutMS="1"
      SSH="1" SSH_AuthenMethod="key" SSH_Passphrase="broken-ssh-passphrase"/>
  <Connection ConnectionName="demo-mongo" ConnType="mongodb" Password="ignored-unsupported"/>
  <Connection ConnType="MONGODB"/>
  <Connection ConnType="Redis" Host="redis.example.internal" UserName="demo_acl" Password="%s" Database="db3"
      SSL="true" ConnectionTimeoutMS="1800" SentinelMasterName="demo-master" SentinelUsername="demo-sentinel"/>
  <Connection/>
`, encrypted(t, "demo-db-secret"), encrypted(t, "demo-ssh-secret"), encrypted(t, "demo-key-secret"), encrypted(t, "demo-redis-secret")))
			parsed, err := ParseNCX(data)
			if err != nil {
				t.Fatal(err)
			}
			mysql, pg := parsed.entries[0].config, parsed.entries[1].config
			if mysql.Type != model.MySQL || mysql.Port != 3306 || mysql.Host != "127.0.0.1" ||
				mysql.User != "demo_user" || mysql.Database != "demo_db" || mysql.Password != "demo-db-secret" ||
				mysql.Params["tls"] != "skip-verify" {
				t.Fatalf("MySQL mapping: %+v", mysql)
			}
			if mysql.SSH != (model.SSHConfig{
				Enabled: true, Host: "jump.example.internal", Port: 22, User: "demo_ssh", AuthType: "password", Password: "demo-ssh-secret",
			}) {
				t.Fatalf("SSH password mapping: %+v", mysql.SSH)
			}
			if pg.Name != "db.example.internal" || pg.Type != model.Postgres || pg.Port != 5544 || pg.Password != "" ||
				pg.Params["sslmode"] != "require" || pg.Params["connect_timeout"] != "3" ||
				pg.SSH.AuthType != "key" || pg.SSH.PrivateKeyPath != "/demo/keys/id_demo" ||
				pg.SSH.Password != "" || pg.SSH.Passphrase != "demo-key-secret" {
				t.Fatalf("PostgreSQL/SSH key mapping: %+v", pg)
			}
			sqlite, fallback := parsed.entries[2].config, parsed.entries[3].config
			if sqlite.Name != "/demo/example.db" || sqlite.Type != model.SQLite || sqlite.Port != 0 ||
				sqlite.FilePath != "/demo/example.db" || sqlite.Password != "" ||
				fallback.Name != "未命名连接" || fallback.FilePath != "/demo/fallback.db" {
				t.Fatalf("SQLite mapping: %+v, %+v", sqlite, fallback)
			}
			dm, dmAlt, tidb, pgAlt := parsed.entries[4].config, parsed.entries[5].config, parsed.entries[6].config, parsed.entries[7].config
			if dm.Type != model.DM || dm.Port != 5236 || dm.Params["connectTimeout"] != "9000" ||
				dmAlt.Params["connectTimeout"] != "1500" || tidb.Type != model.TiDB || tidb.Port != 4000 ||
				tidb.Params["tls"] != "skip-verify" || tidb.SSH.Enabled ||
				pgAlt.Port != 5432 || pgAlt.Params["connect_timeout"] != "4" || pgAlt.SSH.AuthType != "key" ||
				pgAlt.SSH.Passphrase != "" {
				t.Fatalf("DM, TiDB or timeout mapping: %+v, %+v, %+v, %+v", dm, dmAlt, tidb, pgAlt)
			}
			redis := parsed.entries[10].config
			if redis.Type != model.Redis || redis.Port != 6379 || redis.Host != "redis.example.internal" ||
				redis.User != "demo_acl" || redis.Password != "demo-redis-secret" || redis.Database != "db3" ||
				!reflect.DeepEqual(redis.Params, map[string]string{
					"tls": "true", "connectTimeout": "1800", "sentinelMaster": "demo-master", "sentinelUser": "demo-sentinel",
				}) {
				t.Fatalf("Redis mapping: %+v", redis)
			}
			preview := parsed.Preview("/demo/fictional.ncx", []model.ConnectionDTO{{ConnectionConfig: model.ConnectionConfig{Name: mysql.Name}}})
			if preview.Version != version || preview.FilePath != "/demo/fictional.ncx" || preview.Canceled ||
				preview.TotalCount != 12 || preview.ImportableCount != 9 || preview.SkippedCount != 3 ||
				!reflect.DeepEqual(preview.SkippedByType, map[string]int{"MONGODB": 2, "UNKNOWN": 1}) ||
				!preview.Items[0].Conflict || !preview.Items[0].HasPassword || !preview.Items[0].SSHEnabled ||
				!preview.Items[0].SSL || preview.Items[1].HasPassword || !preview.Items[1].Supported ||
				preview.Items[8].Supported || preview.Items[8].SkipReason == "" {
				t.Fatalf("unexpected preview: %+v", preview)
			}
			if !slices.Equal(preview.Warnings, []string{
				"连接 db.example.internal 的密码解密失败，已置空",
				"连接 db.example.internal 的SSH 密码解密失败，已置空",
				"连接 demo-pg 的SSH 私钥口令解密失败，已置空",
			}) {
				t.Fatalf("unexpected warnings: %v", preview.Warnings)
			}
			data, err = json.Marshal(preview)
			if err != nil {
				t.Fatal(err)
			}
			for _, value := range []string{"demo-db-secret", "demo-ssh-secret", "demo-key-secret", "demo-redis-secret", "broken-hex", "password", "passphrase"} {
				if bytes.Contains(data, []byte(value)) {
					t.Fatalf("preview exposed credential data or field %q", value)
				}
			}
		})
	}
}

func TestParseNCXDocumentValidation(t *testing.T) {
	for _, data := range []string{
		"", "<Wrong Ver=\"1.5\"/>", "<Connections/>", "<Connections Ver=\"2.0\"/>",
		"<Connections Ver=\"1.5\"><Connection></Connections>",
		"text<Connections Ver=\"1.5\"/>", "<Connections Ver=\"1.5\"/>trailing",
		"<Connections Ver=\"1.5\"/><Connections Ver=\"1.5\"/>",
	} {
		if _, err := ParseNCX([]byte(data)); err == nil {
			t.Errorf("accepted invalid document %q", data)
		}
	}
	data := append([]byte{0xef, 0xbb, 0xbf}, ncxFixture("1.1", "")...)
	parsed, err := ParseNCX(append(data, []byte("\n<!-- end -->")...))
	if err != nil || parsed.Version != "1.1" || len(parsed.entries) != 0 {
		t.Fatalf("empty document with BOM: %+v, %v", parsed, err)
	}
}

func TestImportConflictModes(t *testing.T) {
	for _, mode := range []string{"", "skip", "rename", "overwrite"} {
		t.Run("mode="+mode, func(t *testing.T) {
			dir := t.TempDir()
			st, err := store.NewStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			original, err := st.SaveConnection(model.ConnectionDTO{ConnectionConfig: model.ConnectionConfig{
				Name: "demo-mysql", Type: model.MySQL, Host: "db-old.example.internal", Password: "demo-old-secret",
			}})
			if err != nil {
				t.Fatal(err)
			}
			_, err = st.SaveConnection(model.ConnectionDTO{ConnectionConfig: model.ConnectionConfig{Name: "demo-mysql (1)", Type: model.MySQL}})
			if err != nil {
				t.Fatal(err)
			}
			data := ncxFixture("1.5", fmt.Sprintf(`
  <Connection ConnType="MYSQL" ConnectionName="demo-mysql" Host="db-first.example.internal" Password="broken"/>
  <Connection ConnType="MYSQL" ConnectionName="demo-mysql" Host="db-next.example.internal" Password="%s" SSH="true"
      SSH_AuthenMethod="KEY" SSH_Password="%s" SSH_Passphrase="%s"/>
  <Connection ConnType="SQLITE" ConnectionName="demo-selected" DatabaseFileName="/demo/selected.db"/>
  <Connection ConnType="DM" ConnectionName="demo-unselected"/>
  <Connection ConnType="ORACLE" ConnectionName="demo-unsupported"/>`,
				encrypted(t, "demo-db-secret"), encrypted(t, "demo-ssh-secret"), encrypted(t, "demo-key-secret")))
			result, err := ImportFromBytes(st, data, []string{"demo-mysql", "demo-selected", "demo-unsupported"}, mode)
			if err != nil {
				t.Fatal(err)
			}
			entries, err := st.ListConnections()
			if err != nil {
				t.Fatal(err)
			}
			ids := connectionsByName(entries)
			if ids["demo-selected"] == "" || ids["demo-unselected"] != "" || ids["demo-unsupported"] != "" {
				t.Fatalf("selection not respected: %+v", ids)
			}
			credentialID := ""
			wantNames := []string{"demo-selected"}
			switch mode {
			case "rename":
				wantNames = []string{"demo-mysql (2)", "demo-mysql (3)", "demo-selected"}
				if result.Imported != 3 || result.Overwritten != 0 || result.Skipped != 1 || len(result.Warnings) != 1 ||
					ids["demo-mysql (2)"] == "" || len(entries) != 5 {
					t.Fatalf("rename: %+v, saved: %v", result, ids)
				}
				credentialID = ids["demo-mysql (3)"]
			case "overwrite":
				wantNames = []string{"demo-mysql", "demo-mysql", "demo-selected"}
				if result.Imported != 1 || result.Overwritten != 2 || result.Skipped != 1 || len(result.Warnings) != 1 ||
					!slices.Equal(result.OverwrittenIDs, []string{original.ID}) || len(entries) != 3 {
					t.Fatalf("overwrite: %+v, saved: %v", result, ids)
				}
				credentialID = original.ID
			default:
				if result.Imported != 1 || result.Overwritten != 0 || result.Skipped != 3 || len(result.Warnings) != 0 || len(entries) != 3 {
					t.Fatalf("skip: %+v, saved: %v", result, ids)
				}
			}
			if !slices.Equal(result.ImportedNames, wantNames) || ids[original.Name] != original.ID {
				t.Fatalf("unexpected imported names or changed ID: %+v, %v", result, ids)
			}
			if mode != "overwrite" {
				got, err := st.GetConnection(original.ID)
				if err != nil || got.Password != "demo-old-secret" || got.Host != "db-old.example.internal" {
					t.Fatalf("original connection changed: %+v, %v", got, err)
				}
			}
			if credentialID != "" {
				reopened, err := store.NewStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				got, err := reopened.GetConnection(credentialID)
				if err != nil || got.Password != "demo-db-secret" || got.SSH.Password != "demo-ssh-secret" ||
					got.SSH.Passphrase != "demo-key-secret" || got.Host != "db-next.example.internal" {
					t.Fatalf("credential recovery: %+v, %v", got, err)
				}
			}
			disk, err := os.ReadFile(filepath.Join(dir, "connections.json"))
			if err != nil {
				t.Fatal(err)
			}
			wantEncrypted := 1
			if mode == "overwrite" {
				wantEncrypted = 3
			} else if mode == "rename" {
				wantEncrypted = 4
			}
			if bytes.Count(disk, []byte("enc:v1:")) != wantEncrypted || bytes.Contains(disk, []byte("-secret")) {
				t.Fatal("incorrect credential encryption in connections.json")
			}
		})
	}
}

func TestImportSelectionAndModeValidation(t *testing.T) {
	st, err := store.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := ncxFixture("1.1", `<Connection ConnType="SQLITE" ConnectionName="demo-db"/>`)
	for _, names := range [][]string{nil, {}, {"demo-missing"}} {
		result, err := ImportFromBytes(st, data, names, "rename")
		if err != nil || result.Imported != 0 || result.Overwritten != 0 || len(result.ImportedNames) != 0 {
			t.Fatalf("unexpected result for %v: %+v, %v", names, result, err)
		}
	}
	if _, err := ImportFromBytes(st, data, nil, "invalid"); err == nil {
		t.Fatal("invalid conflict mode accepted")
	}
	saved, err := st.ListConnections()
	if err != nil || len(saved) != 0 {
		t.Fatalf("unexpected saved connections: %+v, %v", saved, err)
	}
}

func TestExportNCXRoundTrip(t *testing.T) {
	conns := []model.ConnectionConfig{
		{Name: `demo-mysql & "demo"`, Type: model.MySQL, Host: "127.0.0.1", Port: 3306, User: "demo_user", Password: "demo-db-secret",
			Database: "demo_db", Params: map[string]string{"tls": "skip-verify"},
			SSH: model.SSHConfig{Enabled: true, Host: "jump.example.internal", Port: 2222, User: "demo_ssh", AuthType: "password", Password: "demo-ssh-secret"}},
		{Name: "demo-tidb", Type: model.TiDB, Port: 4000, Params: map[string]string{"tls": "skip-verify"}},
		{Name: "demo-postgres", Type: model.Postgres, Port: 5432, Params: map[string]string{"sslmode": "require", "connect_timeout": "2"},
			SSH: model.SSHConfig{Enabled: true, Host: "jump.example.internal", Port: 22, AuthType: "key", PrivateKeyPath: "/demo/key", Passphrase: "demo-key-secret"}},
		{Name: "demo-sqlite", Type: model.SQLite, FilePath: "/demo/虚构.db"},
		{Name: "demo-dm", Type: model.DM, Port: 5236, Params: map[string]string{"connectTimeout": "7500"}},
		{Name: "demo-redis", Type: model.Redis, Host: "redis.example.internal", Port: 6379, User: "demo_acl",
			Password: "demo-redis-secret", Database: "db3", Params: map[string]string{
				"tls": "true", "connectTimeout": "1800", "sentinelMaster": "demo-master", "sentinelUser": "demo-sentinel",
			}},
	}
	for _, include := range []bool{false, true} {
		t.Run(fmt.Sprintf("passwords=%t", include), func(t *testing.T) {
			data, err := ExportNCX(conns, include)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(data, []byte(xmlHeader+"<Connections Ver=\"1.5\">\n  <Connection")) ||
				bytes.Contains(data, []byte("-secret")) {
				t.Fatal("invalid formatted XML or plaintext credentials in export")
			}
			for _, attr := range []string{` Password="`, ` SSH_Password="`, ` SSH_Passphrase="`} {
				if bytes.Contains(data, []byte(attr)) != include {
					t.Errorf("unexpected presence of %s", attr)
				}
			}
			parsed, err := ParseNCX(data)
			if err != nil || len(parsed.entries) != len(conns) {
				t.Fatalf("round trip parse: %+v, %v", parsed, err)
			}
			for i, entry := range parsed.entries {
				want := conns[i]
				if !include {
					want.Password, want.SSH.Password, want.SSH.Passphrase = "", "", ""
				}
				if len(entry.warnings) != 0 || !reflect.DeepEqual(entry.config, want) {
					t.Errorf("entry %d: %+v, want %+v", i, entry.config, want)
				}
			}
		})
	}
}
