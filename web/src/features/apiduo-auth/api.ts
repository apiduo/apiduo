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
import { encryptPassword } from '@/features/auth/lib/password-encryption'
import { api } from '@/lib/http-client'

import type { HumanVerifyFields } from './human-verify'

export interface PhoneAuthSiteConfig {
  site_name: string
  logo: string
  icp_number: string
  auth_methods: string[]
  mobile_register_enabled: boolean
  password_login_enabled: boolean
  captcha_scene_id: string
  captcha_prefix?: string
  captcha_region?: string
  captcha_enabled?: boolean
  sandbox_mode?: boolean
  resend_cooldown?: number
  passkey_enabled?: boolean
}

export type AuthNextStep =
  | 'verify_phone_for_wechat'
  | 'dormant_verify'
  | 'device_sms_required'
  | 'switch_account_confirm'
  | 'relogin_required'

export interface NextStepData {
  next_step: AuthNextStep
  handoff_id?: string
  pending_id?: string
  device_id?: string
  phone_masked?: string
  methods?: string[]
  expires_in?: number
}

export interface ApiEnvelope<T = unknown> {
  success: boolean
  message?: string
  code?: string
  remaining_tries?: number
  data?: T
}

const NO_REFRESH = { skipAuthRefresh: true, skipErrorHandler: true } as const

export function ensureHumanVerifyFields(
  captchaOrFields?: string | HumanVerifyFields
): HumanVerifyFields {
  if (typeof captchaOrFields === 'string') {
    return captchaOrFields ? { captcha_param: captchaOrFields } : {}
  }
  return captchaOrFields || {}
}

export async function fetchPhoneAuthSiteConfig(): Promise<PhoneAuthSiteConfig | null> {
  const { data } = await api.get<ApiEnvelope<PhoneAuthSiteConfig>>(
    '/api/apiduo/auth/site-config',
    NO_REFRESH
  )
  if (!data?.success || !data.data) return null
  return data.data
}

export async function sendLoginSMS(
  phone: string,
  captchaOrFields?: string | HumanVerifyFields
): Promise<
  ApiEnvelope<{
    flow_id: string
    resend_after: number
    debug_code?: string
    sandbox_mode?: boolean
  }>
> {
  const { data } = await api.post<
    ApiEnvelope<{
      flow_id: string
      resend_after: number
      debug_code?: string
      sandbox_mode?: boolean
    }>
  >(
    '/api/apiduo/auth/sms/send',
    { phone, ...ensureHumanVerifyFields(captchaOrFields) },
    NO_REFRESH
  )
  return data
}

export async function verifyLoginSMS(
  flowId: string,
  code: string
): Promise<ApiEnvelope> {
  const { data } = await api.post<ApiEnvelope>(
    '/api/apiduo/auth/sms/verify',
    { flow_id: flowId, code },
    NO_REFRESH
  )
  return data
}

export async function startWechatLogin(
  intent: 'login' | 'dormant_wechat' = 'login',
  deviceId?: string
): Promise<{
  auth_url: string
  wx_cid: string
}> {
  const { data } = await api.post<
    ApiEnvelope<{ auth_url: string; wx_cid: string }>
  >(
    '/api/apiduo/auth/wechat/start',
    { intent, ...(deviceId ? { device_id: deviceId } : {}) },
    NO_REFRESH
  )
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'WeChat start failed')}
  return data.data
}

export async function consumeWechatHandoff(
  handoffId: string,
  confirmSwitch = false,
  currentSid = ''
) {
  const { data } = await api.post<ApiEnvelope>(
    '/api/apiduo/auth/wechat/handoff',
    {
      handoff_id: handoffId,
      confirm_switch: confirmSwitch,
      current_sid: currentSid,
    },
    NO_REFRESH
  )
  return data
}

export async function sendWechatPendingSMS(
  pendingId: string,
  phone: string,
  captchaOrFields?: string | HumanVerifyFields
): Promise<ApiEnvelope<{ flow_id: string; debug_code?: string }>> {
  const { data } = await api.post<
    ApiEnvelope<{ flow_id: string; debug_code?: string }>
  >(
    '/api/apiduo/auth/wechat/pending/sms/send',
    {
      pending_id: pendingId,
      phone,
      ...ensureHumanVerifyFields(captchaOrFields),
    },
    NO_REFRESH
  )
  return data
}

export async function completeWechatBindPhone(
  pendingId: string,
  flowId: string,
  code: string
) {
  const { data } = await api.post<ApiEnvelope>(
    '/api/apiduo/auth/wechat/complete-bind-phone',
    { pending_id: pendingId, flow_id: flowId, code },
    NO_REFRESH
  )
  return data
}

export async function sendDeviceSMS(
  deviceId: string,
  captchaOrFields?: string | HumanVerifyFields
): Promise<ApiEnvelope<{ phone_masked?: string; debug_code?: string }>> {
  const { data } = await api.post<
    ApiEnvelope<{ phone_masked?: string; debug_code?: string }>
  >(
    '/api/apiduo/auth/device/sms/send',
    { device_id: deviceId, ...ensureHumanVerifyFields(captchaOrFields) },
    NO_REFRESH
  )
  return data
}

export async function verifyDevice(
  deviceId: string,
  method: 'sms' | 'password',
  value: string,
  passwordEnc?: { password_encryption_enabled?: boolean }
) {
  let payload: Record<string, string>
  if (method === 'sms') {
    payload = { device_id: deviceId, method, code: value }
  } else if (passwordEnc?.password_encryption_enabled) {
    const enc = await encryptPassword(value)
    payload = {
      device_id: deviceId,
      method,
      password_encrypted: enc.password_encrypted,
      encryption_key_id: enc.encryption_key_id,
    }
  } else {
    payload = { device_id: deviceId, method, password: value }
  }
  const { data } = await api.post<ApiEnvelope>(
    '/api/apiduo/auth/device/verify',
    payload,
    NO_REFRESH
  )
  return data
}

export async function fetchPendingWechatBind(pendingId: string) {
  const { data } = await api.get<
    ApiEnvelope<{ pending_id: string; ready: boolean }>
  >('/api/apiduo/auth/wechat/pending-bind', {
    params: { pending_id: pendingId },
    ...NO_REFRESH,
  })
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Pending bind not ready')}
  return data.data
}

export async function confirmWechatBind(pendingId: string) {
  const { data } = await api.post<ApiEnvelope>(
    '/api/apiduo/auth/wechat/bind/confirm',
    { pending_id: pendingId },
    NO_REFRESH
  )
  if (!data?.success) throw new Error(data?.message || 'Bind failed')
}

export async function cancelWechatPendingBind(pendingId: string) {
  await api.post(
    '/api/apiduo/auth/wechat/pending-cancel',
    { pending_id: pendingId },
    NO_REFRESH
  )
}

export async function startSelfWechatBind(): Promise<{
  auth_url: string
  pending_id: string
  wx_cid: string
}> {
  const { data } = await api.post<
    ApiEnvelope<{ auth_url: string; pending_id: string; wx_cid: string }>
  >('/api/apiduo/auth/wechat/bind/start', {}, NO_REFRESH)
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Bind start failed')}
  return data.data
}

export async function fetchPowToken(): Promise<{
  pow_token: string
  difficulty: number
}> {
  const { data } = await api.get<
    ApiEnvelope<{ pow_token: string; difficulty: number }>
  >('/api/apiduo/auth/pow-challenge', NO_REFRESH)
  if (!data?.success || !data.data) throw new Error('PoW unavailable')
  return data.data
}

export async function setInitialPassword(
  grantToken: string,
  password: string,
  passwordEncryptionEnabled = false
) {
  const pwdFields = passwordEncryptionEnabled
    ? await encryptPassword(password)
    : { password }
  const { data } = await api.post<ApiEnvelope>(
    '/api/apiduo/auth/password/set-initial',
    { grant_token: grantToken, ...pwdFields },
    {
      ...NO_REFRESH,
      acceptAuthRotation: true,
    }
  )
  if (!data?.success) throw new Error(data?.message || 'Set password failed')
  return data
}

export async function stepUpVerifyCredential(input: {
  action: string
  method: 'password' | '2fa'
  credential: string
  targetPhone?: string
  passwordEncryptionEnabled?: boolean
}): Promise<ApiEnvelope<{ grant_token: string }>> {
  const body: Record<string, unknown> = {
    action: input.action,
    method: input.method,
  }
  if (input.targetPhone) body.target_phone = input.targetPhone
  if (input.method === 'password' && input.passwordEncryptionEnabled) {
    Object.assign(body, await encryptPassword(input.credential))
  } else if (input.method === 'password') {
    body.password = input.credential
  } else {
    body.code = input.credential
  }
  const { data } = await api.post<ApiEnvelope<{ grant_token: string }>>(
    '/api/apiduo/auth/step-up/verify',
    body,
    NO_REFRESH
  )
  return data
}

export async function stepUpSendSMS(
  action?: string
): Promise<
  ApiEnvelope<{
    flow_id: string
    phone_masked: string
    debug_code?: string
    resend_after?: number
  }>
> {
  const { data } = await api.post<
    ApiEnvelope<{
      flow_id: string
      phone_masked: string
      debug_code?: string
      resend_after?: number
    }>
  >(
    '/api/apiduo/auth/step-up/sms/send',
    action ? { action } : {},
    NO_REFRESH
  )
  return data
}

export async function stepUpVerifyPhoneSMS(
  code: string,
  action: string,
  flowId: string,
  targetPhone?: string
): Promise<ApiEnvelope<{ grant_token: string }>> {
  const { data } = await api.post<ApiEnvelope<{ grant_token: string }>>(
    '/api/apiduo/auth/step-up/verify',
    {
      action,
      method: 'sms',
      code,
      flow_id: flowId,
      ...(targetPhone ? { target_phone: targetPhone } : {}),
    },
    NO_REFRESH
  )
  return data
}

export async function prepareStepUpPasskey(
  action: string,
  targetPhone?: string
): Promise<{
  nonce: string
  scope: string
  context: Record<string, unknown>
}> {
  const { data } = await api.post<
    ApiEnvelope<{
      nonce: string
      scope: string
      context: Record<string, unknown>
    }>
  >(
    '/api/apiduo/auth/step-up/passkey-prepare',
    { action, ...(targetPhone ? { target_phone: targetPhone } : {}) },
    NO_REFRESH
  )
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Passkey prepare failed')}
  return data.data
}

export async function exchangeStepUpPasskeyProof(
  proofToken: string,
  nonce: string
): Promise<string> {
  const { data } = await api.post<
    ApiEnvelope<{ grant_token: string }>
  >(
    '/api/apiduo/auth/step-up/exchange-proof',
    { proof_token: proofToken, nonce },
    NO_REFRESH
  )
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Passkey verification failed')}
  return data.data.grant_token
}

export async function bindPhone(
  grantToken: string,
  flowId: string,
  code: string
) {
  const { data } = await api.post<ApiEnvelope>(
    '/api/apiduo/auth/phone/bind',
    { grant_token: grantToken, flow_id: flowId, code },
    NO_REFRESH
  )
  if (!data?.success) throw new Error(data?.message || 'Bind failed')
  return data
}

export async function rebindPhone(
  grantToken: string,
  flowId: string,
  code: string,
  targetPhone: string
) {
  const { data } = await api.post<ApiEnvelope>(
    '/api/apiduo/auth/phone/rebind',
    {
      grant_token: grantToken,
      flow_id: flowId,
      code,
      target_phone: targetPhone,
    },
    NO_REFRESH
  )
  if (!data?.success) throw new Error(data?.message || 'Rebind failed')
  return data
}

export async function unbindPhone(grantToken: string) {
  const { data } = await api.post<ApiEnvelope>(
    '/api/apiduo/auth/phone/unbind',
    { grant_token: grantToken },
    NO_REFRESH
  )
  if (!data?.success) throw new Error(data?.message || 'Unbind failed')
  return data
}

export async function unbindWechat(grantToken: string) {
  const { data } = await api.post<ApiEnvelope>(
    '/api/apiduo/auth/wechat/unbind',
    { grant_token: grantToken },
    NO_REFRESH
  )
  if (!data?.success) throw new Error(data?.message || 'Unbind failed')
  return data
}

export async function sendSessionPhoneSMS(
  phone: string,
  scene: 'bind' | 'phone_rebind',
  captchaOrFields?: string | HumanVerifyFields
): Promise<ApiEnvelope<{ flow_id: string; debug_code?: string }>> {
  const { data } = await api.post<
    ApiEnvelope<{ flow_id: string; debug_code?: string }>
  >(
    '/api/apiduo/auth/phone/sms/send',
    {
      phone,
      scene,
      ...ensureHumanVerifyFields(captchaOrFields),
    },
    NO_REFRESH
  )
  return data
}

// ── Admin settings API ──────────────────────────────────────────────────────

export interface PhoneAuthAdminSettings {
  sms_enabled: boolean
  wechat_enabled: boolean
  mobile_register_enabled: boolean
  resend_cooldown_seconds: number
  daily_per_phone_limit: number
  daily_global_budget_count: number
  dormant_days_threshold: number
  new_device_sms_required: boolean
}

export interface PhoneAuthAdminConfigResponse {
  settings: PhoneAuthAdminSettings
  brand_sites?: unknown[]
  wechat_app_id?: string
  wechat_secret_set?: boolean
  pnvs_configured?: boolean
  captcha_configured?: boolean
  captcha_prefix_set?: boolean
  sandbox_enabled?: boolean
  pepper_configured?: boolean
}

export async function getPhoneAuthAdminConfig(): Promise<PhoneAuthAdminConfigResponse> {
  const { data } = await api.get<ApiEnvelope<PhoneAuthAdminConfigResponse>>(
    '/api/apiduo/auth/admin/config',
    NO_REFRESH
  )
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Failed to load phone auth config')}
  return data.data
}

export async function updatePhoneAuthAdminConfig(
  settings: PhoneAuthAdminSettings
): Promise<PhoneAuthAdminSettings> {
  const { data } = await api.put<ApiEnvelope<PhoneAuthAdminSettings>>(
    '/api/apiduo/auth/admin/config',
    settings,
    NO_REFRESH
  )
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Failed to save phone auth config')}
  return data.data
}
