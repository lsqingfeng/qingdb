import type { CellValue, FilterCondition, GridRowState, SortDirection, SortRule, TableChangeBatch } from '../types'

export function normalizeWhere(input: string): string {
  return input.trim().replace(/^where(?=\s|\(|$)/i, '').trim()
}

export function nextSort(currentColumn: string, currentDirection: SortDirection, column: string) {
  const direction: SortDirection = currentColumn !== column || !currentDirection
    ? 'ASC' : currentDirection === 'ASC' ? 'DESC' : ''
  return { sortColumn: direction ? column : '', sortDir: direction }
}

export function totalPages(totalRows: number, pageSize: number): number {
  return Math.max(1, Math.ceil(totalRows / pageSize))
}

export function isView(type: string): boolean {
  return type.toUpperCase().includes('VIEW')
}

export type CellValues = Record<string, CellValue>

export interface TableDraft {
  inserts: Map<number, CellValues>
  updates: Map<number, CellValues>
  deletes: Set<number>
}

export function tableDraft(): TableDraft {
  return { inserts: new Map(), updates: new Map(), deletes: new Set() }
}

export function asCell(value: unknown): CellValue {
  return { isNull: value == null, value: value ?? null }
}

export function editTableCell(draft: TableDraft, row: number, column: string, value: CellValue, original: unknown) {
  if (draft.deletes.has(row)) return
  const inserted = draft.inserts.get(row)
  if (inserted) {
    draft.inserts.set(row, { ...inserted, [column]: value })
    return
  }
  const changes: CellValues = { ...draft.updates.get(row) }
  if (value.isNull ? original == null : Object.is(value.value, original)
    || (original != null && typeof original !== 'object' && String(original) === value.value)) {
    delete changes[column]
  } else {
    Object.defineProperty(changes, column, { value, enumerable: true, configurable: true })
  }
  if (Object.keys(changes).length) draft.updates.set(row, changes)
  else draft.updates.delete(row)
}

export function toggleRowDeletion(draft: TableDraft, row: number) {
  if (draft.inserts.delete(row)) return
  if (!draft.deletes.delete(row)) draft.deletes.add(row)
}

export function pendingRowCount(draft: TableDraft): number {
  return draft.inserts.size + draft.deletes.size
    + Array.from(draft.updates.keys()).filter(row => !draft.deletes.has(row)).length
}

export function buildTableChangeBatch(draft: TableDraft, columns: string[], rows: unknown[][],
  primaryKeys: string[], originalKeys: CellValues[] = []): TableChangeBatch {
  function keysFor(row: number): CellValues {
    if (originalKeys[row]) return originalKeys[row]
    const names = primaryKeys.length ? primaryKeys : columns
    return Object.fromEntries(names.map(column => [column, asCell(rows[row]?.[columns.indexOf(column)])]))
  }
  return {
    inserts: Array.from(draft.inserts.values(), values => ({ values })),
    updates: Array.from(draft.updates, ([row, changes]) => ({ row, changes }))
      .filter(({ row }) => !draft.deletes.has(row)).map(({ row, changes }) => ({ keys: keysFor(row), changes })),
    deletes: Array.from(draft.deletes, row => ({ keys: keysFor(row) })),
  }
}

export function tableRows(draft: TableDraft, columns: string[], rows: unknown[][], offset: number) {
  function decorate(id: number, index: number, original: unknown[], inserted: boolean) {
    const changes = inserted ? draft.inserts.get(id) : draft.updates.get(id)
    const state: GridRowState = {
      id, number: offset + index + 1, inserted, deleted: draft.deletes.has(id),
      changed: new Set(Object.keys(changes ?? {})),
    }
    const values = columns.map((column, position) => {
      const cell = changes && Object.hasOwn(changes, column) ? changes[column] : undefined
      return cell ? cell.isNull ? null : cell.value : original[position]
    })
    return { state, values }
  }
  return [
    ...rows.map((row, index) => decorate(index, index, row, false)),
    ...Array.from(draft.inserts.keys(), (id, index) => decorate(id, rows.length + index, [], true)),
  ]
}

export const filterOperators = [
  ['=', '='], ['!=', '!='], ['<', '<'], ['<=', '<='], ['>', '>'], ['>=', '>='],
  ['contains', '包含'], ['not_contains', '不包含'],
  ['starts_with', '开头是'], ['not_starts_with', '开头不是'],
  ['ends_with', '结尾是'], ['not_ends_with', '结尾不是'],
  ['is_null', '是 null'], ['is_not_null', '不是 null'], ['is_empty', '是空的'], ['is_not_empty', '是非空的'],
  ['between', '介于'], ['not_between', '不介于'], ['in', '在列表'], ['not_in', '不在列表'],
] as const

export function filterValueMode(operator: string): 'none' | 'range' | 'list' | 'single' {
  switch (operator) {
    case 'is_null': case 'is_not_null': case 'is_empty': case 'is_not_empty': return 'none'
    case 'between': case 'not_between': return 'range'
    case 'in': case 'not_in': return 'list'
    default: return 'single'
  }
}

export function serializeFilters(filters: FilterCondition[], sorts: SortRule[], where: string) {
  return {
    filters: filters.filter(filter => filter.enabled).map((filter, index): FilterCondition => {
      const mode = filterValueMode(filter.operator)
      return {
        enabled: true, column: filter.column, operator: filter.operator,
        value: mode === 'none' ? '' : filter.value,
        ...(mode === 'range' ? { value2: filter.value2 ?? '' } : {}),
        logic: index && filter.logic === 'OR' ? 'OR' : 'AND',
      }
    }),
    sorts: sorts.map(sort => ({ column: sort.column, dir: sort.dir })),
    whereClause: normalizeWhere(where),
  }
}

export function columnTypeIcon(signature: string): string {
  const type = signature.toUpperCase()
  if (/TIME|DATE/.test(type)) return '◷'
  if (/INT|DECIMAL|NUMERIC|NUMBER|REAL|FLOAT|DOUBLE|MONEY/.test(type)) return '#'
  if (/BOOL|^BIT\b/.test(type)) return '◐'
  if (/BLOB|BINARY|BYTEA/.test(type)) return '▤'
  return 'Aa'
}
