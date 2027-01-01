import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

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
  installTrustStepUpAxiosInterceptor,
  settleTrustStepUpPrompt,
  setTrustStepUpPromptListener,
  submitTrustStepUpVerification,
  type TrustStepUpPromptPayload,
} from '@/lib/trust-stepup'

/**
 * Global Trust-Anchor Step-Up Bridge.
 * Mounted once in AuthenticatedSurfaceLayout; catches TRUST_STEPUP_REQUIRED from
 * any settings page or custom OAuth form, prompts 2FA / password, and retries.
 */
export function TrustStepUpBridge() {
  const { t } = useTranslation()
  const [prompt, setPrompt] = useState<TrustStepUpPromptPayload | null>(null)
  const [method, setMethod] = useState<'2fa' | 'password'>('2fa')
  const [inputValue, setInputValue] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [errorText, setErrorText] = useState<string | null>(null)

  useEffect(() => {
    const uninstallAxios = installTrustStepUpAxiosInterceptor()
    const unsubscribe = setTrustStepUpPromptListener((p) => {
      setPrompt(p)
      const methods = p?.context.methods ?? []
      if (methods.includes('2fa')) {
        setMethod('2fa')
      } else {
        setMethod('password')
      }
      setInputValue('')
      setErrorText(null)
      setSubmitting(false)
    })
    return () => {
      unsubscribe()
      uninstallAxios()
    }
  }, [])

  const handleClose = () => {
    if (submitting) return
    settleTrustStepUpPrompt(null)
    setPrompt(null)
  }

  const handleSubmit = async () => {
    if (!prompt || submitting || !inputValue.trim()) return
    setSubmitting(true)
    setErrorText(null)
    try {
      const token = await submitTrustStepUpVerification(
        prompt.context,
        method === '2fa'
          ? { method: '2fa', code: inputValue }
          : { method: 'password', password: inputValue }
      )
      setInputValue('')
      settleTrustStepUpPrompt(token)
      setPrompt(null)
    } catch {
      setErrorText(t('Verification failed, please try again'))
      setSubmitting(false)
      setInputValue('')
    }
  }

  const methods = prompt?.context.methods ?? []
  const hasTwoFa = methods.includes('2fa')
  const hasPassword = methods.includes('password') || methods.length === 0

  return (
    <Dialog
      open={prompt !== null}
      onOpenChange={(open) => {
        if (!open) handleClose()
      }}
    >
      <DialogContent className='sm:max-w-md'>
        <DialogHeader>
          <DialogTitle>{t('Verify identity to change security settings')}</DialogTitle>
          <DialogDescription>
            {t(
              'Changing domain, login, email or payment settings requires additional verification. This verification is valid for 5 minutes and for this exact change only.'
            )}
          </DialogDescription>
        </DialogHeader>

        {prompt && prompt.context.summary && prompt.context.summary.length > 0 ? (
          <div className='rounded-md bg-muted p-3 text-xs text-muted-foreground'>
            <div className='mb-1 font-medium text-foreground'>{t('Fields to change')}:</div>
            <ul className='list-inside list-disc space-y-0.5'>
              {prompt.context.summary.slice(0, 12).map((item) => (
                <li key={item} className='font-mono break-all'>{item}</li>
              ))}
            </ul>
          </div>
        ) : null}

        {hasTwoFa && hasPassword ? (
          <div className='flex gap-2'>
            <Button
              type='button'
              size='sm'
              variant={method === '2fa' ? 'default' : 'outline'}
              onClick={() => {
                setMethod('2fa')
                setInputValue('')
                setErrorText(null)
              }}
            >
              {t('2FA code')}
            </Button>
            <Button
              type='button'
              size='sm'
              variant={method === 'password' ? 'default' : 'outline'}
              onClick={() => {
                setMethod('password')
                setInputValue('')
                setErrorText(null)
              }}
            >
              {t('Password')}
            </Button>
          </div>
        ) : null}

        <form
          onSubmit={(e) => {
            e.preventDefault()
            void handleSubmit()
          }}
          className='space-y-3'
        >
          <div className='space-y-1.5'>
            <Label htmlFor='trust-stepup-input'>
              {method === '2fa' ? t('Two-factor authentication code') : t('Current password')}
            </Label>
            <Input
              id='trust-stepup-input'
              autoFocus
              type={method === '2fa' ? 'text' : 'password'}
              inputMode={method === '2fa' ? 'numeric' : undefined}
              autoComplete={method === '2fa' ? 'one-time-code' : 'current-password'}
              value={inputValue}
              onChange={(e) => setInputValue(e.target.value)}
              disabled={submitting}
            />
          </div>
          {errorText ? <p className='text-sm text-destructive'>{errorText}</p> : null}
          <DialogFooter>
            <Button type='button' variant='outline' onClick={handleClose} disabled={submitting}>
              {t('Cancel')}
            </Button>
            <Button type='submit' disabled={submitting || !inputValue.trim()}>
              {submitting ? t('Verifying...') : t('Verify and continue')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
