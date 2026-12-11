import type { model } from '../../wailsjs/go/models'

export const redisTypes = ['string', 'hash', 'list', 'set', 'zset', 'stream'] as const
export const editableRedisTypes = redisTypes.filter(type => type !== 'stream')
export const redisTypeLabels: Record<string, string> = {
  string: 'STR', hash: 'HASH', list: 'LIST', set: 'SET', zset: 'ZSET', stream: 'STRM',
}

export function mergeRedisKeys(previous: model.RedisKeyItem[], page: model.RedisKeyItem[]) {
  const keys = new Map(previous.map(item => [item.key, item]))
  for (const item of page) keys.set(item.key, item)
  return [...keys.values()]
}

export function redisTTL(value: number | string) {
  const seconds = Number(value)
  if (seconds !== -1 && (!Number.isInteger(seconds) || seconds < 1 || seconds > 9_223_372_036)) {
    throw new Error('TTL 必须为 -1（永久）或有效的正整数秒数')
  }
  return seconds
}

export function redisSaveTTL(value: number | string, original?: { ttl: number; sampledAt: number }, now = Date.now()) {
  if (!original || value === '' || Number(value) !== original.ttl || original.ttl === -1) return redisTTL(value)
  const remaining = original.ttl - Math.floor(Math.max(0, now - original.sampledAt) / 1000)
  if (remaining <= 0) throw new Error('键的 TTL 可能已到期，请重新打开该键或设置新的 TTL')
  return redisTTL(remaining)
}

export function isPartialRedisValue(detail: model.RedisKeyDetail) {
  if (detail.type === 'list') return (detail.listItems?.length ?? 0) < detail.length
  if (detail.type === 'zset') return (detail.zsetMembers?.length ?? 0) < detail.length
  if (detail.type === 'stream') return (detail.streamEntries?.length ?? 0) < detail.length
  return false
}

export function formatRedisJSON(value: string, pretty: boolean) {
  JSON.parse(value)
  // Preserve numeric literals, key order, and duplicate keys while changing whitespace.
  const tokens = value.match(/"(?:\\[\s\S]|[^"\\])*"|[{}\[\],:]|[^\s{}\[\],:"]+/g) ?? []
  if (!pretty) return tokens.join('')
  let level = 0
  const line = () => '\n' + '  '.repeat(level)
  return tokens.map((token, index) => {
    const previous = tokens[index - 1]
    if (token === '}' || token === ']') {
      level--
      return (previous === '{' || previous === '[' ? '' : line()) + token
    }
    const prefix = previous === ',' || previous === '{' || previous === '[' ? line() : previous === ':' ? ' ' : ''
    if (token === '{' || token === '[') level++
    return prefix + token
  }).join('')
}

export function canRecallRedisHistory(value: string, start: number, end: number, key: string) {
  if (start !== end) return false
  if (key === 'ArrowUp') return !value.slice(0, start).includes('\n')
  return key === 'ArrowDown' && !value.slice(end).includes('\n')
}
