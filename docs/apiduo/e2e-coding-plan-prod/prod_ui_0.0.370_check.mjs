import puppeteer from 'puppeteer-core'
import { mkdirSync } from 'node:fs'

const CHROME = '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
const OUT = '/Users/macstudio/WorkBuddy/apiduo/docs/apiduo/e2e-coding-plan-prod'
mkdirSync(OUT, { recursive: true })
const ADMIN = process.env.E2E_ADMIN
const PASS = process.env.E2E_PASS
const results = []
const check = (name, ok, detail = '') => {
  results.push({ name, ok: !!ok })
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${ok ? '' : ' :: ' + String(detail).slice(0, 240)}`)
}
async function clickExact(page, text, selectors = ['button', 'a']) {
  for (const sel of selectors) {
    for (const h of await page.$$(sel)) {
      const info = await h.evaluate((el) => ({
        t: (el.innerText || '').trim(),
        visible: el.getBoundingClientRect().width > 0 && getComputedStyle(el).visibility !== 'hidden',
      }))
      if (info.visible && info.t === text) {
        await h.evaluate((el) => el.scrollIntoView({ block: 'center' }))
        try { await h.click() } catch { await h.evaluate((el) => el.click()) }
        return true
      }
    }
  }
  throw new Error(`no visible ${selectors.join('/')} with exact text "${text}"`)
}
async function dismissAnnouncements(page) {
  await page.waitForFunction(
    () => [...document.querySelectorAll('button')].some((b) => ['I have read', '我已阅读', '已读'].includes((b.innerText || '').trim())),
    { timeout: 4000 }
  ).catch(() => {})
  for (const b of await page.$$('button')) {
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
  const ctx = await browser.createBrowserContext()
  const page = await ctx.newPage()
  await page.setViewport({ width: 1440, height: 900 })
  await page.evaluateOnNewDocument(() => { try { localStorage.setItem('i18nextLng', 'en') } catch {} })
  const errors = { console: [], pageerror: [], bad: [] }
  page.on('console', (m) => { if (m.type() === 'error') { const t = m.text(); if (!/favicon|Failed to load resource.*40[13]/.test(t)) errors.console.push(t) } })
  page.on('pageerror', (e) => errors.pageerror.push(String(e)))
  page.on('response', (r) => { if (r.status() >= 400) errors.bad.push(`${r.status()} ${r.request().method()} ${r.url().replace('https://apiduo.cn', '')}`) })

  const t0 = Date.now()
  await page.goto('https://apiduo.cn/sign-in?redirect=%2F', { waitUntil: 'networkidle2', timeout: 45000 })
  await page.waitForFunction(() => (document.body?.innerText || '').includes('Sign in'), { timeout: 20000 })
  await page.type('input[placeholder="Enter your username or email"]', ADMIN, { delay: 15 })
  await page.type('input[placeholder="Enter password"]', PASS, { delay: 15 })
  await clickExact(page, 'Sign in')
  await page.waitForFunction(() => location.pathname === '/' && (document.body?.innerText || '').length > 300, { timeout: 25000 })
  await page.waitForNetworkIdle({ idleTime: 600, timeout: 10000 }).catch(() => {})
  const homeMs = Date.now() - t0
  const homeText = await page.evaluate(() => document.body.innerText)
  check('登录后首页渲染（懒加载 Home 门面正常）', homeText.length > 500 && !/Failed to load/i.test(homeText), `len=${homeText.length}`)
  const headerInfo = await page.evaluate(() => ({
    headerButtons: [...document.querySelectorAll('header button, header a')].map((e) => (e.getAttribute('aria-label') || e.innerText || '').trim()).filter(Boolean).slice(0, 20),
    headerHtmlLen: (document.querySelector('header')?.innerHTML || '').length,
  }))
  check('登录态公共头部渲染（含懒加载 ProfileDropdown）', headerInfo.headerHtmlLen > 500 && headerInfo.headerButtons.length >= 3, JSON.stringify(headerInfo).slice(0, 200))
  await page.screenshot({ path: `${OUT}/13-home-logged-in-0.0.370.png`, fullPage: false })

  await page.goto('https://apiduo.cn/system-settings/site/coding-plan', { waitUntil: 'networkidle2', timeout: 45000 })
  await dismissAnnouncements(page)
  await page.waitForFunction(() => (document.body?.innerText || '').includes('Subscription operations'), { timeout: 30000 })
  await page.waitForNetworkIdle({ idleTime: 600, timeout: 10000 }).catch(() => {})
  let text = await page.evaluate(() => document.body.innerText)
  check('管理端 Coding Plan 配置页出现「Subscription operations」区块', text.includes('Subscription operations') && text.includes('Uncertain reservations') === false, text.slice(-400))
  const heading = await page.$('h3')
  const hs = await page.$$('h3')
  let opsHeading = null
  for (const h of hs) { if (((await h.evaluate((e) => e.innerText)) || '').trim() === 'Subscription operations') opsHeading = h }
  if (opsHeading) await opsHeading.evaluate((el) => el.scrollIntoView({ block: 'start' }))
  await new Promise((r) => setTimeout(r, 400))
  await page.screenshot({ path: `${OUT}/14-admin-subscription-ops-0.0.370.png`, fullPage: false })
  let opsSection = null
  for (const sec of await page.$$('section')) {
    const has = await sec.evaluate((el) => [...el.querySelectorAll('h3')].some((h) => (h.innerText || '').trim() === 'Subscription operations'))
    if (has) { opsSection = sec; break }
  }
  check('找到订阅运维区块容器', !!opsSection)
  // Load reservations read-only for existing subscription #8
  const lookup = opsSection ? await opsSection.$('input') : null
  await lookup.click({ clickCount: 3 })
  await lookup.type('8', { delay: 20 })
  const loaded = await clickExact(page, 'Load reservations').then(() => true).catch(() => false)
  check('点击 Load reservations 可提交查询', loaded)
  await page.waitForFunction(() => {
    const t = document.body?.innerText || ''
    return t.includes('No uncertain reservations.') || t.includes('Uncertain reservations') && /Resolve reservation|Settlement pending/.test(t) || t.includes('Could not load reservations.')
  }, { timeout: 15000 }).catch(() => {})
  await page.waitForNetworkIdle({ idleTime: 500, timeout: 8000 }).catch(() => {})
  text = await page.evaluate(() => document.body.innerText)
  check('订阅 #8 待核实预扣列表加载完成（空态或列表/错误态可见）', text.includes('Uncertain reservations') && (text.includes('No uncertain reservations.') || text.includes('Resolve reservation') || text.includes('Could not load reservations.')), text.slice(-500))
  check('Rebuild Gate 表单存在且未自动提交', text.includes('Rebuild Gate') && text.includes('Operation ID'))
  const loadedInputs = opsSection ? await opsSection.$$('input') : []
  check('加载后区块包含订阅 ID / Operation ID / Reason 输入', loadedInputs.length >= 3, `inputs=${loadedInputs.length}`)
  await page.screenshot({ path: `${OUT}/15-admin-uncertain-loaded-0.0.370.png`, fullPage: false })
  check('管理端页面无 console error', errors.console.length === 0, errors.console.join(' | '))
  check('管理端页面无 pageerror', errors.pageerror.length === 0, errors.pageerror.join(' | '))
  const badNonAuth = errors.bad.filter((x) => !/\/api\/user\/auth\/refresh|401 \/api\/user\/self|403 \/api\/user\/self/.test(x))
  check('管理端页面无 4xx/5xx API 响应', badNonAuth.length === 0, badNonAuth.join(' | '))
  console.log('HOME_READY_MS=', homeMs)
  await ctx.close()
} catch (e) {
  check('脚本执行未抛异常', false, e?.stack || String(e))
} finally {
  await browser.close().catch(() => {})
}
const failed = results.filter((r) => !r.ok)
console.log(`\n== SUMMARY: PASS=${results.length - failed.length} FAIL=${failed.length}`)
process.exit(failed.length ? 1 : 0)
