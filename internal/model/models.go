package model

import "time"

type DBType string

const (
	DM       DBType = "dm"
	MySQL    DBType = "mysql"
	TiDB     DBType = "tidb"
	Postgres DBType = "postgres"
	SQLite   DBType = "sqlite"
	Redis    DBType = "redis"

	DBTypeRedis = Redis
)

type EnvTag string

const (
	EnvNone EnvTag = ""
	EnvDev  EnvTag = "dev"
	EnvTest EnvTag = "test"
	EnvProd EnvTag = "prod"
)

type SSHConfig struct {
	Enabled        bool   `json:"enabled"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	User           string `json:"user"`
	AuthType       string `json:"authType"`
	Password       string `json:"password"`
	PrivateKeyPath string `json:"privateKeyPath"`
	Passphrase     string `json:"passphrase"`
}

type ConnectionConfig struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Type      DBType            `json:"type"`
	Env       EnvTag            `json:"env"`
	Host      string            `json:"host"`
	Port      int               `json:"port"`
	User      string            `json:"user"`
	Password  string            `json:"password"`
	Database  string            `json:"database"`
	Schema    string            `json:"schema"`
	FilePath  string            `json:"filePath"`
	Params    map[string]string `json:"params"`
	SSH       SSHConfig         `json:"ssh"`
	CreatedAt time.Time         `json:"createdAt"`
	UpdatedAt time.Time         `json:"updatedAt"`
}

type ConnectionDTO struct {
	ConnectionConfig
	HasPassword       bool `json:"hasPassword"`
	HasSSHPassword    bool `json:"hasSSHPassword"`
	HasSSHPassphrase  bool `json:"hasSSHPassphrase"`
	KeepPassword      bool `json:"keepPassword"`
	KeepSSHPassword   bool `json:"keepSSHPassword"`
	KeepSSHPassphrase bool `json:"keepSSHPassphrase"`
}

func (c ConnectionConfig) DTO() ConnectionDTO {
	dto := ConnectionDTO{
		ConnectionConfig: c,
		HasPassword:      c.Password != "",
		HasSSHPassword:   c.SSH.Password != "",
		HasSSHPassphrase: c.SSH.Passphrase != "",
	}
	dto.Password = ""
	dto.SSH.Password = ""
	dto.SSH.Passphrase = ""
	return dto
}

type TestConnectionResult struct {
	Success       bool   `json:"success"`
	Message       string `json:"message"`
	LatencyMs     int64  `json:"latencyMs"`
	ServerVersion string `json:"serverVersion"`
}

type SchemaInfo struct {
	Name      string `json:"name"`
	IsDefault bool   `json:"isDefault"`
	KeyCount  int64  `json:"keyCount,omitempty"`
}

type RedisKeyItem struct {
	Key  string `json:"key"`
	Type string `json:"type"`
	TTL  int64  `json:"ttl"`
}

type RedisKeyListRequest struct {
	ConnID     string `json:"connId"`
	Schema     string `json:"schema"`
	Pattern    string `json:"pattern"`
	TypeFilter string `json:"typeFilter"`
	Cursor     uint64 `json:"cursor"`
	Count      int64  `json:"count"`
}

type RedisKeyListResult struct {
	Cursor    uint64         `json:"cursor"`
	HasMore   bool           `json:"hasMore"`
	Keys      []RedisKeyItem `json:"keys"`
	TotalHint int64          `json:"totalHint"`
}

type RedisHashEntry struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

type RedisZSetMember struct {
	Member string  `json:"member"`
	Score  float64 `json:"score"`
}

type RedisStreamEntry struct {
	ID     string            `json:"id"`
	Fields map[string]string `json:"fields"`
}

type RedisKeyDetail struct {
	Key           string             `json:"key"`
	Type          string             `json:"type"`
	TTL           int64              `json:"ttl"`
	Length        int64              `json:"length"`
	StringValue   string             `json:"stringValue"`
	HashEntries   []RedisHashEntry   `json:"hashEntries"`
	ListItems     []string           `json:"listItems"`
	SetMembers    []string           `json:"setMembers"`
	ZSetMembers   []RedisZSetMember  `json:"zsetMembers"`
	StreamEntries []RedisStreamEntry `json:"streamEntries"`
}

type RedisSaveKeyRequest struct {
	ConnID      string            `json:"connId"`
	Schema      string            `json:"schema"`
	Key         string            `json:"key"`
	Type        string            `json:"type"`
	TTL         int64             `json:"ttl"`
	CreateOnly  bool              `json:"createOnly"`
	StringValue string            `json:"stringValue"`
	HashEntries []RedisHashEntry  `json:"hashEntries"`
	ListItems   []string          `json:"listItems"`
	SetMembers  []string          `json:"setMembers"`
	ZSetMembers []RedisZSetMember `json:"zsetMembers"`
}

type RedisCommandResult struct {
	Command    string `json:"command"`
	Type       string `json:"type"`
	Output     string `json:"output"`
	DurationMs int64  `json:"durationMs"`
	Error      string `json:"error"`
}

type TableItem struct {
	Schema  string `json:"schema"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Comment string `json:"comment"`
	RowsEst int64  `json:"rowsEst"`
}

type ColumnInfo struct {
	Name         string `json:"name"`
	DataType     string `json:"dataType"`
	Nullable     bool   `json:"nullable"`
	DefaultVal   string `json:"defaultVal"`
	IsPrimaryKey bool   `json:"isPrimaryKey"`
	Comment      string `json:"comment"`
	Ordinal      int    `json:"ordinal"`
}

type IndexInfo struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique"`
	Type    string   `json:"type"`
}

type TableMeta struct {
	Schema  string       `json:"schema"`
	Table   string       `json:"table"`
	Columns []ColumnInfo `json:"columns"`
	Indexes []IndexInfo  `json:"indexes"`
	DDL     string       `json:"ddl"`
}

type QueryResult struct {
	QueryID      string   `json:"queryId"`
	Columns      []string `json:"columns"`
	ColumnTypes  []string `json:"columnTypes"`
	Rows         [][]any  `json:"rows"`
	RowCount     int      `json:"rowCount"`
	AffectedRows int64    `json:"affectedRows"`
	DurationMs   int64    `json:"durationMs"`
	Truncated    bool     `json:"truncated"`
	IsSelect     bool     `json:"isSelect"`
	Message      string   `json:"message"`
	Error        string   `json:"error"`
}

type FilterCondition struct {
	Enabled  bool   `json:"enabled"`
	Column   string `json:"column"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
	Value2   string `json:"value2,omitempty"`
	Logic    string `json:"logic"`
}

type SortRule struct {
	Column string `json:"column"`
	Dir    string `json:"dir"`
}

type TableDataRequest struct {
	ConnID      string            `json:"connId"`
	Schema      string            `json:"schema"`
	Table       string            `json:"table"`
	Page        int               `json:"page"`
	PageSize    int               `json:"pageSize"`
	SortColumn  string            `json:"sortColumn"`
	SortDir     string            `json:"sortDir"`
	WhereClause string            `json:"whereClause"`
	Filters     []FilterCondition `json:"filters,omitempty"`
	Sorts       []SortRule        `json:"sorts,omitempty"`
}

type TableDataResult struct {
	QueryResult
	TotalRows  int64                  `json:"totalRows"`
	Page       int                    `json:"page"`
	PageSize   int                    `json:"pageSize"`
	QuerySQL   string                 `json:"querySql,omitempty"`
	ColumnInfo []ColumnInfo           `json:"columnInfo"`
	RowKeys    []map[string]CellValue `json:"rowKeys"`
}

type CellValue struct {
	IsNull bool `json:"isNull"`
	Value  any  `json:"value"`
}

type RowInsert struct {
	Values map[string]CellValue `json:"values"`
}

type RowUpdate struct {
	Keys    map[string]CellValue `json:"keys"`
	Changes map[string]CellValue `json:"changes"`
}

type RowDelete struct {
	Keys map[string]CellValue `json:"keys"`
}

type TableChangeBatch struct {
	Inserts []RowInsert `json:"inserts"`
	Updates []RowUpdate `json:"updates"`
	Deletes []RowDelete `json:"deletes"`
}

type TableChangeResult struct {
	Inserted    int      `json:"inserted"`
	Updated     int      `json:"updated"`
	Deleted     int      `json:"deleted"`
	DurationMs  int64    `json:"durationMs"`
	Summary     string   `json:"summary"`
	ExecutedSQL []string `json:"executedSql,omitempty"`
}

type HistoryItem struct {
	ID         string `json:"id"`
	ConnID     string `json:"connId"`
	ConnName   string `json:"connName"`
	DBType     DBType `json:"dbType"`
	SQL        string `json:"sql"`
	DurationMs int64  `json:"durationMs"`
	RowCount   int    `json:"rowCount"`
	Status     string `json:"status"`
	Error      string `json:"error"`
	ExecutedAt string `json:"executedAt"`
}
