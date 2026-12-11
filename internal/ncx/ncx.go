package ncx

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"qingdb/internal/model"
	"qingdb/internal/store"
)

const (
	navicatKey = "libcckeylibcckey"
	navicatIV  = "libcciv libcciv "
)

type ncxDocument struct {
	XMLName     xml.Name        `xml:"Connections"`
	Version     string          `xml:"Ver,attr"`
	Connections []ncxConnection `xml:"Connection"`
}

type ncxConnection struct {
	Name           string `xml:"ConnectionName,attr"`
	Type           string `xml:"ConnType,attr"`
	Host           string `xml:"Host,attr"`
	Port           string `xml:"Port,attr"`
	User           string `xml:"UserName,attr"`
	Password       string `xml:"Password,attr,omitempty"`
	Database       string `xml:"Database,attr"`
	FilePath       string `xml:"DatabaseFileName,attr,omitempty"`
	SSL            string `xml:"SSL,attr"`
	SSH            string `xml:"SSH,attr"`
	SSHHost        string `xml:"SSH_Host,attr,omitempty"`
	SSHPort        string `xml:"SSH_Port,attr,omitempty"`
	SSHUser        string `xml:"SSH_UserName,attr,omitempty"`
	SSHAuth        string `xml:"SSH_AuthenMethod,attr,omitempty"`
	SSHKeyPath     string `xml:"SSH_PrivateKey,attr,omitempty"`
	SSHPassword    string `xml:"SSH_Password,attr,omitempty"`
	SSHPassphrase  string `xml:"SSH_Passphrase,attr,omitempty"`
	UseTimeout     string `xml:"UseConnectionTimeout,attr,omitempty"`
	TimeoutSeconds string `xml:"ConnectionTimeoutSeconds,attr,omitempty"`
	TimeoutMS      string `xml:"ConnectionTimeoutMS,attr,omitempty"`
	SentinelMaster string `xml:"SentinelMasterName,attr,omitempty"`
	SentinelUser   string `xml:"SentinelUsername,attr,omitempty"`
}

type PreviewItem struct {
	Name        string       `json:"name"`
	NavicatType string       `json:"navicatType"`
	DBType      model.DBType `json:"dbType"`
	Host        string       `json:"host"`
	Port        int          `json:"port"`
	User        string       `json:"user"`
	Database    string       `json:"database"`
	FilePath    string       `json:"filePath"`
	HasPassword bool         `json:"hasPassword"`
	SSHEnabled  bool         `json:"sshEnabled"`
	SSL         bool         `json:"ssl"`
	Conflict    bool         `json:"conflict"`
	Supported   bool         `json:"supported"`
	SkipReason  string       `json:"skipReason"`
}

type PreviewResult struct {
	Canceled        bool           `json:"canceled"`
	FilePath        string         `json:"filePath"`
	Version         string         `json:"version"`
	TotalCount      int            `json:"totalCount"`
	ImportableCount int            `json:"importableCount"`
	SkippedCount    int            `json:"skippedCount"`
	SkippedByType   map[string]int `json:"skippedByType"`
	Warnings        []string       `json:"warnings"`
	Items           []PreviewItem  `json:"items"`
}

type ImportResult struct {
	Imported       int      `json:"imported"`
	Overwritten    int      `json:"overwritten"`
	Skipped        int      `json:"skipped"`
	Warnings       []string `json:"warnings"`
	ImportedNames  []string `json:"importedNames"`
	OverwrittenIDs []string `json:"overwrittenIDs"`
}

type ParsedNCX struct {
	Version string
	entries []parsedConnection
}

type parsedConnection struct {
	config      model.ConnectionConfig
	navicatType string
	ssl         bool
	warnings    []string
}

func EncryptPassword(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	block, err := aes.NewCipher([]byte(navicatKey))
	if err != nil {
		return "", err
	}
	padding := aes.BlockSize - len(plain)%aes.BlockSize
	data := make([]byte, len(plain)+padding)
	copy(data, plain)
	for i := len(plain); i < len(data); i++ {
		data[i] = byte(padding)
	}
	cipher.NewCBCEncrypter(block, []byte(navicatIV)).CryptBlocks(data, data)
	return strings.ToUpper(hex.EncodeToString(data)), nil
}

func DecryptPassword(cipherHex string) (string, error) {
	if cipherHex == "" {
		return "", nil
	}
	data, err := hex.DecodeString(cipherHex)
	if err != nil {
		return "", errors.New("密码密文不是有效的 Hex")
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return "", errors.New("密码密文长度无效")
	}
	block, err := aes.NewCipher([]byte(navicatKey))
	if err != nil {
		return "", err
	}
	cipher.NewCBCDecrypter(block, []byte(navicatIV)).CryptBlocks(data, data)
	padding := int(data[len(data)-1])
	if padding < 1 || padding > aes.BlockSize {
		return "", errors.New("密码填充无效")
	}
	for _, value := range data[len(data)-padding:] {
		if int(value) != padding {
			return "", errors.New("密码填充无效")
		}
	}
	return string(data[:len(data)-padding]), nil
}

func ParseNCX(data []byte) (ParsedNCX, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var document ncxDocument
	root, err := documentStart(decoder)
	if err != nil || root.Name.Local != "Connections" {
		return ParsedNCX{}, errors.New("NCX 文件缺少有效的 Connections 根元素")
	}
	if err := decoder.DecodeElement(&document, &root); err != nil {
		line, _ := decoder.InputPos()
		return ParsedNCX{}, fmt.Errorf("NCX 文件的 XML 无效（第 %d 行）", line)
	}
	if _, err := documentStart(decoder); err != io.EOF {
		return ParsedNCX{}, errors.New("NCX 文件在 Connections 根元素后包含无效内容")
	}
	if document.Version != "1.5" && document.Version != "1.1" {
		return ParsedNCX{}, errors.New("NCX 文件需要使用 1.5 或 1.1 版本")
	}
	parsed := ParsedNCX{Version: document.Version, entries: make([]parsedConnection, 0, len(document.Connections))}
	for _, raw := range document.Connections {
		parsed.entries = append(parsed.entries, raw.parse())
	}
	return parsed, nil
}

func documentStart(decoder *xml.Decoder) (xml.StartElement, error) {
	for {
		token, err := decoder.Token()
		if err != nil {
			return xml.StartElement{}, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			return token, nil
		case xml.Comment, xml.ProcInst:
			continue
		case xml.CharData:
			if len(bytes.TrimSpace(token)) == 0 {
				continue
			}
		}
		return xml.StartElement{}, errors.New("invalid NCX document content")
	}
}

func (raw ncxConnection) parse() parsedConnection {
	kind := strings.ToUpper(strings.TrimSpace(raw.Type))
	if kind == "" {
		kind = "UNKNOWN"
	}
	name := raw.Name
	if strings.TrimSpace(name) == "" {
		name = strings.TrimSpace(raw.Host)
	}
	if name == "" {
		name = strings.TrimSpace(raw.FilePath)
	}
	if name == "" {
		name = "未命名连接"
	}
	dbType, defaultPort := databaseType(kind)
	entry := parsedConnection{
		navicatType: kind, ssl: enabled(raw.SSL),
		config: model.ConnectionConfig{
			Name: name, Type: dbType, Host: raw.Host, Port: port(raw.Port, defaultPort),
			User: raw.User, Database: raw.Database,
		},
	}
	config := &entry.config
	if dbType == model.SQLite {
		config.FilePath = raw.FilePath
		if config.FilePath == "" {
			config.FilePath = raw.Database
		}
	}
	config.SSH.Enabled = enabled(raw.SSH)
	if dbType == "" {
		return entry
	}
	config.Password = entry.decrypt(raw.Password, "密码")
	if config.SSH.Enabled {
		config.SSH = model.SSHConfig{
			Enabled: true, Host: raw.SSHHost, Port: port(raw.SSHPort, 22), User: raw.SSHUser,
			AuthType: "password", PrivateKeyPath: raw.SSHKeyPath,
			Password:   entry.decrypt(raw.SSHPassword, "SSH 密码"),
			Passphrase: entry.decrypt(raw.SSHPassphrase, "SSH 私钥口令"),
		}
		switch strings.ToUpper(strings.TrimSpace(raw.SSHAuth)) {
		case "PUBLICKEY", "KEY":
			config.SSH.AuthType = "key"
		}
	}
	entry.setParams(raw)
	return entry
}

func (entry *parsedConnection) decrypt(encrypted, field string) string {
	plain, err := DecryptPassword(encrypted)
	if err != nil {
		entry.warnings = append(entry.warnings, fmt.Sprintf("连接 %s 的%s解密失败，已置空", entry.config.Name, field))
	}
	return plain
}

func (entry *parsedConnection) setParams(raw ncxConnection) {
	params := make(map[string]string)
	seconds, milliseconds := positiveInt(raw.TimeoutSeconds), positiveInt(raw.TimeoutMS)
	// A positive timeout is sufficient even when UseConnectionTimeout is absent.
	// Without a positive duration, the driver supplies its usual default.
	switch entry.config.Type {
	case model.DM:
		if milliseconds == 0 && seconds <= math.MaxInt64/1000 {
			milliseconds = seconds * 1000
		}
		if milliseconds > 0 {
			params["connectTimeout"] = strconv.FormatInt(milliseconds, 10)
		}
	case model.Postgres:
		if entry.ssl {
			params["sslmode"] = "require"
		}
		if seconds == 0 && milliseconds > 0 {
			seconds = 1 + (milliseconds-1)/1000
		}
		if seconds > 0 {
			params["connect_timeout"] = strconv.FormatInt(seconds, 10)
		}
	case model.MySQL, model.TiDB:
		if entry.ssl {
			params["tls"] = "skip-verify"
		}
	case model.Redis:
		if entry.ssl {
			params["tls"] = "true"
		}
		if milliseconds > 0 {
			params["connectTimeout"] = strconv.FormatInt(milliseconds, 10)
		}
		if raw.SentinelMaster != "" {
			params["sentinelMaster"] = raw.SentinelMaster
		}
		if raw.SentinelUser != "" {
			params["sentinelUser"] = raw.SentinelUser
		}
	}
	if len(params) > 0 {
		entry.config.Params = params
	}
}

func enabled(value string) bool {
	value = strings.TrimSpace(value)
	return value == "1" || strings.EqualFold(value, "true")
}

func positiveInt(value string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func port(value string, fallback int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && n > 0 {
		return n
	}
	return fallback
}

func databaseType(kind string) (model.DBType, int) {
	switch kind {
	case "MYSQL", "MARIADB":
		return model.MySQL, 3306
	case "TIDB":
		return model.TiDB, 4000
	case "POSTGRESQL", "PGSQL":
		return model.Postgres, 5432
	case "SQLITE", "SQLITE3":
		return model.SQLite, 0
	case "DM", "DAMENG", "DM8":
		return model.DM, 5236
	case "REDIS":
		return model.Redis, 6379
	default:
		return "", 0
	}
}

func (parsed ParsedNCX) Preview(filePath string, existing []model.ConnectionDTO) PreviewResult {
	result := PreviewResult{
		FilePath: filePath, Version: parsed.Version, TotalCount: len(parsed.entries),
		SkippedByType: make(map[string]int), Warnings: []string{}, Items: make([]PreviewItem, 0, len(parsed.entries)),
	}
	saved := connectionsByName(existing)
	for _, entry := range parsed.entries {
		config := entry.config
		item := PreviewItem{
			Name: config.Name, NavicatType: entry.navicatType, DBType: config.Type,
			Host: config.Host, Port: config.Port, User: config.User,
			Database: config.Database, FilePath: config.FilePath, HasPassword: config.Password != "",
			SSHEnabled: config.SSH.Enabled, SSL: entry.ssl, Supported: config.Type != "",
		}
		if item.Supported {
			_, item.Conflict = saved[item.Name]
			result.ImportableCount++
		} else {
			item.SkipReason = "暂不支持此数据库类型"
			result.SkippedCount++
			result.SkippedByType[entry.navicatType]++
		}
		result.Warnings = append(result.Warnings, entry.warnings...)
		result.Items = append(result.Items, item)
	}
	return result
}

func connectionsByName(conns []model.ConnectionDTO) map[string]string {
	ids := make(map[string]string, len(conns))
	for _, conn := range conns {
		if _, exists := ids[conn.Name]; !exists {
			ids[conn.Name] = conn.ID
		}
	}
	return ids
}

// ImportFromBytes imports only the named entries. An empty selection imports nothing.
func ImportFromBytes(st *store.Store, data []byte, selectedNames []string, conflictMode string) (ImportResult, error) {
	result := ImportResult{Warnings: []string{}, ImportedNames: []string{}, OverwrittenIDs: []string{}}
	switch conflictMode {
	case "":
		conflictMode = "skip"
	case "skip", "rename", "overwrite":
	default:
		return result, errors.New("无效的 NCX 同名连接处理策略")
	}
	if len(selectedNames) == 0 {
		return result, nil
	}
	parsed, err := ParseNCX(data)
	if err != nil {
		return result, err
	}
	existing, err := st.ListConnections()
	if err != nil {
		return result, err
	}
	ids := connectionsByName(existing)
	selected := make(map[string]bool, len(selectedNames))
	for _, name := range selectedNames {
		selected[name] = true
	}
	overwritten := make(map[string]bool)
	for _, entry := range parsed.entries {
		config := entry.config
		if config.Type == "" {
			result.Skipped++
			continue
		}
		if !selected[config.Name] {
			continue
		}
		if id, exists := ids[config.Name]; exists {
			switch conflictMode {
			case "skip":
				result.Skipped++
				continue
			case "overwrite":
				config.ID = id
			case "rename":
				config.Name = availableName(config.Name, ids)
			}
		}
		saved, err := st.SaveConnection(model.ConnectionDTO{ConnectionConfig: config})
		if err != nil {
			return result, fmt.Errorf("保存连接 %s 失败: %w", config.Name, err)
		}
		ids[saved.Name] = saved.ID
		result.ImportedNames = append(result.ImportedNames, saved.Name)
		result.Warnings = append(result.Warnings, entry.warnings...)
		if config.ID == "" {
			result.Imported++
		} else {
			result.Overwritten++
			if !overwritten[saved.ID] {
				overwritten[saved.ID] = true
				result.OverwrittenIDs = append(result.OverwrittenIDs, saved.ID)
			}
		}
	}
	return result, nil
}

func availableName(name string, ids map[string]string) string {
	for i := 1; ; i++ {
		candidate := fmt.Sprintf("%s (%d)", name, i)
		if _, exists := ids[candidate]; !exists {
			return candidate
		}
	}
}

func ExportNCX(conns []model.ConnectionConfig, includePasswords bool) ([]byte, error) {
	document := ncxDocument{Version: "1.5", Connections: make([]ncxConnection, 0, len(conns))}
	for _, config := range conns {
		raw, err := encodeConnection(config, includePasswords)
		if err != nil {
			return nil, err
		}
		document.Connections = append(document.Connections, raw)
	}
	data, err := xml.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, err
	}
	return []byte(xml.Header + string(data) + "\n"), nil
}

func encodeConnection(config model.ConnectionConfig, includePasswords bool) (ncxConnection, error) {
	raw := ncxConnection{
		Name: config.Name, Host: config.Host, Port: strconv.Itoa(config.Port), User: config.User,
		Database: config.Database, SSH: strconv.FormatBool(config.SSH.Enabled),
	}
	ssl := false
	switch config.Type {
	case model.MySQL, model.TiDB:
		raw.Type = strings.ToUpper(string(config.Type))
		tls := strings.ToLower(config.Params["tls"])
		ssl = tls != "" && tls != "false" && tls != "0"
	case model.Postgres:
		raw.Type = "POSTGRESQL"
		switch strings.ToLower(config.Params["sslmode"]) {
		case "require", "verify-ca", "verify-full":
			ssl = true
		}
		raw.TimeoutSeconds = config.Params["connect_timeout"]
	case model.SQLite:
		raw.Type, raw.FilePath = "SQLITE", config.FilePath
	case model.DM:
		raw.Type, raw.TimeoutMS = "DM", config.Params["connectTimeout"]
	case model.Redis:
		raw.Type, raw.TimeoutMS = "REDIS", config.Params["connectTimeout"]
		raw.SentinelMaster, raw.SentinelUser = config.Params["sentinelMaster"], config.Params["sentinelUser"]
		switch strings.ToLower(strings.TrimSpace(config.Params["tls"])) {
		case "true", "skip-verify":
			ssl = true
		}
	default:
		return ncxConnection{}, fmt.Errorf("连接 %s 的数据库类型不支持 NCX 导出", config.Name)
	}
	raw.SSL = strconv.FormatBool(ssl)
	if positiveInt(raw.TimeoutSeconds) > 0 || positiveInt(raw.TimeoutMS) > 0 {
		raw.UseTimeout = "true"
	}
	if config.SSH.Enabled {
		raw.SSHHost, raw.SSHUser, raw.SSHKeyPath = config.SSH.Host, config.SSH.User, config.SSH.PrivateKeyPath
		raw.SSHPort = strconv.Itoa(config.SSH.Port)
		raw.SSHAuth = "PASSWORD"
		if config.SSH.AuthType == "key" {
			raw.SSHAuth = "PUBLICKEY"
		}
	}
	if includePasswords {
		var err error
		for _, field := range []struct {
			plain string
			attr  *string
		}{
			{config.Password, &raw.Password},
			{config.SSH.Password, &raw.SSHPassword},
			{config.SSH.Passphrase, &raw.SSHPassphrase},
		} {
			*field.attr, err = EncryptPassword(field.plain)
			if err != nil {
				return ncxConnection{}, err
			}
		}
	}
	return raw, nil
}
