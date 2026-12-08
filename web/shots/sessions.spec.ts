import { expect, test, type Page, type Route } from '@playwright/test'
import { existsSync, mkdirSync, readFileSync } from 'node:fs'
import { extname, join } from 'node:path'

// Screenshots of the Sessions window (web/dist, built first): the
// machines' terminals and the agent sessions on the left, terminal tabs on
// the right with a terminal's ⋯ menu. The page's API calls and the
// terminals' WebSockets are answered here.
//   pnpm build && pnpm shots sessions

const dist = join(import.meta.dirname, '..', 'dist')
const out = process.env.SHOTS_DIR ?? join(import.meta.dirname, 'out')
mkdirSync(out, { recursive: true })
const ORIGIN = 'http://tray.test'
const TYPES: Record<string, string> = { '.js': 'text/javascript', '.css': 'text/css', '.html': 'text/html', '.svg': 'image/svg+xml', '.png': 'image/png' }

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString()
const pool = {
  workers: [
    { name: 'lubo_home', state: 'online', node: { name: 'lubo_home', os: 'windows' } },
    { name: 'devbox-7', state: 'online', node: { name: 'devbox-7', os: 'linux' } },
    { name: 'mac-mini', state: 'online', node: { name: 'mac-mini', os: 'darwin' } },
  ],
}
const terms: Record<string, unknown[]> = {
  lubo_home: [
    { name: 'default', argv: [], created_at: ago(190), title: '' },
    { name: 'pwsh-3f2a', argv: ['pwsh.exe'], created_at: ago(25), title: 'web build' },
    { name: 'claude-91be', argv: ['claude'], created_at: ago(40) },
  ],
  'devbox-7': [{ name: 'bash-0c11', argv: ['bash'], created_at: ago(300), title: 'logs' }],
  'mac-mini': [],
}
const agents = {
  items: [
    {
      key: 'lubo_home/claude/abc',
      worker: 'lubo_home',
      agent: 'claude',
      id: 'abc',
      title: 'desktop terminals like the phone',
      where: 'longarm',
      session: 'claude-91be',
      state: 'working',
      last_activity: ago(1),
    },
    { key: 'devbox-7/copilot/x1', worker: 'devbox-7', agent: 'copilot', id: 'x1', title: 'flaky relay test', where: 'none', state: 'ended', modified: ago(600) },
  ],
}

const PROMPT = '\x1b[32mPS\x1b[0m C:\\src\\longarm> '
const screen = [
  '\x1b]9;9;"C:\\src\\longarm"\x07',
  PROMPT + 'node web/build.mjs\r\n',
  'vite v8.3.5 building for production...\r\n',
  '\x1b[32m✓\x1b[0m 1204 modules transformed.\r\n',
  'dist/index.html                  0.41 kB\r\n',
  'dist/assets/index.css           58.20 kB\r\n',
  'dist/assets/index.js           912.66 kB\r\n',
  '\x1b[32m✓ built in 6.12s\x1b[0m\r\n',
  PROMPT + 'git status --short\r\n',
  ' M web/src/sessions/SessionsApp.tsx\r\n',
  '?? web/src/sessions/Terminals.tsx\r\n',
  PROMPT,
].join('')

async function serve(page: Page) {
  const json = (r: Route, body: unknown, status = 200) => r.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })
  await page.routeWebSocket(/\/attach\?/, (ws) => {
    ws.send(JSON.stringify({ type: 'started', session: { name: 'x' } }))
    ws.send(Buffer.from(screen))
    ws.onMessage(() => {})
  })
  await page.route(`${ORIGIN}/**`, async (r) => {
    const p = new URL(r.request().url()).pathname
    if (p.startsWith('/trayapi/')) return json(r, { ok: true })
    if (p === '/local/longarm/v1/pool') return json(r, pool)
    if (p === '/local/longarm/v1/status') return json(r, { hub: { address: 'longarm.dev:7443', connected: true } })
    if (p === '/local/longarm/v1/agent-sessions') return json(r, agents)
    const m = /^\/local\/longarm\/v1\/workers\/([^/]+)\/sessions(?:\/([^/]+))?$/.exec(p)
    if (m && !m[2]) return json(r, { sessions: terms[decodeURIComponent(m[1])] ?? [] })
    if (m) return json(r, (terms[decodeURIComponent(m[1])] ?? []).find((s) => (s as { name: string }).name === m[2]) ?? { name: m[2] })
    if (p.startsWith('/local/')) return json(r, { error: 'not found' }, 404)
    let f = join(dist, p === '/' || p.startsWith('/sessions') ? 'index.html' : p)
    if (!existsSync(f)) f = join(dist, 'index.html')
    return r.fulfill({ body: readFileSync(f), contentType: TYPES[extname(f)] ?? 'application/octet-stream' })
  })
}

for (const scheme of ['light', 'dark'] as const) {
  test.describe(scheme, () => {
    test.use({ colorScheme: scheme, viewport: { width: 1280, height: 760 } })

    test('sessions window: terminals', async ({ page }) => {
      await serve(page)
      await page.goto(`${ORIGIN}/sessions#worker=lubo_home&session=pwsh-3f2a`)
      await expect(page.getByTestId('panel-lubo_home/session/pwsh-3f2a')).toBeVisible()
      await page.getByTestId('term-devbox-7/session/bash-0c11').click()
      await page.getByTestId('tab-lubo_home/session/pwsh-3f2a').click()
      await expect(page.getByTestId('terminal').first()).toHaveAttribute('data-status', 'live')
      await page.waitForTimeout(300)
      await page.screenshot({ path: join(out, `sessions-terminals-${scheme}.png`) })
      await page.getByLabel('Terminal: name, font size, connection, copy text').first().click()
      await expect(page.getByTestId('term-menu')).toBeVisible()
      await page.screenshot({ path: join(out, `sessions-terminal-menu-${scheme}.png`) })
      await page.keyboard.press('Escape')
      await page.getByTestId('tab-devbox-7/session/bash-0c11').click({ button: 'right' })
      await expect(page.getByTestId('tab-menu')).toBeVisible()
      await page.screenshot({ path: join(out, `sessions-tab-menu-${scheme}.png`) })
    })
  })
}
