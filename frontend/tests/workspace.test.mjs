import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import ts from 'typescript'

async function loadUtility(filename) {
  const url = new URL('../src/utils/' + filename, import.meta.url)
  const source = await readFile(url, 'utf8')
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext },
    fileName: filename,
  })
  return import('data:text/javascript;base64,' + Buffer.from(outputText).toString('base64'))
}

const { cellWhereClause } = await loadUtility('sqlCopy.ts')
const {
  asCell,
  buildTableChangeBatch,
  columnTypeIcon,
  editTableCell,
  filterOperators,
  filterValueMode,
  isView,
  pendingRowCount,
  serializeFilters,
  tableDraft,
  tableRows,
  toggleRowDeletion,
} = await loadUtility('workspace.ts')

test('quick filters distinguish SQL NULL, strings, numbers and booleans', () => {
  assert.equal(cellWhereClause('order', null, 'postgres'), '"order" IS NULL')
  assert.equal(cellWhereClause('nickname', 'NULL', 'sqlite'), `"nickname" = 'NULL'`)
  assert.equal(cellWhereClause('value', 42, 'dm'), '"value" = 42')
  assert.equal(cellWhereClause('active', false, 'postgres'), '"active" = FALSE')
  assert.equal(cellWhereClause('active', true, 'sqlite'), '"active" = 1')
})

test('quick filters escape values and identifiers with the current database dialect', () => {
  assert.equal(cellWhereClause('last"name', "O'Reilly", 'postgres'), `"last""name" = 'O''Reilly'`)
  assert.equal(cellWhereClause('odd`column', 'a\\b', 'mysql'), "`odd``column` = CONVERT(X'615c62' USING utf8mb4)")
})

test('object categories include materialized views and ignore case', () => {
  assert.equal(isView('VIEW'), true)
  assert.equal(isView('materialized view'), true)
  assert.equal(isView('BASE TABLE'), false)
})

test('table draft tracks cell edits, NULL vs empty string, inserts, deletes, and batch building', () => {
  const draft = tableDraft()
  const columns = ['id', 'name', 'note']
  const rows = [
    [1, 'alice', null],
    [2, 'bob', 'memo'],
  ]

  // Edit row 0 note from null to empty string "" -> dirty!
  editTableCell(draft, 0, 'note', asCell(''), null)
  assert.equal(pendingRowCount(draft), 1)
  // Revert row 0 note back to null -> clean!
  editTableCell(draft, 0, 'note', asCell(null), null)
  assert.equal(pendingRowCount(draft), 0)

  // Edit row 0 name and mark row 1 for deletion, plus insert row 2
  editTableCell(draft, 0, 'name', asCell('alice2'), 'alice')
  toggleRowDeletion(draft, 1)
  draft.inserts.set(2, { name: asCell('carol'), note: asCell(null) })
  assert.equal(pendingRowCount(draft), 3)

  const decorated = tableRows(draft, columns, rows, 0)
  assert.equal(decorated.length, 3)
  assert.equal(decorated[0].values[1], 'alice2')
  assert.equal(decorated[0].state.changed.has('name'), true)
  assert.equal(decorated[1].state.deleted, true)
  assert.equal(decorated[2].state.inserted, true)

  const batch = buildTableChangeBatch(draft, columns, rows, ['id'])
  assert.equal(batch.inserts.length, 1)
  assert.equal(batch.updates.length, 1)
  assert.deepEqual(batch.updates[0].keys, { id: { isNull: false, value: 1 } })
  assert.deepEqual(batch.updates[0].changes, { name: { isNull: false, value: 'alice2' } })
  assert.equal(batch.deletes.length, 1)
  assert.deepEqual(batch.deletes[0].keys, { id: { isNull: false, value: 2 } })

  // Removing inserted row deletes it immediately without leaving pending delete
  toggleRowDeletion(draft, 2)
  assert.equal(draft.inserts.has(2), false)
  assert.equal(pendingRowCount(draft), 2)
})

test('filter operators, value modes, and serialization cover Navicat structured filters', () => {
  assert.equal(filterOperators.length, 20)
  assert.equal(filterValueMode('is_null'), 'none')
  assert.equal(filterValueMode('is_empty'), 'none')
  assert.equal(filterValueMode('between'), 'range')
  assert.equal(filterValueMode('not_between'), 'range')
  assert.equal(filterValueMode('in'), 'list')
  assert.equal(filterValueMode('contains'), 'single')

  const serialized = serializeFilters(
    [
      { enabled: false, column: 'id', operator: '=', value: '9', logic: 'AND' },
      { enabled: true, column: 'name', operator: 'contains', value: 'admin', logic: 'OR' },
      { enabled: true, column: 'id', operator: 'between', value: '1', value2: '10', logic: 'OR' },
      { enabled: true, column: 'note', operator: 'is_null', value: 'ignored', logic: 'AND' },
    ],
    [{ column: 'id', dir: 'DESC' }],
    '  WHERE status = 1 ',
  )

  assert.equal(serialized.whereClause, 'status = 1')
  assert.equal(serialized.sorts.length, 1)
  assert.equal(serialized.filters.length, 3)
  assert.equal(serialized.filters[0].logic, 'AND')
  assert.equal(serialized.filters[1].logic, 'OR')
  assert.equal(serialized.filters[1].value2, '10')
  assert.equal(serialized.filters[2].value, '')

  assert.equal(columnTypeIcon('bigint'), '#')
  assert.equal(columnTypeIcon('datetime(3)'), '◷')
  assert.equal(columnTypeIcon('varchar(80)'), 'Aa')
})
