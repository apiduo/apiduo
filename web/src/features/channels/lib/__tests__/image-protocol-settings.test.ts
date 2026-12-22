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
  readImageProtocol,
  writeImageProtocol,
} from '../image-protocol-settings'

describe('readImageProtocol', () => {
  it('没有配置时返回 null', () => {
    expect(readImageProtocol(undefined)).toBeNull()
    expect(readImageProtocol('{}')).toBeNull()
    expect(readImageProtocol('not json')).toBeNull()
  })

  // 0.0.74 之前存储值写的是型号名。后端在读取侧兼容了（否则请求 400），
  // 前端不归一的话下拉找不到匹配项，界面会直接显示一个裸的 `seedream`。
  it('旧型号名归一成协议名', () => {
    const legacy = (upstream: string) =>
      readImageProtocol(
        JSON.stringify({ image_protocol: { enabled: true, upstream } })
      )?.upstream
    expect(legacy('seedream')).toBe('ark')
    expect(legacy('gpt-image-2')).toBe('openai')
    expect(legacy(' ARK ')).toBe('ark')
    expect(legacy('openai')).toBe('openai')
  })

  it('读取启用态与从端点，缺 upstream 时回落到默认布局', () => {
    const config = readImageProtocol(
      JSON.stringify({
        image_protocol: {
          enabled: true,
          edit_path: ' /v1/images/custom-edits ',
        },
      })
    )
    expect(config).toEqual({
      enabled: true,
      upstream: 'ark',
      edit_path: '/v1/images/custom-edits',
    })
  })

  // primary_path 不再是协议字段：主端点只有 settings.primary_endpoint 一处。
  // 老配置里残留的值读的时候就丢掉，不能让它再影响界面。
  it('忽略历史 primary_path', () => {
    const config = readImageProtocol(
      JSON.stringify({
        image_protocol: { enabled: true, primary_path: '/v1/images/legacy' },
      })
    )
    expect(config).not.toBeNull()
    expect(config as unknown as Record<string, unknown>).not.toHaveProperty(
      'primary_path'
    )
  })
})

describe('writeImageProtocol', () => {
  it('启用时剪掉空路径并保留其它设置', () => {
    const next = JSON.parse(
      writeImageProtocol(
        JSON.stringify({ primary_endpoint: '/v1/images/generations' }),
        {
          enabled: true,
          upstream: 'openai',
          edit_path: '/v1/images/edits',
        }
      )
    )
    expect(next.primary_endpoint).toBe('/v1/images/generations')
    expect(next.image_protocol).toEqual({
      enabled: true,
      upstream: 'openai',
      edit_path: '/v1/images/edits',
    })
  })

  it('关闭时删键而不是写 enabled:false', () => {
    const raw = JSON.stringify({
      image_protocol: { enabled: true, upstream: 'ark' },
      primary_endpoint: '/v1/images/generations',
    })
    const next = JSON.parse(writeImageProtocol(raw, null))
    expect('image_protocol' in next).toBe(false)
    expect(next.primary_endpoint).toBe('/v1/images/generations')
  })

  it('空上游回落默认值', () => {
    const next = JSON.parse(writeImageProtocol('{}', { enabled: true }))
    expect(next.image_protocol.upstream).toBe('ark')
  })

  // Gemini 是第三种协议形状：模型与动词在路径里，主端点仍然只有一个。
  it('gemini 上游往返保留协议名', () => {
    const raw = writeImageProtocol('{}', { enabled: true, upstream: 'gemini' })
    expect(readImageProtocol(raw)?.upstream).toBe('gemini')
    expect(JSON.parse(raw).primary_endpoint).toBeUndefined()
  })
})

describe('image_protocol.enhance', () => {
  const base = { enabled: true, upstream: 'ark' as const }

  it('读写往返保留编排', () => {
    const raw = writeImageProtocol('{}', {
      ...base,
      enhance: {
        enabled: true,
        max_output: 4096,
        timeout_seconds: 120,
        steps: [
          { model: 'super-resolution', size: 'target', prompt: 'none' },
          {
            model: 'watermark-removal',
            size: 'none',
            prompt: 'fixed',
            prompt_value: 'remove watermark',
          },
        ],
      },
    })
    expect(readImageProtocol(raw)?.enhance).toEqual({
      enabled: true,
      max_output: 4096,
      timeout_seconds: 120,
      steps: [
        {
          model: 'super-resolution',
          size: 'target',
          prompt: 'none',
          prompt_value: '',
        },
        {
          model: 'watermark-removal',
          size: 'none',
          prompt: 'fixed',
          prompt_value: 'remove watermark',
        },
      ],
    })
  })

  // 白名单重建最容易出的错：字段能输入、一保存就被剪掉，读回来显示未设置。
  // 这里锁住 base_max_size 与步骤级 group 的往返。
  it('读写往返保留基座上限与步骤分组', () => {
    const raw = writeImageProtocol('{}', {
      ...base,
      enhance: {
        enabled: true,
        max_output: 8192,
        base_max_size: 4096,
        timeout_seconds: 300,
        steps: [
          {
            model: 'super-resolution',
            group: 'default',
            size: 'target',
            prompt: 'none',
          },
        ],
      },
    })
    const stored = JSON.parse(raw).image_protocol.enhance
    expect(stored.base_max_size).toBe(4096)
    expect(stored.steps[0].group).toBe('default')

    const read = readImageProtocol(raw)?.enhance
    expect(read?.base_max_size).toBe(4096)
    expect(read?.steps?.[0].group).toBe('default')
  })

  it('面积准入上限读写往返保留且旧配置不新增键', () => {
    const current = JSON.stringify({
      image_protocol: {
        enabled: true,
        upstream: 'ark',
        enhance: {
          enabled: true,
          max_output: 12000,
          max_output_pixels: 100000000,
          base_max_size: 4096,
          steps: [{ model: 'super-resolution', size: 'target' }],
        },
      },
    })
    const read = readImageProtocol(current)
    expect(read?.enhance).toHaveProperty('max_output_pixels', 100000000)
    const saved = JSON.parse(writeImageProtocol(current, read))
    expect(saved.image_protocol.enhance.max_output_pixels).toBe(100000000)

    const legacy = readImageProtocol(
      JSON.stringify({
        image_protocol: {
          enabled: true,
          enhance: { enabled: true, steps: [{ model: 'sr' }] },
        },
      })
    )
    expect(legacy?.enhance).not.toHaveProperty('max_output_pixels')
    expect(
      JSON.parse(writeImageProtocol('{}', legacy)).image_protocol.enhance
    ).not.toHaveProperty('max_output_pixels')
  })

  it('没开或没有步骤时不落键', () => {
    const off = JSON.parse(
      writeImageProtocol('{}', {
        ...base,
        enhance: { enabled: false, steps: [{ model: 'x' }] },
      })
    )
    expect('enhance' in off.image_protocol).toBe(false)

    const empty = JSON.parse(
      writeImageProtocol('{}', {
        ...base,
        enhance: { enabled: true, steps: [] },
      })
    )
    expect('enhance' in empty.image_protocol).toBe(false)
  })

  // 开关打开时第一步还没填模型。若在这里把它丢掉，写回就没有 enhance 键，
  // 读回来是 null，开关永远打不开 —— 实测在渠道编辑页上就是这个表现。
  it('未填模型的步骤保留，超过上限被截断', () => {
    const raw = writeImageProtocol('{}', {
      ...base,
      enhance: {
        enabled: true,
        steps: [
          { model: '  ' },
          { model: 'a' },
          { model: 'b' },
          { model: 'c' },
        ],
      },
    })
    const steps = JSON.parse(raw).image_protocol.enhance.steps
    expect(steps.map((s: { model: string }) => s.model)).toEqual(['', 'a'])
  })

  it('开关刚打开（空模型 + 零配额）也能往返', () => {
    const raw = writeImageProtocol('{}', {
      ...base,
      enhance: {
        enabled: true,
        steps: [{ model: '', size: 'target', prompt: 'none' }],
      },
    })
    expect(readImageProtocol(raw)?.enhance?.enabled).toBe(true)
    expect(readImageProtocol(raw)?.enhance?.steps).toHaveLength(1)
  })

  // 选中 fixed 后输入框才渲染，所以写回不能用「文本为空」把选中态打回 none，
  // 否则「固定文本」永远点不中；空文本不落 prompt_value 键，缺文本由后端拒绝保存。
  it('fixed 文本未填时保留选中态且不落空文本键', () => {
    const raw = writeImageProtocol('{}', {
      ...base,
      enhance: { enabled: true, steps: [{ model: 'a', prompt: 'fixed' }] },
    })
    const step = JSON.parse(raw).image_protocol.enhance.steps[0]
    expect(step.prompt).toBe('fixed')
    expect('prompt_value' in step).toBe(false)
    // 回读后仍是 fixed，编辑器据此渲染指令输入框。
    expect(readImageProtocol(raw)?.enhance?.steps?.[0]).toMatchObject({
      prompt: 'fixed',
      prompt_value: '',
    })
  })

  it('缺省 size/prompt 归一成 target/none，非法数字回落 0 且不落键', () => {
    const raw = writeImageProtocol('{}', {
      ...base,
      enhance: {
        enabled: true,
        max_output: Number.NaN,
        steps: [{ model: 'a' }],
      },
    })
    const enhance = JSON.parse(raw).image_protocol.enhance
    expect(enhance.steps[0]).toEqual({
      model: 'a',
      size: 'target',
      prompt: 'none',
    })
    expect('max_output' in enhance).toBe(false)
  })

  it('读取时把未知 size/prompt 收敛成合法值', () => {
    const config = readImageProtocol(
      JSON.stringify({
        image_protocol: {
          enabled: true,
          upstream: 'ark',
          enhance: {
            enabled: true,
            steps: [{ model: 'a', size: 'CAP', prompt: 'inherit' }],
          },
        },
      })
    )
    expect(config?.enhance?.steps?.[0]).toMatchObject({
      size: 'target',
      prompt: 'none',
    })
  })
})
