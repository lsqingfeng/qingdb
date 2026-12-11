export namespace ai {
	
	export interface ChatMessage {
	    role: string;
	    content: string;
	}
	export interface ConnectionSummary {
	    id: string;
	    name: string;
	    type: string;
	    database: string;
	    connected: boolean;
	    schemas?: string[];
	}
	export interface TableSummary {
	    name: string;
	    type: string;
	    comment: string;
	    columns: string[];
	    indexes: string[];
	}
	export interface ChatRequest {
	    streamId: string;
	    dbType: string;
	    connName: string;
	    schema: string;
	    includeSchema: boolean;
	    includeSql: boolean;
	    includeError: boolean;
	    currentSql: string;
	    lastError: string;
	    tables: TableSummary[];
	    messages: ChatMessage[];
	    connections: ConnectionSummary[];
	}
	export interface ProviderPreset {
	    id: string;
	    name: string;
	    baseUrl: string;
	    models: string[];
	    requiresKey: boolean;
	}
	export interface ConfigDTO {
	    provider: string;
	    baseUrl: string;
	    apiKey: string;
	    hasApiKey: boolean;
	    keepApiKey: boolean;
	    model: string;
	    temperature: number;
	    maxTokens: number;
	    presets: ProviderPreset[];
	}
	
	
	export interface SQLRiskResult {
	    risk: string;
	    readOnly: boolean;
	    reason: string;
	    statements: string[];
	}
	
	export interface TestResult {
	    success: boolean;
	    message: string;
	    latencyMs: number;
	}

}

export namespace model {
	
	export interface CellValue {
	    isNull: boolean;
	    value: any;
	}
	export interface ColumnInfo {
	    name: string;
	    dataType: string;
	    nullable: boolean;
	    defaultVal: string;
	    isPrimaryKey: boolean;
	    comment: string;
	    ordinal: number;
	}
	export interface SSHConfig {
	    enabled: boolean;
	    host: string;
	    port: number;
	    user: string;
	    authType: string;
	    password: string;
	    privateKeyPath: string;
	    passphrase: string;
	}
	export interface ConnectionDTO {
	    id: string;
	    name: string;
	    type: string;
	    env: string;
	    host: string;
	    port: number;
	    user: string;
	    password: string;
	    database: string;
	    schema: string;
	    filePath: string;
	    params: Record<string, string>;
	    // Go type: SSHConfig
	    ssh: any;
	    // Go type: time
	    createdAt: any;
	    // Go type: time
	    updatedAt: any;
	    hasPassword: boolean;
	    hasSSHPassword: boolean;
	    hasSSHPassphrase: boolean;
	    keepPassword: boolean;
	    keepSSHPassword: boolean;
	    keepSSHPassphrase: boolean;
	}
	export interface FilterCondition {
	    enabled: boolean;
	    column: string;
	    operator: string;
	    value: string;
	    value2?: string;
	    logic: string;
	}
	export interface HistoryItem {
	    id: string;
	    connId: string;
	    connName: string;
	    dbType: string;
	    sql: string;
	    durationMs: number;
	    rowCount: number;
	    status: string;
	    error: string;
	    executedAt: string;
	}
	export interface IndexInfo {
	    name: string;
	    columns: string[];
	    unique: boolean;
	    type: string;
	}
	export interface QueryResult {
	    queryId: string;
	    columns: string[];
	    columnTypes: string[];
	    rows: any[][];
	    rowCount: number;
	    affectedRows: number;
	    durationMs: number;
	    truncated: boolean;
	    isSelect: boolean;
	    message: string;
	    error: string;
	}
	export interface RedisCommandResult {
	    command: string;
	    type: string;
	    output: string;
	    durationMs: number;
	    error: string;
	}
	export interface RedisHashEntry {
	    field: string;
	    value: string;
	}
	export interface RedisStreamEntry {
	    id: string;
	    fields: Record<string, string>;
	}
	export interface RedisZSetMember {
	    member: string;
	    score: number;
	}
	export interface RedisKeyDetail {
	    key: string;
	    type: string;
	    ttl: number;
	    length: number;
	    stringValue: string;
	    hashEntries: RedisHashEntry[];
	    listItems: string[];
	    setMembers: string[];
	    zsetMembers: RedisZSetMember[];
	    streamEntries: RedisStreamEntry[];
	}
	export interface RedisKeyItem {
	    key: string;
	    type: string;
	    ttl: number;
	}
	export interface RedisKeyListRequest {
	    connId: string;
	    schema: string;
	    pattern: string;
	    typeFilter: string;
	    cursor: number;
	    count: number;
	}
	export interface RedisKeyListResult {
	    cursor: number;
	    hasMore: boolean;
	    keys: RedisKeyItem[];
	    totalHint: number;
	}
	export interface RedisSaveKeyRequest {
	    connId: string;
	    schema: string;
	    key: string;
	    type: string;
	    ttl: number;
	    createOnly: boolean;
	    stringValue: string;
	    hashEntries: RedisHashEntry[];
	    listItems: string[];
	    setMembers: string[];
	    zsetMembers: RedisZSetMember[];
	}
	
	
	export interface RowDelete {
	    keys: Record<string, CellValue>;
	}
	export interface RowInsert {
	    values: Record<string, CellValue>;
	}
	export interface RowUpdate {
	    keys: Record<string, CellValue>;
	    changes: Record<string, CellValue>;
	}
	export interface SchemaInfo {
	    name: string;
	    isDefault: boolean;
	    keyCount?: number;
	}
	export interface SortRule {
	    column: string;
	    dir: string;
	}
	export interface TableChangeBatch {
	    inserts: RowInsert[];
	    updates: RowUpdate[];
	    deletes: RowDelete[];
	}
	export interface TableChangeResult {
	    inserted: number;
	    updated: number;
	    deleted: number;
	    durationMs: number;
	    summary: string;
	    executedSql?: string[];
	}
	export interface TableDataRequest {
	    connId: string;
	    schema: string;
	    table: string;
	    page: number;
	    pageSize: number;
	    sortColumn: string;
	    sortDir: string;
	    whereClause: string;
	    filters?: FilterCondition[];
	    sorts?: SortRule[];
	}
	export interface TableDataResult {
	    queryId: string;
	    columns: string[];
	    columnTypes: string[];
	    rows: any[][];
	    rowCount: number;
	    affectedRows: number;
	    durationMs: number;
	    truncated: boolean;
	    isSelect: boolean;
	    message: string;
	    error: string;
	    totalRows: number;
	    page: number;
	    pageSize: number;
	    querySql?: string;
	    columnInfo: ColumnInfo[];
	    rowKeys: any[];
	}
	export interface TableItem {
	    schema: string;
	    name: string;
	    type: string;
	    comment: string;
	    rowsEst: number;
	}
	export interface TableMeta {
	    schema: string;
	    table: string;
	    columns: ColumnInfo[];
	    indexes: IndexInfo[];
	    ddl: string;
	}
	export interface TestConnectionResult {
	    success: boolean;
	    message: string;
	    latencyMs: number;
	    serverVersion: string;
	}

}

export namespace ncx {
	
	export interface ImportResult {
	    imported: number;
	    overwritten: number;
	    skipped: number;
	    warnings: string[];
	    importedNames: string[];
	    overwrittenIDs: string[];
	}
	export interface PreviewItem {
	    name: string;
	    navicatType: string;
	    dbType: string;
	    host: string;
	    port: number;
	    user: string;
	    database: string;
	    filePath: string;
	    hasPassword: boolean;
	    sshEnabled: boolean;
	    ssl: boolean;
	    conflict: boolean;
	    supported: boolean;
	    skipReason: string;
	}
	export interface PreviewResult {
	    canceled: boolean;
	    filePath: string;
	    version: string;
	    totalCount: number;
	    importableCount: number;
	    skippedCount: number;
	    skippedByType: Record<string, number>;
	    warnings: string[];
	    items: PreviewItem[];
	}

}

