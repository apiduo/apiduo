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
import z from 'zod'

// 地址栏里的值在路由默认解析器里先过一遍 JSON.parse：`?userId=2` 到手是数字 2，
// `?username=true` 是布尔。裸 z.string() 遇到这种标量校验失败后被 catch('') 吞成
// 空串 —— 筛选看着填了，刷新或收藏链接就丢（channel 一直是这个坑，userId 同理）。
// 文本字段统一走 textParam：标量还原成字符串，对象/数组这类解释不了的值退回 undefined。
export const textParam = z
  .union([z.string(), z.number(), z.boolean()])
  .nullish()
  .transform((value) => (value == null ? undefined : String(value)))
  .catch(undefined)

const logTypeValues = ['0', '1', '2', '3', '4', '5', '6', '7'] as const
const logTypeSearchSchema = z
  .preprocess(
    (value) => {
      if (value == null || value === '') return undefined
      return Array.isArray(value) ? value : [value]
    },
    z.array(z.enum(logTypeValues)).optional()
  )
  .catch([])

export const usageLogsSearchSchema = z.object({
  page: z.number().optional().catch(1),
  pageSize: z.number().optional().catch(undefined),
  type: logTypeSearchSchema.optional(),
  filter: textParam,
  model: textParam,
  // 任务日志的状态是多值（一个选项对应库里多个状态），用逗号串走 URL；
  // 不给这个键，validateSearch 会把它从 search 里剥掉。
  status: textParam,
  // 「用户」关键词（用户名 / 姓名 / 邮箱 / 数字 ID），与用户管理页搜索同语义。
  // username / userId 是 0.0.309 的旧参数，留键位做一次兼容回显（见 filter bar 的 fallback）。
  user: textParam,
  userId: textParam,
  token: textParam,
  channel: textParam,
  group: textParam,
  /* APIDUO:log-ip-filter:BEGIN */
  ip: textParam,
  /* APIDUO:log-ip-filter:END */
  username: textParam,
  requestId: textParam,
  upstreamRequestId: textParam,
  startTime: z.number().optional(),
  endTime: z.number().optional(),
})
