import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { native, type PhoneState } from './api'
import { PhoneBody, PhoneCard, phoneSummary } from './Phone'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function mockPhone(state: () => PhoneState, extra: Record<string, (init?: RequestInit) => [number, unknown]> = {}) {
  const calls: { url: string; init?: RequestInit }[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      calls.push({ url, init })
      const key = Object.keys(extra).find((k) => url.startsWith(k))
      const [status, body] = key ? extra[key](init) : url.startsWith('/mapi/phone') ? [200, state()] : [404, { error: 'not found' }]
      return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
    }),
  )
  return calls
}

const fresh: PhoneState = { android: true, supported: true, sdk: 33, model: 'Mi 10S', suggestedName: 'mi-10s', name: '', adbCommand: 'adb shell x' }

describe('phoneSummary', () => {
  it('says how the worker is', () => {
    expect(phoneSummary(fresh).label).toBe('Not set up')
    expect(phoneSummary({ ...fresh, paired: true }).label).toBe('Paired · not started yet')
    expect(phoneSummary({ ...fresh, name: 'p' })).toEqual({ label: 'Stopped', tone: 'off' })
    expect(phoneSummary({ ...fresh, name: 'p', running: true }).tone).toBe('warn')
    expect(phoneSummary({ ...fresh, name: 'p', running: true, node: { name: 'p', online: true } }).label).toBe('Running · online')
  })
})

describe('PhoneCard', () => {
  it('shows nothing off Android', async () => {
    const calls = mockPhone(() => ({ android: false, supported: false }))
    const { container } = render(<PhoneCard onOpen={() => {}} />)
    await waitFor(() => expect(calls.length).toBeGreaterThan(0))
    expect(container.innerHTML).toBe('')
  })

  it('offers the set-up on Android', async () => {
    mockPhone(() => fresh)
    const open = vi.fn()
    render(<PhoneCard onOpen={open} />)
    fireEvent.click(await screen.findByText('Set up'))
    expect(open).toHaveBeenCalled()
  })
})

describe('PhoneBody', () => {
  it('pairs first: Start waits for it', async () => {
    mockPhone(() => fresh)
    const go = vi.spyOn(native, 'open').mockImplementation(() => {})
    render(<PhoneBody />)
    const start = (await screen.findByText('Join and start')) as HTMLButtonElement
    expect(start.disabled).toBe(true)
    fireEvent.click(screen.getByText('Pair'))
    expect(go).toHaveBeenCalledWith('longarm-native://phone?op=pair')
  })

  it('joins with the name, then starts', async () => {
    const calls = mockPhone(() => ({ ...fresh, paired: true }), { '/mapi/phone/join': () => [200, { name: 'my-phone' }] })
    const go = vi.spyOn(native, 'open').mockImplementation(() => {})
    render(<PhoneBody />)
    const field = (await screen.findByDisplayValue('mi-10s')) as HTMLInputElement
    fireEvent.change(field, { target: { value: 'my-phone' } })
    fireEvent.click(screen.getByText('Join and start'))
    await waitFor(() => expect(go).toHaveBeenCalledWith('longarm-native://phone?op=start'))
    const join = calls.find((c) => c.url.startsWith('/mapi/phone/join'))
    expect(JSON.parse(String(join?.init?.body))).toEqual({ name: 'my-phone' })
  })

  it('a refused join says why and starts nothing', async () => {
    mockPhone(() => ({ ...fresh, paired: true }), { '/mapi/phone/join': () => [503, { error: 'not signed in' }] })
    const go = vi.spyOn(native, 'open').mockImplementation(() => {})
    render(<PhoneBody />)
    // enabled once the suggested name is filled in (an effect after the
    // first picture): a click before that does nothing
    const join = (await screen.findByText('Join and start')) as HTMLButtonElement
    await waitFor(() => expect(join.disabled).toBe(false))
    fireEvent.click(join)
    await screen.findByText(/not signed in/)
    expect(go).not.toHaveBeenCalled()
  })

  it('a joined worker: restart, stop, the settings, remove', async () => {
    const calls = mockPhone(() => ({ ...fresh, paired: true, name: 'mi-10s', running: true, node: { name: 'mi-10s', online: true, version: '0.1.48' } }))
    const go = vi.spyOn(native, 'open').mockImplementation(() => {})
    vi.stubGlobal('confirm', () => true)
    render(<PhoneBody />)
    await screen.findByText('Running · online')
    expect(screen.getByText('longarmd 0.1.48')).toBeTruthy()
    fireEvent.click(screen.getByText('Stop'))
    expect(go).toHaveBeenLastCalledWith('longarm-native://phone?op=stop')
    fireEvent.click(screen.getByLabelText(/Start when the phone starts/))
    await waitFor(() => expect(calls.some((c) => c.init?.method === 'PUT' && c.init.body === JSON.stringify({ startAtBoot: true }))).toBe(true))
    fireEvent.click(screen.getByText('Remove this phone from the hub'))
    expect(go).toHaveBeenLastCalledWith('longarm-native://phone?op=leave')
  })

  it('shows the operation under way and a failure with its output', async () => {
    let st: PhoneState = { ...fresh, paired: true, op: { op: 'start', phase: 'Running as the shell user', done: false, at: new Date().toISOString() } }
    mockPhone(() => st)
    const { rerender } = render(<PhoneBody />)
    await screen.findByText('Starting: Running as the shell user')
    st = { ...fresh, paired: true, op: { op: 'start', error: 'no longarmd at /x', output: 'some output', done: true, at: new Date().toISOString() } }
    rerender(<PhoneBody />)
    await screen.findByText(/no longarmd at \/x/, undefined, { timeout: 3000 })
    expect(screen.getByText('some output')).toBeTruthy()
  })

  it('Android before 12: the adb command instead', async () => {
    mockPhone(() => ({ ...fresh, supported: false, sdk: 30 }))
    render(<PhoneBody />)
    await screen.findByText(/before 12 can't start the worker from the app/)
    expect(screen.queryByText('Pair')).toBeNull()
    expect(screen.getAllByText('adb shell x').length).toBeGreaterThan(0)
  })
})
