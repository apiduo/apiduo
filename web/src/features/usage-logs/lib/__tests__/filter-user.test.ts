import { describe, expect, it } from 'vitest'

import { buildSearchParams } from '../filter'

// 用户维度的 URL 透传：任务日志同时支持用户名与用户 ID，普通日志只加用户 ID
// （用户名早就有了）。
describe('buildSearchParams user filters', () => {
  it('carries username and user id for task logs', () => {
    expect(
      buildSearchParams({ username: 'alice', userId: '9101' }, 'task')
    ).toMatchObject({ username: 'alice', userId: '9101' })
  })

  it('carries user id for common logs', () => {
    expect(buildSearchParams({ userId: '42' }, 'common')).toMatchObject({
      userId: '42',
    })
  })
})
