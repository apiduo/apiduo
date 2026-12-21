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
import { afterEach, expect, it, vi } from 'vitest'

import { editImages, generateImages } from '../image/api'
import { createVideoTask } from '../video/api'

vi.mock('@/lib/api', () => ({ getFreshAuthHeaders: async () => ({}) }))

const options = {
  group: 'vip',
  model: 'image-model',
  prompt: 'sunrise',
  n: 1,
  size: '1024x1024',
}
const url = 'https://example.com/a.png'

afterEach(() => vi.unstubAllGlobals())

it('sends the selected group in image generation, multipart editing and video requests', async () => {
  const fetch = vi.fn<typeof globalThis.fetch>(async () => Response.json({}))
  vi.stubGlobal('fetch', fetch)
  await generateImages(options)
  await editImages({
    ...options,
    files: [new File(['image'], 'reference.png')],
  })
  await createVideoTask({ ...options, duration: 6, resolution: '1280x720' })

  const [[imagePath, image], [editPath, edit], [videoPath, video]] =
    fetch.mock.calls
  expect([imagePath, editPath, videoPath]).toEqual([
    '/pg/images/generations',
    '/pg/images/edits',
    '/pg/video/generations',
  ])
  expect(JSON.parse(String(image?.body)).group).toBe('vip')
  const form = edit?.body
  expect(form).toBeInstanceOf(FormData)
  expect((form as FormData).get('group')).toBe('vip')
  expect(JSON.parse(String(video?.body)).group).toBe('vip')
})

it.each([
  { name: 'single object', data: { url }, items: [{ url }] },
  {
    name: 'array',
    data: [
      { url, b64_json: 'unused' },
      { b64_json: 'YWJj', revised_prompt: 'sky' },
    ],
    items: [
      { url },
      { url: 'data:image/png;base64,YWJj', revisedPrompt: 'sky' },
    ],
  },
  { name: 'empty array', data: [], items: [] },
  {
    name: 'base64 data URL',
    data: { b64_json: 'data:image/webp;base64,YWJj' },
    items: [{ url: 'data:image/webp;base64,YWJj' }],
  },
])('returns the image items from a $name response', async ({ data, items }) => {
  vi.stubGlobal('fetch', async () => Response.json({ data }))
  expect((await generateImages(options)).items).toEqual(items)
})
