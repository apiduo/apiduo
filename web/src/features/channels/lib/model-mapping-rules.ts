export type ModelMappingPair = {
  /** Request model name that users call. */
  from: string
  /** Upstream model name sent to the provider. */
  to: string
}

/** Which side of the mapping the selected model names belong to. */
export type ModelMappingDirection = 'upstream' | 'request'

/**
 * A naming rule applied to the selected names to derive the other side of the
 * mapping. `strip-*` rules accept several comma-separated affixes and remove
 * the first one that matches. The backend matches mapping keys exactly, so
 * rules are expanded on the client into explicit pairs before saving.
 */
export type ModelMappingRule =
  | { type: 'strip-prefix'; values: string }
  | { type: 'strip-suffix'; values: string }
  | { type: 'add-prefix'; value: string }
  | { type: 'add-suffix'; value: string }
  | { type: 'replace'; find: string; replaceWith: string }
  // APIDUO:model-lowercase:BEGIN 上游常见首字母大写模型名（如 DeepSeek-V4-Pro），按小写归一后作为用户可调用名
  | { type: 'lowercase' }
  // APIDUO:model-lowercase:END

export type ModelMappingDerivation = {
  pairs: ModelMappingPair[]
  /** Selected models the rule left unchanged; they produce no mapping. */
  unchanged: string[]
  /** Selected models whose request name is already taken by an earlier pair. */
  conflicts: string[]
}

export function deriveModelMappingPairs(
  models: readonly string[],
  direction: ModelMappingDirection,
  rule: ModelMappingRule
): ModelMappingDerivation {
  const seen = new Set<string>()
  const requestNames = new Set<string>()
  const result: ModelMappingDerivation = {
    pairs: [],
    unchanged: [],
    conflicts: [],
  }
  const affixes =
    'values' in rule
      ? rule.values
          .split(',')
          .map((value) => value.trim())
          .filter(Boolean)
      : []
  // APIDUO:model-lowercase:BEGIN
  // An unchanged model keeps its own request name, so derive every name first
  // and let those names claim themselves whatever the selection order is.
  const derivedNames = models
    .map((raw) => raw.trim())
    .filter((model) => model.length > 0)
    .map((model) => {
      let derived = model
      if (rule.type === 'strip-prefix') {
        const prefix = affixes.find((affix) => model.startsWith(affix))
        if (prefix) derived = model.slice(prefix.length)
      } else if (rule.type === 'strip-suffix') {
        const suffix = affixes.find((affix) => model.endsWith(affix))
        if (suffix) derived = model.slice(0, -suffix.length)
      } else if (rule.type === 'add-prefix') {
        derived = `${rule.value}${model}`
      } else if (rule.type === 'add-suffix') {
        derived = `${model}${rule.value}`
      } else if (rule.type === 'lowercase') {
        derived = model.toLowerCase()
      } else if (rule.find) {
        derived = model.replaceAll(rule.find, rule.replaceWith)
      }
      return { model, derived: derived.trim() }
    })
  const keptNames = new Set<string>()
  if (direction === 'upstream') {
    for (const { model, derived } of derivedNames) {
      if (!derived || derived === model) keptNames.add(model)
    }
  }
  for (const { model, derived } of derivedNames) {
    if (seen.has(model)) continue
    seen.add(model)
    if (!derived || derived === model) {
      result.unchanged.push(model)
      continue
    }
    const pair =
      direction === 'upstream'
        ? { from: derived, to: model }
        : { from: model, to: derived }
    if (requestNames.has(pair.from) || keptNames.has(pair.from)) {
      result.conflicts.push(model)
      continue
    }
    requestNames.add(pair.from)
    result.pairs.push(pair)
  }
  // APIDUO:model-lowercase:END
  return result
}

/**
 * Merges pairs into a model-mapping JSON document. Existing request names keep
 * their position and receive the new upstream name; new pairs are appended.
 * Returns `null` when the current document is not a valid mapping object.
 */
export function mergeModelMappingPairs(
  current: string,
  pairs: readonly ModelMappingPair[]
): string | null {
  const mapping: Record<string, string> = {}
  const trimmed = current.trim()
  if (trimmed) {
    let parsed: unknown
    try {
      parsed = JSON.parse(trimmed)
    } catch {
      return null
    }
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null
    }
    for (const [key, value] of Object.entries(parsed)) {
      if (typeof value !== 'string') return null
      mapping[key] = value
    }
  }
  for (const pair of pairs) {
    mapping[pair.from] = pair.to
  }
  if (Object.keys(mapping).length === 0) return ''
  return JSON.stringify(mapping, null, 2)
}

// APIDUO:model-lowercase:BEGIN
export type ModelMappingAnalysis = {
  /** Derived pairs that can be merged without replacing or looping existing mappings. */
  pairs: ModelMappingPair[]
  /** Pairs whose request name is already mapped to a different upstream model. */
  overwrites: Array<{ pair: ModelMappingPair; existing: string }>
  /** Pairs that would make following the mapping revisit a request name. */
  cycles: ModelMappingPair[]
  /** Pairs whose upstream name resolves further through an existing mapping. */
  chains: Array<{ pair: ModelMappingPair; final: string }>
  /** Existing request names whose resolved upstream model changes after the pairs apply. */
  affected: Array<{ from: string; before: string; after: string }>
}

function resolveModelMappingTarget(
  mapping: ReadonlyMap<string, string>,
  start: string
): string {
  let current = start
  const visited = new Set<string>()
  while (!visited.has(current)) {
    visited.add(current)
    const next = mapping.get(current)
    if (!next || next === current) break
    current = next
  }
  return current
}

/**
 * Checks derived pairs against the saved mapping before they are merged: the
 * backend resolves mapping keys exactly and follows chains, so a new alias can
 * shadow an existing entry, redirect another alias, or close a cycle that fails
 * at relay time. `allowOverwrite` keeps the "change upstream model names" task
 * able to replace the upstream target of a request name on purpose.
 */
export function analyzeModelMappingPairs(
  current: string,
  pairs: readonly ModelMappingPair[],
  options: { allowOverwrite?: boolean } = {}
): ModelMappingAnalysis {
  const existing = new Map<string, string>()
  const trimmed = current.trim()
  if (trimmed) {
    let parsed: unknown
    try {
      parsed = JSON.parse(trimmed)
    } catch {
      parsed = null
    }
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      for (const [key, value] of Object.entries(parsed)) {
        if (typeof value === 'string') existing.set(key, value)
      }
    }
  }
  const result: ModelMappingAnalysis = {
    pairs: [],
    overwrites: [],
    cycles: [],
    chains: [],
    affected: [],
  }
  const merged = new Map(existing)
  for (const pair of pairs) {
    const currentTarget = existing.get(pair.from)
    if (
      currentTarget !== undefined &&
      currentTarget !== pair.to &&
      !options.allowOverwrite
    ) {
      result.overwrites.push({ pair, existing: currentTarget })
      continue
    }
    if (currentTarget === pair.to) {
      // Same mapping already saved; keep the pair so the model list still syncs.
      merged.set(pair.from, pair.to)
      result.pairs.push(pair)
      continue
    }
    // Follow the chain from the new upstream name to find cycles and redirects.
    const visited = new Set<string>([pair.from])
    let final = pair.to
    let cycle = false
    for (;;) {
      if (visited.has(final)) {
        cycle = true
        break
      }
      visited.add(final)
      const next = merged.get(final)
      if (!next || next === final) break
      final = next
    }
    if (cycle) {
      result.cycles.push(pair)
      continue
    }
    if (final !== pair.to) {
      result.chains.push({ pair, final })
      continue
    }
    merged.set(pair.from, pair.to)
    result.pairs.push(pair)
  }
  for (const key of existing.keys()) {
    const before = resolveModelMappingTarget(existing, key)
    const after = resolveModelMappingTarget(merged, key)
    if (before !== after) result.affected.push({ from: key, before, after })
  }
  return result
}
// APIDUO:model-lowercase:END
