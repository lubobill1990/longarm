import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { LongarmSession } from '../api/sessions'
import type { NodeInfo, PoolWorker } from '../api/types'
import { ErrorBox, usePoll } from '../components/common'
import { IconBack, IconDesktop, IconPlus, IconTerminal, IconTheme } from '../components/icons'
import { poolMachines } from '../lib/machines'
import { TerminalView } from '../sessions/TerminalView'
import { followTheme, loadTheme, parseTheme, type ThemePref } from '../tray/theme'
import { Skeleton } from '../tray/ui'
import { hasNativeDesktop, mobileApi, nativeURL, sentName, type MobileHub, type MobileStatus, type SignInState } from './api'
import { KeyBar } from './KeyBar'
import { MachineCard } from './MachineCard'
import { DeskBar } from './DeskBar'
import { terminalKeys } from './keys'
import '../tray/tokens.css'
import '../tray/tray.css'
import '../sessions/sessions.css'
import './mobile.css'

// The phone app's shell (/m; docs/mobile.md): sign in, your machines (the
// tray's cards: metrics, state, versions), a machine's sessions with a new
// terminal, a terminal with a key bar. The core (internal/mobile) serves it
// in the app's WebView; the desktop viewer is native (longarm-native://).
//
// Routes are the hash: #/ (machines), #/w/<worker>, #/w/<worker>/s/<session>,
// #/addhub (sign in to another hub) - the phone's back gesture / button goes
// back through them.
//
// Several hubs (docs/multi-hub.md): the core shows one, the selected hub; a
// switcher appears once there are two.

type Route =
  | { kind: 'machines' }
  | { kind: 'machine'; worker: string }
  | { kind: 'terminal'; worker: string; session: string }
  | { kind: 'desk'; worker: string }
  | { kind: 'addhub' }

function parseRoute(hash: string): Route {
  const p = hash.replace(/^#\/?/, '').split('/').map(decodeURIComponent)
  if (p[0] === 'desk' && p[1]) return { kind: 'desk', worker: p[1] } // the native desktop viewer's bar (DeskBar)
  if (p[0] === 'addhub') return { kind: 'addhub' }
  if (p[0] === 'w' && p[1]) return p[2] === 's' && p[3] ? { kind: 'terminal', worker: p[1], session: p[3] } : { kind: 'machine', worker: p[1] }
  return { kind: 'machines' }
}

export const go = (...parts: string[]) => {
  location.hash = '#/' + parts.map(encodeURIComponent).join('/')
}

function useRoute(): Route {
  const [r, setR] = useState(() => parseRoute(location.hash))
  useEffect(() => {
    const on = () => setR(parseRoute(location.hash))
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])
  return r
}

/** The app's theme (system / light / dark): the core keeps it (mobileApi.prefs). */
function useMobileTheme(): [ThemePref, (p: ThemePref) => void] {
  const [pref, setPref] = useState<ThemePref>(loadTheme)
  useEffect(() => followTheme(pref), [pref])
  useEffect(() => {
    mobileApi
      .prefs()
      .then((p) => setPref(parseTheme(p.theme)))
      .catch(() => {}) // an older core: this run's choice
  }, [])
  const set = useCallback((p: ThemePref) => {
    setPref(p)
    mobileApi.setPrefs({ theme: p === 'system' ? '' : p }).catch(() => {})
  }, [])
  return [pref, set]
}

const NEXT_THEME: Record<ThemePref, ThemePref> = { system: 'light', light: 'dark', dark: 'system' }
const THEME_LABEL: Record<ThemePref, string> = { system: "Theme: the phone's", light: 'Theme: light', dark: 'Theme: dark' }

/** ThemeButton: system → light → dark (the terminal's colours follow). */
function ThemeButton({ theme }: { theme: [ThemePref, (p: ThemePref) => void] }) {
  const [pref, set] = theme
  return (
    <button className="m-icon" aria-label={THEME_LABEL[pref]} title={THEME_LABEL[pref]} onClick={() => set(NEXT_THEME[pref])}>
      <IconTheme theme={pref} size={18} />
    </button>
  )
}

export function MobileApp() {
  const route = useRoute()
  const st = usePoll(mobileApi.status, 0)
  const stFailing = useRetry(st)
  const theme = useMobileTheme()
  // the native desktop viewer's bar: a web view of its own over the picture
  if (route.kind === 'desk') return <DeskBar worker={route.worker} />
  if (!st.data)
    return (
      <div className="m-app">
        {/* the header as the list will have it: the skeleton below it, not under the status bar */}
        <Header title="Machines" />
        <div className="m-body">{st.error ? <Reconnecting since={stFailing} error={st.error} to="the app's core" /> : <Skeleton card lines={4} label="starting…" />}</div>
      </div>
    )
  if (route.kind === 'addhub')
    return (
      <SignIn
        status={st.data}
        newHub
        onDone={() => {
          st.reload()
          go()
        }}
      />
    )
  if (!st.data.signedIn) return <SignIn status={st.data} onDone={st.reload} />
  return (
    <div className="m-app" data-route={route.kind}>
      {route.kind === 'machines' && <Machines key={st.data.hubName} status={st.data} onSignedOut={st.reload} onSwitched={st.reload} theme={theme} />}
      {route.kind === 'machine' && <Machine worker={route.worker} />}
      {route.kind === 'terminal' && <Terminal worker={route.worker} session={route.session} />}
    </div>
  )
}

// ---------------------------------------------------------------- reconnecting

const SHOW_AFTER = 1500 // failing this long: the note shows
const STILL = 30_000 // failing this long: the error shows too

/**
 * useRetry: a poll that failed tries again soon (1, 2, 4… up to 8 s) - back
 * from another app the core dials the hub again, and the first requests
 * fail. Returns since when it fails (undefined: it doesn't).
 */
function useRetry(p: { error?: string; reload: () => void }): number | undefined {
  const [since, setSince] = useState<number>()
  const tries = useRef(0)
  useEffect(() => {
    if (!p.error) {
      tries.current = 0
      setSince(undefined)
      return
    }
    setSince((s) => s ?? Date.now())
    const t = setTimeout(p.reload, Math.min(1000 * 2 ** tries.current++, 8000))
    return () => clearTimeout(t)
  }, [p.error, p.reload])
  return since
}

/**
 * Reconnecting: a quiet note while it tries again - after a moment (a quick
 * reconnect shows nothing), floating over the page (the list doesn't move);
 * the error only when it keeps failing.
 */
function Reconnecting({ since, error, to }: { since?: number; error?: string; to: string }) {
  const [, tick] = useState(0)
  useEffect(() => {
    if (since === undefined) return
    const t = setInterval(() => tick((n) => n + 1), 1000)
    return () => clearInterval(t)
  }, [since])
  if (since === undefined || Date.now() - since < SHOW_AFTER) return null
  const long = Date.now() - since > STILL
  return (
    <div className="m-reconnect" role="status">
      <span className="m-spin" aria-hidden="true" />
      <div>
        <div>{long ? `Still trying to reach ${to}…` : `Reconnecting to ${to}…`}</div>
        {long && error && <div className="muted small">{error}</div>}
      </div>
    </div>
  )
}

/** Header: center puts the title in the middle (the terminal's bar), between back and right. */
function Header({ title, sub, back, right, center }: { title: string; sub?: string; back?: boolean; right?: React.ReactNode; center?: boolean }) {
  return (
    <header className={`m-head${center ? ' center' : ''}`}>
      {back && (
        <button className="m-icon" aria-label="back" onClick={() => history.back()}>
          <IconBack size={18} />
        </button>
      )}
      <div className="m-title">
        <div className="m-name">{title}</div>
        {sub && <div className="m-sub muted">{sub}</div>}
      </div>
      {center ? <div className="m-head-right">{right}</div> : right}
    </header>
  )
}

// ---------------------------------------------------------------- sign-in

// ---------------------------------------------------------------- hubs

const ADD_HUB = '\u0000add'

/** HubSwitch: the phone's hubs, the selected one shown; "Add a hub…" signs in to another. Only with two or more. */
export function HubSwitch({ count, onSwitched }: { count?: number; onSwitched: () => void }) {
  const [hubs, setHubs] = useState<MobileHub[]>()
  const [error, setError] = useState<string>()
  useEffect(() => {
    if ((count ?? 0) < 2) return
    mobileApi
      .hubs()
      .then(setHubs)
      .catch((e) => setError(String(e)))
  }, [count])
  if ((count ?? 0) < 2 || !hubs) return error ? <ErrorBox error={error} /> : null
  const cur = hubs.find((h) => h.current)?.name ?? 'default'
  return (
    <label className="m-field m-hubs">
      <span>Hub</span>
      <select
        aria-label="Hub"
        value={cur}
        onChange={async (e) => {
          const v = e.target.value
          if (v === ADD_HUB) return go('addhub')
          try {
            await mobileApi.selectHub(v)
            onSwitched()
          } catch (err) {
            setError(err instanceof Error ? err.message : String(err))
          }
        }}
      >
        {hubs.map((h) => (
          <option key={h.name} value={h.name}>
            {h.name}
            {h.address ? ` · ${h.address.replace(/:7443$/, '')}` : ''}
            {h.signedIn ? '' : ' (not signed in)'}
          </option>
        ))}
        <option value={ADD_HUB}>Add a hub…</option>
      </select>
    </label>
  )
}

// ---------------------------------------------------------------- sign-in

const HUB_NAME = /^[a-z0-9][a-z0-9-]{0,31}$/

/** SignIn: the selected hub's sign-in; newHub: another hub's, under a name of the phone's (work, home). */
function SignIn({ status, onDone, newHub }: { status: MobileStatus; onDone: () => void; newHub?: boolean }) {
  const [hub, setHub] = useState(newHub ? '' : (status.hub ?? ''))
  const [hubName, setHubName] = useState('')
  const [st, setSt] = useState<SignInState>()
  const [error, setError] = useState(status.error)
  const running = !!st && !st.done
  useEffect(() => {
    if (!running) return
    const t = setInterval(async () => {
      try {
        const s = await mobileApi.signInState()
        setSt(s)
        if (s.done) {
          if (s.error) setError(s.error)
          else onDone()
        }
      } catch (e) {
        setError(String(e))
      }
    }, 1000)
    return () => clearInterval(t)
  }, [running, onDone])
  const start = async () => {
    setError(undefined)
    try {
      setSt(await mobileApi.signIn(hub.trim(), 'phone', newHub ? hubName.trim() : ''))
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }
  return (
    <div className="m-app">
      <Header title="Longarm" sub={newHub ? 'Add a hub' : status.hubName && status.hubName !== 'default' ? `Sign this phone in to ${status.hubName}` : 'Sign this phone in'} back={newHub} />
      <div className="m-body">
        <img className="m-logo" src="/favicon.png" alt="" width={64} height={64} />
        <ErrorBox error={error} />
        {!newHub && <HubSwitch count={status.hubs} onSwitched={onDone} />}
        {newHub && (
          <label className="m-field">
            <span>Name on this phone</span>
            <input value={hubName} onChange={(e) => setHubName(e.target.value.toLowerCase())} placeholder="work" autoCapitalize="off" autoCorrect="off" spellCheck={false} disabled={running} />
          </label>
        )}
        <label className="m-field">
          <span>Hub</span>
          <input value={hub} onChange={(e) => setHub(e.target.value)} placeholder="longarm.example.com" autoCapitalize="off" autoCorrect="off" spellCheck={false} disabled={running} />
        </label>
        <button className="m-btn primary" disabled={running || !hub.trim() || (newHub && !HUB_NAME.test(hubName.trim()))} onClick={start}>
          {running ? 'Waiting for approval…' : 'Sign in'}
        </button>
        {st?.code && !st.done && (
          <div className="m-card m-code">
            <p>
              Open this on any device, sign in with your account and enter the code:
            </p>
            <p>
              <a href={st.url} target="_blank" rel="noreferrer" className="mono">
                {st.url}
              </a>
            </p>
            <p className="m-codeval mono">{st.code}</p>
            <button className="m-btn" onClick={() => navigator.clipboard?.writeText(st.url ?? '')}>
              Copy link
            </button>
          </div>
        )}
        {st?.message && !st.done && <p className="muted small">{st.message}</p>}
        <p className="muted small">The phone gets a certificate of its own; your machines then show here. Only machines you own are listed.</p>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- machines

function asWorker(n: NodeInfo): PoolWorker {
  return { name: n.name ?? '', state: n.online ? 'online' : 'offline', since: n.last_seen, source: 'hub', metrics: n.metrics, node: n }
}
// The machines' list as last seen (its hub's), and where it was scrolled to:
// a terminal's visit unmounts it, the desktop viewer turned sideways
// reflows it - it comes back as it was.
let machinesSeen: { hub: string; nodes: NodeInfo[] } | undefined
let listTop = 0

/** useKeptScroll: the list's place (.m-app scrolls), kept from the user's scrolling, put back when it shows again or the page is resized. */
function useKeptScroll(ready: boolean) {
  useLayoutEffect(() => {
    const el = document.querySelector<HTMLElement>('.m-app')
    if (!el || !ready) return
    el.scrollTop = listTop
    let resized = 0
    // a resize's reflow scrolls too (clamped): not the user's
    const onScroll = () => {
      if (Date.now() - resized > 700) listTop = el.scrollTop
    }
    const onResize = () => {
      resized = Date.now()
      requestAnimationFrame(() => (el.scrollTop = listTop))
      setTimeout(() => (el.scrollTop = listTop), 400)
    }
    el.addEventListener('scroll', onScroll, { passive: true })
    window.addEventListener('resize', onResize)
    return () => {
      el.removeEventListener('scroll', onScroll)
      window.removeEventListener('resize', onResize)
    }
  }, [ready])
}

function Machines({ status, onSignedOut, onSwitched, theme }: { status: MobileStatus; onSignedOut: () => void; onSwitched: () => void; theme: [ThemePref, (p: ThemePref) => void] }) {
  const other = !!status.hubName && status.hubName !== 'default'
  const ms = usePoll(mobileApi.machines, 5000)
  const failing = useRetry(ms)
  // the list as last seen, at once when coming back (a terminal, another hub's): no skeleton, no jump
  if (ms.data) machinesSeen = { hub: status.hubName ?? '', nodes: ms.data }
  const seen = ms.data ?? (machinesSeen?.hub === (status.hubName ?? '') ? machinesSeen.nodes : undefined)
  useKeptScroll(!!seen)
  const now = Date.now()
  const desktop = hasNativeDesktop() ? (w: string) => (location.href = nativeURL('desktop', w)) : undefined
  const workers = (seen ?? []).map((n) => asWorker(n))
  const { active, offline } = poolMachines(workers, now)
  return (
    <>
      <Header
        title="Machines"
        sub={`${status.user} · ${status.hub}`}
        right={
          <>
          <ThemeButton theme={theme} />
          <button
            className="m-link small"
            onClick={async () => {
              const q = other
                ? `Sign this phone out of ${status.hubName}? It forgets this hub and its certificate.`
                : 'Sign this phone out? It forgets its certificate; sign in again to come back.'
              if (!confirm(q)) return
              await mobileApi.signOut()
              onSignedOut()
            }}
          >
            Sign out
          </button>
          </>
        }
      />
      <div className="m-body">
        <HubSwitch count={status.hubs} onSwitched={onSwitched} />
        <Reconnecting since={failing} error={ms.error} to="the hub" />
        {!seen && !ms.error && <Skeleton card lines={4} label="asking the hub…" />}
        {seen && workers.length === 0 && <p className="muted">No machines of yours yet: add one from a computer (longarm worker add, or the tray).</p>}
        <div className="m-cards">
          {active.map((m) => (
            <MachineCard key={m.key} m={m} now={now} terminal={(w) => go('w', w)} desktop={desktop} />
          ))}
        </div>
        {offline.length > 0 && (
          <details className="offline-section">
            <summary>
              <span className="summary-title">Offline ({offline.length})</span>
            </summary>
            <div className="m-cards">
              {offline.map((m) => (
                <MachineCard key={m.key} m={m} now={now} terminal={(w) => go('w', w)} />
              ))}
            </div>
          </details>
        )}
        <p className="muted small m-foot">
          Longarm {status.version}
          {(status.hubs ?? 1) < 2 && (
            <>
              {' · '}
              <button className="m-link small" onClick={() => go('addhub')}>
                Add a hub
              </button>
            </>
          )}
        </p>
      </div>
    </>
  )
}

// ---------------------------------------------------------------- one machine

function Machine({ worker }: { worker: string }) {
  const ss = usePoll(() => mobileApi.sessions(worker), 5000, [worker])
  const failing = useRetry(ss)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const desktop = hasNativeDesktop()
  const start = async (agent?: 'claude' | 'copilot') => {
    setBusy(true)
    setError(undefined)
    try {
      // a size close to the phone's: the terminal resizes it when it attaches
      const s = await mobileApi.start(worker, { agent, cols: 60, rows: 30 })
      go('w', worker, 's', s.name)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }
  // Stop answers at once: the row shows "Stopping…" while the worker ends
  // the session (Ctrl-C, then the end: seconds), and goes when it has -
  // not on the next poll, which may still list it, ended
  const [stopping, setStopping] = useState<ReadonlySet<string>>(new Set())
  const [gone, setGone] = useState<ReadonlySet<string>>(new Set())
  const stop = async (name: string) => {
    if (!confirm(`Stop ${name}? Its program gets Ctrl-C, then is ended.`)) return
    setError(undefined)
    setStopping((s) => new Set(s).add(name))
    try {
      await mobileApi.stop(worker, name)
      setGone((s) => new Set(s).add(name))
      ss.reload()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setStopping((s) => {
        const n = new Set(s)
        n.delete(name)
        return n
      })
    }
  }
  const sessions = (ss.data ?? [])
    .filter((s) => !gone.has(s.name))
    .sort((a, b) => (b.created_at ?? '').localeCompare(a.created_at ?? ''))
  return (
    <>
      <Header title={worker} sub="Sessions" back />
      <div className="m-body">
        <ErrorBox error={error} />
        <Reconnecting since={failing} error={ss.error} to={worker} />
        <div className="m-actions">
          <button className="m-btn primary" disabled={busy} onClick={() => start()}>
            <IconPlus size={16} /> New terminal
          </button>
          {desktop && (
            <button className="m-btn" onClick={() => (location.href = nativeURL('desktop', worker))}>
              Desktop
            </button>
          )}
        </div>
        <div className="m-actions">
          <button className="m-btn small" disabled={busy} onClick={() => start('claude')}>
            New Claude Code
          </button>
          <button className="m-btn small" disabled={busy} onClick={() => start('copilot')}>
            New Copilot CLI
          </button>
        </div>
        {!ss.data && !ss.error && <Skeleton lines={3} label={`connecting to ${worker}…`} />}
        {ss.data && sessions.length === 0 && <p className="muted">No sessions on {worker}. A new terminal keeps running when you leave it: come back to it here (or with longarm attach on a computer).</p>}
        {sessions.map((s) => (
          <SessionRow key={s.name} worker={worker} s={s} stopping={stopping.has(s.name)} onStop={() => stop(s.name)} />
        ))}
      </div>
    </>
  )
}

function SessionRow({ worker, s, stopping, onStop }: { worker: string; s: LongarmSession; stopping: boolean; onStop: () => void }) {
  const ended = !!s.ended_at || s.state === 'JOB_STATE_SUCCEEDED' || s.state === 'JOB_STATE_FAILED'
  const cmd = (s.argv ?? []).join(' ') || 'shell'
  return (
    <div className="m-card m-session" data-stopping={stopping || undefined} onClick={() => !stopping && go('w', worker, 's', s.name)}>
      <IconTerminal size={16} />
      <div className="m-sinfo">
        <div className="m-name">{s.name}</div>
        <div className="muted small mono">
          {cmd}
          {ended ? ` · ended${s.has_exit_code ? ` (${s.exit_code})` : ''}` : s.attached ? ` · ${s.attached} attached` : ''}
        </div>
      </div>
      {!ended && (
        <button
          className="m-link small m-stop"
          disabled={stopping}
          onClick={(e) => {
            e.stopPropagation()
            onStop()
          }}
        >
          {stopping ? (
            <>
              <span className="m-spin small" aria-hidden="true" /> Stopping…
            </>
          ) : (
            'Stop'
          )}
        </button>
      )}
    </div>
  )
}

// ---------------------------------------------------------------- terminal

const FONT = { min: 9, max: 20, def: 12 } // the terminal's font size (px)
const clampFont = (n: number) => Math.min(FONT.max, Math.max(FONT.min, Math.round(n)))

/** The terminal's font size: one for every terminal on the phone, kept by the core (mobileApi.prefs, as the theme). */
function useTermFont(): [number, (n: number, keep?: boolean) => void] {
  const [size, setSize] = useState(FONT.def)
  useEffect(() => {
    mobileApi
      .prefs()
      .then((p) => p.termFont && setSize(clampFont(Number(p.termFont) || FONT.def)))
      .catch(() => {}) // an older core: the default
  }, [])
  const set = useCallback((n: number, keep = true) => {
    const v = clampFont(n)
    setSize(v)
    if (keep) mobileApi.setPrefs({ termFont: v === FONT.def ? '' : String(v) }).catch(() => {})
  }, [])
  return [size, set]
}

/** keepFocus: a press that isn't on a field leaves the focus (and the phone's keyboard) where it is. */
const keepFocus = (e: React.PointerEvent | React.MouseEvent) => {
  if (!(e.target as HTMLElement).closest('input, textarea, select')) e.preventDefault()
}

function Terminal({ worker, session }: { worker: string; session: string }) {
  const [font, setFont] = useTermFont()
  const [fontPanel, setFontPanel] = useState(false)
  // two fingers: the size follows the pinch, kept when the fingers go
  const pinchBase = useRef(font)
  const pinchLast = useRef(font)
  const fontNow = useRef(font)
  fontNow.current = font
  const pinch = useCallback(
    (phase: 'start' | 'move' | 'end', scale: number) => {
      if (phase === 'start') pinchBase.current = pinchLast.current = fontNow.current
      else if (phase === 'move') setFont((pinchLast.current = clampFont(pinchBase.current * scale)), false)
      else setFont(pinchLast.current)
    },
    [setFont],
  )
  const send = useRef<(b: Uint8Array<ArrayBuffer>) => void>(undefined)
  const bracketed = useRef<() => boolean>(undefined)
  const ime = useRef<HTMLInputElement>(null)
  const sendText = useCallback((s: string) => send.current?.(new TextEncoder().encode(s)), [])
  const keys = useMemo(() => terminalKeys(sendText, () => !!bracketed.current?.()), [sendText])
  // the visible part: the soft keyboard takes the rest, and iOS scrolls the
  // page to the focused input - the terminal page follows (visualViewport)
  const vp = () => ({ h: window.visualViewport?.height ?? window.innerHeight, top: window.visualViewport?.offsetTop ?? 0 })
  const [v, setV] = useState(vp)
  useEffect(() => {
    const vv = window.visualViewport
    if (!vv) return
    const on = () => setV(vp())
    vv.addEventListener('resize', on)
    vv.addEventListener('scroll', on)
    return () => {
      vv.removeEventListener('resize', on)
      vv.removeEventListener('scroll', on)
    }
  }, [])
  return (
    // The phone's keyboard comes and goes by the key bar's buttons only: a
    // tap anywhere else on the page (the terminal, the bar, Aa) doesn't move
    // the focus - moving it took the keyboard down. Fields keep theirs
    // (compose).
    <div className="m-termpage" style={{ height: v.h, top: v.top }} onPointerDownCapture={keepFocus} onMouseDownCapture={keepFocus}>
      <Header
        title={session}
        sub={worker}
        back
        center
        right={
          <>
            <button className={`m-icon m-aa${fontPanel ? ' on' : ''}`} aria-label="Font size" title="Font size (or pinch the terminal)" onClick={() => setFontPanel(!fontPanel)}>
              Aa
            </button>
            {hasNativeDesktop() && (
              <button className="m-icon" aria-label={`The desktop of ${worker}`} title={`The desktop of ${worker}`} onClick={() => (location.href = nativeURL('desktop', worker))}>
                <IconDesktop size={18} />
              </button>
            )}
          </>
        }
      />
      {fontPanel && (
        <div className="m-fontpanel" role="dialog" aria-label="Font size">
          <button className="m-key" aria-label="Smaller" disabled={font <= FONT.min} onClick={() => setFont(font - 1)}>
            A−
          </button>
          <span className="m-fontsize mono">{font}</span>
          <button className="m-key" aria-label="Bigger" disabled={font >= FONT.max} onClick={() => setFont(font + 1)}>
            A+
          </button>
          <button className="m-link small" disabled={font === FONT.def} onClick={() => setFont(FONT.def)}>
            Reset
          </button>
          <span className="muted small">or pinch</span>
        </div>
      )}
      {/* a tap doesn't bring up the keyboard (the key bar's button does): it clicks for a program that asked for the mouse; a drag scrolls */}
      <div className="m-term">
        <TerminalView worker={worker} session={session} visible touch send={send} bracketed={bracketed} fontSize={font} pinch={pinch} />
      </div>
      <KeyBar keys={keys} ime={ime} upload={(f) => mobileApi.upload(worker, `.longarm/phone/${sentName(f.name)}`, f).then((r) => r.path)} />
    </div>
  )
}
