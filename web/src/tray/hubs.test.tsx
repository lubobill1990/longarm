import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { TrayHub, TrayInfo } from '../api/local'
import { Toasts } from '../components/common'
import { AddHubCard, HubSwitch } from './Hubs'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function mockFetch(routes: Record<string, (init?: RequestInit) => [number, unknown]>) {
  const calls: { url: string; init?: RequestInit }[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      calls.push({ url, init })
      const key = Object.keys(routes)
        .sort((a, b) => b.length - a.length)
        .find((k) => url.startsWith(k))
      const [status, body] = key ? routes[key](init) : [404, { error: 'not found' }]
      return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
    }),
  )
  return calls
}

const info = (hub: string): TrayInfo => ({
  version: '0.1.4',
  roles: { client: true, worker: true },
  client: { running: true },
  worker: { running: true, enrolled: true },
  pinned: true,
  hub,
})

const hubs: TrayHub[] = [
  { name: 'default', address: 'longarm.example.com:7443', signed_in: true, current: true },
  { name: 'work', address: 'work.example.com:7443', signed_in: true, current: false },
]

describe('HubSwitch', () => {
  it('is not there with one hub', async () => {
    const calls = mockFetch({ '/trayapi/hubs': () => [200, hubs.slice(0, 1)] })
    render(<HubSwitch info={info('default')} />)
    await waitFor(() => expect(calls.length).toBeGreaterThan(0))
    expect(screen.queryByTestId('hub-select')).toBeNull()
  })

  it('switches to another hub', async () => {
    const calls = mockFetch({
      '/trayapi/hubs/use': () => [200, { hub: 'work' }],
      '/trayapi/hubs': () => [200, hubs],
    })
    const onChange = vi.fn()
    render(
      <Toasts>
        <HubSwitch info={info('default')} onChange={onChange} />
      </Toasts>,
    )
    const sel = (await screen.findByTestId('hub-select')) as HTMLSelectElement
    expect(sel.value).toBe('default')
    expect(screen.getByText('work · work.example.com')).toBeTruthy()
    fireEvent.change(sel, { target: { value: 'work' } })
    await waitFor(() => expect(onChange).toHaveBeenCalled())
    const use = calls.find((c) => c.url === '/trayapi/hubs/use')
    expect(JSON.parse(String(use?.init?.body))).toEqual({ name: 'work' })
  })
})

describe('AddHubCard', () => {
  it('adds a hub and starts its sign-in', async () => {
    const calls = mockFetch({ '/trayapi/hubs/add': () => [200, { state: 'running', hub: 'work.example.com' }] })
    const onStarted = vi.fn()
    render(
      <Toasts>
        <AddHubCard onStarted={onStarted} />
      </Toasts>,
    )
    fireEvent.click(screen.getByTestId('add-hub'))
    const start = screen.getByTestId('add-hub-start') as HTMLButtonElement
    fireEvent.change(screen.getByLabelText('hub name'), { target: { value: 'Work Hub' } })
    fireEvent.change(screen.getByLabelText('new hub address'), { target: { value: 'work.example.com' } })
    expect(start.disabled).toBe(true) // not a hub name
    fireEvent.change(screen.getByLabelText('hub name'), { target: { value: 'work' } })
    expect(start.disabled).toBe(false)
    fireEvent.click(start)
    await waitFor(() => expect(onStarted).toHaveBeenCalledWith({ state: 'running', hub: 'work.example.com' }))
    const add = calls.find((c) => c.url === '/trayapi/hubs/add')
    expect(JSON.parse(String(add?.init?.body))).toEqual({ name: 'work', hub: 'work.example.com' })
  })
})
