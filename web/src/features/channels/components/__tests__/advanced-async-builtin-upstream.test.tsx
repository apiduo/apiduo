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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, test } from 'vitest'

import { AdvancedAsyncEditorDialog } from '../dialogs/advanced-async-editor-dialog'

const builtinValue = JSON.stringify({
  protocol: 'images',
  upstream: 'mps',
  upstream_config: {
    bucket: 'chaofen-1436636638',
    region: 'ap-guangzhou',
    object_prefix: 'apiduo/sr/',
  },
  incoming_paths: ['/async/v1/images/generations'],
  submit: { upstream_path: '', method: 'POST', content_type: 'json' },
  query: {
    upstream_path: '',
    method: 'POST',
    task_id_param: 'task_id',
    task_id_location: 'query',
  },
  fields: { task_id_path: [], status_path: [] },
  sync_bridge: { enabled: true, max_wait_seconds: 180 },
})

describe('AdvancedAsyncEditorDialog with the Ark template', () => {
  // 空配置打开即方舟模板：没有一串待填的空格，也没有红字提示。
  test('an empty config opens on the Ark template with the wire fields folded away', () => {
    render(
      <AdvancedAsyncEditorDialog
        open
        onOpenChange={() => {}}
        value=''
        onSave={() => {}}
      />
    )

    const driver = screen.getByRole('combobox', { name: /Upstream driver/i })
    expect((driver as HTMLSelectElement).value).toBe('ark')
    // 第一项就是方舟：运营不需要先认出「自定义报文」再去理解报文形状。
    expect(
      Array.from((driver as HTMLSelectElement).options)[0].textContent
    ).toBe('Ark task API')
    expect(screen.queryByText('Upstream driver')).toBeTruthy()
    // 模板模式下没有可手填的报文输入，也没有需要展开的字段映射。
    expect(
      screen.queryByDisplayValue('/api/v3/contents/generations/tasks')
    ).toBeNull()
    expect(screen.queryByText('Field paths and status mapping')).toBeNull()
    expect(
      screen.getAllByText(
        (_, node) =>
          node?.tagName === 'DD' &&
          (node.textContent || '').includes(
            'POST /api/v3/contents/generations/tasks'
          )
      ).length
    ).toBeGreaterThan(0)
    expect(screen.queryByText('Save changes')).toBeTruthy()
  })

  // 切到自定义报文只解锁输入，模板填好的值原样保留。
  test('switching to the custom wire format keeps the template values', async () => {
    const user = userEvent.setup()
    render(
      <AdvancedAsyncEditorDialog
        open
        onOpenChange={() => {}}
        value=''
        onSave={() => {}}
      />
    )

    await user.click(
      screen.getByRole('button', { name: 'Switch to custom wire format' })
    )

    const driver = screen.getByRole('combobox', { name: /Upstream driver/i })
    expect((driver as HTMLSelectElement).value).toBe('custom')
    expect(
      screen.getByDisplayValue('/api/v3/contents/generations/tasks')
    ).toBeTruthy()
    expect(
      screen.getByDisplayValue('/api/v3/contents/generations/tasks/{task_id}')
    ).toBeTruthy()
  })
})

describe('AdvancedAsyncEditorDialog with a built-in upstream', () => {
  test('the driver settings are editable and the hand-written wire format is hidden', () => {
    render(
      <AdvancedAsyncEditorDialog
        open
        onOpenChange={() => {}}
        value={builtinValue}
        onSave={() => {}}
      />
    )

    // 驱动的参数要看得见、改得了。
    expect(screen.getByDisplayValue('chaofen-1436636638')).toBeTruthy()
    expect(screen.getByDisplayValue('ap-guangzhou')).toBeTruthy()

    // 内置模式下 submit/query 由驱动提供，再摆一排空输入只会让人以为没配完。
    expect(screen.queryByText('Upstream submit')).toBeNull()
    expect(screen.queryByText('Field paths and status mapping')).toBeNull()
  })

  // 线上首测：选中驱动后表单立刻变红，提示 sync_bridge.max_wait_seconds
  // 必须在 1..300 之间，而输入框是空的 —— 用户不知道该填什么。
  test('turning the sync bridge on seeds a valid wait budget', async () => {
    const user = userEvent.setup()
    const withoutBridge = JSON.stringify({
      ...JSON.parse(builtinValue),
      sync_bridge: undefined,
    })
    render(
      <AdvancedAsyncEditorDialog
        open
        onOpenChange={() => {}}
        value={withoutBridge}
        onSave={() => {}}
      />
    )
    await user.click(screen.getByRole('switch', { name: 'Sync bridge' }))
    const wait = screen.getByRole('spinbutton', { name: /Max wait/i })
    expect((wait as HTMLInputElement).value).toBe('180')
  })

  // 预设会把 images 的上游路径写进 submit/query；内置模式下那两段不生效，
  // 留着会触发「使用上游路径时必须填 Base URL」，渠道创建不了。
  test('switching to the built-in driver clears the preset wire paths', async () => {
    const user = userEvent.setup()
    const custom = JSON.stringify({
      protocol: 'images',
      incoming_paths: ['/v1/images/generations/async'],
      submit: { upstream_path: '/v1/images/generations', method: 'POST' },
      query: {
        upstream_path: '/v1/images/generations/{task_id}',
        method: 'GET',
        task_id_param: 'task_id',
        task_id_location: 'path',
      },
      fields: { task_id_path: ['id'], status_path: ['status'] },
    })
    render(
      <AdvancedAsyncEditorDialog
        open
        onOpenChange={() => {}}
        value={custom}
        onSave={() => {}}
      />
    )
    await user.selectOptions(
      screen.getByRole('combobox', { name: /Upstream driver/i }),
      'mps'
    )
    await user.click(screen.getByRole('tab', { name: 'Full JSON' }))
    const areas = Array.from(document.querySelectorAll('textarea'))
    const json = areas
      .map((area) => area.value)
      .find((text) => text.startsWith('{'))
    expect(json).toBeTruthy()
    const parsed = JSON.parse(json as string)
    expect(parsed.upstream).toBe('mps')
    expect(parsed.submit.upstream_path).toBe('')
    expect(parsed.query.upstream_path).toBe('')
  })
})
