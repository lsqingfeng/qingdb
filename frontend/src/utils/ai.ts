import type { ai, model } from '../../wailsjs/go/models'

type MessageBlock = { kind: 'text' | 'code'; lang: string; content: string }

export interface AiPromptOptions {
  prompt: string
  includeSchema?: boolean
  includeSql?: boolean
  includeError?: boolean
  sqlOverride?: string
  errorOverride?: string
}

export interface AiCode {
  code: string
  lang: string
  connId?: string
  schema?: string
}

type AiTableTarget = { action: 'open_table'; connId: string; schema: string; table: string; mode: 'data' | 'structure' }
type AiQueryTarget = { action: 'open_query'; connId: string; schema: string; sql: string; title?: string; autoExecute: boolean }
export type AiWorkspaceTarget = AiTableTarget | AiQueryTarget | { action: 'open_schema'; connId: string; schema: string }
export type AiToolTarget = {
  tool: string; status: string; connId?: string; schema?: string; table?: string
  sql?: string; mode?: string; title?: string; autoExecute?: boolean
}

export function parseAIWorkspaceEvent(value: unknown): (AiTableTarget | AiQueryTarget) & { streamId: string } | undefined {
  if (!value || typeof value !== 'object') return
  const event = value as Record<string, unknown>
  const { streamId, action, connId, schema, table, mode, sql, title, autoExecute } = event
  if (typeof streamId !== 'string' || !streamId.trim() || typeof connId !== 'string' || !connId.trim()) return
  if (action === 'open_table' && typeof schema === 'string' && schema.trim() && typeof table === 'string' && table.trim()) {
    if (mode !== undefined && mode !== 'data' && mode !== 'structure') return
    return { streamId, action, connId, schema, table, mode: mode ?? 'data' }
  }
  if (action === 'open_query' && typeof sql === 'string' && sql.trim() && (schema === undefined || typeof schema === 'string')) {
    return { streamId, action, connId, schema: schema ?? '', sql, title: typeof title === 'string' ? title : undefined, autoExecute: autoExecute === true }
  }
}

export function canAutoExecuteAIQuery(requested: boolean, risk: ai.SQLRiskResult): boolean {
  return requested === true && risk.readOnly === true && risk.risk === 'readonly' && risk.statements?.length === 1
}

export function aiToolWorkspaceTarget(step: AiToolTarget): AiWorkspaceTarget | undefined {
  const { tool, status, connId, schema = '', table, sql, mode, title, autoExecute } = step
  if (status !== 'done' || !connId) return
  if (table?.trim()) {
    return { action: 'open_table', connId, schema, table, mode: mode === 'structure' || tool === 'get_table_schema'
      || tool === 'describe_table' ? 'structure' : 'data' }
  }
  if (sql?.trim()) {
    return { action: 'open_query', connId, schema, sql, title, autoExecute: autoExecute === true || tool === 'run_readonly_sql' }
  }
  if (tool === 'list_tables') return { action: 'open_schema', connId, schema }
}

export function completedChatMessages(messages: readonly (ai.ChatMessage & { status?: string })[]): ai.ChatMessage[] {
  const completed: ai.ChatMessage[] = []
  for (let index = 0; index + 1 < messages.length; index++) {
    const user = messages[index]
    const assistant = messages[index + 1]
    if (user.role === 'user' && assistant.role === 'assistant'
      && assistant.status === 'done' && assistant.content.trim()) {
      completed.push({ role: user.role, content: user.content }, { role: assistant.role, content: assistant.content })
      index++
    }
  }
  return completed
}

export function parseMessageBlocks(content: string): MessageBlock[] {
  const blocks: MessageBlock[] = []
  const fences = /^ {0,3}(`{3,})([^`\r\n]*)\r?(?:\n|$)/gm
  let cursor = 0
  let opening: { length: number; lang: string } | undefined
  for (const match of content.matchAll(fences)) {
    const [line, marks, info] = match
    const start = match.index!
    if (opening) {
      if (marks.length < opening.length || info.trim()) continue
      blocks.push({ kind: 'code', lang: opening.lang, content: content.slice(cursor, start).replace(/\r?\n$/, '') })
      opening = undefined
    } else {
      if (start > cursor) blocks.push({ kind: 'text', lang: '', content: content.slice(cursor, start) })
      opening = { length: marks.length, lang: info.trim().split(/\s+/, 1)[0].toLowerCase() }
    }
    cursor = start + line.length
  }
  if (opening) blocks.push({ kind: 'code', lang: opening.lang, content: content.slice(cursor) })
  else if (cursor < content.length) blocks.push({ kind: 'text', lang: '', content: content.slice(cursor) })
  return blocks
}

export type MarkdownInline = { kind: 'text' | 'strong' | 'code'; content: string }
type MarkdownBlock =
  | { kind: 'paragraph'; content: MarkdownInline[] }
  | { kind: 'heading'; tag: 'h1' | 'h2' | 'h3'; content: MarkdownInline[] }
  | { kind: 'list'; ordered: boolean; start?: number; items: MarkdownInline[][] }
  | { kind: 'table'; headers: MarkdownInline[][]; rows: MarkdownInline[][][] }

export function parseMarkdownInline(content: string): MarkdownInline[] {
  const tokens: MarkdownInline[] = []
  const marks = /(<!--.*?(?:-->|$)|<\/?[a-zA-Z](?:[^<>"']|"[^"]*"|'[^']*')*>)|(?<!\x60)(\x60+)(?!\x60)(.+?)\2(?!\x60)|\*\*(.+?)\*\*/g
  let cursor = 0
  for (const match of content.matchAll(marks)) {
    const [raw, html, , code, strong] = match
    if (html) continue
    if (match.index > cursor) tokens.push({ kind: 'text', content: content.slice(cursor, match.index) })
    tokens.push(code !== undefined ? { kind: 'code', content: code } : { kind: 'strong', content: strong })
    cursor = match.index + raw.length
  }
  if (cursor < content.length) tokens.push({ kind: 'text', content: content.slice(cursor) })
  return tokens
}

function tableCells(line: string): string[] {
  const row = line.trim()
  const cells = ['']
  const delimiters = /(?<!\x60)(\x60+)(?!\x60).+?\1(?!\x60)|\\\||\|/g
  let cursor = 0
  for (const match of row.matchAll(delimiters)) {
    const [value] = match
    cells[cells.length - 1] += row.slice(cursor, match.index)
    if (value === '|') cells.push('')
    else cells[cells.length - 1] += value === '\\|' ? '|' : value
    cursor = match.index + value.length
  }
  cells[cells.length - 1] += row.slice(cursor)
  if (cells.length === 1) return []
  if (cells[0] === '') cells.shift()
  if (cells.at(-1) === '') cells.pop()
  return cells.map(cell => cell.trim())
}

export function parseMarkdown(content: string): MarkdownBlock[] {
  const blocks: MarkdownBlock[] = []
  const lines = content.split(/\r?\n/)
  const headings = ['h1', 'h2', 'h3'] as const
  const heading = /^ {0,3}(#{1,3})[ \t]+(.+)$/
  const listItem = /^ {0,3}(?:([-*])|(\d{1,9})\.)[ \t]+(.*)$/
  let paragraph: string[] = []
  function flushParagraph() {
    if (paragraph.length) blocks.push({ kind: 'paragraph', content: parseMarkdownInline(paragraph.join('\n')) })
    paragraph = []
  }
  for (let index = 0; index < lines.length;) {
    const line = lines[index++]
    if (!line.trim()) {
      flushParagraph()
      continue
    }
    const title = line.match(heading)
    if (title) {
      flushParagraph()
      blocks.push({ kind: 'heading', tag: headings[title[1].length - 1], content: parseMarkdownInline(title[2]) })
      continue
    }
    const item = line.match(listItem)
    if (item) {
      flushParagraph()
      const ordered = item[2] !== undefined
      const items = [parseMarkdownInline(item[3])]
      for (let next = lines[index]?.match(listItem); next && (next[2] !== undefined) === ordered; next = lines[++index]?.match(listItem)) {
        items.push(parseMarkdownInline(next[3]))
      }
      blocks.push({ kind: 'list', ordered, start: ordered ? Number(item[2]) : undefined, items })
      continue
    }
    const headers = tableCells(line)
    const separator = tableCells(lines[index] ?? '')
    if (headers.length && headers.length === separator.length && separator.every(cell => /^:?-{3,}:?$/.test(cell))) {
      flushParagraph()
      index++
      const rows: MarkdownInline[][][] = []
      for (let cells = tableCells(lines[index] ?? ''); cells.length && cells.length <= headers.length; cells = tableCells(lines[++index] ?? '')) {
        rows.push(headers.map((_, column) => parseMarkdownInline(cells[column] ?? '')))
      }
      blocks.push({ kind: 'table', headers: headers.map(parseMarkdownInline), rows })
      continue
    }
    paragraph.push(line)
  }
  flushParagraph()
  return blocks
}

const executableLanguages = new Set(['sql', 'mysql', 'postgres', 'postgresql', 'sqlite', 'dm', 'redis'])

export function isExecutableCodeBlock(lang: string, dbType: string): boolean {
  return executableLanguages.has(lang.trim().toLowerCase()) || (!lang.trim() && !!dbType.trim())
}

export function buildTableSummaries(
  tables: model.TableItem[],
  metadataMap: Map<string, model.TableMeta>,
  connId: string,
  schema: string,
): ai.TableSummary[] {
  return tables.map(table => {
    const meta = metadataMap.get(JSON.stringify([connId, table.schema || schema, table.name]))
    return {
      name: table.name,
      type: table.type,
      comment: table.comment,
      columns: (meta?.columns ?? []).map(column => [
        column.name, column.dataType, column.isPrimaryKey ? 'PRIMARY KEY' : '',
        column.nullable ? '' : 'NOT NULL', column.comment ? '— ' + column.comment : '',
      ].filter(Boolean).join(' ')),
      indexes: (meta?.indexes ?? []).map(index =>
        [index.name, index.unique ? 'UNIQUE' : '', index.type, '(' + (index.columns ?? []).join(', ') + ')'].filter(Boolean).join(' ')),
    }
  })
}
