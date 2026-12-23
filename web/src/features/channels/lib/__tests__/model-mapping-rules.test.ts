import { describe, expect, test } from 'vitest'

// APIDUO:model-lowercase:BEGIN
import {
  analyzeModelMappingPairs,
  deriveModelMappingPairs,
  mergeModelMappingPairs,
} from '../model-mapping-rules'
// APIDUO:model-lowercase:END

describe('deriveModelMappingPairs', () => {
  test('stripping one of several suffixes from upstream names yields request-to-upstream pairs and skips unchanged models', () => {
    expect(
      deriveModelMappingPairs(
        [' gpt-4o-all ', 'claude-sonnet-latest', 'o3', 'gpt-4o-all'],
        'upstream',
        { type: 'strip-suffix', values: '-all, -latest' }
      )
    ).toEqual({
      pairs: [
        { from: 'gpt-4o', to: 'gpt-4o-all' },
        { from: 'claude-sonnet', to: 'claude-sonnet-latest' },
      ],
      unchanged: ['o3'],
      conflicts: [],
    })
  })

  test('stripping a vendor prefix reports models that collapse onto the same request name', () => {
    expect(
      deriveModelMappingPairs(
        ['openai/gpt-4o', 'azure/gpt-4o', 'anthropic/claude'],
        'upstream',
        { type: 'strip-prefix', values: 'openai/,azure/, anthropic/' }
      )
    ).toEqual({
      pairs: [
        { from: 'gpt-4o', to: 'openai/gpt-4o' },
        { from: 'claude', to: 'anthropic/claude' },
      ],
      unchanged: [],
      conflicts: ['azure/gpt-4o'],
    })
  })

  test('request names derive upstream names by adding an affix or replacing text', () => {
    expect(
      deriveModelMappingPairs(['gemini-2.5-flash'], 'request', {
        type: 'add-suffix',
        value: '-all',
      }).pairs
    ).toEqual([{ from: 'gemini-2.5-flash', to: 'gemini-2.5-flash-all' }])
    expect(
      deriveModelMappingPairs(['gpt-4o'], 'request', {
        type: 'add-prefix',
        value: 'openai/',
      }).pairs
    ).toEqual([{ from: 'gpt-4o', to: 'openai/gpt-4o' }])
    expect(
      deriveModelMappingPairs(['claude-3.5-sonnet'], 'upstream', {
        type: 'replace',
        find: '.',
        replaceWith: '-',
      }).pairs
    ).toEqual([{ from: 'claude-3-5-sonnet', to: 'claude-3.5-sonnet' }])
  })

  test('an empty replace search or an affix that strips the whole name produces no pair', () => {
    expect(
      deriveModelMappingPairs(['gpt-4o'], 'request', {
        type: 'replace',
        find: '',
        replaceWith: 'x',
      })
    ).toEqual({ pairs: [], unchanged: ['gpt-4o'], conflicts: [] })
    expect(
      deriveModelMappingPairs(['-all'], 'upstream', {
        type: 'strip-suffix',
        values: '-all',
      })
    ).toEqual({ pairs: [], unchanged: ['-all'], conflicts: [] })
  })
  // APIDUO:model-lowercase:BEGIN
  test('lowercasing derives request aliases from capitalized upstream names and skips names already lowercase', () => {
    expect(
      deriveModelMappingPairs(
        ['DeepSeek-V4-Pro', 'minimax-m4', 'Kimi-K3.1-Pro'],
        'upstream',
        { type: 'lowercase' }
      )
    ).toEqual({
      pairs: [
        { from: 'deepseek-v4-pro', to: 'DeepSeek-V4-Pro' },
        { from: 'kimi-k3.1-pro', to: 'Kimi-K3.1-Pro' },
      ],
      unchanged: ['minimax-m4'],
      conflicts: [],
    })
    expect(
      deriveModelMappingPairs(['DeepSeek-V4-Pro'], 'request', {
        type: 'lowercase',
      }).pairs
    ).toEqual([{ from: 'DeepSeek-V4-Pro', to: 'deepseek-v4-pro' }])
  })

  test('lowercasing reports models that collapse onto the same request name', () => {
    expect(
      deriveModelMappingPairs(['DeepSeek', 'DEEPSEEK'], 'upstream', {
        type: 'lowercase',
      })
    ).toEqual({
      pairs: [{ from: 'deepseek', to: 'DeepSeek' }],
      unchanged: [],
      conflicts: ['DEEPSEEK'],
    })
  })

  test('an unchanged model keeps its own request name against later aliases in either selection order', () => {
    const expected = {
      pairs: [],
      unchanged: ['deepseek'],
      conflicts: ['DeepSeek'],
    }
    expect(
      deriveModelMappingPairs(['deepseek', 'DeepSeek'], 'upstream', {
        type: 'lowercase',
      })
    ).toEqual(expected)
    expect(
      deriveModelMappingPairs(['DeepSeek', 'deepseek'], 'upstream', {
        type: 'lowercase',
      })
    ).toEqual(expected)
  })
  // APIDUO:model-lowercase:END
})

describe('mergeModelMappingPairs', () => {
  test('appends new request names and updates existing ones in place', () => {
    expect(
      mergeModelMappingPairs('{"gpt-4o":"old","o3":"o3-all"}', [
        { from: 'gpt-4o', to: 'gpt-4o-all' },
        { from: 'claude', to: 'claude-all' },
      ])
    ).toBe(
      '{\n  "gpt-4o": "gpt-4o-all",\n  "o3": "o3-all",\n  "claude": "claude-all"\n}'
    )
  })

  test('starts from an empty document and returns an empty string when nothing remains', () => {
    expect(mergeModelMappingPairs('  ', [{ from: 'a', to: 'b' }])).toBe(
      '{\n  "a": "b"\n}'
    )
    expect(mergeModelMappingPairs('', [])).toBe('')
  })

  test('refuses to merge into invalid or non-object documents', () => {
    expect(mergeModelMappingPairs('{not json', [{ from: 'a', to: 'b' }])).toBe(
      null
    )
    expect(mergeModelMappingPairs('["a"]', [{ from: 'a', to: 'b' }])).toBe(null)
    expect(mergeModelMappingPairs('{"a":1}', [{ from: 'a', to: 'b' }])).toBe(
      null
    )
  })
})

// APIDUO:model-lowercase:BEGIN
describe('analyzeModelMappingPairs', () => {
  const pair = { from: 'deepseek', to: 'DeepSeek' }

  test('passes pairs through when nothing in the saved mapping collides', () => {
    expect(analyzeModelMappingPairs('', [pair])).toEqual({
      pairs: [pair],
      overwrites: [],
      cycles: [],
      chains: [],
      affected: [],
    })
    expect(analyzeModelMappingPairs('{"other":"Other"}', [pair]).pairs).toEqual(
      [pair]
    )
    expect(
      analyzeModelMappingPairs('{"deepseek":"DeepSeek"}', [pair]).pairs
    ).toEqual([pair])
  })

  test('reports a request name already mapped to another upstream model unless overwriting is allowed', () => {
    const current = '{"deepseek":"old"}'
    expect(analyzeModelMappingPairs(current, [pair])).toMatchObject({
      pairs: [],
      overwrites: [{ pair, existing: 'old' }],
    })
    expect(
      analyzeModelMappingPairs(current, [pair], { allowOverwrite: true })
        .pairs
    ).toEqual([pair])
  })

  test('skips pairs that would close a mapping cycle', () => {
    expect(
      analyzeModelMappingPairs('{"DeepSeek":"deepseek"}', [pair])
    ).toMatchObject({
      pairs: [],
      cycles: [pair],
    })
  })

  test('skips pairs whose upstream name already resolves further through a chain', () => {
    expect(analyzeModelMappingPairs('{"DeepSeek":"B"}', [pair])).toMatchObject({
      pairs: [],
      chains: [{ pair, final: 'B' }],
    })
  })

  test('lists existing mappings that resolve to a different upstream model afterwards', () => {
    expect(
      analyzeModelMappingPairs('{"alias":"deepseek"}', [pair])
    ).toMatchObject({
      pairs: [pair],
      affected: [{ from: 'alias', before: 'deepseek', after: 'DeepSeek' }],
    })
  })

  test('treats an unreadable saved mapping as empty instead of throwing', () => {
    expect(analyzeModelMappingPairs('{not json', [pair]).pairs).toEqual([pair])
  })
})
// APIDUO:model-lowercase:END
