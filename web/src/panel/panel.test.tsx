import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Toasts } from '../components/common'
import { LoginPage } from './LoginPage'
import { PanelApp } from './PanelApp'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

function mockFetch(routes: Record<string, (init?: RequestInit) => [number, unknown]>) {
  const calls: { url: string; init?: RequestInit }[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      calls.push({ url, init })
      const key = Object.keys(routes).find((k) => url.startsWith(k))
      const [status, body] = key ? routes[key](init) : [404, { error: 'not found' }]
      return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
    }),
  )
  return calls
}

class FakeEventSource {
  addEventListener() {}
  close() {}
}

describe('LoginPage', () => {
  it('posts user, password and TOTP as JSON and shows errors', async () => {
    let ok = false
    const calls = mockFetch({ '/api/login': () => (ok ? [200, { user: 'ops' }] : [401, { error: 'wrong user, password or code' }]) })
    const onLogin = vi.fn()
    render(
      <Toasts>
        <LoginPage onLogin={onLogin} />
      </Toasts>,
    )
    fireEvent.change(await screen.findByLabelText('user'), { target: { value: 'ops' } })
    fireEvent.change(screen.getByLabelText('password'), { target: { value: 'secret secret' } })
    fireEvent.change(screen.getByLabelText('TOTP code'), { target: { value: '123 456' } })
    fireEvent.click(screen.getByText('Log in'))
    await screen.findByText('wrong user, password or code')
    const login = calls.find((c) => c.url === '/api/login')!
    expect(JSON.parse(String(login.init?.body))).toEqual({ user: 'ops', password: 'secret secret', totp: '123456' })
    expect((login.init?.headers as Record<string, string>)['Content-Type']).toBe('application/json')
    ok = true
    fireEvent.change(screen.getByLabelText('TOTP code'), { target: { value: '654321' } })
    fireEvent.click(screen.getByText('Log in'))
    await waitFor(() => expect(onLogin).toHaveBeenCalled())
  })
})

describe('PanelApp', () => {
  it('shows the login page when /api/me is 401', async () => {
    history.pushState(null, '', '/login')
    mockFetch({ '/api/me': () => [401, { error: 'login required' }] })
    render(<PanelApp />)
    expect(await screen.findByText('Log in')).toBeTruthy()
  })

  it('shows the front page at / signed out, with Sign in and this hub\'s installers', async () => {
    history.pushState(null, '', '/')
    mockFetch({
      '/api/me': () => [401, { error: 'login required' }],
      // dev builds, no release candidate newer than the stable release
      '/releases/latest.json?channel=dev': () => [200, { version: 'v1.2.4-dev.7', channel: 'dev', files: [{ name: 'longarm-windows-amd64.msi' }] }],
      '/releases/latest.json?channel=preview': () => [200, { version: 'v1.2.3', channel: 'stable', files: [{ name: 'longarm-windows-amd64.msi' }] }],
      '/releases/latest.json': () => [200, { version: 'v1.2.3', channel: 'stable', files: [{ name: 'longarm-windows-amd64.msi' }] }],
      '/auth/info': () => [
        200,
        { providers: [{ id: 'entra', label: 'Microsoft' }], feedback_url: 'https://chat.example.com/team', repo_url: 'https://git.example.com/team/longarm' },
      ],
    })
    const play = vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue(undefined)
    render(<PanelApp />)
    const out = await screen.findByTestId('landing-signed-out')
    // the hub's repository copy in the footer
    await waitFor(() => expect(screen.getByTestId('landing-repo').getAttribute('href')).toBe('https://git.example.com/team/longarm'))
    // the hero's "Watch the film" plays it at once
    fireEvent.click(screen.getByTestId('hero-film'))
    expect(play).toHaveBeenCalled()
    expect(screen.getByTestId('landing-film').hasAttribute('controls')).toBe(true)
    // the film streams from its release asset, only once it is played
    const film = screen.getByTestId('landing-film')
    expect(film.getAttribute('src')).toBe('https://git.example.com/team/longarm/releases/download/promo-film/longarm-promo.mp4')
    expect(film.getAttribute('preload')).toBe('none')
    // the hub's feedback channel
    await waitFor(() => expect(screen.getByTestId('landing-feedback').getAttribute('href')).toBe('https://chat.example.com/team'))
    expect(out.querySelector('a[href="/login"]')?.textContent).toBe('Sign in')
    fireEvent.click(screen.getByRole('tab', { name: 'Windows' }))
    expect((await screen.findByTestId('landing-msi')).getAttribute('href')).toBe('/releases/v1.2.3/longarm-windows-amd64.msi')
    expect(screen.getByTestId('landing-ps1').textContent).toContain(`irm ${location.origin}/install.ps1 | iex`)
    expect(screen.getByTestId('landing-ps1-user').textContent).toContain('$env:LONGARM_PER_USER=1;')
    expect(screen.getByTestId('landing-uninstall').textContent).toContain(`irm ${location.origin}/uninstall.ps1 | iex`)
    // a release channel: its one-liners (the machine follows it), the version asked of that channel;
    // only the channels the hub has releases of (no preview here)
    fireEvent.click(await screen.findByRole('radio', { name: 'Dev' }))
    expect(screen.queryByRole('radio', { name: 'Preview' })).toBeNull()
    await waitFor(() => expect(screen.getByTestId('landing-channel-help').textContent).toContain('v1.2.4-dev.7'))
    expect(screen.getByTestId('landing-ps1').textContent).toContain(`irm ${location.origin}/install.ps1?channel=dev | iex`)
    await waitFor(() => expect(screen.getByTestId('landing-channel-help').textContent).toContain('least tested'))
    // automatic updates: off unless asked for (Windows; the one-liner asks the MSI)
    const autoBox = screen.getByRole('checkbox', { name: /Update automatically/ }) as HTMLInputElement
    expect(autoBox.checked).toBe(false)
    expect(screen.getByTestId('landing-ps1').textContent).not.toContain('LONGARM_AUTO_UPDATE')
    fireEvent.click(autoBox)
    expect(screen.getByTestId('landing-ps1').textContent).toContain(`$env:LONGARM_AUTO_UPDATE=1; irm ${location.origin}/install.ps1?channel=dev | iex`)
    expect(screen.getByTestId('landing-auto').textContent).toContain('new Dev releases by itself')
    expect(screen.getByTestId('landing-ps1-user').textContent).not.toContain('LONGARM_AUTO_UPDATE')
    fireEvent.click(screen.getByRole('tab', { name: 'macOS · Linux' }))
    expect(screen.getByTestId('landing-sh').textContent).toContain(`curl -fsSL '${location.origin}/install.sh?channel=dev' |`)
    // step 2's code is an example, said so
    expect(screen.getByTestId('landing-code-example').textContent).toContain('Example')
    expect(screen.queryByText('Log in')).toBeNull()
  })

  it('shows no channel choice on a hub with stable releases only (e.g. GitHub releases)', async () => {
    history.pushState(null, '', '/')
    mockFetch({
      '/api/me': () => [401, { error: 'login required' }],
      // nothing newer in preview / dev: the stable release comes back
      '/releases/latest.json': () => [200, { version: '0.1.31', channel: 'stable', files: [{ name: 'longarm-windows-amd64.msi' }] }],
      '/auth/info': () => [200, {}],
    })
    vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue(undefined)
    render(<PanelApp />)
    await screen.findByTestId('landing-signed-out')
    fireEvent.click(screen.getByRole('tab', { name: 'Windows' }))
    expect((await screen.findByTestId('landing-msi')).getAttribute('href')).toBe('/releases/0.1.31/longarm-windows-amd64.msi')
    await waitFor(() => expect(screen.getByTestId('landing-channel-help').textContent).toContain('0.1.31'))
    expect(screen.queryByTestId('landing-channel')).toBeNull()
    expect(screen.getByTestId('landing-ps1').textContent).not.toContain('channel=')
  })

  it('shows the front page at / signed in, with the way into the hub', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/')
    mockFetch({
      '/api/me': () => [200, { user: 'alice', hub: 'hub1', version: 'dev', role: 'user', tenant: 'alice' }],
      '/releases/latest.json': () => [200, { version: '' }],
      '/auth/info': () => [200, {}],
    })
    render(<PanelApp />)
    const signedIn = await screen.findByTestId('landing-signed-in')
    expect(signedIn.textContent).toContain('alice')
    const open = signedIn.querySelector('a.primary')!
    expect(open.getAttribute('href')).toBe('/jobs')
    // a hub naming no repository nor feedback channel: no such links
    expect(screen.queryByTestId('landing-feedback')).toBeNull()
    expect(screen.queryByTestId('landing-repo')).toBeNull()
    expect(screen.queryByTestId('hero-film')).toBeNull()
    fireEvent.click(open)
    expect(await screen.findByRole('heading', { name: 'My jobs' })).toBeTruthy()
    expect(screen.queryByTestId('panel-feedback')).toBeNull()
  })

  it('moves a signed-in visitor from /login into their hub', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/login')
    mockFetch({
      '/api/me': () => [200, { user: 'ops', hub: 'hub1', version: 'dev' }],
      '/api/nodes': () => [200, { nodes: [] }],
      '/api/history': () => [200, { nodes: [] }],
      '/api/links': () => [200, { reports: [] }],
      '/api/profiles': () => [200, { profiles: [] }],
    })
    render(<PanelApp />)
    await waitFor(() => expect(location.pathname).toBe('/nodes'))
  })

  it('lists pending nodes with an approve button and workers', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/nodes')
    const calls = mockFetch({
      '/api/me': () => [200, { user: 'ops', hub: 'hub1', version: 'dev' }],
      '/api/nodes/new1/approve': () => [200, { name: 'new1', state: 'approved' }],
      '/api/nodes': () => [
        200,
        {
          nodes: [
            { name: 'new1', role: 'worker', state: 'pending', os: 'linux' },
            { name: 'wa', role: 'worker', state: 'approved', online: true, metrics: { cpu_percent: 12, mem_total_bytes: '100', mem_used_bytes: '50' }, labels: { pool: 'x', os: 'windows' } },
          ],
        },
      ],
      '/api/history': () => [200, { nodes: [{ node: 'wa', points: [{ cpu: 1, mem: 2 }] }] }],
      '/api/links': () => [200, { reports: [{ client: 'alice', links: [{ worker: 'wa', state: 'online', active: 'tcp', rtt_ms: 2.5, legs: [{ label: 'tcp', active: true, up: true, kind: 'direct' }] }] }] }],
      '/api/profiles': () => [200, { profiles: [] }],
    })
    render(<PanelApp />)
    expect(await screen.findByTestId('pending-new1')).toBeTruthy()
    expect(await screen.findByTestId('node-wa')).toBeTruthy()
    expect(screen.getByTestId('node-wa').textContent).toContain('pool=x')
    expect((await screen.findByText(/alice:/)).parentElement?.textContent).toContain('2.5 ms')
    fireEvent.click(screen.getByText('Approve'))
    await waitFor(() => expect(calls.some((c) => c.url === '/api/nodes/new1/approve' && c.init?.method === 'POST')).toBe(true))
  })

  it('keys nodes by ID: a reused name shows both nodes, short IDs, actions by ID, rename', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    vi.stubGlobal('prompt', () => 'box2')
    vi.stubGlobal('confirm', () => true)
    history.pushState(null, '', '/nodes')
    const live = '3f2a9c1e-4b5d-4c3e-8f00-1234567890ab'
    const old = '77aa0000-0000-4000-8000-000000000001'
    const calls = mockFetch({
      '/api/me': () => [200, { user: 'ops', hub: 'hub1', version: 'dev' }],
      [`/api/nodes/${live}/rename`]: () => [200, { name: 'box2', id: live, state: 'approved' }],
      '/api/nodes': () => [
        200,
        {
          nodes: [
            { name: 'box', id: old, role: 'worker', state: 'revoked' },
            { name: 'box', id: live, role: 'worker', state: 'approved', online: true },
          ],
        },
      ],
      '/api/history': () => [200, { nodes: [] }],
      '/api/links': () => [200, { reports: [] }],
      '/api/profiles': () => [200, { profiles: [] }],
    })
    render(<PanelApp />)
    await screen.findByTestId('node-box')
    expect(screen.getAllByTestId('node-box')).toHaveLength(1)
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show revoked (1)' }))
    expect(screen.getAllByTestId('node-box')).toHaveLength(2)
    const ids = screen.getAllByTestId('id-box').map((e) => e.textContent)
    expect(ids).toContain('3f2a9c1e')
    expect(ids).toContain('77aa0000')
    fireEvent.click(screen.getByText('Rename'))
    await waitFor(() =>
      expect(calls.some((c) => c.url === `/api/nodes/${live}/rename` && c.init?.method === 'POST' && String(c.init?.body).includes('box2'))).toBe(true),
    )
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show revoked (1)' }))
    expect(screen.getAllByTestId('node-box')).toHaveLength(1)
  })

  it.each([true, false])('marks only ownerless non-admin workers when tenancy is %s', async (tenancy) => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/nodes')
    mockFetch({
      '/api/me': () => [200, { user: 'alice', hub: 'hub1', version: 'dev', role: 'user', tenancy }],
      '/api/nodes': () => [200, { nodes: [
        { name: 'worker-1', role: 'worker', state: 'approved' },
        { name: 'worker-2', role: 'worker', state: 'approved', owner: 'alice' },
        { name: 'worker-3', role: 'worker', state: 'approved', admin_worker: true },
        { name: 'worker-4', role: 'worker', state: 'approved', labels: { 'longarm.io/admin': 'true' } },
        { name: 'worker-5', role: 'worker', state: 'revoked' },
        { name: 'alice', role: 'client', state: 'approved' },
      ] }],
      '/api/history': () => [200, { nodes: [] }],
    })
    render(<PanelApp />)
    await screen.findByTestId('node-worker-1')
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show revoked (1)' }))
    expect(screen.queryAllByText('no owner')).toHaveLength(tenancy ? 1 : 0)
    if (tenancy) {
      expect(screen.getByText('no owner').getAttribute('title')).toBe('Usable by every user. Its user should run: longarm worker claim worker-1 (#173)')
    }
  })
})

describe('multi-tenancy', () => {
  const userMe = {
    user: 'alice',
    hub: 'hub1',
    version: 'dev',
    role: 'user',
    tenant: 'alice',
    teams: ['dev'],
    tenancy: true,
    quota: { maxJobs: 4, maxMemGb: 32 }, // plain protojson: lowerCamelCase
    usage: { jobs: 1, memGb: 8 },
  }
  const running = (id: string, owner: string, share?: string[]) => ({
    worker: 'wa',
    worker_online: true,
    job: { spec: { id, argv: ['make', 'test'], owner, submitted_by: `client/${owner}`, share_teams: share }, state: 'JOB_STATE_RUNNING', created_at: '2026-01-01T00:00:00Z' },
  })

  it('shows user-role logins only My jobs, My machines, Nodes, Port links, Traffic, Get Longarm and Me (with quota and usage)', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/login')
    const calls = mockFetch({
      '/api/me': () => [200, userMe],
      '/api/jobs': () => [200, { jobs: [] }],
      '/api/nodes': () => [200, { nodes: [{ name: 'wa', role: 'worker', state: 'approved', online: true, isolation: 'per-user' }] }],
      '/api/history': () => [200, { nodes: [] }],
    })
    render(<PanelApp />)
    expect(await screen.findByRole('heading', { name: 'My jobs' })).toBeTruthy()
    const nav = screen.getByRole('navigation')
    expect(Array.from(nav.querySelectorAll('a')).map((a) => a.textContent)).toEqual(['My jobs', 'My machines', 'Nodes', 'Port links', 'Traffic', 'Get Longarm', 'Me'])
    fireEvent.click(screen.getByText('Nodes'))
    expect(await screen.findByTestId('node-wa')).toBeTruthy()
    expect(screen.queryByText('Drain')).toBeNull()
    expect(screen.queryByText('Revoke')).toBeNull()
    expect(screen.queryByText('edit')).toBeNull()
    fireEvent.click(screen.getByText('Me'))
    const me = await screen.findByTestId('me')
    expect(me.textContent).toContain('1/4')
    expect(me.textContent).toContain('8/32 GB')
    expect(screen.getByTestId('me-teams').textContent).toBe('dev')
    // no admin-only endpoints were called
    expect(calls.some((c) => /\/api\/(links|profiles|tenants|users|joincodes)/.test(c.url))).toBe(false)
  })

  it('hides Kill on jobs of other users for user-role logins', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/jobs')
    mockFetch({
      '/api/me': () => [200, userMe],
      '/api/jobs': () => [200, { jobs: [running('j-own', 'alice'), running('j-bob', 'bob', ['dev'])] }],
      '/api/nodes': () => [200, { nodes: [] }],
    })
    render(<PanelApp />)
    const own = await screen.findByTestId('job-j-own')
    const shared = screen.getByTestId('job-j-bob')
    expect(own.textContent).toContain('Kill')
    expect(shared.textContent).not.toContain('Kill')
    expect(shared.textContent).toContain('bob')
    expect(screen.getByTestId('shared-j-bob').textContent).toContain('dev')
  })

  it('lets administrators kill any job and shows the owner', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/jobs')
    mockFetch({
      '/api/me': () => [200, { user: 'ops', hub: 'hub1', version: 'dev', role: 'admin', tenant: 'ops' }],
      '/api/jobs': () => [200, { jobs: [running('j-bob', 'bob')] }],
      '/api/nodes': () => [200, { nodes: [] }],
    })
    render(<PanelApp />)
    const row = await screen.findByTestId('job-j-bob')
    expect(row.textContent).toContain('Kill')
    expect(row.textContent).toContain('bob')
    expect(screen.getByRole('heading', { name: 'Jobs' })).toBeTruthy()
  })

  it('TenantsPage lists users and teams and posts a PutUserRequest on add', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/tenants')
    const calls = mockFetch({
      '/api/me': () => [200, { user: 'ops', hub: 'hub1', version: 'dev', role: 'admin', hub_address: 'hub.example.com:7443', ca_fingerprint: 'sha256:ab' }],
      '/api/tenants': (init) =>
        init?.method === 'POST'
          ? [
              200,
              {
                user: { name: 'carol', teams: ['dev', 'ops'], panel: true },
                join_code: { code: 'K7P-Q2M', role: 'client', name: 'carol', user: 'carol', expires_at: '2026-01-02T00:00:00Z' },
                panel_password: 'pw-placeholder',
                totp_secret: 'TOTPSECRET',
                otpauth: 'otpauth://totp/longarm:carol?secret=TOTPSECRET',
              },
            ]
          : [
              200,
              {
                users: [
                  { name: 'alice', teams: ['dev'], device_count: 2, worker_count: 1, usage: { jobs: 2, mem_gb: 12 }, quota: { max_jobs: 5 }, panel: true },
                  { name: 'bob', disabled: true },
                ],
                default_quota: { max_jobs: 8, max_mem_gb: 64 },
                tenancy: true,
              },
            ],
      '/api/teams': () => [200, { teams: [{ name: 'dev', members: ['alice'] }] }],
      '/api/install': () => [200, { windows: 'irm https://hub.example.com/install.ps1', linux: 'curl -fsSL https://hub.example.com/install.sh', longarmd: '' }],
    })
    render(<PanelApp />)
    const alice = await screen.findByTestId('tenant-alice')
    expect(alice.textContent).toContain('2/5') // own quota override
    expect(alice.textContent).toContain('12/64 GB') // default quota
    // device and worker counts, never names
    const cells = alice.querySelectorAll('td')
    expect(cells[2].textContent).toBe('2')
    expect(cells[3].textContent).toBe('1')
    expect(screen.getByTestId('tenant-bob').textContent).toContain('disabled')
    expect(screen.getByTestId('tenancy').textContent).toContain('on')
    expect(screen.getByTestId('default-quota').textContent).toContain('64 GB')
    expect((await screen.findByTestId('team-dev')).textContent).toContain('alice')

    fireEvent.click(screen.getByRole('button', { name: 'Add user' }))
    fireEvent.change(screen.getByLabelText('user name'), { target: { value: 'carol' } })
    fireEvent.change(screen.getByLabelText('teams'), { target: { value: 'dev, ops' } })
    fireEvent.change(screen.getByLabelText('quota active jobs (fleet)'), { target: { value: '3' } })
    fireEvent.click(screen.getByLabelText('web panel login'))
    fireEvent.click(screen.getByText('Create user'))
    expect((await screen.findByTestId('join-code')).textContent).toBe('K7P-Q2M')
    const post = calls.find((c) => c.url === '/api/tenants' && c.init?.method === 'POST')
    expect((post?.init?.headers as Record<string, string>)['Content-Type']).toBe('application/json')
    expect(JSON.parse(String(post?.init?.body))).toEqual({
      name: 'carol',
      create: true,
      set_teams: true,
      teams: ['dev', 'ops'],
      join_code: true,
      panel: true,
      set_quota: true,
      quota: { max_jobs: 3 },
      ttl: '86400s',
      admin: false,
    })
    expect(calls.some((c) => c.url === '/api/install?code=K7P-Q2M&role=client')).toBe(true)
    expect((await screen.findByTestId('install-windows')).textContent).toContain('install.ps1')
    expect(screen.getByTestId('panel-password').textContent).toBe('pw-placeholder')
    expect(screen.getByTestId('panel-totp').textContent).toBe('TOTPSECRET')
  })

  it('FleetPage shows per-user counts and versions, never machine names', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/fleet')
    const summary = {
      time: '2026-10-29T10:00:00Z',
      users: [
        { user: 'alice', counts: { workers: 3, workers_online: 2, admin_workers: 1, admin_workers_online: 1, clients: 2 } },
        { user: 'bob', counts: { clients: 1 } },
        { counts: { workers: 4, workers_online: 4 } },
      ],
      totals: { workers: 7, workers_online: 6, admin_workers: 1, admin_workers_online: 1, clients: 3 },
      worker_versions: [
        { version: '0.2.0', workers: 6, online: 6 },
        { version: '0.1.9', workers: 1 },
      ],
      tenancy: true,
    }
    const withRows = {
      ...summary,
      users: [{ ...summary.users[0], versions: [{ version: '0.2.1', workers: 3, online: 2, clients: 2 }] }, ...summary.users.slice(1)],
    }
    const calls = mockFetch({
      '/api/me': () => [200, { user: 'ops', hub: 'hub1', version: 'dev', role: 'admin' }],
      '/api/admin/summary?rows=1': () => [200, withRows],
      '/api/admin/summary': () => [200, summary],
    })
    render(<PanelApp />)
    const alice = await screen.findByTestId('fleet-alice')
    expect(Array.from(alice.querySelectorAll('td')).map((td) => td.textContent).slice(0, 7)).toEqual(['alice', '3', '2', '1', '1', '2', '0'])
    expect(screen.getByTestId('fleet-fleet').textContent).toContain('workers with no owner')
    expect(screen.getByTestId('fleet-total').textContent).toContain('7')
    expect(screen.getByTestId('fleet-versions').textContent).toContain('0.1.9')
    // only the summary: no node list, jobs or links behind it
    expect(calls.some((c) => /\/api\/(nodes|jobs|links|history)/.test(c.url))).toBe(false)
    fireEvent.click(screen.getByLabelText('versions per user'))
    const rows = await screen.findByTestId('fleet-rows-alice')
    expect(Array.from(rows.querySelectorAll('tbody td')).map((td) => td.textContent)).toEqual(['0.2.1', '3', '2', '2'])
    expect(calls.some((c) => c.url === '/api/admin/summary?rows=1')).toBe(true)
  })

  it('TrafficPage shows days, users (admins), machines and what it is, with the cost', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/traffic')
    const hist = (rows: object[], extra = {}) => ({
      since: '2026-11-02T00:00:00Z',
      until: '2026-12-02T10:00:00Z',
      step: 'all',
      by: [],
      rows,
      bytes_in: 3e6,
      bytes_out: 2e9,
      egress_usd_per_gb: 0.1,
      ...extra,
    })
    const calls = mockFetch({
      '/api/me': () => [200, { user: 'ops', hub: 'hub1', version: 'dev', role: 'admin' }],
      '/api/traffic/history?days=30&step=day&by=kind': () => [
        200,
        hist([
          { t: '2026-12-01T00:00:00Z', kind: 'grpc', bytes_in: 1e6, bytes_out: 5e8 },
          { t: '2026-12-01T00:00:00Z', kind: 'relay', bytes_in: 1e6, bytes_out: 5e8 },
          { t: '2026-12-01T00:00:00Z', kind: 'p2p', bytes_in: 3e6, bytes_out: 2e6 },
          { t: '2026-12-02T00:00:00Z', kind: 'http', bytes_in: 1e6, bytes_out: 1e9 },
        ]),
      ],
      '/api/traffic/history?days=30&step=all&by=user,kind': () => [
        200,
        hist([
          { t: '2026-11-02T00:00:00Z', kind: 'relay', user: 'bob', bytes_in: 0, bytes_out: 1.5e9 },
          { t: '2026-11-02T00:00:00Z', kind: 'http', user: '', bytes_in: 0, bytes_out: 5e8 },
        ]),
      ],
      '/api/traffic/history?days=30&step=all&by=node,kind': () => [
        200,
        hist([
          { t: '2026-11-02T00:00:00Z', kind: 'relay', node: '(other users)', bytes_in: 0, bytes_out: 1.5e9 },
          { t: '2026-11-02T00:00:00Z', kind: 'http', bytes_in: 0, bytes_out: 5e8 },
        ]),
      ],
      '/api/traffic/history?days=30&step=all&by=kind,detail': () => [
        200,
        hist([{ t: '2026-11-02T00:00:00Z', kind: 'grpc', detail: '/longarm.v1.Node/Session', bytes_in: 0, bytes_out: 5e8 }]),
      ],
      '/api/traffic/history?days=7': () => [200, hist([])],
    })
    render(<PanelApp />)
    expect((await screen.findByTestId('traffic-total')).textContent).toContain('$0.20')
    const day = await screen.findByTestId('traffic-day-2026-12-01')
    expect(Array.from(day.querySelectorAll('td')).map((td) => td.textContent)).toEqual(['2026-12-01', '477M', '477M', '0B', '954M', '2M', '$0.10', '5M'])
    // newest day first
    expect(screen.getByTestId('traffic-days').querySelector('tbody tr')?.getAttribute('data-testid')).toBe('traffic-day-2026-12-02')
    expect((await screen.findByTestId('traffic-user-bob')).textContent).toContain('1.4G')
    expect(screen.getByTestId('traffic-user-none').textContent).toContain('no user')
    expect(screen.getByTestId('traffic-nodes').textContent).toContain('(other users)')
    expect(screen.getByTestId('traffic-details').textContent).toContain('/longarm.v1.Node/Session')
    fireEvent.change(screen.getByLabelText('period'), { target: { value: '7' } })
    await waitFor(() => expect(calls.some((c) => c.url === '/api/traffic/history?days=7&step=day&by=kind')).toBe(true))
  })

  it('TrafficPage for a user: no per-user table', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/traffic')
    const empty = { since: '', until: '', step: 'day', by: [], rows: [], bytes_in: 0, bytes_out: 0 }
    const calls = mockFetch({
      '/api/me': () => [200, { user: 'carol', hub: 'hub1', version: 'dev', role: 'user', tenant: 'carol' }],
      '/api/traffic/history': () => [200, empty],
    })
    render(<PanelApp />)
    await waitFor(() => expect(screen.getByTestId('traffic-days').textContent).toContain('No traffic'))
    expect(screen.queryByTestId('traffic-users')).toBeNull()
    expect(calls.some((c) => c.url.includes('by=user'))).toBe(false)
  })

  it('AuditPage shows the own records and only counts of the others', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/audit')
    mockFetch({
      '/api/me': () => [200, { user: 'ops', hub: 'hub1', version: 'dev', role: 'admin' }],
      '/api/nodes': () => [200, { nodes: [] }],
      '/api/audit': () => [
        200,
        {
          records: [{ node: 'hub', who: 'web/ops', method: 'workers/label', time: '2026-10-29T10:00:00Z', json: '{"worker":"w1"}' }],
          hidden: [
            { method: '/longarm.v1.Jobs/Submit', count: 7 },
            { method: 'users/remove', count: 1 },
          ],
          hidden_total: 8,
        },
      ],
    })
    render(<PanelApp />)
    const note = await screen.findByTestId('audit-hidden')
    expect(note.textContent).toContain('8 records of other users')
    expect(note.textContent).toContain('Jobs/Submit 7')
    expect(screen.getByTestId('audit').textContent).toContain('workers/label')
  })

  it('TenantsPage removes a user with purge and changes team members', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/tenants')
    const calls = mockFetch({
      '/api/me': () => [200, { user: 'ops', hub: 'hub1', version: 'dev', role: 'admin' }],
      '/api/tenants/bob': () => [200, { revoked_count: 1, purge: true }],
      '/api/tenants': () => [200, { users: [{ name: 'alice', teams: ['dev'] }, { name: 'bob' }], tenancy: true }],
      '/api/teams/dev': () => [200, { teams: [{ name: 'dev', members: ['alice', 'bob'] }] }],
      '/api/teams': () => [200, { teams: [{ name: 'dev', members: ['alice'] }] }],
    })
    render(<PanelApp />)
    const bob = await screen.findByTestId('tenant-bob')
    fireEvent.click(bob.querySelector('button.danger')!)
    fireEvent.click(screen.getByLabelText('purge data and OS account on workers'))
    fireEvent.click(screen.getByText('Remove bob'))
    await waitFor(() => expect(calls.some((c) => c.url === '/api/tenants/bob?purge=1' && c.init?.method === 'DELETE')).toBe(true))

    await screen.findByTestId('team-dev')
    fireEvent.change(screen.getByLabelText('add member to dev'), { target: { value: 'bob' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add' }))
    await waitFor(() => {
      const c = calls.find((x) => x.url === '/api/teams/dev')
      expect(c && JSON.parse(String(c.init?.body))).toEqual({ add: ['bob'], remove: [] })
    })
  })
})

describe('PortLinksPage', () => {
  const userMe = { user: 'alice', hub: 'hub1', version: 'dev', role: 'user', tenant: 'alice' }
  const inHours = (h: number) => new Date(Date.now() + h * 3600e3).toISOString()
  // plain protojson (lowerCamelCase, int64 as strings, zero fields omitted)
  const link = {
    id: 'pl-1',
    owner: 'alice',
    from: 'wa',
    to: 'wb',
    port: 5432,
    listenPort: 15432,
    expiresAt: inHours(3),
    jobId: 'job-abc',
    createdBy: 'client/alice-laptop',
    status: { id: 'pl-1', state: 'listening', connections: '7', active: 2, bytesSent: '2048', bytesReceived: '3145728', path: 'tcp/direct 1ms', refused: '1' },
  }

  it('lists the links with their state, counters and expiry', async () => {
    history.pushState(null, '', '/port-links')
    mockFetch({
      '/api/me': () => [200, userMe],
      '/api/port-links': () => [
        200,
        {
          links: [
            link,
            // proto names (writePB), not reported yet
            { id: 'pl-2', owner: 'alice', from: 'wb', to: 'wa', port: 8080, listen_port: 9090, expires_at: inHours(-1), status: { state: 'error', error: 'address in use' } },
          ],
        },
      ],
    })
    render(<PanelApp />)
    const row = await screen.findByTestId('port-link-pl-1')
    expect(screen.getByRole('heading', { name: 'Port links' })).toBeTruthy()
    expect(row.textContent).toContain('wa → 127.0.0.1:15432')
    expect(row.textContent).toContain('wb:5432')
    expect(row.textContent).toContain('listening')
    expect(row.textContent).toContain('tcp/direct 1ms')
    expect(row.textContent).toContain('7 / 2 / 1')
    expect(row.textContent).toContain('2K / 3M')
    expect(row.textContent).toMatch(/in (2|3)h/)
    expect(row.textContent).toContain('job-abc')
    const bad = screen.getByTestId('port-link-pl-2')
    expect(bad.textContent).toContain('wb → 127.0.0.1:9090')
    expect(bad.textContent).toContain('address in use')
    expect(bad.textContent).toContain('expired')
    expect(Array.from(screen.getByRole('navigation').querySelectorAll('a')).map((a) => a.textContent)).toContain('Port links')
  })

  it('explains port links and the CLI when there are none', async () => {
    history.pushState(null, '', '/port-links')
    mockFetch({
      '/api/me': () => [200, { user: 'ops', hub: 'hub1', version: 'dev', role: 'admin' }],
      '/api/port-links': () => [200, {}],
    })
    render(<PanelApp />)
    const empty = await screen.findByTestId('port-links-empty')
    expect(empty.textContent).toContain('longarm link create <worker>:<port> --on <worker> [--port N] [--ttl 8h] [--job <id>]')
    expect(screen.getByText('Port links', { selector: 'nav a' })).toBeTruthy()
  })

  it('removes a link with DELETE /api/port-links/<id> and reloads', async () => {
    history.pushState(null, '', '/port-links')
    vi.stubGlobal('confirm', vi.fn(() => true))
    let removed = false
    const calls = mockFetch({
      '/api/me': () => [200, userMe],
      '/api/port-links/pl-1': (init) => {
        removed = init?.method === 'DELETE'
        return [200, link]
      },
      '/api/port-links': () => [200, { links: removed ? [] : [link] }],
    })
    render(<PanelApp />)
    const row = await screen.findByTestId('port-link-pl-1')
    fireEvent.click(row.querySelector('button.danger')!)
    await waitFor(() => expect(calls.some((c) => c.url === '/api/port-links/pl-1' && c.init?.method === 'DELETE')).toBe(true))
    expect(await screen.findByTestId('port-links-empty')).toBeTruthy()
    expect(screen.queryByTestId('port-link-pl-1')).toBeNull()
  })
})

describe('sign-in, machines, updates', () => {
  const userMe = { user: 'alice', hub: 'hub1', version: '0.1.3', role: 'user', tenant: 'alice', base_url: 'https://hub.example.com' }
  const latest = { version: '0.1.3', files: [{ name: 'longarm-windows-amd64.msi', sha256: 'ab', size: 10, signed: true }] }

  it('My machines toggles only its own revoked workers and devices, keeping reused names distinct', async () => {
    history.pushState(null, '', '/machines')
    mockFetch({
      '/api/me': () => [200, userMe],
      '/api/nodes': () => [200, { nodes: [
        { id: 'old', name: 'worker-1', role: 'worker', state: 'revoked', owner: 'alice' },
        { id: 'live', name: 'worker-1', role: 'worker', state: 'approved', owner: 'alice' },
        { id: 'device-old', name: 'alice', role: 'client', state: 'revoked', user: 'alice' },
        { id: 'device-live', name: 'alice', role: 'client', state: 'approved', user: 'alice' },
        { id: 'other', name: 'worker-2', role: 'worker', state: 'revoked', owner: 'bob' },
        { id: 'ownerless', name: 'worker-3', role: 'worker', state: 'revoked' },
      ] }],
    })
    render(<PanelApp />)
    await screen.findByTestId('worker-worker-1')
    expect(screen.getAllByTestId('worker-worker-1')).toHaveLength(1)
    expect(screen.getAllByTestId('device-alice')).toHaveLength(1)
    const toggle = screen.getByRole('checkbox', { name: 'Show revoked (2)' })
    fireEvent.click(toggle)
    const workers = screen.getAllByTestId('worker-worker-1')
    expect(workers).toHaveLength(2)
    const revoked = workers.find((w) => w.textContent?.includes('revoked'))!
    expect(Array.from(revoked.querySelectorAll('button')).every((b) => b.disabled)).toBe(true)
    expect(screen.getAllByTestId('device-alice')).toHaveLength(2)
    expect(screen.queryByTestId('worker-worker-2')).toBeNull()
    expect(screen.queryByTestId('worker-worker-3')).toBeNull()
    fireEvent.click(toggle)
    expect(screen.getAllByTestId('worker-worker-1')).toHaveLength(1)
    expect(screen.getAllByTestId('device-alice')).toHaveLength(1)
  })

  it('LoginPage: "Sign in with Microsoft" first when the hub has Entra, the panel account folded', async () => {
    mockFetch({ '/auth/info': () => [200, { entra: true, mode: 'spa' }] })
    history.pushState(null, '', '/jobs')
    render(
      <Toasts>
        <LoginPage onLogin={() => {}} />
      </Toasts>,
    )
    const ms = await screen.findByTestId('signin-microsoft')
    expect(ms.getAttribute('href')).toBe('/auth/login?next=%2Fjobs')
    expect(ms.className).toContain('primary')
    const details = screen.getByText('Panel account').closest('details')
    expect(details?.open).toBe(false)
    expect(details?.querySelector('input[aria-label="TOTP code"]')).toBeTruthy()
  })

  it('LoginPage: one button per provider (work or school, Microsoft account, Google, Apple)', async () => {
    mockFetch({
      '/auth/info': () => [
        200,
        {
          entra: false,
          providers: [
            { id: 'microsoft', label: 'Microsoft account' },
            { id: 'google', label: 'Google' },
            { id: 'apple', label: 'Apple' },
          ],
        },
      ],
    })
    history.pushState(null, '', '/jobs')
    render(
      <Toasts>
        <LoginPage onLogin={() => {}} />
      </Toasts>,
    )
    const g = await screen.findByTestId('signin-google')
    expect(g.getAttribute('href')).toBe('/auth/login?provider=google&next=%2Fjobs')
    expect(g.textContent).toBe('Sign in with Google')
    expect(screen.getByTestId('signin-microsoft-account').className).toBe('button primary')
    expect(screen.getByTestId('signin-apple').getAttribute('href')).toBe('/auth/login?provider=apple&next=%2Fjobs')
    expect(g.className).toBe('button')
  })

  it('LoginPage: the password form alone without Entra', async () => {
    mockFetch({ '/auth/info': () => [200, { entra: false }] })
    render(
      <Toasts>
        <LoginPage onLogin={() => {}} />
      </Toasts>,
    )
    expect(await screen.findByLabelText('TOTP code')).toBeTruthy()
    expect(screen.queryByTestId('signin-microsoft')).toBeNull()
  })

  it('Nodes marks outdated versions with the reason a worker cannot update itself', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/nodes')
    mockFetch({
      '/api/me': () => [200, { user: 'ops', hub: 'hub1', version: '0.1.3', role: 'admin' }],
      '/releases/latest.json': () => [200, latest],
      '/api/nodes': () => [
        200,
        {
          nodes: [
            { name: 'old', role: 'worker', state: 'approved', online: true, version: '0.1.2', update_available: { version: '0.1.3', reason: 'MSI install' } },
            { name: 'new', role: 'worker', state: 'approved', online: true, version: '0.1.3' },
            { name: 'dev', role: 'worker', state: 'approved', online: true, version: 'dev' },
          ],
        },
      ],
      '/api/history': () => [200, { nodes: [] }],
      '/api/links': () => [200, { reports: [] }],
      '/api/profiles': () => [200, { profiles: [] }],
    })
    render(<PanelApp />)
    const tag = await screen.findByTestId('outdated-old')
    expect(tag.textContent).toContain('0.1.3')
    expect(tag.getAttribute('title')).toContain('MSI install')
    expect(screen.queryByTestId('outdated-new')).toBeNull()
    expect(screen.queryByTestId('outdated-dev')).toBeNull()
  })

  it('confirms a kill with the job name, worker and owner', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/jobs')
    const ask = vi.fn((_msg?: string) => false)
    vi.stubGlobal('confirm', ask)
    const calls = mockFetch({
      '/api/me': () => [200, userMe],
      '/api/jobs': () => [
        200,
        { jobs: [{ worker: 'wa', worker_online: true, job: { spec: { id: 'j-1', name: 'tests', argv: ['make'], owner: 'alice' }, state: 'JOB_STATE_RUNNING' } }] },
      ],
      '/api/nodes': () => [200, { nodes: [] }],
    })
    render(<PanelApp />)
    const row = await screen.findByTestId('job-j-1')
    fireEvent.click(row.querySelector('button.danger')!)
    expect(ask).toHaveBeenCalledTimes(1)
    const text = String(ask.mock.calls[0][0])
    expect(text).toContain('tests')
    expect(text).toContain('worker wa')
    expect(text).toContain('alice')
    expect(calls.some((c) => c.url.includes('/kill'))).toBe(false) // refused: nothing killed
  })

  it('Jobs: a page at a time; Load older jobs asks for the next; the filters go to the hub', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/jobs')
    const job = (id: string, at: string) => ({ worker: 'wa', job: { spec: { id, name: id, owner: 'alice' }, state: 'JOB_STATE_DONE', created_at: at } })
    const calls = mockFetch({
      '/api/me': () => [200, userMe],
      '/api/jobs?before=c1': () => [200, { jobs: [job('old', '2026-11-01T00:00:00Z')] }],
      '/api/jobs?state=failed': () => [200, { jobs: [] }],
      '/api/jobs': () => [200, { jobs: [job('new', '2026-12-01T00:00:00Z')], next: 'c1' }],
      '/api/nodes': () => [200, { nodes: [] }],
    })
    render(<PanelApp />)
    expect(await screen.findByTestId('job-new')).toBeTruthy()
    expect(screen.queryByTestId('job-old')).toBeNull()
    expect(calls.filter((c) => c.url.startsWith('/api/jobs')).map((c) => c.url)).toEqual(['/api/jobs?'])
    fireEvent.click(screen.getByTestId('load-more'))
    expect(await screen.findByTestId('job-old')).toBeTruthy()
    const rows = Array.from(screen.getByTestId('jobs').querySelectorAll('tbody > tr')).map((r) => r.getAttribute('data-testid'))
    expect(rows).toEqual(['job-new', 'job-old'])
    expect(screen.queryByTestId('load-more')).toBeNull() // the last page
    fireEvent.change(screen.getByLabelText('state filter'), { target: { value: 'failed' } })
    await waitFor(() => expect(calls.some((c) => c.url === '/api/jobs?state=failed')).toBe(true))
  })

  it('empty My jobs links to Get Longarm and My machines', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/jobs')
    mockFetch({ '/api/me': () => [200, userMe], '/api/jobs': () => [200, { jobs: [] }], '/api/nodes': () => [200, { nodes: [] }] })
    render(<PanelApp />)
    const empty = await screen.findByTestId('jobs-empty')
    const hrefs = Array.from(empty.querySelectorAll('a')).map((a) => a.getAttribute('href'))
    expect(hrefs).toEqual(['/get', '/machines'])
  })

  it('My machines: worker and admin worker as one machine; share, labels and remove', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/machines')
    vi.stubGlobal(
      'prompt',
      vi.fn(() => 'bob team:dev'),
    )
    vi.stubGlobal(
      'confirm',
      vi.fn(() => true),
    )
    const calls = mockFetch({
      '/api/me': () => [200, userMe],
      '/releases/latest.json': () => [200, latest],
      '/api/nodes/devbox/share': () => [200, { name: 'devbox' }],
      '/api/nodes/devbox/remove': () => [200, { name: 'devbox' }],
      '/api/nodes': () => [
        200,
        {
          nodes: [
            { name: 'devbox', role: 'worker', state: 'approved', hostname: 'devbox', owner: 'alice', online: true, version: '0.1.2', shares: { users: ['carol'] } },
            { name: 'devbox-admin', role: 'worker', state: 'approved', hostname: 'devbox', owner: 'alice', admin_worker: true, version: '0.1.3' },
            { name: 'shared-w', role: 'worker', state: 'approved', hostname: 'other', owner: '', version: '0.1.3' },
            { name: 'bobs', role: 'worker', state: 'approved', hostname: 'bobs', owner: 'bob', version: '0.1.3' },
          ],
        },
      ],
    })
    render(<PanelApp />)
    const m = await screen.findByTestId('machine-devbox')
    expect(m.textContent).toContain('devbox-admin')
    expect(screen.queryByTestId('machine-other')).toBeNull() // not hers
    expect(screen.queryByTestId('machine-bobs')).toBeNull()
    expect(await screen.findByTestId('outdated-devbox')).toBeTruthy()
    expect(screen.getByTestId('shares-devbox').textContent).toContain('carol')
    expect(screen.getByTestId('shares-devbox-admin').textContent).toContain('only you')
    fireEvent.click(screen.getByText('share'))
    await waitFor(() => expect(calls.some((c) => c.url === '/api/nodes/devbox/share')).toBe(true))
    const share = calls.find((c) => c.url === '/api/nodes/devbox/share')!
    expect(JSON.parse(String(share.init?.body))).toEqual({ add_users: ['bob'], add_teams: ['dev'] })
    fireEvent.click(screen.getByTestId('worker-devbox').querySelector('button.danger')!)
    await waitFor(() => expect(calls.some((c) => c.url === '/api/nodes/devbox/remove' && c.init?.method === 'POST')).toBe(true))
  })

  it('Get Longarm: the MSI of the newest release and the one-liners for this hub', async () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    history.pushState(null, '', '/get')
    mockFetch({ '/api/me': () => [200, userMe], '/releases/latest.json': () => [200, latest] })
    render(<PanelApp />)
    const msi = await screen.findByTestId('get-msi')
    expect(msi.getAttribute('href')).toBe('/releases/0.1.3/longarm-windows-amd64.msi')
    expect(screen.getByTestId('get-ps1').textContent).toBe("$env:LONGARM_LOGIN=1; $env:LONGARM_ROLE='both'; irm https://hub.example.com/install.ps1 | iex")
    expect(screen.getByTestId('get-sh').textContent).toBe('curl -fsSL https://hub.example.com/install.sh | sudo sh -s -- --login --role both')
    expect(screen.getByTestId('get-steps').querySelectorAll('li').length).toBe(3)
  })
})
