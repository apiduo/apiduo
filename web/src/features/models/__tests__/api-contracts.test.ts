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
import { describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  deleteModelContract,
  getModelContract,
  listContractTemplates,
  previewModelContract,
  saveModelContract,
} from '../api-contracts'

const base = '/api/apiduo/model-contracts'
const template = 'images.generate@1'
const delta = { params: { n: { max: 4 } } }
const row = { model_id: 7, template, revision: 2 }
const view = { model_id: 7, contract: { ...row, delta } }

describe('model contract API', () => {
  it('unwraps the template list and decodes a serialized row delta without changing object deltas on save', async () => {
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValueOnce({
        data: {
          success: true,
          message: '',
          data: { templates: [{ id: template }] },
        },
      })
      .mockResolvedValueOnce({
        data: {
          success: true,
          message: '',
          data: {
            model_id: 7,
            contract: { ...row, delta: JSON.stringify(delta) },
          },
        },
      })
    const put = vi.spyOn(api, 'put').mockResolvedValueOnce({
      data: { success: true, message: '', data: view },
    })
    expect(await listContractTemplates()).toEqual([{ id: template }])
    expect(get).toHaveBeenCalledWith(`${base}/templates`)
    expect(await getModelContract(7)).toEqual(view)
    expect(get).toHaveBeenCalledWith(base, { params: { model_id: 7 } })
    const update = { expected_revision: 1, template, delta }
    expect(await saveModelContract(7, update)).toEqual(view)
    expect(put).toHaveBeenCalledWith(`${base}/7`, update)
  })
  it('requests a selected operation while preserving a different saved override and diagnostics', async () => {
    const selected = {
      ...view,
      selected_operation: 'audio.speech',
      override_operation: 'images.generate',
      can_save_independently: false,
      diagnostics: [
        { code: 'LIMIT', severity: 'warn', message: 'Check the limit.' },
      ],
    }
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValueOnce({ data: { success: true, data: selected } })
    expect(await getModelContract(7, 'audio.speech')).toEqual(selected)
    expect(get).toHaveBeenCalledWith(base, {
      params: { model_id: 7, operation: 'audio.speech' },
    })
  })
  it('preserves a successful preview response with validation issues', async () => {
    const result = {
      valid: false,
      errors: [
        {
          code: 'RANGE_LOOSENS',
          field: 'params.n.max',
          message: 'Too high',
          hint: 'Decrease max.',
        },
      ],
    }
    const post = vi.spyOn(api, 'post').mockResolvedValueOnce({
      data: { success: true, message: '', data: result },
    })
    const body = { model_id: 7, template, delta }
    expect(await previewModelContract(body)).toEqual(result)
    expect(post).toHaveBeenCalledWith(`${base}/preview`, body)
  })
  it('sends the revision on delete and propagates HTTP errors unchanged', async () => {
    const conflict = {
      response: {
        status: 409,
        data: {
          success: false,
          code: 'MODEL_CONTRACT_CONFLICT',
          current_revision: 3,
          message: 'Conflict',
        },
      },
    }
    const remove = vi.spyOn(api, 'delete').mockRejectedValueOnce(conflict)
    await expect(deleteModelContract(7, 2)).rejects.toBe(conflict)
    expect(remove).toHaveBeenCalledWith(`${base}/7`, {
      params: { expected_revision: 2 },
    })
  })
})
