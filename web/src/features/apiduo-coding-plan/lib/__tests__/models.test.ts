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
import { describe, expect, it } from 'vitest'

import {
  modelCategoryOf,
  planDisplayModels,
  planModelPreview,
  uniqueModels,
} from '../models'

describe('planDisplayModels', () => {
  it('prefers resolved model names when the server resolved them', () => {
    expect(
      planDisplayModels({
        coding_models: ['qwen3.8-max', 'glm-5-4'],
        coding_model_prefixes: ['qwen3*', 'glm-5*'],
      })
    ).toEqual(['qwen3.8-max', 'glm-5-4'])
  })

  it('falls back to prefixes when coding_models is missing or empty', () => {
    expect(
      planDisplayModels({ coding_model_prefixes: ['qwen3*', 'glm-5*'] })
    ).toEqual(['qwen3*', 'glm-5*'])
    expect(
      planDisplayModels({
        coding_models: [],
        coding_model_prefixes: ['qwen3*'],
      })
    ).toEqual(['qwen3*'])
  })

  it('returns an empty list when neither field has entries', () => {
    expect(planDisplayModels({})).toEqual([])
  })
})

describe('planModelPreview', () => {
  it('picks one representative per prefix family before filling by catalog order', () => {
    const models = [
      'glm-5-4',
      'qwen3.5-omni-plus',
      'qwen3.5-plus',
      'qwen3.6-plus',
      'qwen3.7-max',
      'qwen3.7-plus',
      'qwen3.8-flash-agent',
    ]
    expect(
      planModelPreview(
        { coding_models: models, coding_model_prefixes: ['qwen3*', 'glm-5*'] },
        3
      )
    ).toEqual(['qwen3.5-omni-plus', 'glm-5-4', 'qwen3.5-plus'])
  })

  it('returns every model when the list fits in the limit', () => {
    expect(
      planModelPreview(
        {
          coding_models: ['qwen3.8-max', 'glm-5-4'],
          coding_model_prefixes: ['qwen3*', 'glm-5*'],
        },
        6
      )
    ).toEqual(['qwen3.8-max', 'glm-5-4'])
  })
})

describe('modelCategoryOf', () => {
  it('defaults to language when metadata is missing', () => {
    expect(modelCategoryOf('glm-5-4')).toBe('language')
    expect(modelCategoryOf('qwen3.5-omni-plus', {})).toBe('language')
  })

  it('derives embedding, vision and speech categories from capabilities, modalities or names', () => {
    expect(
      modelCategoryOf('qwen-embedding-4', { capabilities: ['embedding'] })
    ).toBe('embedding')
    expect(modelCategoryOf('bge-rerank-v3')).toBe('embedding')
    expect(
      modelCategoryOf('qwen-vl-max', { input_modalities: ['text', 'image'] })
    ).toBe('vision')
    expect(modelCategoryOf('glm-5-vision', { capabilities: ['vision'] })).toBe(
      'vision'
    )
    expect(modelCategoryOf('cosyvoice', { output_modalities: ['audio'] })).toBe(
      'speech'
    )
    expect(modelCategoryOf('whisper-large-v3')).toBe('speech')
  })
})

describe('uniqueModels', () => {
  it('dedupes names, trims whitespace and keeps insertion order', () => {
    expect(uniqueModels([' glm-5-4 ', 'qwen4-max', 'glm-5-4', ''])).toEqual([
      'glm-5-4',
      'qwen4-max',
    ])
  })
})
