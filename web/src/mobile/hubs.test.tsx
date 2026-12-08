import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { HubSwitch } from './MobileApp'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  location.hash = ''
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

const hubs = [
  { name: 'default', address: 'longarm.example.com:7443', signedIn: true, current: true },
  { name: 'work', address: 'hub.example.com:7443', signedIn: false, current: false },
]

describe('HubSwitch', () => {
  it('shows nothing with one hub', () => {
    const calls = mockFetch({})
    const { container } = render(<HubSwitch count={1} onSwitched={() => {}} />)
    expect(container.innerHTML).toBe('')
    expect(calls).toHaveLength(0)
  })

  it('lists the hubs and selects one', async () => {
    const calls = mockFetch({
      '/mapi/hubs/select': () => [200, { hubs }],
      '/mapi/hubs': () => [200, { hubs }],
    })
    const switched = vi.fn()
    render(<HubSwitch count={2} onSwitched={switched} />)
    const sel = (await screen.findByLabelText('Hub', { selector: 'select' })) as HTMLSelectElement
    expect(sel.value).toBe('default')
    expect(screen.getByText(/work · hub\.example\.com \(not signed in\)/)).toBeTruthy()
    fireEvent.change(sel, { target: { value: 'work' } })
    await waitFor(() => expect(switched).toHaveBeenCalled())
    const sent = calls.find((c) => c.url.startsWith('/mapi/hubs/select'))
    expect(JSON.parse(String(sent?.init?.body))).toEqual({ name: 'work' })
  })

  it('"Add a hub…" goes to the sign-in', async () => {
    mockFetch({ '/mapi/hubs': () => [200, { hubs }] })
    render(<HubSwitch count={2} onSwitched={() => {}} />)
    const sel = (await screen.findByLabelText('Hub', { selector: 'select' })) as HTMLSelectElement
    const add = Array.from(sel.options).find((o) => o.text === 'Add a hub…')!
    fireEvent.change(sel, { target: { value: add.value } })
    expect(location.hash).toBe('#/addhub')
  })

  it('a build with one hub offers no "Add a hub…"', async () => {
    mockFetch({ '/mapi/hubs': () => [200, { hubs }] })
    render(<HubSwitch count={2} canAdd={false} onSwitched={() => {}} />)
    const sel = (await screen.findByLabelText('Hub', { selector: 'select' })) as HTMLSelectElement
    expect(Array.from(sel.options).map((o) => o.text)).not.toContain('Add a hub…')
  })
})
