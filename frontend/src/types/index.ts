import type { model } from '../../wailsjs/go/models'

export const databaseKinds = {
  dm: { label: 'DM8', name: '达梦 DM8', port: 5236 },
  mysql: { label: 'MySQL', name: 'MySQL', port: 3306 },
  tidb: { label: 'TiDB', name: 'TiDB', port: 4000 },
  postgres: { label: 'PG', name: 'PostgreSQL', port: 5432 },
  sqlite: { label: 'SQLite', name: 'SQLite', port: 0 },
  redis: { label: 'Redis', name: 'Redis', port: 6379 },
} as const

export type DatabaseKind = keyof typeof databaseKinds
export type Connection = Omit<model.ConnectionDTO, 'ssh'> & { ssh: model.SSHConfig }
export type Theme = 'light' | 'dark'
export type ExportFormat = 'csv' | 'json'
export type SortDirection = '' | 'ASC' | 'DESC'
export type ConnectionAction = 'connect' | 'disconnect' | 'edit' | 'duplicate' | 'delete' | 'query' | 'redis-keys' | 'redis-cli'

export interface ObjectTarget {
  schema: string
  table: string
}

interface TabBase {
  id: string
  connId: string
  schema: string
  title: string
}

export type WorkspaceTab =
  | (TabBase & { kind: 'query'; seed?: string; target?: ObjectTarget })
  | (TabBase & { kind: 'redis' })
  | (TabBase & { kind: 'redis-cli'; seed?: string })
  | (TabBase & ObjectTarget & { kind: 'data' | 'structure' })

export type FilterCondition = model.FilterCondition
export type SortRule = model.SortRule
export type CellValue = model.CellValue
export type RowInsert = model.RowInsert
export type RowUpdate = model.RowUpdate
export type RowDelete = model.RowDelete
export type TableChangeBatch = model.TableChangeBatch
export type TableChangeResult = model.TableChangeResult

export interface GridRowState {
  id: number
  number: number
  inserted: boolean
  deleted: boolean
  changed: ReadonlySet<string>
}

export interface OperationStats {
  durationMs: number
  rowCount: number
  affectedRows: number
  truncated: boolean
  isSelect: boolean
}

export function databaseLabel(type: string): string {
  return databaseKinds[type as DatabaseKind]?.label ?? type
}

export function errorMessage(error: unknown): string {
  if (error instanceof Error) return error.message
  if (typeof error === 'string') return error
  return '操作失败，请重试'
}

export interface MenuItem {
  label: string
  icon?: import('vue').Component
  shortcut?: string
  detail?: string
  divider?: boolean
  disabled?: boolean
  danger?: boolean
  action: () => void
}

export interface MenuPosition {
  x: number
  y: number
}

export type ObjectCategory = 'all' | 'table' | 'view'

export type TreeSelection =
  | { kind: 'connection'; connId: string }
  | { kind: 'schema'; connId: string; schema: string }
  | { kind: 'object'; connId: string; schema: string; object: model.TableItem }
