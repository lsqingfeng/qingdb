import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import ts from 'typescript'
import { createSSRApp } from 'vue'
import { compileTemplate, parse } from 'vue/compiler-sfc'
import { renderToString } from 'vue/server-renderer'

const source = await readFile(new URL('../src/utils/ai.ts', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext },
  fileName: 'ai.ts',
})
const { parseMessageBlocks, parseMarkdown, parseMarkdownInline, isExecutableCodeBlock, buildTableSummaries,
  completedChatMessages, parseAIWorkspaceEvent, canAutoExecuteAIQuery, aiToolWorkspaceTarget } =
  await import('data:text/javascript;base64,' + Buffer.from(outputText).toString('base64'))

test('AI settings connect the model refresh button to the binding and preserve preset choices', async () => {
  const panel = await readFile(new URL('../src/components/AiChatPanel.vue', import.meta.url), 'utf8')
  assert.match(panel, /@click="refreshModels"[^>]*>[\s\S]*?刷新模型/)
  assert.match(panel, /await FetchAIModels\(\{[\s\S]*?keepApiKey: config\.value\.hasApiKey && config\.value\.apiKey === ''/)
  assert.match(panel, /fetchedModels\.value, \.\.\.\(preset\.value\?\.models \?\? \[\]\)/)
  assert.match(panel, /v-for="model in modelOptions"[^>]*:aria-pressed="config\.model === model"/)
})

test('AI message parsing preserves prose around multiple complete fenced code blocks', () => {
  const content = '建议如下\n```SQL\nSELECT 1;\n```\n或用命令\n```redis\nPING\n```\n后续说明'
  assert.deepEqual(parseMessageBlocks(content), [
    { kind: 'text', lang: '', content: '建议如下\n' },
    { kind: 'code', lang: 'sql', content: 'SELECT 1;' },
    { kind: 'text', lang: '', content: '或用命令\n' },
    { kind: 'code', lang: 'redis', content: 'PING' },
    { kind: 'text', lang: '', content: '后续说明' },
  ])
})

test('AI message parsing shows streaming fences and preserves code whitespace', () => {
  assert.deepEqual(parseMessageBlocks('计划\n```postgresql\n  SELECT\n    1\n'), [
    { kind: 'text', lang: '', content: '计划\n' },
    { kind: 'code', lang: 'postgresql', content: '  SELECT\n    1\n' },
  ])
  assert.deepEqual(parseMessageBlocks('```'), [{ kind: 'code', lang: '', content: '' }])
  assert.deepEqual(parseMessageBlocks('```\r\nPING\r\n```'), [{ kind: 'code', lang: '', content: 'PING' }])
})

test('AI message parsing keeps inline code, backticks within longer fences, and HTML as literal content', () => {
  const prose = '使用 `x` 或 ```inline``` <img src=x onerror=alert(1)>'
  assert.deepEqual(parseMessageBlocks(prose), [{ kind: 'text', lang: '', content: prose }])
  assert.deepEqual(parseMessageBlocks('````text\n```\n<b>内容</b>\n````'), [
    { kind: 'code', lang: 'text', content: '```\n<b>内容</b>' },
  ])
  assert.deepEqual(parseMessageBlocks(''), [])
})

test('AI Markdown recognizes headings, ordered and unordered lists, and inline formatting', () => {
  const lines = ['# 概览', '## 查询结果', '### 明细', '', '- **重点**', '* 使用 ' + '\x60id\x60',
    '', '3. 提交', '4. 查看', '', '共 **2** 行']
  const text = content => ({ kind: 'text', content })
  assert.deepEqual(parseMarkdown(lines.join('\r\n')), [
    { kind: 'heading', tag: 'h1', content: [text('概览')] },
    { kind: 'heading', tag: 'h2', content: [text('查询结果')] },
    { kind: 'heading', tag: 'h3', content: [text('明细')] },
    { kind: 'list', ordered: false, start: undefined, items: [
      [{ kind: 'strong', content: '重点' }], [text('使用 '), { kind: 'code', content: 'id' }],
    ] },
    { kind: 'list', ordered: true, start: 3, items: [[text('提交')], [text('查看')]] },
    { kind: 'paragraph', content: [text('共 '), { kind: 'strong', content: '2' }, text(' 行')] },
  ])
})

test('AI Markdown uses table separators, preserves cell pipes, and resumes prose', () => {
  const blocks = parseMarkdown('| 列 | 备注 |\n| :--- | ---: |\n| **键** | \x60a|b\x60 |\n| 值 | x\\|y |\n| 缺列 |\n结束')
  const text = content => ({ kind: 'text', content })
  assert.deepEqual(blocks, [
    { kind: 'table', headers: [[text('列')], [text('备注')]], rows: [
      [[{ kind: 'strong', content: '键' }], [{ kind: 'code', content: 'a|b' }]],
      [[text('值')], [text('x|y')]],
      [[text('缺列')], []],
    ] },
    { kind: 'paragraph', content: [text('结束')] },
  ])
  assert.deepEqual(parseMarkdown('| a | b |\n| x | y |'), [
    { kind: 'paragraph', content: [text('| a | b |\n| x | y |')] },
  ])
})

test('AI Markdown keeps HTML literal and Vue escapes it in the rendered output', async () => {
  const html = '<script>alert(1)</script> <img src=x title="**literal**" onerror=alert(1)>'
  const tokens = parseMarkdownInline(html + ' **安全** ' + '\x60<b>\x60')
  assert.deepEqual(tokens, [
    { kind: 'text', content: html + ' ' },
    { kind: 'strong', content: '安全' },
    { kind: 'text', content: ' ' },
    { kind: 'code', content: '<b>' },
  ])
  assert.deepEqual(parseMarkdown(html), [{ kind: 'paragraph', content: [{ kind: 'text', content: html }] }])
  const panel = await readFile(new URL('../src/components/AiChatPanel.vue', import.meta.url), 'utf8')
  const inline = await readFile(new URL('../src/components/AiMarkdownInline.vue', import.meta.url), 'utf8')
  assert.doesNotMatch(panel + inline, /\bv-html\b/)
  const filename = 'AiMarkdownInline.vue'
  const { descriptor } = parse(inline, { filename })
  const compiled = compileTemplate({ filename, id: 'ai-markdown-inline', source: descriptor.template.content, ssr: true, ssrCssVars: [] })
  assert.deepEqual(compiled.errors, [])
  const code = compiled.code.replace(/from "(vue(?:\/server-renderer)?)"/g, (_, name) => 'from ' + JSON.stringify(import.meta.resolve(name)))
  const { ssrRender } = await import('data:text/javascript;base64,' + Buffer.from(code).toString('base64'))
  const rendered = await renderToString(createSSRApp({ props: ['tokens'], ssrRender }, { tokens }))
  assert.match(rendered, /&lt;script&gt;alert\(1\)&lt;\/script&gt;/)
  assert.match(rendered, /&lt;img src=x title=&quot;\*\*literal\*\*&quot; onerror=alert\(1\)&gt;/)
  assert.match(rendered, /<strong>安全<\/strong>/)
  assert.match(rendered, /<code>&lt;b&gt;<\/code>/)
  assert.doesNotMatch(rendered, /<(script|img)\b/)
})

test('AI workspace events accept valid targets and require a literal auto-execution flag', () => {
  const event = { streamId: 'active', connId: 'saved', schema: 'main' }
  assert.deepEqual(parseAIWorkspaceEvent({ ...event, action: 'open_table', table: 'orders' }),
    { ...event, action: 'open_table', table: 'orders', mode: 'data' })
  assert.equal(parseAIWorkspaceEvent({ ...event, action: 'open_table', table: 'orders', mode: 'structure' }).mode, 'structure')
  assert.equal(parseAIWorkspaceEvent({ ...event, action: 'open_table', table: 'orders', mode: 'other' }), undefined)
  assert.equal(parseAIWorkspaceEvent({ ...event, action: 'open_table', schema: '', table: 'orders' }), undefined)
  assert.equal(parseAIWorkspaceEvent({ ...event, action: 'open_table', table: ' ' }), undefined)
  const query = { ...event, action: 'open_query', sql: 'SELECT 1', title: '查询' }
  assert.deepEqual(parseAIWorkspaceEvent({ ...query, autoExecute: true }), { ...query, autoExecute: true })
  assert.deepEqual(parseAIWorkspaceEvent({ ...query, autoExecute: 'true' }), { ...query, autoExecute: false })
  for (const invalid of [undefined, {}, { ...query, sql: '' }, { ...query, connId: ' ' },
    { ...query, streamId: '' }, { ...query, action: 'open_schema' }]) {
    assert.equal(parseAIWorkspaceEvent(invalid), undefined)
  }
})

test('workspace automatic execution requires a requested single, read-only statement', () => {
  const risk = { risk: 'readonly', readOnly: true, statements: ["SELECT ';'"] }
  assert.equal(canAutoExecuteAIQuery(true, risk), true)
  assert.equal(canAutoExecuteAIQuery(false, risk), false)
  assert.equal(canAutoExecuteAIQuery('true', risk), false)
  assert.equal(canAutoExecuteAIQuery(true, { ...risk, statements: [] }), false)
  assert.equal(canAutoExecuteAIQuery(true, { ...risk, statements: ['SELECT 1', 'SELECT 2'] }), false)
  for (const level of ['write', 'ddl', 'destructive', 'multiple_statements']) {
    assert.equal(canAutoExecuteAIQuery(true, { ...risk, risk: level }), false)
  }
  assert.equal(canAutoExecuteAIQuery(true, { ...risk, readOnly: false }), false)
})

test('completed AI tool steps link to the exact workspace table, query, or schema', () => {
  const step = { status: 'done', connId: 'saved', schema: 'main' }
  const target = { connId: 'saved', schema: 'main' }
  for (const tool of ['get_table_schema', 'describe_table', 'sample_rows', 'open_table_preview']) {
    assert.deepEqual(aiToolWorkspaceTarget({ ...step, tool, table: 'orders' }), {
      ...target, action: 'open_table', table: 'orders', mode: tool.includes('schema') || tool === 'describe_table' ? 'structure' : 'data',
    })
  }
  assert.deepEqual(aiToolWorkspaceTarget({ ...step, tool: 'list_tables' }), { ...target, action: 'open_schema' })
  assert.deepEqual(aiToolWorkspaceTarget({ ...step, tool: 'run_readonly_sql', sql: 'SELECT 1' }),
    { ...target, action: 'open_query', sql: 'SELECT 1', title: undefined, autoExecute: true })
  assert.deepEqual(aiToolWorkspaceTarget({ ...step, tool: 'open_query_in_workspace', sql: 'DROP TABLE orders', autoExecute: false }),
    { ...target, action: 'open_query', sql: 'DROP TABLE orders', title: undefined, autoExecute: false })
  assert.equal(aiToolWorkspaceTarget({ ...step, tool: 'list_tables', status: 'error' }), undefined)
})

test('AI code actions recognize database languages and unlabeled blocks with a connection', () => {
  for (const label of ['sql', 'MYSQL', 'postgres', 'postgresql', 'sqlite', 'dm', ' redis ']) {
    assert.equal(isExecutableCodeBlock(label, 'mysql'), true, label)
  }
  assert.equal(isExecutableCodeBlock('', 'sqlite'), true)
  assert.equal(isExecutableCodeBlock(' ', ''), false)
  assert.equal(isExecutableCodeBlock('javascript', 'mysql'), false)
})

test('AI schema summaries use matching connection and schema metadata and retain uncached tables', () => {
  const tables = [
    { name: 'users', schema: 'public', type: 'table', comment: '用户' },
    { name: 'users', schema: 'archive', type: 'view', comment: '' },
    { name: 'events', schema: '', type: 'table', comment: '' },
    { name: 'pending', schema: 'public', type: 'table', comment: '' },
  ]
  const key = (conn, schema, table) => JSON.stringify([conn, schema, table])
  const metadata = new Map([
    [key('active', 'public', 'users'), {
      columns: [{ name: 'id', dataType: 'bigint', isPrimaryKey: true, nullable: false, comment: '主键' }],
      indexes: [{ name: 'users_pkey', type: 'btree', unique: true, columns: ['id'] }],
    }],
    [key('other', 'archive', 'users'), { columns: [{ name: 'wrong_connection' }] }],
    [key('active', 'archive', 'users'), { columns: [{ name: 'name', dataType: 'text', nullable: true }] }],
    [key('active', 'public', 'events'), { columns: [{ name: 'payload', dataType: 'json', nullable: true }], indexes: null }],
  ])
  assert.deepEqual(buildTableSummaries(tables, metadata, 'active', 'public'), [
    { name: 'users', type: 'table', comment: '用户', columns: ['id bigint PRIMARY KEY NOT NULL — 主键'], indexes: ['users_pkey UNIQUE btree (id)'] },
    { name: 'users', type: 'view', comment: '', columns: ['name text'], indexes: [] },
    { name: 'events', type: 'table', comment: '', columns: ['payload json'], indexes: [] },
    { name: 'pending', type: 'table', comment: '', columns: [], indexes: [] },
  ])
  assert.deepEqual(buildTableSummaries([], metadata, 'active', 'public'), [])
})

test('AI retry history includes only immediately paired, completed replies', () => {
  const user = content => ({ role: 'user', content })
  const assistant = (content, status) => ({ role: 'assistant', content, status })
  const history = [
    user('first'), assistant('answer', 'done'),
    user('failed'), assistant('partial output', 'failed'),
    user('stopped'), assistant('partial output', 'stopped'),
    user('empty'), assistant(' \n\t', 'done'),
    user('unanswered'), user('later'), assistant('later answer', 'done'),
    user('pending'), assistant('partial output', 'pending'),
    user('orphan'),
  ]
  assert.deepEqual(completedChatMessages(history), [
    user('first'), { role: 'assistant', content: 'answer' },
    user('later'), { role: 'assistant', content: 'later answer' },
  ])
})
