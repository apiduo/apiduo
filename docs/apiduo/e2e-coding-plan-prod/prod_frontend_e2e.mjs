import puppeteer from 'puppeteer-core'
import { mkdirSync } from 'node:fs'

const CHROME = '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
const OUT = '/Users/macstudio/WorkBuddy/apiduo/docs/apiduo/e2e-coding-plan-prod'
mkdirSync(OUT, { recursive: true })

const USER = process.env.E2E_USER
const PASS = process.env.E2E_PASS
const ADMIN = process.env.E2E_ADMIN
const ADMIN_PASS = process.env.E2E_ADMIN_PASS
const results = []
const check = (name, ok, detail = '') => {
  results.push({ name, ok: !!ok, detail: String(detail).slice(0, 300) })
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${ok ? '' : ' :: ' + String(detail).slice(0, 300)}`)
}

async function newPage(browser) {
  const ctx = await browser.createBrowserContext()
  const page = await ctx.newPage()
  await page.setViewport({ width: 1440, height: 900, deviceScaleFactor: 1 })
  await page.evaluateOnNewDocument(() => {
    try { localStorage.setItem('i18nextLng', 'en') } catch {}
  })
  const errors = { console: [], pageerror: [], failed: [], bad: [] }
  page.on('console', (m) => {
    if (m.type() === 'error') {
      const text = m.text()
      if (!/favicon|Failed to load resource.*40[13]/.test(text)) errors.console.push(text)
    }
  })
  page.on('pageerror', (e) => errors.pageerror.push(String(e)))
  page.on('requestfailed', (r) => errors.failed.push(`${r.url()} ${r.failure()?.errorText || ''}`))
  page.on('response', (r) => {
    const s = r.status()
    if (s >= 400) errors.bad.push(`${s} ${r.request().method()} ${r.url().replace('https://apiduo.cn', '')}`)
  })
  return { page, errors, ctx }
}

async function waitText(page, text, timeout = 20000) {
  await page.waitForFunction((t) => (document.body?.innerText || '').includes(t), { timeout }, text)
}

async function bodyText(page) {
  return page.evaluate(() => document.body?.innerText || '')
}

async function clickExact(page, text, selectors = ['button', 'a']) {
  for (const sel of selectors) {
    const handles = await page.$$(sel)
    for (const h of handles) {
      const info = await h.evaluate((el) => {
        const r = el.getBoundingClientRect()
        return { t: (el.innerText || '').trim(), visible: r.width > 0 && r.height > 0 && getComputedStyle(el).visibility !== 'hidden' }
      })
      if (info.visible && info.t === text) {
        await h.evaluate((el) => el.scrollIntoView({ block: 'center' }))
        try {
          await h.click()
        } catch {
          await h.evaluate((el) => el.click())
        }
        return true
      }
    }
  }
  throw new Error(`no visible ${selectors.join('/')} with exact text "${text}"`)
}

async function login(page, username, password, redirectPath) {
  const url = `https://apiduo.cn/sign-in?redirect=${encodeURIComponent(redirectPath)}`
  await page.goto(url, { waitUntil: 'networkidle2', timeout: 30000 })
  await waitText(page, 'Sign in')
  await page.type('input[placeholder="Enter your username or email"]', username, { delay: 15 })
  await page.type('input[placeholder="Enter password"]', password, { delay: 15 })
  await clickExact(page, 'Sign in')
  await page.waitForFunction((p) => location.pathname.startsWith(p), { timeout: 20000 }, redirectPath.split('?')[0])
  await page.waitForNetworkIdle({ idleTime: 800, timeout: 20000 }).catch(() => {})
}

async function dismissAnnouncements(page) {
  await page.waitForFunction(
    () => [...document.querySelectorAll('button')].some((b) => ['I have read', '我已阅读', '已读'].includes((b.innerText || '').trim())),
    { timeout: 5000 }
  ).catch(() => {})
  const btns = await page.$$('button')
  for (const b of btns) {
    const t = await b.evaluate((el) => (el.innerText || '').trim())
    if (['I have read', '我已阅读', '已读'].includes(t)) {
      await b.evaluate((el) => el.click())
      await new Promise((r) => setTimeout(r, 600))
      return true
    }
  }
  return false
}

const browser = await puppeteer.launch({
  executablePath: CHROME,
  headless: true,
  args: ['--no-sandbox', '--disable-gpu', '--hide-scrollbars', '--window-size=1440,900'],
})

try {
  // ---------------- user console ----------------
  if (!process.env.E2E_SKIP_USER) {
    const { page, errors, ctx } = await newPage(browser)
    await login(page, USER, PASS, '/coding-plan/console')
    await waitText(page, 'Token Plan', 25000)
    const dismissed = await dismissAnnouncements(page)
    check('新用户登录后强提醒公告弹窗可确认关闭', dismissed, 'no confirm button found')
    await waitText(page, 'Active subscriptions', 20000)
    let text = await bodyText(page)
    check('登录后进入 /coding-plan/console 并加载订阅概览', page.url().includes('/coding-plan/console') && text.includes('Active subscriptions'), page.url())
    check('概览展示测试 Team 订阅（E2E Team Prod 113651）', text.includes('E2E Team Prod 113651'), text.slice(0, 600))
    check('概览展示 2 个生效订阅（#17/#18）', text.includes('#17') && text.includes('#18'), text.slice(0, 800))
    check('概览展示 Team 字段/分组信息', /Team|key group|Key groups/i.test(text), text.slice(0, 1200))
    await page.screenshot({ path: `${OUT}/05-console-overview.png`, fullPage: false })

    // Team page
    await clickExact(page, 'Team', ['a', 'button'])
    await waitText(page, 'Key groups', 15000)
    await page.waitForNetworkIdle({ idleTime: 600, timeout: 10000 }).catch(() => {})
    text = await bodyText(page)
    check('Team 页展示分组列表（alice/project-x/replacement）', ['alice', 'ci-bot', 'project-x', 'replacement'].every((n) => text.includes(n)), text.slice(0, 800))
    check('Team 页展示名额占用 5 / 5 与名额用尽提示', text.includes('5 / 5') && text.includes('Group limit reached'), text.slice(0, 600))
    check('Team 页展示归档分组（archived）', /archived/i.test(text), text.slice(0, 1200))
    await page.screenshot({ path: `${OUT}/06-console-team.png`, fullPage: false })

    // Switch to the second (empty) Team subscription and create a group via UI
    const picker = await page.$('select[aria-label="Subscription"]')
    check('Team 页多订阅下拉可切换（Subscription picker）', !!picker)
    if (picker) {
      await page.select('select[aria-label="Subscription"]', '18')
      await page.waitForFunction(() => (document.body?.innerText || '').includes('0 / 5'), { timeout: 10000 }).catch(() => {})
    }
    text = await bodyText(page)
    check('切换到订阅 #18 后分组占用 0 / 5', text.includes('0 / 5') && text.includes('#18'), text.slice(0, 800))
    await clickExact(page, 'Create group', ['button'])
    await waitText(page, 'Group name', 5000)
    const nameInput = await page.$('input[id$="-name"]')
    check('打开 Create group 对话框并出现分组名称输入框', !!nameInput)
    if (nameInput) {
      await nameInput.type('ui-group', { delay: 10 })
      await clickExact(page, 'Save', ['button'])
      await page.waitForFunction(() => (document.body?.innerText || '').includes('ui-group') && (document.body?.innerText || '').includes('Group created'), { timeout: 15000 }).catch(() => {})
    }
    text = await bodyText(page)
    check('UI 创建分组 ui-group 成功（toast Group created + 列表出现）', text.includes('ui-group') && text.includes('Group created'), text.slice(0, 1200))
    await page.screenshot({ path: `${OUT}/07-console-team-created.png`, fullPage: false })

    // Tokens page
    await clickExact(page, 'API tokens', ['a', 'button'])
    await waitText(page, 'Dedicated tokens', 15000)
    await page.waitForNetworkIdle({ idleTime: 600, timeout: 10000 }).catch(() => {})
    text = await bodyText(page)
    check('API tokens 页展示已有 Key（alice-mac/ci-main/proj-key）', ['alice-mac', 'ci-main', 'proj-key'].every((n) => text.includes(n)), text.slice(0, 900))
    check('API tokens 页展示已吊销 ci-main', /revoked/i.test(text), text.slice(0, 900))
    await page.screenshot({ path: `${OUT}/08-console-tokens.png`, fullPage: false })

    await clickExact(page, 'Create token', ['button'])
    await waitText(page, 'Token name', 8000)
    const seatSelect = await page.$('#coding-plan-token-group')
    check('Create token 对话框出现分组下拉（Team 必选）', !!seatSelect)
    if (seatSelect) {
      if (await page.$('#coding-plan-token-subscription')) {
        await page.select('#coding-plan-token-subscription', '18')
      }
      await page.waitForFunction(() => {
        const sel = document.querySelector('#coding-plan-token-group')
        return [...(sel?.options || [])].some((o) => (o.textContent || '').includes('ui-group'))
      }, { timeout: 10000 }).catch(() => {})
      const val = await page.evaluate(() => {
        const sel = document.querySelector('#coding-plan-token-group')
        const opt = [...(sel?.options || [])].find((o) => (o.textContent || '').includes('ui-group'))
        return opt ? opt.value : ''
      })
      if (val) await page.select('#coding-plan-token-group', val)
      await page.type('#coding-plan-token-name', 'ui-token', { delay: 10 })
      await clickExact(page, 'Confirm', ['button'])
      await page.waitForFunction(() => {
        const t = document.body?.innerText || ''
        return t.includes('Coding Plan token created') || t.includes('sk-coding-')
      }, { timeout: 15000 }).catch(() => {})
      await page.waitForNetworkIdle({ idleTime: 600, timeout: 10000 }).catch(() => {})
      text = await bodyText(page)
      check('UI 创建 Token（ui-group/ui-token）成功并显示明文或 toast', text.includes('Coding Plan token created') || /sk-coding-[A-Za-z0-9_-]{8,}/.test(text), text.slice(0, 1500))
      await page.screenshot({ path: `${OUT}/09-console-token-created.png`, fullPage: false })
    }

    // Usage page
    await clickExact(page, 'Usage', ['a', 'button'])
    await waitText(page, 'Recent requests', 20000)
    await page.waitForNetworkIdle({ idleTime: 800, timeout: 15000 }).catch(() => {})
    text = await bodyText(page)
    check('Usage 页加载近期请求并展示真实模型调用', text.includes('glm-5-3-flash'), text.slice(0, 1000))
    check('Usage 页展示导出与筛选控件（Export CSV/All groups/All keys）', text.includes('Export CSV') && /All groups|All keys/i.test(text), text.slice(0, 1200))
    await page.screenshot({ path: `${OUT}/10-console-usage.png`, fullPage: false })

    // Plan overview / landing link
    await clickExact(page, 'Plan overview', ['a', 'button'])
    await waitText(page, 'Invite & earn', 15000)
    text = await bodyText(page)
    check('概览页展示邀请返利卡片', text.includes('Invite & earn'), text.slice(0, 600))

    check('用户端控制台无 pageerror', errors.pageerror.length === 0, errors.pageerror.join(' | '))
    check('用户端控制台无 console error', errors.console.length === 0, errors.console.join(' | '))
    const badNonAuth = errors.bad.filter((x) => !/\/api\/user\/auth\/refresh|401 \/api\/user\/self|403 \/api\/user\/self/.test(x))
    check('用户端控制台无 4xx/5xx API 响应', badNonAuth.length === 0, badNonAuth.join(' | '))
    await ctx.close()
  }

  // ---------------- admin settings ----------------
  if (ADMIN) {
    const { page, errors, ctx } = await newPage(browser)
    await login(page, ADMIN, ADMIN_PASS, '/system-settings/site/coding-plan')
    await dismissAnnouncements(page)
    await waitText(page, 'Coding Plan', 25000).catch(() => {})
    await waitText(page, 'Lite', 20000).catch(() => {})
    await page.waitForNetworkIdle({ idleTime: 800, timeout: 15000 }).catch(() => {})
    const text = await bodyText(page)
    check('管理员进入 Coding Plan 设置页（/system-settings/site/coding-plan）', page.url().includes('/system-settings/site/coding-plan'), page.url())
    check('设置页展示套餐列表（Lite/Pro/Max/Ultra/Team）', ['Lite', 'Pro', 'Max', 'Ultra', 'Team'].every((n) => text.includes(n)), text.slice(0, 1200))
    check('设置页展示开关与全局配置（Enable Coding Plan / Display name）', /Enable Coding Plan|Coding Plan/i.test(text) && text.includes('Display name'), text.slice(0, 1200))
    await page.screenshot({ path: `${OUT}/11-admin-coding-plan-settings.png`, fullPage: false })
    check('管理端设置页无 pageerror', errors.pageerror.length === 0, errors.pageerror.join(' | '))
    const badNonAuth = errors.bad.filter((x) => !/\/api\/user\/auth\/refresh|401 \/api\/user\/self|403 \/api\/user\/self/.test(x))
    check('管理端设置页无 4xx/5xx API 响应', badNonAuth.length === 0, badNonAuth.join(' | '))
    await ctx.close()
  }
} catch (err) {
  check('脚本执行未抛异常', false, err?.stack || String(err))
} finally {
  await browser.close().catch(() => {})
}

const failed = results.filter((r) => !r.ok)
console.log(`\n== FRONTEND SUMMARY: PASS=${results.length - failed.length} FAIL=${failed.length}`)
for (const f of failed) console.log(`FAILED: ${f.name} :: ${f.detail}`)
process.exit(failed.length ? 1 : 0)
