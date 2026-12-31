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
import { useTranslation } from 'react-i18next'

/**
 * 文案。
 *
 * 全局语言包里还没有这批键：那 7 个文件正被另一条会话改写（追踪相关），
 * 一次性塞 60 个键进去会和它的改动缠在一起。这里先自带一份中文兜底，
 * `t(key, { defaultValue })` 在语言包补齐后会自动改用翻译，不需要再动组件。
 */
const FALLBACK: Record<string, string> = {
  Models: '模型',
  'Error rules': '错误规则',
  Observations: '观察记录',
  Inspection: '巡检',
  Adopt: '采纳',
  Adopted: '已采纳',
  Refresh: '刷新',
  'New model': '新建模型',
  Save: '保存',
  Saved: '已存',
  Delete: '删除',
  Enable: '启用',
  Disable: '停用',
  'Model ID': '模型 ID',
  'Output kind': '产物类型',
  Protocol: '协议',
  Execution: '执行方式',
  'Display name (optional)': '显示名（可选）',
  'Default priority': '默认优先级',
  'Higher wins when the caller omits model. Competes inside the same output kind; ties fall back to id.':
    '调用方不指定 model 时，优先级高的先被选中。只在同一产物类型内竞争；同值按 model_id 字典序。',
  'Cost note (optional)': '价格说明（可选）',
  'Effective parameter rule: explicit model contracts override these fields completely; template-inferred contracts keep profile extensions but take the stricter limit for shared fields.':
    '生效规则：模型显式契约存在时完全以契约参数为准（此处手填不参与运行）；无显式契约仅有路由推导契约时，这里只补充契约未声明的扩展参数，同名字段取更严上限。',
  'Edit model contract': '前往编辑模型契约',
  '$0.01/run — shown to agents verbatim': '$0.01/次 —— 原样展示给 agent',
  'Free text: fixed price, ratio, or an expression. Never parsed into a number.':
    '自由文本：固定价、倍率或计费表达式。不会被解析成数字。',
  'Ref image limit': '参考图上限',
  'Ref video limit': '参考视频上限',
  'Prompt limit': '提示词上限',
  'Parameter constraints': '参数约束',
  Summary: '一句话',
  'Capability description': '能力描述',
  Audio: '音频',
  Embedding: '向量',
  Text: '文本',
  Other: '其它',
  'Tags (comma separated)': '标签（逗号分隔）',
  'Assist model': '辅助模型',
  'Auto-fill': '一键补全',
  'Auto-fill empty fields with the assist model': '用辅助模型补全空着的字段',
  'Nothing to fill — all fields already set': '没有可补的字段，都已填过',
  'Filled {{filled}} fields': '补全了 {{filled}} 个字段',
  'Filled {{filled}}, kept {{kept}} already set':
    '补全了 {{filled}} 个，保留了 {{kept}} 个已填字段',
  'Select a model first': '先选一个模型',
  Image: '图片',
  Video: '视频',
  Search: '搜索',
  Fetch: '抓取网页',
  'Image, video, search, fetch and audio are live. Files can be declared now; its endpoint is not connected yet.':
    '图片、视频、搜索、抓取、语音合成已可用；文件现在可以先登记，端点接通后即可调用。',
  'Sync response': '同步直返',
  'Async task · task.get': '异步任务 · task.get',
  Undeclared: '未声明',
  Unsupported: '不支持',
  Limit: '上限',
  'Search models': '搜索模型',
  'Basic · three required, the rest empty means no enforcement':
    '基础 · 3 项必填，其余留空即不拦截',
  'Undeclared is not 0 — treating it as 0 locks image-to-image models':
    '未声明 ≠ 0，别把图生图模型锁死',
  'JSON, e.g. {"size":{"enum":["1K","2K"],"default":"2K"}}':
    'JSON：{"size":{"enum":["1K","2K"],"default":"2K"}}',
  'Shown in tools/list and models.list': '进 tools/list 与 models.list',
  'Select a model on the left, or click New model':
    '从左侧选一个模型，或点「新建模型」',
  'No models match': '没有匹配的模型',
  'Failed to load': '读取失败',
  'Model ID is required': '模型 ID 不能为空',
  'Parameter constraints is not valid JSON': '参数约束不是合法 JSON',
  'Delete this declaration?': '删除这条能力声明？',
  'The agent loses its parameter constraints for this model.':
    '删除后该模型的能力声明会消失，agent 将失去参数约束。',
  'Global defaults': '全局默认规则',
  'Unmatched errors are treated as non-retryable; retrying costs money':
    '未匹配到的错误一律按不可重试处理；重试的代价是计费',
  'Model overrides': '模型级覆盖',
  'This model has no overrides — the global defaults apply':
    '该模型没有覆盖规则，使用全局默认',
  'No rules yet': '暂无规则',
  Match: '匹配',
  Retryable: '可重试',
  Action: '动作',
  'Message to the agent': '给 agent 的话',
  Yes: '是',
  No: '否',
  'No samples yet — the distribution appears once parameter snapshots reach the log store.':
    '还没有样本。参数快照写入日志后这里会出现分布。',
  'Failed samples': '被拒',
  'No inconsistency found': '没有发现需要处理的不一致',
  'Running inspection…': '巡检中…',
  Conflict: '冲突',
  'To confirm': '待确认',
  'To verify': '待验证',
  Consistent: '一致',
  'Pick a model first': '先选一个模型',
  'Input limits': '输入限制',
  Loading: '加载中…',
  'enabled {{count}}': '已启用 {{count}}',
  'Log store': '日志库',
  Form: '表单',
  Default: '默认',
  'Set as default': '设为默认',
  'Remove value': '删除取值',
  'Add value': '添加取值',
  Enum: '枚举',
  Range: '范围',
  Min: '最小值',
  Max: '最大值',
  'Add parameter': '添加参数',
  'Remove parameter': '删除参数',
  'Lowercase letters, digits and _, starting with a letter':
    '小写字母开头，只能含小写字母、数字、下划线',
  'Not valid JSON — switch back to Form after fixing it':
    '不是合法 JSON —— 改好后可切回表单',
  'No constraints yet — add one, or switch to JSON.':
    '还没有约束，可以加一条，或切到 JSON。',
  'Enum or range, per parameter. Both views write the same JSON.':
    '按参数声明枚举或范围；表单与 JSON 写的是同一份内容。',
  'No declarations yet — click New model to start':
    '还没有能力声明，点右上角「新建模型」开始',
  'No declarations yet — {{count}} enabled models are available to declare':
    '还没有能力声明。站点有 {{count}} 个启用模型可声明',
  'Enabled models you can declare': '可声明的启用模型',
  '{{count}} more to declare': '另有 {{count}} 个可声明',
  'Pick an enabled model, or type a custom ID': '从启用模型里选，或手输模型 ID',
  'Candidates come from enabled models; MCP serves image and video only':
    '候选来自站点启用模型；MCP 目前只服务图片/视频生成',
  'Likely image': '可能是图片模型',
  'Likely video': '可能是视频模型',
  'Type not detected · confirm before declaring': '未识别类型，声明前请确认',
  'Short image': '图片?',
  'Short video': '视频?',
  'Short unknown': '未识别?',
  'No enabled model found — type an ID manually':
    '没有匹配的启用模型，可手输模型 ID',
  'Candidate list unavailable — type an ID manually':
    '候选列表暂时不可用，可手输模型 ID',

  '{{count}} models': '{{count}} 个模型',
  '{{count}} samples': '{{count}} 次样本',

  samples: '次样本',
}

export function useMcpCopy() {
  const { t } = useTranslation()
  // 统一加 `mcp.` 前缀：`Limit`、`Disable`、`Action` 这类通用词在语言包里
  // 已经有各自的条目，直接复用会显示成别的分区的措辞（实测出现半截英文）。
  // 前缀之后这些键永远走下面的兜底，接入翻译时按 `mcp.*` 补即可。
  return (key: string, options?: Record<string, unknown>) =>
    t(`mcp.${key}`, { defaultValue: FALLBACK[key] ?? key, ...options })
}
