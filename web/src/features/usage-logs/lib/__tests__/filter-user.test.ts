import { describe, expect, it } from 'vitest'

import { buildSearchParams } from '../filter'

// 用户维度用一个关键词参数 `user`（用户名 / 姓名 / 邮箱 / 数字 ID，同用户管理页搜索），
// 任务与通用日志都走它，不再分别发 username 与 userId。
describe('buildSearchParams user keyword', () => {
  it('carries the user keyword for task logs', () => {
    expect(buildSearchParams({ user: 'alice' }, 'task')).toMatchObject({
      user: 'alice',
    })
  })

  it('carries the user keyword for common logs', () => {
    expect(buildSearchParams({ user: '9101' }, 'common')).toMatchObject({
      user: '9101',
    })
  })
})
