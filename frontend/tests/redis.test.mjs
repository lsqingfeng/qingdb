import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import ts from 'typescript'

const source = await readFile(new URL('../src/utils/redis.ts', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext },
  fileName: 'redis.ts',
})
const { canRecallRedisHistory, formatRedisJSON, isPartialRedisValue, mergeRedisKeys, redisSaveTTL, redisTTL } =
  await import('data:text/javascript;base64,' + Buffer.from(outputText).toString('base64'))

test('Redis SCAN pages retain order and update duplicate key metadata', () => {
  const items = [{ key: 'a', type: 'string', ttl: -1 }, { key: 'b', type: 'list', ttl: 20 }]
  const page = [{ key: 'b', type: 'list', ttl: 18 }, { key: 'c', type: 'hash', ttl: -1 }]
  assert.deepEqual(mergeRedisKeys(items, page), [items[0], ...page])
  assert.equal(items[1].ttl, 20)
})

test('Redis TTL accepts persistence and supported positive integers', () => {
  assert.equal(redisTTL('-1'), -1)
  assert.equal(redisTTL('90'), 90)
  assert.equal(redisTTL(9_223_372_036), 9_223_372_036)
  for (const ttl of ['', 0, -2, 1.5, Infinity, 9_223_372_037]) {
    assert.throws(() => redisTTL(ttl), /TTL/)
  }
})

test('saving an edited Redis value subtracts elapsed seconds from the original TTL', () => {
  const original = { ttl: 30, sampledAt: 1000 }
  assert.equal(redisSaveTTL(30, original, 5600), 26)
  assert.equal(redisSaveTTL(60, original, 5600), 60)
  assert.equal(redisSaveTTL(-1, original, 5600), -1)
  assert.equal(redisSaveTTL(-1, { ttl: -1, sampledAt: 1000 }, 100_000), -1)
  assert.throws(() => redisSaveTTL(30, original, 31_001), /到期/)
  assert.throws(() => redisSaveTTL(0, { ttl: 0, sampledAt: 1000 }, 1000), /到期/)
})

test('truncated Redis collection previews are detected before enabling replacement', () => {
  for (const [type, field] of [['list', 'listItems'], ['zset', 'zsetMembers'], ['stream', 'streamEntries']]) {
    assert.equal(isPartialRedisValue({ type, length: 2, [field]: [{}] }), true)
    assert.equal(isPartialRedisValue({ type, length: 1, [field]: [{}] }), false)
    assert.equal(isPartialRedisValue({ type, length: 1, [field]: null }), true)
  }
  assert.equal(isPartialRedisValue({ type: 'string', length: 12 }), false)
})

test('formatting Redis JSON preserves large numbers, escaped strings and duplicate keys', () => {
  const compact = String.raw`{"id":9007199254740993,"id":1e+99,"nested":[{},[],{"text":"a \"b\" \\ c"}]}`
  const pretty = [
    '{',
    '  "id": 9007199254740993,',
    '  "id": 1e+99,',
    '  "nested": [',
    '    {},',
    '    [],',
    '    {',
    String.raw`      "text": "a \"b\" \\ c"`,
    '    }',
    '  ]',
    '}',
  ].join('\n')
  assert.equal(formatRedisJSON(compact, true), pretty)
  assert.equal(formatRedisJSON(pretty, false), compact)
  assert.throws(() => formatRedisJSON('{"broken":}', true), SyntaxError)
})

test('Redis console recalls history only at the matching line boundary with no selection', () => {
  const command = 'PING\nDBSIZE\nGET x'
  assert.equal(canRecallRedisHistory(command, 4, 4, 'ArrowUp'), true)
  assert.equal(canRecallRedisHistory(command, 5, 5, 'ArrowUp'), false)
  assert.equal(canRecallRedisHistory(command, 11, 11, 'ArrowDown'), false)
  assert.equal(canRecallRedisHistory(command, 12, 12, 'ArrowDown'), true)
  assert.equal(canRecallRedisHistory(command, 1, 3, 'ArrowUp'), false)
  assert.equal(canRecallRedisHistory(command, 1, 1, 'ArrowLeft'), false)
})
