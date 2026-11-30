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
})
