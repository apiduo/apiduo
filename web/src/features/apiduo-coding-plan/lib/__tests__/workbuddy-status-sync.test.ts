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
import { QueryClient } from '@tanstack/react-query'
import { afterEach, beforeEach, describe, expect, test } from 'vitest'

import { api } from '@/lib/api'
import { ensureStatus } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

type ApiMethod = (url: string) => Promise<{ data: unknown }>
type MockableApi = { get: ApiMethod }

const apiClient = api as unknown as MockableApi
const originalGet = apiClient.get

function stubStatus(status: Record<string, unknown>): void {
  apiClient.get = async (url) => {
    if (url !== '/api/status') throw new Error(`Unexpected GET ${url}`)
    return { data: { success: true, data: status } }
  }
}

beforeEach(() => {
  window.localStorage.clear()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(() => {
  apiClient.get = originalGet
  window.localStorage.clear()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

/** /api/status 下发的 coding_plan_workbuddy_link 会规范化后落进 system-config-store。 */
describe('workbuddy deep link status sync', () => {
  test('syncs the admin-configured templates into the system config', async () => {
    stubStatus({
      system_name: 'wb',
      coding_plan_workbuddy_link: {
        url_template: '  workbuddy://task?prompt={prompt}  ',
        prompt_template: '\n网关：{base_url}\n',
      },
    })

    await ensureStatus(new QueryClient())

    expect(
      useSystemConfigStore.getState().config.codingPlanWorkBuddyLink
    ).toEqual({
      url_template: 'workbuddy://task?prompt={prompt}',
      prompt_template: '网关：{base_url}',
    })
  })

  test('falls back to empty templates when the field is absent', async () => {
    useSystemConfigStore.getState().setConfig({
      codingPlanWorkBuddyLink: {
        url_template: 'stale',
        prompt_template: 'stale',
      },
    })
    stubStatus({ system_name: 'plain' })

    await ensureStatus(new QueryClient())

    expect(
      useSystemConfigStore.getState().config.codingPlanWorkBuddyLink
    ).toEqual({ url_template: '', prompt_template: '' })
  })
})
