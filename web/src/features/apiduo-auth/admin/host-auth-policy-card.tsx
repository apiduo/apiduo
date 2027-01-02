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
*/
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { TitledCard } from '@/components/ui/titled-card'

import {
  getPhoneAuthAdminConfig,
  updatePhoneAuthAdminConfig,
  type HostAuthPolicyRule,
} from '../api'

type PolicyRow = {
  pattern: string
  rule: HostAuthPolicyRule
}

const DEFAULT_RULE: HostAuthPolicyRule = {
  password_login: true,
  mobile_login: true,
  wechat_login: true,
  password_register: false,
  mobile_register: true,
  wechat_register: true,
}

const COLS: Array<{ key: keyof HostAuthPolicyRule; label: string }> = [
  { key: 'password_login', label: 'Password login' },
  { key: 'mobile_login', label: 'Phone SMS login' },
  { key: 'wechat_login', label: 'WeChat login' },
  { key: 'password_register', label: 'Password sign-up' },
  { key: 'mobile_register', label: 'Phone SMS sign-up' },
  { key: 'wechat_register', label: 'WeChat sign-up' },
]

export function HostAuthPolicyCard({
  initialPolicies,
  onSaved,
}: {
  initialPolicies?: Record<string, HostAuthPolicyRule>
  onSaved?: () => void
}) {
  const { t } = useTranslation()
  const [rows, setRows] = useState<PolicyRow[]>(() =>
    Object.entries(initialPolicies ?? {})
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([pattern, rule]) => ({ pattern, rule: { ...rule } }))
  )
  const [newPattern, setNewPattern] = useState('')
  const [busy, setBusy] = useState(false)

  const handleAdd = () => {
    const p = newPattern.trim().toLowerCase()
    if (!p) return
    if (rows.some((r) => r.pattern.toLowerCase() === p)) {
      toast.error(t('This domain is already in the list'))
      return
    }
    setRows([...rows, { pattern: p, rule: { ...DEFAULT_RULE } }])
    setNewPattern('')
  }

  const handleSave = async () => {
    setBusy(true)
    try {
      const map: Record<string, HostAuthPolicyRule> = {}
      for (const r of rows) {
        map[r.pattern.trim().toLowerCase()] = r.rule
      }
      const fresh = await getPhoneAuthAdminConfig()
      const freshBody = fresh.settings as unknown as Record<string, unknown>
      delete freshBody.host_auth_policies
      await updatePhoneAuthAdminConfig({
        ...(freshBody as unknown as Parameters<
          typeof updatePhoneAuthAdminConfig
        >[0]),
        host_auth_policies: map,
      })
      toast.success(
        t('Per-domain login & sign-up policies saved (effective immediately, no restart)')
      )
      onSaved?.()
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <TitledCard
      title={t('Per-domain login & sign-up policy (hot reload, zero restart)')}
      description={t(
        'Hosts listed here use ONLY these switches; domains not listed keep global settings. Supports exact hosts (jieapi.cn) and wildcard suffixes (*.apiduo.cn); exact match wins. Updates apply in-memory immediately and sync across instances within ~3 seconds.'
      )}
    >
      <div className='space-y-4'>
        <div className='overflow-x-auto'>
          <table className='w-full min-w-[680px] text-sm'>
            <thead>
              <tr className='text-muted-foreground border-b text-left text-xs'>
                <th className='py-2 pr-3 font-medium'>{t('Domain / pattern')}</th>
                {COLS.map((c) => (
                  <th key={c.key} className='px-2 py-2 text-center font-medium'>
                    {t(c.label)}
                  </th>
                ))}
                <th className='py-2 pl-2' />
              </tr>
            </thead>
            <tbody>
              {rows.map((row, idx) => (
                <tr key={row.pattern} className='border-b last:border-0'>
                  <td className='py-2 pr-3 font-mono text-xs font-semibold'>
                    {row.pattern}
                  </td>
                  {COLS.map((c) => (
                    <td key={c.key} className='px-2 py-2 text-center'>
                      <Switch
                        checked={row.rule[c.key]}
                        onCheckedChange={(checked) => {
                          const next = rows.map((r, i) =>
                            i === idx
                              ? { ...r, rule: { ...r.rule, [c.key]: checked } }
                              : r
                          )
                          setRows(next)
                        }}
                        aria-label={`${row.pattern}-${c.key}`}
                      />
                    </td>
                  ))}
                  <td className='py-2 pl-2 text-right'>
                    <Button
                      type='button'
                      variant='ghost'
                      size='sm'
                      onClick={() => setRows(rows.filter((_, i) => i !== idx))}
                    >
                      {t('Remove')}
                    </Button>
                  </td>
                </tr>
              ))}
              {rows.length === 0 && (
                <tr>
                  <td
                    colSpan={8}
                    className='text-muted-foreground py-4 text-center text-xs'
                  >
                    {t(
                      'No per-domain overrides configured. All domains follow global settings.'
                    )}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>

        <div className='flex flex-wrap items-center gap-2'>
          <Input
            className='max-w-xs font-mono text-sm'
            placeholder='jieapi.cn or *.apiduo.cn'
            value={newPattern}
            onChange={(e) => setNewPattern(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                handleAdd()
              }
            }}
          />
          <Button type='button' variant='outline' onClick={handleAdd}>
            {t('Add domain')}
          </Button>
          <div className='flex-1' />
          <Button type='button' disabled={busy} onClick={() => void handleSave()}>
            {busy ? t('Saving...') : t('Save per-domain policies')}
          </Button>
        </div>
        <p className='text-muted-foreground text-xs'>
          {t(
            'Note: at least one login method must remain enabled per domain. Password sign-up requires Password login enabled. WeChat sign-up follows WeChat login. Global SMS switch, daily budget and phone rate limits still apply.'
          )}
        </p>
      </div>
    </TitledCard>
  )
}
