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
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { handleServerError } from '@/lib/handle-server-error'

import { executeUserDomainAction } from './api'
import type {
  UserDomainActionDescriptor,
  UserDomainActionField,
  UserDomainRow,
} from './types'

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
  domainId: string
  action: UserDomainActionDescriptor | null
  user: UserDomainRow | null
  onDone: () => void
}

function initialFieldValue(f: UserDomainActionField): string {
  // 只为下拉框预选第一项；文本与数字字段一律留空，由 placeholder 给出提示，避免「看似已填实则提示词」陷阱。
  if (f.type === 'select' && f.options && f.options.length > 0) {
    return f.options[0]
  }
  return ''
}

function ActionFieldControl(props: {
  field: UserDomainActionField
  value: string
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const { field, value, onChange } = props

  if (field.type === 'select') {
    return (
      <Select value={value} onValueChange={(v) => onChange(v ?? '')}>
        <SelectTrigger className='w-full'>
          <SelectValue
            placeholder={field.placeholder ? t(field.placeholder) : undefined}
          />
        </SelectTrigger>
        <SelectContent>
          {(field.options ?? []).map((opt) => (
            <SelectItem key={opt} value={opt}>
              {opt}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    )
  }
  if (field.type === 'textarea') {
    return (
      <Textarea
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={field.placeholder}
      />
    )
  }
  const inputType =
    field.type === 'number' || field.type === 'integer' ? 'number' : 'text'
  return (
    <Input
      type={inputType}
      min={field.min}
      max={field.max}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      placeholder={field.placeholder}
    />
  )
}

function DomainActionForm(
  props: Omit<Props, 'open'> & {
    action: UserDomainActionDescriptor
    user: UserDomainRow
    requestId: string
  }
) {
  const { t } = useTranslation()
  const { action, user, domainId, requestId } = props
  const [values, setValues] = useState<Record<string, string>>(() => {
    const init: Record<string, string> = {}
    for (const f of action.fields ?? []) init[f.name] = initialFieldValue(f)
    return init
  })
  const [reason, setReason] = useState('')
  const [submitting, setSubmitting] = useState(false)
  // requestId 由外层 DomainActionDialog 缓存（跨关闭/重开保持不变），成功提交后清除。

  const handleSubmit = async () => {
    const payload: Record<string, unknown> = {}
    for (const f of action.fields ?? []) {
      const raw = (values[f.name] ?? '').trim()
      if (f.required && raw === '') {
        toast.error(`${t(f.label)} (${t('Required')})`)
        return
      }
      if (raw === '') continue
      if (f.type === 'number' || f.type === 'integer') {
        const n = Number(raw)
        if (
          !Number.isFinite(n) ||
          (f.type === 'integer' && !Number.isInteger(n))
        ) {
          toast.error(`${t(f.label)}: ${t('Invalid number')}`)
          return
        }
        if ((f.min != null && n < f.min) || (f.max != null && n > f.max)) {
          toast.error(
            f.min != null && n < f.min
              ? t('Field {{field}} is below minimum {{min}}', {
                  field: t(f.label),
                  min: f.min,
                })
              : t('Field {{field}} is above maximum {{max}}', {
                  field: t(f.label),
                  max: f.max,
                })
          )
          return
        }
        payload[f.name] = n
      } else {
        payload[f.name] = raw
      }
    }
    setSubmitting(true)
    try {
      const msg = await executeUserDomainAction({
        domainId,
        userId: user.id,
        action,
        reason: reason.trim(),
        values: { ...payload, request_id: requestId },
      })
      toast.success(msg || t('Operation successful'))
      props.onOpenChange(false)
      props.onDone()
    } catch (err) {
      handleServerError(err, t('Failed to execute operation'))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Dialog open onOpenChange={props.onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {t(action.label)} · {user.username}
          </DialogTitle>
          {action.description && (
            <DialogDescription className='text-xs leading-relaxed'>
              {t(action.description)}
            </DialogDescription>
          )}
        </DialogHeader>

        <div className='space-y-3 py-1'>
          {action.fields?.map((f) => (
            <div key={f.name} className='space-y-1.5'>
              <Label>
                {t(f.label)}
                {f.required && <span className='text-destructive ml-1'>*</span>}
              </Label>
              <ActionFieldControl
                field={f}
                value={values[f.name] ?? ''}
                onChange={(val) =>
                  setValues((prev) => ({ ...prev, [f.name]: val }))
                }
              />
            </div>
          ))}

          <div className='space-y-1.5'>
            <Label>
              {t('Reason (required for audit)')}
              <span className='text-destructive ml-1'>*</span>
            </Label>
            <Textarea
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder={t('Recorded in audit log (at least 4 characters)')}
            />
          </div>
        </div>

        <DialogFooter>
          <Button
            variant='outline'
            onClick={() => props.onOpenChange(false)}
            disabled={submitting}
          >
            {t('Cancel')}
          </Button>
          <Button
            variant={action.style === 'destructive' ? 'destructive' : 'default'}
            onClick={() => void handleSubmit()}
            disabled={submitting || reason.trim().length < 4}
          >
            {t('Confirm')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export function DomainActionDialog(props: Props) {
  // 使用 useState 持有 Map 容器（引用稳定，跨组件重渲染保留），配合 useMemo 按 key 惰性生成 request_id，
  // 不在 render 中读写 ref.current（符合 react(refs) 与 React Compiler 规则）。
  const [requestIdStore] = useState(() => new Map<string, string>())
  if (!props.open || !props.action || !props.user) return null

  return (
    <DomainActionDialogInner
      {...props}
      action={props.action}
      user={props.user}
      requestIdStore={requestIdStore}
    />
  )
}

function DomainActionDialogInner(
  props: Props & {
    action: UserDomainActionDescriptor
    user: UserDomainRow
    requestIdStore: Map<string, string>
  }
) {
  const { requestIdStore } = props
  const key = `${props.domainId}:${props.action.action_key}:${props.user.id}`
  const requestId = useMemo(() => {
    const cached = requestIdStore.get(key)
    if (cached) return cached
    const created = crypto.randomUUID()
    requestIdStore.set(key, created)
    return created
  }, [requestIdStore, key])

  return (
    <DomainActionForm
      key={`${key}:${requestId}`}
      requestId={requestId}
      onOpenChange={props.onOpenChange}
      domainId={props.domainId}
      action={props.action}
      user={props.user}
      onDone={() => {
        // 成功后删除缓存 key：下一次为同一用户重新打开弹窗会生成新的独立补偿单号。
        requestIdStore.delete(key)
        props.onDone()
      }}
    />
  )
}
