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

import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  PLAN_MODEL_PREVIEW_LIMIT,
  planDisplayModels,
  planModelPreview,
} from '../lib/models'

/**
 * 套餐模型标签（霓虹胶囊）：默认只展示折叠预览（每个白名单前缀取最新版本一个
 * 代表），其余折叠为「+N more」，可展开/收起，避免长列表把卡片撑满。
 */
export function CodingPlanModelTags(props: {
  plan: {
    coding_models?: string[] | null
    coding_model_prefixes?: string[] | null
    coding_extra_models?: string[] | null
  }
  limit?: number
}) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  const models = planDisplayModels(props.plan)
  if (models.length === 0) {
    return <span className='text-muted-foreground text-xs'>—</span>
  }
  const limit = props.limit ?? PLAN_MODEL_PREVIEW_LIMIT
  const preview = planModelPreview(props.plan, limit)
  const hiddenCount = models.length - preview.length
  const visible = expanded ? models : preview
  const extraSet = new Set(props.plan.coding_extra_models ?? [])
  return (
    <div className='cs-tags'>
      {visible.map((item) => (
        <span
          key={item}
          className={extraSet.has(item) ? 'cs-tag cs-tag--extra' : 'cs-tag'}
        >
          {item}
        </span>
      ))}
      {hiddenCount > 0 ? (
        <button
          type='button'
          className='cs-tag'
          style={{ cursor: 'pointer', fontFamily: 'inherit' }}
          aria-expanded={expanded}
          onClick={() => setExpanded((value) => !value)}
        >
          {expanded
            ? t('Collapse')
            : t('+{{count}} more', { count: hiddenCount })}
        </button>
      ) : null}
    </div>
  )
}
