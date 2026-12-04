import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { TrayHub, TrayInfo } from '../api/local'
import { Toasts } from '../components/common'
import { AddHubCard, HubsCard, HubSwitch, RemoveHub } from './Hubs'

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

describe('RemoveHub', () => {
  it('removes the hub after a confirmation, and not without', async () => {
    const calls = mockFetch({ '/trayapi/hubs/remove': () => [200, { hub: 'default' }] })
    const onChange = vi.fn()
    const confirm = vi.fn(() => false)
    vi.stubGlobal('confirm', confirm)
    render(
      <Toasts>
        <RemoveHub hub="work" onChange={onChange} />
      </Toasts>,
    )
    fireEvent.click(screen.getByTestId('remove-hub'))
    await waitFor(() => expect(confirm).toHaveBeenCalled())
    expect(calls.length).toBe(0)
    confirm.mockReturnValue(true)
    fireEvent.click(screen.getByTestId('remove-hub'))
    await waitFor(() => expect(onChange).toHaveBeenCalled())
    const rm = calls.find((c) => c.url === '/trayapi/hubs/remove')
    expect(JSON.parse(String(rm?.init?.body))).toEqual({ name: 'work' })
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

describe('HubsCard', () => {
  it('lists the hubs, shows another, removes one after a confirmation; the machine’s own has no Remove', async () => {
    const calls = mockFetch({
      '/trayapi/hubs/use': () => [200, { hub: 'work' }],
      '/trayapi/hubs/remove': () => [200, { hub: 'default' }],
      '/trayapi/hubs': () => [200, hubs],
    })
    const onChange = vi.fn()
    vi.stubGlobal('confirm', vi.fn(() => true))
    render(
      <Toasts>
        <HubsCard info={info('default')} onChange={onChange} onStarted={vi.fn()} />
      </Toasts>,
    )
    const work = await screen.findByTestId('hub-work')
    const own = screen.getByTestId('hub-default')
    expect(own.textContent).toContain('shown')
    expect(own.textContent).not.toContain('Remove')
    fireEvent.click(screen.getByText('Show'))
    await waitFor(() => expect(onChange).toHaveBeenCalledTimes(1))
    expect(JSON.parse(String(calls.find((c) => c.url === '/trayapi/hubs/use')?.init?.body))).toEqual({ name: 'work' })
    fireEvent.click(work.querySelector('button.danger')!)
    await waitFor(() => expect(onChange).toHaveBeenCalledTimes(2))
    expect(JSON.parse(String(calls.find((c) => c.url === '/trayapi/hubs/remove')?.init?.body))).toEqual({ name: 'work' })
    expect(screen.getByTestId('add-hub')).toBeTruthy()
  })
})
