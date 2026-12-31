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
import { toast } from 'sonner'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { TitledCard } from '@/components/ui/titled-card'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'

import {
  adminListUserIdentities,
  adminLookupUserByMobile,
  adminPrepareIdentityUnbind,
  adminPreparePhoneBindingContext,
  adminRebindUserPhone,
  adminUnbindUserIdentity,
  type AdminUserIdentityItem,
} from '../api'

interface LoadedUser {
  user: {
    id: number
    username: string
    display_name: string
    status: number
    has_password: boolean
  }
  identities: AdminUserIdentityItem[]
}

export function PhoneIdentityAdminCard() {
  const { t } = useTranslation()
  const verification = useSecureVerification()
  const [keyword, setKeyword] = useState('')
  const [loaded, setLoaded] = useState<LoadedUser | null>(null)
  const [newPhone, setNewPhone] = useState('')
  const [busy, setBusy] = useState(false)

  const refresh = async (userId: number) => {
    const data = await adminListUserIdentities(userId)
    setLoaded(data)
  }

  const handleLookup = async () => {
    if (!keyword.trim()) return
    setBusy(true)
    try {
      const found = await adminLookupUserByMobile(keyword.trim())
      if (found.found && found.user_id) {
        await refresh(found.user_id)
        toast.success(
          t('User found: {{name}}', {
            name: found.display_name || found.username || found.user_id,
          })
        )
      } else {
        // Allow numeric user ID lookup when keyword is not a phone number.
        const numeric = Number.parseInt(keyword.trim(), 10)
        if (Number.isInteger(numeric) && numeric > 0) {
          await refresh(numeric)
        } else {
          setLoaded(null)
          toast.info(t('No account is bound to this phone number.'))
        }
      }
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const handleRebind = async () => {
    if (!loaded || !newPhone.trim()) return
    setBusy(true)
    try {
      const ctx = await adminPreparePhoneBindingContext(
        loaded.user.id,
        newPhone.trim()
      )
      const proof = await verification.requestVerification({
        scope: 'admin.user.binding.clear',
        context: {
          user_id: ctx.user_id,
          binding_type: ctx.binding_type,
        },
        title: t('Super admin verification: change user phone'),
        description: t(
          'Confirm your own identity to set phone {{phone}} on user {{name}}. All user sessions will be signed out.',
          { phone: ctx.phone_masked, name: loaded.user.username }
        ),
      })
      if (!proof) return
      const result = await adminRebindUserPhone(
        loaded.user.id,
        ctx.phone_e164,
        proof.proof_token
      )
      toast.success(
        t('User phone updated to {{phone}} and all sessions revoked.', {
          phone: result?.phone_masked ?? ctx.phone_masked,
        })
      )
      setNewPhone('')
      if (result?.next_step === 'relogin_required') {
        window.location.href = '/sign-in'
        return
      }
      await refresh(loaded.user.id)
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const handleUnbind = async (item: AdminUserIdentityItem) => {
    setBusy(true)
    try {
      const ctx = await adminPrepareIdentityUnbind(item.id)
      const proof = await verification.requestVerification({
        scope: 'admin.user.binding.clear',
        context: {
          user_id: ctx.user_id,
          binding_type: ctx.binding_type,
        },
        title: t('Super admin verification: unbind login identity'),
        description: t(
          'Confirm your own identity to remove {{label}} from this user.',
          { label: item.masked || item.provider }
        ),
      })
      if (!proof) return
      await adminUnbindUserIdentity(ctx.identity_id, proof.proof_token)
      toast.success(t('Login identity removed'))
      await refresh(ctx.user_id)
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <TitledCard title={t('Super admin: manage user phone & identity')}>
      <div className='space-y-4 text-sm'>
        <p className='text-muted-foreground text-xs leading-relaxed'>
          {t(
            'Users cannot unbind their phone number themselves (change only). A super administrator can change a phone (e.g. lost SIM) or remove an identity after completing personal security verification. Changing or unbinding a phone signs out all sessions of that user.'
          )}
        </p>

        <div className='flex flex-wrap items-end gap-2'>
          <div className='min-w-56 flex-1 space-y-1'>
            <Label>{t('Phone number or user ID')}</Label>
            <Input
              value={keyword}
              placeholder={t('Enter exact phone number or numeric user ID')}
              onChange={(e) => setKeyword(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') void handleLookup()
              }}
            />
          </div>
          <Button
            type='button'
            variant='outline'
            disabled={busy}
            onClick={() => void handleLookup()}
          >
            {t('Look up user')}
          </Button>
        </div>

        {loaded && (
          <div className='space-y-4 rounded-md border p-3'>
            <div className='flex flex-wrap items-center gap-2'>
              <span className='font-medium'>
                {loaded.user.display_name || loaded.user.username}
              </span>
              <Badge variant='secondary'>@{loaded.user.username}</Badge>
              <Badge variant='outline'>ID: {loaded.user.id}</Badge>
              <Badge variant={loaded.user.has_password ? 'default' : 'secondary'}>
                {loaded.user.has_password
                  ? t('Has password')
                  : t('No password set')}
              </Badge>
            </div>

            <div className='space-y-2'>
              <div className='text-xs font-medium'>
                {t('Bound identities')} ({loaded.identities.length})
              </div>
              {loaded.identities.length === 0 ? (
                <p className='text-muted-foreground text-xs'>
                  {t('No phone or WeChat identity bound to this account.')}
                </p>
              ) : (
                loaded.identities.map((it) => (
                  <div
                    key={it.id}
                    className='flex flex-wrap items-center justify-between gap-2 rounded border px-2 py-1.5'
                  >
                    <div className='flex items-center gap-2 text-xs'>
                      <Badge
                        variant={
                          it.provider === 'mobile' ? 'default' : 'secondary'
                        }
                      >
                        {it.provider === 'mobile' ? t('Phone') : t('WeChat')}
                      </Badge>
                      <span>{it.masked}</span>
                    </div>
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      disabled={busy}
                      onClick={() => void handleUnbind(it)}
                    >
                      {it.provider === 'mobile'
                        ? t('Admin force unbind phone')
                        : t('Unlink')}
                    </Button>
                  </div>
                ))
              )}
            </div>

            <div className='space-y-2 border-t pt-3'>
              <Label>
                {loaded.identities.some((i) => i.provider === 'mobile')
                  ? t('Rebind phone number (set a new number directly)')
                  : t('Assign phone number')}
              </Label>
              <div className='flex flex-wrap gap-2'>
                <Input
                  className='min-w-56 flex-1'
                  placeholder={t('New phone number (mainland China)')}
                  value={newPhone}
                  onChange={(e) => setNewPhone(e.target.value)}
                  inputMode='tel'
                />
                <Button
                  type='button'
                  disabled={busy || !newPhone.trim()}
                  onClick={() => void handleRebind()}
                >
                  {t('Verify & change phone')}
                </Button>
              </div>
              {loaded.identities.some((i) => i.provider === 'mobile') &&
                !loaded.user.has_password && (
                  <p className='text-xs text-amber-600'>
                    {t(
                      'Warning: this user has no password set. Unbinding or changing the phone without telling the user the new number may lock them out.'
                    )}
                  </p>
                )}
            </div>
          </div>
        )}
      </div>
      <SecureVerificationDialog {...verification.dialogProps} />
    </TitledCard>
  )
}
