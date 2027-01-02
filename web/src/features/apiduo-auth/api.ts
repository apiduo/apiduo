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
  password_register_enabled?: boolean
  wechat_bind_phone_enabled?: boolean
  legacy_password_migration_enabled?: boolean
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

export async function startSelfWechatBind(grantToken: string): Promise<{
  auth_url: string
  pending_id: string
  wx_cid: string
}> {
  const { data } = await api.post<
    ApiEnvelope<{ auth_url: string; pending_id: string; wx_cid: string }>
  >('/api/apiduo/auth/wechat/bind/start', { grant_token: grantToken }, NO_REFRESH)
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

export interface BindPhoneResultData {
  next_step?: string
  has_phone?: boolean
  session_advanced?: boolean
  access_token?: string
  token_type?: string
  access_expires_at?: number
  session?: Record<string, unknown>
}

export async function bindPhone(
  grantToken: string,
  flowId: string,
  code: string
): Promise<{ success: boolean; data?: BindPhoneResultData }> {
  const { data } = await api.post<
    ApiEnvelope<BindPhoneResultData> & { data?: BindPhoneResultData }
  >(
    '/api/apiduo/auth/phone/bind',
    { grant_token: grantToken, flow_id: flowId, code },
    { ...NO_REFRESH, acceptAuthRotation: true }
  )
  if (!data?.success) throw new Error(data?.message || 'Bind failed')
  return data
}

export interface PhoneAuthMe {
  user_id?: number
  display_name?: string
  has_phone: boolean
  phone_masked?: string
  wechat_bound: boolean
  wechat_enabled?: boolean
  sms_enabled?: boolean
  has_password?: boolean
  password_encryption?: boolean
  phone_newly_bound?: boolean
  step_up_methods?: string[]
  needs_phone_binding_migration?: boolean
  password_login_retired?: boolean
}

export async function fetchPhoneAuthMe(): Promise<PhoneAuthMe | null> {
  const { data } = await api.get<ApiEnvelope<PhoneAuthMe>>(
    '/api/apiduo/auth/me',
    NO_REFRESH
  )
  if (!data?.success || !data.data) return null
  return data.data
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


export async function unbindWechat(grantToken: string, identityId?: number) {
  const { data } = await api.post<ApiEnvelope>(
    '/api/apiduo/auth/wechat/unbind',
    { grant_token: grantToken, ...(identityId ? { identity_id: identityId } : {}) },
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
  wechat_bind_phone_enabled: boolean
  anonymous_phone_login_enabled: boolean
  legacy_password_migration_enabled?: boolean
  password_login_legacy_unbound_only?: boolean
  block_virtual_prefixes?: string[]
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
  credentials?: AuthCredentialsSnapshot
  host_auth_policies?: Record<string, HostAuthPolicyRule>
}

export interface HostAuthPolicyRule {
  password_login: boolean
  mobile_login: boolean
  wechat_login: boolean
  password_register: boolean
  mobile_register: boolean
  wechat_register: boolean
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
  settings: PhoneAuthAdminSettings & {
    host_auth_policies?: Record<string, HostAuthPolicyRule>
  }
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

// ── Super admin identity management (Root browser session + X-Security-Proof) ──

export interface AdminUserIdentityItem {
  id: number
  provider: string
  namespace: string
  masked: string
  verified_at: number
  last_verified_at: number
}

export async function adminListUserIdentities(userId: number): Promise<{
  user: { id: number; username: string; display_name: string; status: number; has_password: boolean }
  identities: AdminUserIdentityItem[]
}> {
  const { data } = await api.get<
    ApiEnvelope<{
      user: { id: number; username: string; display_name: string; status: number; has_password: boolean }
      identities: AdminUserIdentityItem[]
    }>
  >(`/api/apiduo/auth/admin/users/${userId}/identities`, NO_REFRESH)
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Failed to load user identities')}
  return data.data
}

export async function adminLookupUserByMobile(phone: string) {
  const { data } = await api.post<
    ApiEnvelope<{
      found: boolean
      user_id?: number
      username?: string
      display_name?: string
      phone_masked?: string
      identity_id?: number
    }>
  >('/api/apiduo/auth/admin/users/by-phone', { phone }, NO_REFRESH)
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Lookup failed')}
  return data.data
}

export async function adminPreparePhoneBindingContext(
  userId: number,
  phone: string
): Promise<{ user_id: number; binding_type: string; phone_e164: string; phone_masked: string }> {
  const { data } = await api.post<
    ApiEnvelope<{
      user_id: number
      binding_type: string
      phone_e164: string
      phone_masked: string
    }>
  >(
    `/api/apiduo/auth/admin/users/${userId}/phone/prepare`,
    { phone },
    NO_REFRESH
  )
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Failed to prepare phone change')}
  return data.data
}

export async function adminRebindUserPhone(
  userId: number,
  phone: string,
  proofToken: string
) {
  const { data } = await api.put<
    ApiEnvelope<{ next_step: string; phone_masked: string; replaced: boolean }>
  >(
    `/api/apiduo/auth/admin/users/${userId}/phone`,
    { phone },
    {
      ...NO_REFRESH,
      headers: { 'X-Security-Proof': proofToken },
    }
  )
  if (!data?.success) throw new Error(data?.message || 'Phone change failed')
  return data.data
}

export async function adminPrepareIdentityUnbind(
  identityId: number
): Promise<{ user_id: number; identity_id: number; provider: string; masked: string; binding_type: string }> {
  const { data } = await api.get<
    ApiEnvelope<{
      user_id: number
      identity_id: number
      provider: string
      masked: string
      binding_type: string
    }>
  >(`/api/apiduo/auth/admin/identities/${identityId}/prepare-unbind`, NO_REFRESH)
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Failed to prepare unbind')}
  return data.data
}

export async function adminUnbindUserIdentity(
  identityId: number,
  proofToken: string
) {
  const { data } = await api.delete<ApiEnvelope>(
    `/api/apiduo/auth/admin/identities/${identityId}`,
    {
      ...NO_REFRESH,
      headers: { 'X-Security-Proof': proofToken },
    }
  )
  if (!data?.success) throw new Error(data?.message || 'Unbind failed')
  return data.data
}

// ── Page-configured provider credentials (Root only, secrets write-only in UI) ──

export interface AuthCredentialsSnapshot {
  sms_provider?: 'aliyun_pnvs' | 'volc'
  sms_ready?: boolean
  sms_provider_source?: string
  db_sms_provider?: 'aliyun_pnvs' | 'volc'
  db_volc_ak_id_masked?: string
  db_volc_secret_set?: boolean
  db_volc_sms_account?: string
  db_volc_sign_name?: string
  db_volc_template_id?: string
  db_volc_scene?: string
  volc_ready?: boolean
  volc_source?: string
  volc_effective_ak_id_masked?: string
  volc_effective_sign_name?: string
  volc_effective_template_id?: string
  db_configured: boolean
  revision: number
  pepper_configured: boolean

  db_pnvs_access_key_id_masked: string
  db_pnvs_secret_set: boolean
  db_pnvs_sign_name: string
  db_pnvs_template_code: string
  db_pnvs_template_param: string
  db_pnvs_scheme_name: string

  captcha_db_reuse_sms_key: boolean
  captcha_db_access_key_id_masked: string
  captcha_db_access_key_id_set: boolean
  captcha_db_secret_set: boolean
  captcha_db_scene_id: string
  captcha_db_prefix: string
  captcha_db_region: string

  db_wechat_app_id: string
  db_wechat_secret_set: boolean

  pnvs_ready: boolean
  pnvs_source: 'db' | 'env' | 'db+env' | 'none'
  pnvs_effective_ak_id_masked: string
  pnvs_effective_sign_name: string
  pnvs_effective_template_code: string

  captcha_ready: boolean
  captcha_scene_only: boolean
  captcha_ak_source: string
  captcha_effective_scene_id: string
  captcha_effective_prefix: string

  wechat_ready: boolean
  wechat_source: 'db' | 'env' | 'db+env' | 'none'
  wechat_effective_app_id: string
}

export interface UpdateAuthCredentialsPayload {
  sms_provider?: 'aliyun_pnvs' | 'volc'
  volc_access_key_id?: string
  volc_access_key_secret?: string
  volc_sms_account?: string
  volc_sign_name?: string
  volc_template_id?: string
  volc_scene?: string
  pnvs_access_key_id?: string
  pnvs_access_key_secret?: string
  pnvs_sign_name?: string
  pnvs_template_code?: string
  pnvs_template_param?: string
  pnvs_scheme_name?: string
  captcha_reuse_sms_key?: boolean
  captcha_access_key_id?: string
  captcha_access_key_secret?: string
  captcha_scene_id?: string
  captcha_prefix?: string
  captcha_region?: string
  wechat_app_id?: string
  wechat_app_secret?: string
}

export async function getAuthCredentials(): Promise<AuthCredentialsSnapshot> {
  const { data } = await api.get<ApiEnvelope<AuthCredentialsSnapshot>>(
    '/api/apiduo/auth/admin/credentials',
    NO_REFRESH
  )
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Failed to load provider credentials')}
  return data.data
}

export async function updateAuthCredentials(
  payload: UpdateAuthCredentialsPayload
): Promise<AuthCredentialsSnapshot> {
  const { data } = await api.put<ApiEnvelope<AuthCredentialsSnapshot>>(
    '/api/apiduo/auth/admin/credentials',
    payload,
    NO_REFRESH
  )
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Failed to save credentials')}
  return data.data
}

export async function adminPrepareTestSMS(
  phone: string
): Promise<{ user_id: number; phone_e164: string; phone_masked: string; binding_type: string }> {
  const { data } = await api.post<
    ApiEnvelope<{
      user_id: number
      phone_e164: string
      phone_masked: string
      binding_type: string
    }>
  >('/api/apiduo/auth/admin/sms/test/prepare', { phone }, NO_REFRESH)
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Failed to prepare test SMS')}
  return data.data
}

export async function adminSendTestSMS(
  phone: string,
  proofToken: string,
  provider?: 'aliyun_pnvs' | 'volc'
): Promise<{ sent: boolean; provider?: string; phone_masked: string; message: string }> {
  const { data } = await api.post<
    ApiEnvelope<{ sent: boolean; provider?: string; phone_masked: string; message: string }>
  >(
    '/api/apiduo/auth/admin/sms/test',
    { phone, provider },
    { ...NO_REFRESH, headers: { 'X-Security-Proof': proofToken } }
  )
  if (!data?.success || !data.data)
    {throw new Error(data?.message || 'Test SMS failed')}
  return data.data
}
