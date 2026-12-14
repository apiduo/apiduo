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
import { describe, expect, test } from 'vitest'

import { channelSchema, type AdvancedAsyncBillingFactor } from '../../types'
import {
  ADVANCED_ASYNC_SYNC_BRIDGE_MAX_WAIT_SECONDS,
  ADVANCED_ASYNC_SYNC_BRIDGE_MIN_POLL_MS,
  ADVANCED_ASYNC_UPSTREAMS,
  applyAdvancedAsyncProtocol,
  applyAdvancedAsyncUpstream,
  createAdvancedAsyncConfig,
  detectAdvancedAsyncUpstream,
  parseAdvancedAsyncConfig,
  stringifyAdvancedAsyncConfig,
  validateAdvancedAsyncConfig,
} from '../advanced-async'
import {
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToUpdatePayload,
} from '../channel-form'

const resolutionFactor: AdvancedAsyncBillingFactor = {
  key: 'resolution',
  path: ['resolution'],
  values: { '720p': 1, '1080p': 3.2 },
  default: 1,
}

function configWithFactor() {
  const config = createAdvancedAsyncConfig()
  config.billing = { ...config.billing, factors: [resolutionFactor] }
  return config
}

describe('advanced async billing factors', () => {
  // The channel form runs the config through the normalizer on load and again
  // on save, so one round trip is not enough to prove the table survives.
  test('a load/save round trip keeps the factor table', () => {
    const loaded = parseAdvancedAsyncConfig(
      stringifyAdvancedAsyncConfig(configWithFactor())
    )
    if (!loaded) throw new Error('the config must survive a load')

    const saved = parseAdvancedAsyncConfig(stringifyAdvancedAsyncConfig(loaded))

    expect(saved?.billing?.factors).toEqual([resolutionFactor])
  })

  // The panel reaches the normalizer twice through the form: once when the
  // channel loads and once when the update payload is serialized. This pins
  // the real save path, not just the normalizer in isolation.
  test('loading a channel and saving its settings keeps the factors', () => {
    const channel = channelSchema.parse({
      id: 1,
      type: 8001,
      key: 'sk-test',
      status: 1,
      name: 'async',
      created_time: 0,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      settings: JSON.stringify({ advanced_async: configWithFactor() }),
    })

    const form = transformChannelToFormDefaults(channel)
    const payload = transformFormDataToUpdatePayload(form, channel.id)
    const saved = JSON.parse(payload.settings || '{}')

    expect(saved.advanced_async.billing.factors).toEqual([resolutionFactor])
  })

  test('switching the protocol keeps the factors', () => {
    const switched = applyAdvancedAsyncProtocol(configWithFactor(), 'ark')

    expect(switched.protocol).toBe('ark')
    expect(switched.billing?.factors).toEqual([resolutionFactor])
  })

  test('a channel without factors gains no factors key', () => {
    const saved = JSON.parse(
      stringifyAdvancedAsyncConfig(createAdvancedAsyncConfig())
    )

    expect(saved.billing).not.toHaveProperty('factors')
  })

  test('an empty table is not written back', () => {
    const config = createAdvancedAsyncConfig()
    config.billing = { ...config.billing, factors: [] }
    const saved = JSON.parse(stringifyAdvancedAsyncConfig(config))

    expect(saved.billing).not.toHaveProperty('factors')
  })
})

describe('advanced async sync bridge', () => {
  function bridgedConfig(wait: number | null = 60) {
    const config = createAdvancedAsyncConfig()
    config.protocol = 'images'
    config.submit.upstream_path = '/v1/images/generations'
    config.query.upstream_path = '/v1/tasks/{task_id}'
    config.query.task_id_location = 'path'
    config.sync_bridge = { enabled: true, max_wait_seconds: wait ?? undefined }
    return config
  }

  // 关闭的桥不写进配置：一个长期存在的 enabled:false 块会让人以为开关坏了，
  // 而后端只把「没有这个块」当成「这条渠道只做异步」。
  test('a disabled bridge is dropped from the saved config', () => {
    const config = createAdvancedAsyncConfig()
    config.protocol = 'images'
    config.sync_bridge = { enabled: false, max_wait_seconds: 60 }

    const saved = parseAdvancedAsyncConfig(stringifyAdvancedAsyncConfig(config))

    expect(saved?.sync_bridge).toBeUndefined()
  })

  test('an enabled bridge survives a load/save round trip', () => {
    const saved = parseAdvancedAsyncConfig(
      stringifyAdvancedAsyncConfig(bridgedConfig())
    )

    expect(saved?.sync_bridge).toEqual({
      enabled: true,
      max_wait_seconds: 60,
      poll_interval_ms: undefined,
    })
  })

  test('a bridge without a wait budget is rejected before saving', () => {
    const error = validateAdvancedAsyncConfig(bridgedConfig(null))

    expect(error?.message).toContain('max_wait_seconds')
  })

  test('a bridge above the wait cap is rejected before saving', () => {
    const error = validateAdvancedAsyncConfig(
      bridgedConfig(ADVANCED_ASYNC_SYNC_BRIDGE_MAX_WAIT_SECONDS + 1)
    )

    expect(error?.message).toContain('max_wait_seconds')
  })

  test('a bridge outside the images protocol is rejected before saving', () => {
    const config = bridgedConfig()
    config.protocol = 'ark'

    const error = validateAdvancedAsyncConfig(config)

    expect(error?.message).toContain('images protocol')
  })

  test('a poll interval below the floor is rejected before saving', () => {
    const config = bridgedConfig()
    config.sync_bridge = {
      ...config.sync_bridge,
      poll_interval_ms: ADVANCED_ASYNC_SYNC_BRIDGE_MIN_POLL_MS - 1,
    }

    const error = validateAdvancedAsyncConfig(config)

    expect(error?.message).toContain('poll_interval_ms')
  })

  test('a valid bridge passes validation', () => {
    expect(validateAdvancedAsyncConfig(bridgedConfig())).toBeNull()
  })

  // 切到 ark 后界面上不再显示同步桥开关：残留的块会让保存被 Validate 拒绝，
  // 而运营在表单里找不到任何相关控件。normalize 必须把它清掉。
  test('switching away from images drops a residual bridge', () => {
    const config = bridgedConfig()
    config.protocol = 'ark'

    const saved = parseAdvancedAsyncConfig(stringifyAdvancedAsyncConfig(config))

    expect(saved?.sync_bridge).toBeUndefined()
    expect(validateAdvancedAsyncConfig(saved)).toBeNull()
  })
})

describe('Ark task protocol template', () => {
  // 上游驱动第一项就是方舟模板：新建即完整，运营只需要填 base URL 与模型。
  test('a new config starts on the Ark template and validates as is', () => {
    const config = createAdvancedAsyncConfig()

    expect(detectAdvancedAsyncUpstream(config)).toBe('ark')
    expect(config.protocol).toBe('ark')
    expect(config.submit.upstream_path).toBe(
      '/api/v3/contents/generations/tasks'
    )
    expect(config.query.upstream_path).toBe(
      '/api/v3/contents/generations/tasks/{task_id}'
    )
    expect(config.query.task_id_location).toBe('path')
    expect(validateAdvancedAsyncConfig(config)).toBeNull()
  })

  test('switching to custom keeps the fields the template filled in', () => {
    const custom = applyAdvancedAsyncUpstream(
      createAdvancedAsyncConfig(),
      'custom'
    )

    expect(custom.submit.upstream_path).toBe(
      '/api/v3/contents/generations/tasks'
    )
    expect(custom.upstream).toBeUndefined()
  })

  // 模板只描述上游报文：客户端形状（protocol / 入站路径）与运营手填的鉴权
  // 都不该被它覆盖。
  test('applying the template keeps protocol, auth and billing factors', () => {
    const base = createAdvancedAsyncConfig()
    base.protocol = 'images'
    base.incoming_paths = ['/async/v1/images/generations']
    base.submit.auth = { type: 'header', name: 'X-Key', value: '{api_key}' }
    base.billing = { ...base.billing, factors: [resolutionFactor] }

    const applied = applyAdvancedAsyncUpstream(base, 'ark')

    expect(applied.protocol).toBe('images')
    expect(applied.incoming_paths).toEqual(['/async/v1/images/generations'])
    expect(applied.submit.auth?.name).toBe('X-Key')
    expect(applied.billing?.factors).toEqual([resolutionFactor])
  })

  // 改过路径就不再是模板：下拉要退成自定义，否则运营会以为改动来自模板。
  test('an edited template path reads as a custom wire format', () => {
    const edited = createAdvancedAsyncConfig()
    edited.submit.upstream_path =
      'https://ark.example.com/api/v3/contents/generations/tasks'

    expect(detectAdvancedAsyncUpstream(edited)).toBe('custom')
  })

  // 只改计费时长同样要退成自定义：只读摘要会把改动藏起来。
  test('an edited billing default reads as a custom wire format', () => {
    const edited = createAdvancedAsyncConfig()
    edited.billing = { ...edited.billing, default_seconds: 10 }

    expect(detectAdvancedAsyncUpstream(edited)).toBe('custom')
  })

  test('the MPS driver drops the template paths but keeps its own settings', () => {
    const mps = applyAdvancedAsyncUpstream(createAdvancedAsyncConfig(), 'mps')

    expect(detectAdvancedAsyncUpstream(mps)).toBe('mps')
    expect(mps.submit.upstream_path).toBe('')
    expect(mps.query.upstream_path).toBe('')
  })
})

describe('built-in upstream', () => {
  // 选项顺序即推荐顺序：方舟是默认档排第一，自定义是兜底垫底。
  test('drivers are listed with ark first and custom last', () => {
    const values = ADVANCED_ASYNC_UPSTREAMS.map((c) => c.value)
    expect(values[0]).toBe('ark')
    expect(values[values.length - 1]).toBe('custom')
  })

  test('a brand-new config starts on the ark template', () => {
    const fresh = createAdvancedAsyncConfig()
    expect(detectAdvancedAsyncUpstream(fresh)).toBe('ark')
  })

  // 这一组是白名单事故的回归锁：normalizeAdvancedAsyncConfig 是逐键重建，
  // 任何没被显式带过的键都会在"打开对话框再保存"时消失。
  test('a driver config survives normalize and stringify', () => {
    const saved = parseAdvancedAsyncConfig(
      JSON.stringify({
        protocol: 'images',
        upstream: 'mps',
        upstream_config: {
          bucket: 'chaofen-1436636638',
          region: 'ap-guangzhou',
          percent_max: 8,
        },
        incoming_paths: ['/async/v1/images/generations'],
        submit: { upstream_path: '' },
        query: { upstream_path: '' },
        fields: {},
      })
    )
    expect(saved?.upstream).toBe('mps')
    expect(saved?.upstream_config).toEqual({
      bucket: 'chaofen-1436636638',
      region: 'ap-guangzhou',
      percent_max: 8,
    })
    expect(JSON.parse(stringifyAdvancedAsyncConfig(saved!)).upstream).toBe(
      'mps'
    )
  })

  test('a built-in upstream does not need submit, query or field paths', () => {
    const config = {
      ...createAdvancedAsyncConfig(),
      protocol: 'images',
      incoming_paths: ['/async/v1/images/generations'],
      submit: { upstream_path: '' },
      query: { upstream_path: '' },
      fields: { task_id_path: [], status_path: [] },
      upstream: 'mps',
      upstream_config: { bucket: 'b', region: 'ap-guangzhou' },
    }
    expect(validateAdvancedAsyncConfig(config as never)).toBeNull()
  })

  test('the driver own required fields are still enforced', () => {
    const config = {
      ...createAdvancedAsyncConfig(),
      incoming_paths: ['/async/v1/images/generations'],
      submit: { upstream_path: '' },
      query: { upstream_path: '' },
      fields: { task_id_path: [], status_path: [] },
      upstream: 'mps',
      upstream_config: { region: 'ap-guangzhou' },
    }
    const error = validateAdvancedAsyncConfig(config as never)
    expect(error?.message).toContain('bucket')
  })

  test('clearing the upstream keeps the driver config for the next switch', () => {
    const config = {
      ...createAdvancedAsyncConfig(),
      upstream: undefined,
      upstream_config: { bucket: 'kept', region: 'ap-guangzhou' },
    }
    expect(
      parseAdvancedAsyncConfig(JSON.stringify(config))?.upstream_config
    ).toEqual({ bucket: 'kept', region: 'ap-guangzhou' })
  })
})

describe('built-in upstream form rules', () => {
  // 线上首测就卡在这里：内置驱动不用 base URL，但预设写进去的 submit 路径
  // 触发了「使用上游路径时必须填 Base URL」，渠道根本创建不了。
  test('a stale submit path does not require a base URL when a driver is set', () => {
    const config = {
      ...createAdvancedAsyncConfig(),
      protocol: 'images',
      upstream: 'mps',
      upstream_config: { bucket: 'chaofen-1436636638', region: 'ap-guangzhou' },
      incoming_paths: ['/async/v1/images/generations'],
      submit: { upstream_path: '/v1/images/generations', method: 'POST' },
      query: {
        upstream_path: '/v1/images/generations/{task_id}',
        method: 'GET',
      },
    }
    const parsed = channelFormSchema.safeParse({
      name: 'mps',
      type: 8001,
      status: 1,
      base_url: '',
      key: 'sk-test',
      models: 'super-resolution',
      group: ['default'],
      advanced_async: JSON.stringify(config),
    })
    expect(parsed.success).toBe(true)
  })

  test('a custom channel still needs a base URL for relative upstream paths', () => {
    const config = {
      ...createAdvancedAsyncConfig(),
      submit: { upstream_path: '/v1/video_generation', method: 'POST' },
      query: { upstream_path: '/v1/query', method: 'GET' },
    }
    const parsed = channelFormSchema.safeParse({
      name: 'custom',
      type: 8001,
      status: 1,
      base_url: '',
      key: 'sk-test',
      models: 'm',
      group: ['default'],
      advanced_async: JSON.stringify(config),
    })
    expect(parsed.success).toBe(false)
    if (!parsed.success) {
      expect(
        parsed.error.issues.some((issue) => issue.path[0] === 'base_url')
      ).toBe(true)
    }
  })
})
