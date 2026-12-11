import type { ObjectTarget } from '../types'

function isMySQL(type: string): boolean {
  return type === 'mysql' || type === 'tidb'
}

export function quoteIdentifier(name: string, type: string): string {
  const quote = isMySQL(type) ? String.fromCharCode(96) : '"'
  return quote + name.split(quote).join(quote + quote) + quote
}

export function qualifiedTable(target: ObjectTarget, type: string): string {
  const table = quoteIdentifier(target.table, type)
  return target.schema ? quoteIdentifier(target.schema, type) + '.' + table : table
}

export function previewSQL(target: ObjectTarget, type: string): string {
  const from = 'SELECT * FROM ' + qualifiedTable(target, type)
  return from + (type === 'dm' ? ' FETCH FIRST 100 ROWS ONLY;' : ' LIMIT 100;')
}

export function rowAsJSON(columns: string[], row: unknown[]): string {
  const entries = new Map<string, unknown>()
  columns.forEach((column, index) => {
    let uniqueName = column
    for (let suffix = 2; entries.has(uniqueName); suffix++) uniqueName = column + '_' + suffix
    entries.set(uniqueName, row[index] ?? null)
  })
  return JSON.stringify(Object.fromEntries(entries), null, 2)
}

function stringAsHex(value: string): string {
  return Array.from(new TextEncoder().encode(value), byte => byte.toString(16).padStart(2, '0')).join('')
}

function sqlLiteral(value: unknown, type: string): string {
  if (value == null) return 'NULL'
  if (typeof value === 'number' && Number.isFinite(value)) return String(value)
  if (typeof value === 'boolean') return type === 'sqlite' || type === 'dm' ? (value ? '1' : '0') : (value ? 'TRUE' : 'FALSE')
  const text = typeof value === 'string' ? value : JSON.stringify(value) ?? String(value)
  const escaped = text.replaceAll("'", "''")
  if (isMySQL(type) && (text.includes('\\') || text.includes('\0'))) {
    return "CONVERT(X'" + stringAsHex(text) + "' USING utf8mb4)"
  }
  if (type === 'sqlite' && text.includes('\0')) return "CAST(X'" + stringAsHex(text) + "' AS TEXT)"
  if (type === 'postgres' && text.includes('\\')) return "E'" + escaped.replaceAll('\\', '\\\\') + "'"
  return "'" + escaped + "'"
}

export function cellWhereClause(column: string, value: unknown, type: string): string {
  const identifier = quoteIdentifier(column, type)
  return value == null ? identifier + ' IS NULL' : identifier + ' = ' + sqlLiteral(value, type)
}

export function rowAsInsert(target: ObjectTarget, columns: string[], row: unknown[], type: string): string {
  if (columns.some(column => !column) || new Set(columns).size !== columns.length) {
    throw new Error('生成 INSERT 需要非空且唯一的列名，请先为结果列设置别名。')
  }
  const fields = columns.map(column => quoteIdentifier(column, type)).join(', ')
  const values = columns.map((_, index) => sqlLiteral(row[index], type)).join(', ')
  return 'INSERT INTO ' + qualifiedTable(target, type) + ' (' + fields + ') VALUES (' + values + ');'
}

export function cellAsText(value: unknown): string {
  if (value == null) return 'NULL'
  return typeof value === 'object' ? JSON.stringify(value) : String(value)
}

export async function copyText(text: string): Promise<void> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return
    } catch {
      // A desktop webview may only allow copying through the selection API.
    }
  }
  const focus = document.activeElement
  const input = document.createElement('textarea')
  input.value = text
  input.readOnly = true
  input.className = 'clipboard-buffer'
  document.body.append(input)
  try {
    input.select()
    if (!document.execCommand('copy')) throw new Error('无法写入剪贴板')
  } finally {
    input.remove()
    if (focus instanceof HTMLElement) focus.focus({ preventScroll: true })
  }
}
