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
  // 用户维度：任务日志按用户名/用户 ID 筛，普通日志也支持按用户 ID 筛。
  userId: textParam,
  token: textParam,
  channel: textParam,
  group: textParam,
  username: textParam,
  requestId: textParam,
  upstreamRequestId: textParam,
  startTime: z.number().optional(),
  endTime: z.number().optional(),
})
