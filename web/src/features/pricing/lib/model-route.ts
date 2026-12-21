/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import type { PricingModel } from '../types'

/**
 * How a URL segment found its model. `exact` is the only kind that needs no
 * rewrite; every other kind is canonicalised to the main model name.
 */
export type ModelRouteMatchKind = 'exact' | 'case' | 'alias' | 'prefix'

export type ModelRouteMatch = {
  model: PricingModel
  kind: ModelRouteMatchKind
}

const normalize = (value: string) => value.trim().toLowerCase()

/**
 * Resolve `/pricing/<segment>` to a model.
 *
 * The order is deliberate:
 *   1. exact        — a page always renders what its URL says
 *   2. case         — model names are mixed case upstream (`HappyHorse`)
 *   3. alias        — callers copy the upstream name (`mj-v7`), which the plaza
 *                     folds into its main row and therefore hides
 *   4. unique prefix — `deepseek` is a reasonable thing to type
 *
 * Ambiguity is a miss, never a guess: sending someone to another model's price
 * page is worse than telling them it is not here. That is also why a prefix
 * only resolves when every candidate points at the same model.
 */
export function resolveModelRoute(
  models: PricingModel[] | undefined,
  segment: string | undefined
): ModelRouteMatch | null {
  const requested = (segment ?? '').trim()
  if (!requested || !models || models.length === 0) return null

  const exact = models.find((model) => model.model_name === requested)
  if (exact) return { model: exact, kind: 'exact' }

  const lower = normalize(requested)

  const caseMatches = models.filter(
    (model) => normalize(model.model_name) === lower
  )
  if (caseMatches.length === 1) return { model: caseMatches[0], kind: 'case' }

  const aliasMatches = models.filter((model) =>
    (model.aliases ?? []).some((alias) => normalize(alias) === lower)
  )
  if (aliasMatches.length === 1)
    {return { model: aliasMatches[0], kind: 'alias' }}

  const prefixMatches = models.filter(
    (model) =>
      normalize(model.model_name).startsWith(lower) ||
      (model.aliases ?? []).some((alias) => normalize(alias).startsWith(lower))
  )
  if (prefixMatches.length === 1) {
    return { model: prefixMatches[0], kind: 'prefix' }
  }

  return null
}

/**
 * Closest models for a segment that did not resolve, best first.
 *
 * This is a suggestion list, not a search: the scoring puts "starts with" above
 * "contains" so typing `deepseek` offers `deepseek-chat` before a model that
 * merely mentions deepseek in its description.
 */
export function suggestModels(
  models: PricingModel[] | undefined,
  segment: string | undefined,
  limit = 5
): PricingModel[] {
  const query = normalize(segment ?? '')
  if (!query || !models) return []

  const scored: { model: PricingModel; score: number }[] = []
  for (const model of models) {
    const name = normalize(model.model_name)
    const aliases = (model.aliases ?? []).map(normalize)
    let score = -1
    if (name.startsWith(query)) score = 0
    else if (aliases.some((alias) => alias.startsWith(query))) score = 1
    else if (name.includes(query)) score = 2
    else if (aliases.some((alias) => alias.includes(query))) score = 3
    else if (normalize(model.vendor_name ?? '').includes(query)) score = 4
    if (score >= 0) scored.push({ model, score })
  }

  return scored
    .sort(
      (a, b) =>
        a.score - b.score ||
        a.model.model_name.localeCompare(b.model.model_name)
    )
    .slice(0, limit)
    .map((entry) => entry.model)
}
