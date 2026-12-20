import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { LongarmSession } from '../api/sessions'
import type { NodeInfo, PoolWorker } from '../api/types'
import { ErrorBox, usePoll } from '../components/common'
import { IconBack, IconChevron, IconClose, IconDesktop, IconMore, IconPaste, IconPlus, IconTerminal, IconTheme } from '../components/icons'
import { fmtLastSeen, poolMachines } from '../lib/machines'
import { TerminalView, type Traffic } from '../sessions/TerminalView'
import { followTheme, loadTheme, parseTheme, type ThemePref } from '../tray/theme'
import { Skeleton } from '../tray/ui'
import { hasNativeDesktop, hubPage, mobileApi, nativeURL, sentName, type MobileHub, type MobileStatus, type SignInState } from './api'
import { KeyBar, type KeyBarApi } from './KeyBar'
import { MachineCard } from './MachineCard'
import { DeskBar } from './DeskBar'
import { PhoneBody, PhoneCard } from './Phone'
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
// #/addhub (sign in to another hub), #/phone (this phone as a worker,
// Android) - the phone's back gesture / button goes back through them.
//
// Several hubs (docs/multi-hub.md): the core shows one, the selected hub; a
// switcher appears once there are two.

type Route =
  | { kind: 'machines' }
  | { kind: 'machine'; worker: string }
  | { kind: 'terminal'; worker: string; session: string }
  | { kind: 'desk'; worker: string }
  | { kind: 'addhub' }
  | { kind: 'phone' }

function parseRoute(hash: string): Route {
  const p = hash.replace(/^#\/?/, '').split('/').map(decodeURIComponent)
  if (p[0] === 'desk' && p[1]) return { kind: 'desk', worker: p[1] } // the native desktop viewer's bar (DeskBar)
  if (p[0] === 'addhub') return { kind: 'addhub' }
  if (p[0] === 'phone') return { kind: 'phone' } // this phone as a worker (Phone.tsx)
  if (p[0] === 'w' && p[1]) return p[2] === 's' && p[3] ? { kind: 'terminal', worker: p[1], session: p[3] } : { kind: 'machine', worker: p[1] }
  return { kind: 'machines' }
}

export const go = (...parts: string[]) => {
  location.hash = '#/' + parts.map(encodeURIComponent).join('/')
}

/** goInstead: another page in this one's place (a terminal switched to: Back still goes where it went). */
const goInstead = (...parts: string[]) => location.replace('#/' + parts.map(encodeURIComponent).join('/'))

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
        <div className="m-body">{st.error ? <Reconnecting since={stFailing} error={st.error} to="the app's core" /> : <CardSkeletons label="starting…" />}</div>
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
  return <Signed route={route} status={st.data} reload={st.reload} theme={theme} />
}

/** The signed-in app: its pages, and the terminals kept connected under them (useKeptTerminals). */
function Signed({ route, status, reload, theme }: { route: Route; status: MobileStatus; reload: () => void; theme: [ThemePref, (p: ThemePref) => void] }) {
  const kept = useKeptTerminals(route)
  useEffect(() => {
    mobileApi
      .prefs()
      .then((p) => {
        if (p.termKeep) keepMs = Number(p.termKeep) * 60_000
      })
      .catch(() => {})
  }, [])
  const st = { data: status, reload }
  return (
    <div className="m-app" data-route={route.kind}>
      {route.kind === 'machines' && <Machines key={st.data.hubName} status={st.data} onSignedOut={st.reload} onSwitched={st.reload} theme={theme} />}
      {route.kind === 'machine' && <Machine key={route.worker} worker={route.worker} />}
      {route.kind === 'phone' && (
        <>
          <Header title="This phone" sub="as a worker" back />
          <div className="m-body">
            <PhoneBody />
          </div>
        </>
      )}
      {kept.map((k) => (
        <Terminal key={termKey(k)} worker={k.worker} session={k.session} active={k.left === undefined} kept={kept} />
      ))}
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
 * reconnect shows nothing), floating at the bottom of the page (the list
 * doesn't move, no button is covered); the error, one line, only when it
 * keeps failing.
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
        <div>{long ? `No connection to ${to}: showing what was last seen` : `Reconnecting to ${to}…`}</div>
        {long && error && <div className="m-reconnect-err small">{error}</div>}
      </div>
    </div>
  )
}

/** Header: center puts the title in the middle (the terminal's bar), between back and right. */
function Header({
  title,
  sub,
  back,
  right,
  center,
  onTitle,
  onSub,
}: {
  title: string
  sub?: React.ReactNode
  back?: boolean
  right?: React.ReactNode
  center?: boolean
  /** the title opens something (a ▾ after it) */
  onTitle?: () => void
  onSub?: () => void
}) {
  return (
    <header className={`m-head${center ? ' center' : ''}`}>
      {back && (
        <button className="m-icon" aria-label="back" onClick={() => history.back()}>
          <IconBack size={18} />
        </button>
      )}
      <div className="m-title">
        {onTitle ? (
          <button className="m-name m-title-btn" onClick={onTitle} aria-haspopup="dialog">
            <span className="m-title-text">{title}</span>
            <span className="m-title-chev" aria-hidden>
              <IconChevron size={12} />
            </span>
          </button>
        ) : (
          <div className="m-name">{title}</div>
        )}
        {sub && (
          <div className="m-sub muted" onClick={onSub} role={onSub ? 'button' : undefined}>
            {sub}
          </div>
        )}
      </div>
      {center ? <div className="m-head-right">{right}</div> : right}
    </header>
  )
}

// ---------------------------------------------------------------- sign-in

// ---------------------------------------------------------------- hubs

const ADD_HUB = '\u0000add'

/**
 * HubSwitch: the phone's hubs, the selected one shown; "Add a hub…" signs in to another (not in a build
 * with one hub: canAdd false). Only with two or more.
 */
export function HubSwitch({ count, canAdd = true, onSwitched }: { count?: number; canAdd?: boolean; onSwitched: () => void }) {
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
            sessionsSeen.clear() // another hub: its machines are others, even of the same name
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
        {canAdd && <option value={ADD_HUB}>Add a hub…</option>}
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
        {!newHub && <HubSwitch count={status.hubs} canAdd={status.multiHub !== false} onSwitched={onDone} />}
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
let offlineOpen = false // the Offline section, as it was left
/** each machine's sessions as last seen: shown at once (its page, Terminals) while they're asked again */
const sessionsSeen = new Map<string, LongarmSession[]>()

/** The hub's address as a person reads it: no default port. */
const hubHost = (h?: string) => (h ?? '').replace(/:7443$/, '')

/** useTick: renders again every ms (0: not). */
function useTick(ms: number) {
  const [, tick] = useState(0)
  useEffect(() => {
    if (!ms) return
    const t = setInterval(() => tick((n) => n + 1), ms)
    return () => clearInterval(t)
  }, [ms])
}

/** Loading: cards' shapes at a card's height, so the list doesn't change size when they come. */
function CardSkeletons({ label }: { label: string }) {
  return (
    <div className="m-cards" aria-busy="true">
      <span className="sr-only">{label}</span>
      {[0, 1, 2].map((i) => (
        <div key={i} className="m-card m-machine m-skel" aria-hidden="true">
          <span className="skeleton-line w40" />
          <span className="skeleton-line w80" />
          <span className="skeleton-line w60" />
          <span className="skeleton-line w70" />
        </div>
      ))}
    </div>
  )
}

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
  useTick(failing !== undefined ? 5000 : 0)
  const now = Date.now()
  const desktop = hasNativeDesktop() ? (w: string) => (location.href = nativeURL('desktop', w)) : undefined
  const workers = (seen ?? []).map((n) => asWorker(n))
  const { active, offline } = poolMachines(workers, now)
  return (
    <>
      <Header title="Machines" sub={`${status.user} · ${hubHost(status.hub)}`} right={<ThemeButton theme={theme} />} />
      <div className="m-body">
        <HubSwitch count={status.hubs} canAdd={status.multiHub !== false} onSwitched={onSwitched} />
        <Reconnecting since={failing} error={ms.error} to="the hub" />
        <PhoneCard onOpen={() => go('phone')} />
        {!seen && !ms.error && <CardSkeletons label="asking the hub…" />}
        {seen && workers.length === 0 && <p className="muted">No machines of yours yet: add one from a computer (longarm worker add, or the tray).</p>}
        <div className="m-cards">
          {active.map((m) => (
            <MachineCard key={m.key} m={m} now={now} terminal={(w) => go('w', w)} desktop={desktop} />
          ))}
        </div>
        {offline.length > 0 && (
          <details className="offline-section" open={offlineOpen} onToggle={(e) => (offlineOpen = e.currentTarget.open)}>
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
        {/* the foot once the list is there (it would jump down with it) */}
        {seen && (
          <p className="muted small m-foot">
            Longarm {status.version}
            {(status.hubs ?? 1) < 2 && status.multiHub !== false && (
              <>
                {' · '}
                <button className="m-link small" onClick={() => go('addhub')}>
                  Add a hub
                </button>
              </>
            )}
            {' · '}
            <button
              className="m-link small"
              onClick={async () => {
                const q = other
                  ? `Sign this phone out of ${status.hubName}? It forgets this hub and its certificate.`
                  : 'Sign this phone out? It forgets its certificate; sign in again to come back.'
                if (!confirm(q)) return
                await mobileApi.signOut()
                sessionsSeen.clear()
                onSignedOut()
              }}
            >
              Sign out
            </button>
            {/* the hub's pages, in the browser: the account is the hub's, not the app's */}
            {hubPage(status.hub, '/privacy') && (
              <>
                {' · '}
                <a className="m-link small" href={hubPage(status.hub, '/privacy')} target="_blank" rel="noopener noreferrer">
                  Privacy
                </a>
                {' · '}
                <a className="m-link small" href={hubPage(status.hub, '/account/delete')} target="_blank" rel="noopener noreferrer">
                  Delete account
                </a>
              </>
            )}
          </p>
        )}
      </div>
    </>
  )
}

// ---------------------------------------------------------------- one machine

/** The agents running on the machine (its card's counts), said on its page: not all are sessions listed there. */
function agentsOutside(node?: NodeInfo): string {
  const name: Record<string, string> = { claude: 'Claude Code', copilot: 'Copilot CLI' }
  const running = Object.entries(node?.metrics?.agents ?? {})
    .filter(([, a]) => (a?.sessions ?? 0) > 0)
    .map(([k, a]) => `${name[k] ?? k} ${a?.sessions}`)
  if (!running.length) return ''
  return `Running there now: ${running.join(', ')}. Those started from Longarm are below; the rest were started on the computer itself.`
}

function Machine({ worker }: { worker: string }) {
  // the machine as the list last saw it: an offline one says so (its sessions can't be asked)
  const node = machinesSeen?.nodes.find((n) => n.name === worker)
  const offline = node ? !node.online : false
  const polled = usePoll(() => (offline ? Promise.resolve([]) : mobileApi.sessions(worker)), offline ? 0 : 5000, [worker])
  if (polled.data && !offline) sessionsSeen.set(worker, polled.data)
  const ss = { ...polled, data: polled.data ?? sessionsSeen.get(worker) }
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
      <Header title={worker} sub={node ? (offline ? 'offline' : `online${node.version ? ' · ' + node.version : ''}`) : 'Sessions'} back />
      <div className="m-body">
        <ErrorBox error={error} />
        {offline ? (
          <p className="m-note">
            {worker} is offline{node?.last_seen ? ` · last seen ${fmtLastSeen((Date.now() - Date.parse(node.last_seen)) / 1000)} ago` : ''}. Its sessions and desktop come back with it.
          </p>
        ) : (
          <Reconnecting since={failing} error={ss.error} to={worker} />
        )}
        <div className="m-starts">
          {desktop && (
            <button className="m-tile-btn" disabled={offline} onClick={() => (location.href = nativeURL('desktop', worker))}>
              <IconDesktop size={20} /> Desktop
            </button>
          )}
          <button className="m-tile-btn" disabled={busy || offline} onClick={() => start()}>
            <IconTerminal size={20} /> New terminal
          </button>
          <button className="m-tile-btn" disabled={busy || offline} onClick={() => start('claude')}>
            <IconPlus size={20} /> <span style={{ color: 'var(--claude)' }}>Claude Code</span>
          </button>
          <button className="m-tile-btn" disabled={busy || offline} onClick={() => start('copilot')}>
            <IconPlus size={20} /> <span style={{ color: 'var(--copilot)' }}>Copilot CLI</span>
          </button>
        </div>
        {!offline && agentsOutside(node) && <p className="muted small">{agentsOutside(node)}</p>}        {!offline && !ss.data && !ss.error && <Skeleton lines={3} label={`connecting to ${worker}…`} />}
        {!offline && ss.data && sessions.length === 0 && <p className="muted">No sessions on {worker}. A new terminal keeps running when you leave it: come back to it here (or with longarm attach on a computer).</p>}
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
  // the program by its short name (pwsh, claude, copilot), how long it runs
  const prog = ((s.argv ?? [])[0] ?? 'shell').split(/[\\/]/).pop()!.replace(/\.exe$/i, '')
  const since = s.started_at ?? s.created_at
  const age = since ? fmtLastSeen((Date.now() - Date.parse(since)) / 1000) : ''
  return (
    <div className="m-card m-session" data-stopping={stopping || undefined} onClick={() => !stopping && go('w', worker, 's', s.name)}>
      <IconTerminal size={16} />
      <div className="m-sinfo">
        <div className="m-name">{s.title || s.name}</div>
        <div className="muted small" title={cmd}>
          {s.title && `${s.name} · `}
          {prog}
          {age && ` · ${age}`}
          {ended ? ` · ended${s.has_exit_code ? ` (${s.exit_code})` : ''}` : s.attached ? ` · ${s.attached} attached` : ''}
        </div>
      </div>
      {!ended && (
        <button
          className="m-btn small m-stop"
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

// ---------------------------------------------------------------- the terminals kept

// A terminal left (another one switched to, back to the list) stays
// connected a while, hidden: coming back is at once - no attach, no
// replay, where it was scrolled. At most KEEP_MAX, each KEEP_MS after it
// was left; a hidden one doesn't resize its session (TerminalView fits
// only when shown). The phone's lock or another app drops the connections
// anyway (iOS): they reconnect when the page is back.
const KEEP_MS = 5 * 60_000
const KEEP_MAX = 4
/** how long a terminal left stays connected (the menu's setting, prefs termKeep in minutes; 0: not) */
let keepMs = KEEP_MS

interface Kept {
  worker: string
  session: string
  /** when it was left (undefined: it's the one shown) */
  left?: number
}

const termKey = (t: { worker: string; session: string }) => t.worker + '/' + t.session

/** The terminals used lately, the latest first (the switcher's Recent): kept across pages. */
let recentTerms: { worker: string; session: string; title?: string }[] = []

/** The terminals opened, in that order: a swipe along a terminal's header goes along it (dots under its title). */
let ringTerms: { worker: string; session: string }[] = []
const RING_MAX = 8

function useKeptTerminals(route: Route): Kept[] {
  const [kept, setKept] = useState<Kept[]>([])
  const active = route.kind === 'terminal' ? termKey(route) : ''
  useEffect(() => {
    const now = Date.now()
    setKept((cur) => {
      let next = cur.map((k) => (termKey(k) === active ? { ...k, left: undefined } : k.left === undefined ? { ...k, left: now } : k))
      if (keepMs <= 0) next = next.filter((k) => k.left === undefined) // kept: off
      if (route.kind === 'terminal' && !next.some((k) => termKey(k) === active)) next = [...next, { worker: route.worker, session: route.session }]
      // more than KEEP_MAX: the one left longest ago goes
      while (next.length > KEEP_MAX) {
        let i = -1
        next.forEach((k, j) => {
          if (k.left !== undefined && (i < 0 || k.left < next[i].left!)) i = j
        })
        if (i < 0) break
        next = next.filter((_, j) => j !== i)
      }
      return next
    })
    // the swipe's order: the terminals opened, in the order they were (8 at most: the oldest goes)
    if (route.kind === 'terminal' && !ringTerms.some((t) => termKey(t) === active)) {
      ringTerms = [...ringTerms, { worker: route.worker, session: route.session }]
      if (ringTerms.length > RING_MAX) ringTerms = ringTerms.slice(-RING_MAX)
    }
    if (route.kind === 'terminal') recentTerms = [{ worker: route.worker, session: route.session }, ...recentTerms.filter((t) => termKey(t) !== active)].slice(0, 12)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active])
  // left longer than KEEP_MS: closed
  useEffect(() => {
    const t = setInterval(
      () =>
        setKept((cur) => {
          const now = Date.now()
          const next = cur.filter((k) => k.left === undefined || now - k.left < keepMs)
          return next.length === cur.length ? cur : next
        }),
      15_000,
    )
    return () => clearInterval(t)
  }, [])
  return kept
}

/** A duration as the header shows it: 4:05, 1:02:03. */
function clock(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000))
  const p = (n: number) => String(n).padStart(2, '0')
  return s >= 3600 ? `${Math.floor(s / 3600)}:${p(Math.floor(s / 60) % 60)}:${p(s % 60)}` : `${Math.floor(s / 60)}:${p(s % 60)}`
}

/** Bytes, short: 812 B, 4.2 KB, 1.3 MB. */
function bytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(n < 10240 ? 1 : 0)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

/**
 * TermSwitcher: another terminal, on this machine or another - the ones
 * used lately first (a dot: still connected, at once), then every machine
 * online with its sessions (loaded when opened) and New terminal there.
 */
function TermSwitcher({ worker, session, kept, onClose }: { worker: string; session: string; kept: Kept[]; onClose: () => void }) {
  const here = termKey({ worker, session })
  const connected = new Set(kept.map(termKey))
  const recent = recentTerms.filter((t) => termKey(t) !== here)
  const ms = usePoll(() => (machinesSeen ? Promise.resolve(machinesSeen.nodes) : mobileApi.machines()), 0)
  const machines = (ms.data ?? [])
    .filter((n) => n.online && n.name)
    .sort((a, b) => (a.name === worker ? -1 : b.name === worker ? 1 : (a.name ?? '').localeCompare(b.name ?? '')))
  const [open, setOpen] = useState<string>(worker)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState<string>()
  const to = (t: { worker: string; session: string }) => {
    onClose()
    if (termKey(t) !== here) goInstead('w', t.worker, 's', t.session)
  }
  const start = async (w: string) => {
    setBusy(w)
    setError(undefined)
    try {
      const s = await mobileApi.start(w, { cols: 60, rows: 30 })
      to({ worker: w, session: s.name })
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy('')
    }
  }
  return (
    <div className="m-switch" role="dialog" aria-label="Switch terminal" onClick={onClose}>
      <div className="m-switch-sheet" onClick={(e) => e.stopPropagation()}>
        <div className="m-switch-head">
          <b>Terminals</b>
          <span className="m-spacer" />
          <button className="m-icon small" aria-label="Close" onClick={onClose}>
            <IconClose size={14} />
          </button>
        </div>
        <ErrorBox error={error} />
        {recent.length > 0 && (
          <>
            <div className="m-switch-label">Recent</div>
            <div className="m-switch-list">
              {recent.map((t) => (
                <button key={termKey(t)} className="m-switch-row" onClick={() => to(t)}>
                  <IconTerminal size={16} />
                  <span className="m-switch-name">{t.title || t.session}</span>
                  <span className="muted small">{t.worker}</span>
                  {connected.has(termKey(t)) && <span className="m-switch-live" title="still connected: at once" />}
                </button>
              ))}
            </div>
          </>
        )}
        <div className="m-switch-label">Machines</div>
        {!ms.data && <Skeleton lines={2} label="machines…" />}
        <div className="m-switch-list">
          {machines.map((n) => (
            <MachineSessions
              key={n.name}
              name={n.name!}
              open={open === n.name}
              toggle={() => setOpen(open === n.name ? '' : n.name!)}
              here={here}
              connected={connected}
              busy={busy === n.name}
              to={to}
              start={() => start(n.name!)}
            />
          ))}
        </div>
      </div>
    </div>
  )
}

function MachineSessions(p: {
  name: string
  open: boolean
  toggle: () => void
  here: string
  connected: Set<string>
  busy: boolean
  to: (t: { worker: string; session: string }) => void
  start: () => void
}) {
  const polled = usePoll(() => (p.open ? mobileApi.sessions(p.name) : Promise.resolve(undefined)), 0, [p.open])
  if (polled.data) sessionsSeen.set(p.name, polled.data)
  const ss = { ...polled, data: polled.data ?? sessionsSeen.get(p.name) }
  const live = (ss.data ?? []).filter((s) => !s.ended_at).sort((a, b) => (b.created_at ?? '').localeCompare(a.created_at ?? ''))
  return (
    <div className="m-switch-machine" data-open={p.open || undefined}>
      <button className="m-switch-row" onClick={p.toggle}>
        <IconDesktop size={16} />
        <span className="m-switch-name">{p.name}</span>
        <span className="m-caret">{p.open ? '▴' : '▾'}</span>
      </button>
      {p.open && (
        <div className="m-switch-sessions">
          {!ss.data && !ss.error && <span className="muted small">sessions…</span>}
          {ss.error && <span className="muted small">{ss.error}</span>}
          {live.map((s) => {
            const k = termKey({ worker: p.name, session: s.name })
            const prog = ((s.argv ?? [])[0] ?? 'shell').split(/[\\/]/).pop()!.replace(/\.exe$/i, '')
            return (
              <button key={s.name} className="m-switch-row" data-here={k === p.here || undefined} onClick={() => p.to({ worker: p.name, session: s.name })}>
                <IconTerminal size={16} />
                <span className="m-switch-name">{s.title || s.name}</span>
                <span className="muted small">{s.title ? `${s.name} · ${prog}` : prog}</span>
                {p.connected.has(k) && <span className="m-switch-live" title="still connected: at once" />}
              </button>
            )
          })}
          <button className="m-switch-row m-switch-new" disabled={p.busy} onClick={p.start}>
            <IconPlus size={16} />
            <span className="m-switch-name">{p.busy ? 'Starting…' : 'New terminal'}</span>
          </button>
        </div>
      )}
    </div>
  )
}

/** A sheet from the bottom over the page (Terminals, the terminal's menu, Copy text): outside the terminal's page, so text in it can be selected. */
function Sheet({ title, onClose, children, className }: { title: string; onClose: () => void; children: React.ReactNode; className?: string }) {
  return createPortal(
    <div className="m-app-sheet-root">
      <div className="m-switch" role="dialog" aria-label={title} onClick={onClose}>
        <div className={`m-switch-sheet${className ? ' ' + className : ''}`} onClick={(e) => e.stopPropagation()}>
          <div className="m-switch-head">
            <b>{title}</b>
            <span className="m-spacer" />
            <button className="m-icon small" aria-label="Close" onClick={onClose}>
              <IconClose size={14} />
            </button>
          </div>
          {children}
        </div>
      </div>
    </div>,
    document.querySelector('.m-app') ?? document.body,
  )
}

/**
 * TermMenu: the terminal's ⋯ - its name (a title the worker keeps; the
 * session's name stays its address), the font size, the connection (time,
 * data, rate), how long a terminal left stays connected, Copy text, Stop.
 */
function TermMenu(p: {
  worker: string
  session: string
  title: string
  setTitle: (t: string) => Promise<void>
  font: number
  setFont: (n: number) => void
  traffic?: Traffic
  rate: number
  upRate: number
  onCopy: () => void
  onClose: () => void
  /** open / closed: the terminal redraws the connection's numbers every second only while it's open */
  onOpen?: (open: boolean) => void
}) {
  const onOpen = p.onOpen
  useEffect(() => {
    onOpen?.(true)
    return () => onOpen?.(false)
  }, [onOpen])
  const [name, setName] = useState(p.title)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string>()
  const [keep, setKeep] = useState(Math.round(keepMs / 60_000))
  const save = async () => {
    setSaving(true)
    setError(undefined)
    try {
      await p.setTitle(name.trim())
    } catch (e) {
      const m = e instanceof Error ? e.message : String(e)
      setError(/unimplemented|not implemented|unknown method/i.test(m) ? 'This computer needs a newer Longarm to rename its sessions.' : m)
    } finally {
      setSaving(false)
    }
  }
  const tr = p.traffic
  return (
    <Sheet title="Terminal" onClose={p.onClose}>
      <div className="m-switch-label">Name</div>
      <div className="m-menu-row">
        <input value={name} maxLength={80} placeholder={p.session} onChange={(e) => setName(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && save()} />
        <button className="m-btn small primary" disabled={saving || name.trim() === p.title} onClick={save}>
          {saving ? 'Saving…' : 'Save'}
        </button>
      </div>
      <div className="muted small m-menu-note">Shown on the phone and the computer; the session stays {p.session} (longarm attach {p.session}).</div>
      <ErrorBox error={error} />
      <div className="m-switch-label">Font size</div>
      <div className="m-menu-row">
        <button className="m-key m-aa-step" aria-label="Smaller" disabled={p.font <= FONT.min} onClick={() => p.setFont(p.font - 1)}>
          <span style={{ fontSize: 12 }}>A</span>
        </button>
        <span className="m-fontsize mono">{p.font}</span>
        <button className="m-key m-aa-step" aria-label="Bigger" disabled={p.font >= FONT.max} onClick={() => p.setFont(p.font + 1)}>
          <span style={{ fontSize: 18 }}>A</span>
        </button>
        <button className="m-link small" disabled={p.font === FONT.def} onClick={() => p.setFont(FONT.def)}>
          Reset
        </button>
        <span className="muted small">or pinch the terminal</span>
      </div>
      <div className="m-switch-label">Connection</div>
      <div className="m-menu-stats">
        <div>
          <span>Connected</span>
          <b>{tr?.since ? clock(Date.now() - tr.since) : '–'}</b>
        </div>
        <div>
          <span>↓ Download</span>
          <b>{bytes(tr?.rx ?? 0)}</b>
          <small>{bytes(Math.round(p.rate))}/s</small>
        </div>
        <div>
          <span>↑ Upload</span>
          <b>{bytes(tr?.tx ?? 0)}</b>
          <small>{bytes(Math.round(p.upRate))}/s</small>
        </div>
      </div>
      <div className="m-switch-label">Kept connected after you leave it</div>
      <div className="m-chips">
        {[
          [0, 'Off'],
          [1, '1 min'],
          [5, '5 min'],
          [15, '15 min'],
        ].map(([m, label]) => (
          <button
            key={m}
            className={`m-chip${keep === m ? ' on' : ''}`}
            onClick={() => {
              setKeep(m as number)
              keepMs = (m as number) * 60_000
              mobileApi.setPrefs({ termKeep: m === 5 ? '' : String(m) }).catch(() => {})
            }}
          >
            {label}
          </button>
        ))}
      </div>
      <div className="m-switch-label">Text</div>
      <div className="m-switch-list">
        <button className="m-switch-row" onClick={p.onCopy}>
          <IconPaste size={16} />
          <span className="m-switch-name">Copy text…</span>
        </button>
      </div>
      <div className="m-switch-label">Session</div>
      <div className="m-switch-list">
        <button
          className="m-switch-row m-danger"
          onClick={async () => {
            if (!confirm(`Stop ${p.title || p.session}? Its program gets Ctrl-C, then is ended.`)) return
            try {
              await mobileApi.stop(p.worker, p.session)
              p.onClose()
              history.back()
            } catch (e) {
              setError(e instanceof Error ? e.message : String(e))
            }
          }}
        >
          <IconClose size={16} />
          <span className="m-switch-name">Stop this session</span>
        </button>
      </div>
    </Sheet>
  )
}

/**
 * CopyText: the terminal's text, selectable (touch and hold: the phone's
 * own handles and Copy) - the screen or all of it at once to the clipboard.
 */
function CopyText({ read, onClose }: { read: () => { screen: string; all: string }; onClose: () => void }) {
  const [text] = useState(read)
  const pre = useRef<HTMLPreElement>(null)
  const [note, setNote] = useState('')
  useLayoutEffect(() => {
    if (pre.current) pre.current.scrollTop = pre.current.scrollHeight // the latest at the bottom, in view
  }, [])
  const copy = async (s: string, what: string) => {
    try {
      await navigator.clipboard.writeText(s)
      setNote(`${what} copied`)
    } catch {
      // no clipboard access here: the text selected, for the phone's own Copy
      const r = document.createRange()
      if (pre.current) {
        r.selectNodeContents(pre.current)
        const sel = window.getSelection()
        sel?.removeAllRanges()
        sel?.addRange(r)
      }
      setNote('Selected: Copy from the menu')
    }
  }
  return (
    <Sheet title="Copy text" onClose={onClose} className="m-copy-sheet">
      <div className="muted small m-menu-note">Touch and hold to select a part, or copy at once:</div>
      <div className="m-menu-row">
        <button className="m-btn small primary" onClick={() => copy(text.screen, 'The screen')}>
          Copy screen
        </button>
        <button className="m-btn small" onClick={() => copy(text.all, 'All of it')}>
          Copy all
        </button>
        <span className="muted small">{note}</span>
      </div>
      <pre className="m-copy-text" ref={pre}>
        {text.all}
      </pre>
    </Sheet>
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

function Terminal({ worker, session, active, kept }: { worker: string; session: string; active: boolean; kept: Kept[] }) {
  const [font, setFont] = useTermFont()
  const kb = useRef<KeyBarApi>(undefined)
  // left (another terminal, the list): its keyboard goes - a hidden page
  // mustn't hold the focus
  useEffect(() => {
    if (!active) kb.current?.hide()
  }, [active])
  const [switching, setSwitching] = useState(false)
  // the connection: how long, how much - in the ⋯ menu (numbers moving under
  // the title all the time were a distraction): sampled every second, the page
  // drawn again only while the menu is open
  const traffic = useRef<Traffic>(undefined)
  const [, tick] = useState(0)
  const menuOpen = useRef(false)
  const lastRx = useRef({ rx: 0, tx: 0, t: 0, rate: 0, up: 0 })
  useEffect(() => {
    if (!active) return
    const t = setInterval(() => {
      const tr = traffic.current
      if (tr) {
        const now = Date.now()
        const l = lastRx.current
        if (l.t) {
          l.rate = ((tr.rx - l.rx) * 1000) / Math.max(now - l.t, 1)
          l.up = ((tr.tx - l.tx) * 1000) / Math.max(now - l.t, 1)
        }
        lastRx.current = { rx: tr.rx, tx: tr.tx, t: now, rate: l.rate, up: l.up }
      }
      if (menuOpen.current) tick((n) => n + 1)
    }, 1000)
    return () => clearInterval(t)
  }, [active])
  // a swipe along the header: along the terminals opened (ringTerms) - to the
  // left the next, to the right the one before; round at either end (the
  // dots under the title: how many, which one)
  const swipe = useRef<{ x: number; y: number; lx: number; ly: number }>(undefined)
  const here = termKey({ worker, session })
  const at = ringTerms.findIndex((t) => termKey(t) === here)
  const neighbour = (dir: number) => {
    if (ringTerms.length < 2) return
    const n = ringTerms[(Math.max(at, 0) + dir + ringTerms.length) % ringTerms.length]
    goInstead('w', n.worker, 's', n.session)
  }
  const swiped = () => {
    const s0 = swipe.current
    swipe.current = undefined
    if (!s0) return
    const dx = s0.lx - s0.x
    if (Math.abs(dx) > 50 && Math.abs(s0.ly - s0.y) < Math.abs(dx) / 2) neighbour(dx < 0 ? 1 : -1)
  }
  // the ⋯ menu, Copy text; the title the worker keeps (the session's name: its address)
  const [menu, setMenu] = useState(false)
  const [copying, setCopying] = useState(false)
  const textOf = useRef<() => { screen: string; all: string }>(undefined)
  const [title, setTitleState] = useState('')
  useEffect(() => {
    mobileApi
      .session(worker, session)
      .then((s) => setTitleState(s.title ?? ''))
      .catch(() => {})
  }, [worker, session])
  useEffect(() => {
    recentTerms = recentTerms.map((t) => (t.worker === worker && t.session === session ? { ...t, title } : t))
  }, [title, worker, session])
  const setTitle = async (t: string) => {
    const s = await mobileApi.setTitle(worker, session, t)
    setTitleState(s.title ?? '')
  }
  // two fingers: the size shows while they move (damped: a pinch is a
  // step or two, not the whole range), set when they go - one new size for
  // the session, not one per move (each re-wraps its lines)
  const pinchBase = useRef(font)
  const fontNow = useRef(font)
  fontNow.current = font
  const [pinching, setPinching] = useState<number>()
  const pinchLast = useRef<number>(undefined)
  const pinch = useCallback(
    (phase: 'start' | 'move' | 'end', scale: number) => {
      if (phase === 'start') {
        pinchBase.current = fontNow.current
        pinchLast.current = undefined
      } else if (phase === 'move') setPinching((pinchLast.current = clampFont(pinchBase.current * Math.pow(scale, 0.6))))
      else {
        if (pinchLast.current !== undefined) setFont(pinchLast.current)
        pinchLast.current = undefined
        setPinching(undefined)
      }
    },
    [setFont],
  )
  const [ended, setEnded] = useState<number>()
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
    <div className="m-termpage" style={{ height: v.h, top: v.top, display: active ? undefined : 'none' }} onPointerDownCapture={keepFocus} onMouseDownCapture={keepFocus}>
      <div
        className="m-swipe"
        onTouchStart={(e) => {
          const t = e.touches[0]
          swipe.current = e.touches.length === 1 ? { x: t.clientX, y: t.clientY, lx: t.clientX, ly: t.clientY } : undefined
        }}
        onTouchMove={(e) => {
          const t = e.touches[0]
          if (swipe.current && t) Object.assign(swipe.current, { lx: t.clientX, ly: t.clientY })
        }}
        onTouchEnd={swiped}
        onTouchCancel={swiped} // iOS cancels a touch it took for itself: the way it went still counts
      >
      <Header
        title={title || session}
        sub={
          <>
            {worker}
            {ringTerms.length > 1 && (
              <span className="m-ring" aria-label={`terminal ${at + 1} of ${ringTerms.length}: swipe for the others`}>
                {ringTerms.map((t) => (
                  <i key={termKey(t)} data-on={termKey(t) === here || undefined} />
                ))}
              </span>
            )}
          </>
        }
        onTitle={() => {
          kb.current?.hide()
          setSwitching(true)
        }}
        back
        center
        right={
          <>
            <button
              className="m-icon"
              aria-label="Terminal: name, font size, connection, copy text"
              onClick={() => {
                kb.current?.hide()
                setMenu(true)
              }}
            >
              <IconMore size={18} />
            </button>
            {hasNativeDesktop() && (
              <button className="m-icon" aria-label={`The desktop of ${worker}`} title={`The desktop of ${worker}`} onClick={() => (location.href = nativeURL('desktop', worker))}>
                <IconDesktop size={18} />
              </button>
            )}
          </>
        }
      />
      </div>
      {switching && <TermSwitcher worker={worker} session={session} kept={kept} onClose={() => setSwitching(false)} />}
      {menu && (
        <TermMenu
          worker={worker}
          session={session}
          title={title}
          setTitle={setTitle}
          font={font}
          setFont={setFont}
          traffic={traffic.current}
          onOpen={(o) => (menuOpen.current = o)}
          rate={lastRx.current.rate}
          upRate={lastRx.current.up}
          onCopy={() => {
            setMenu(false)
            setCopying(true)
          }}
          onClose={() => setMenu(false)}
        />
      )}
      {copying && <CopyText read={() => textOf.current?.() ?? { screen: '', all: '' }} onClose={() => setCopying(false)} />}
      {/* a tap doesn't bring up the keyboard (the key bar's button does): it clicks for a program that asked for the mouse; a drag scrolls */}
      <div className="m-term">
        <TerminalView worker={worker} session={session} visible={active} touch send={send} bracketed={bracketed} fontSize={font} pinch={pinch} onExit={setEnded} traffic={traffic} textOf={textOf} />
        {pinching !== undefined && <div className="m-pinchsize">{pinching} px</div>}
      </div>
      {ended !== undefined ? (
        <div className="m-ended">
          <span>The session ended{ended ? ` (code ${ended})` : ''}.</span>
          <span className="m-spacer" />
          <button className="m-btn small" onClick={() => history.back()}>
            Back
          </button>
        </div>
      ) : (
      <KeyBar keys={keys} ime={ime} api={kb} upload={(f) => mobileApi.upload(worker, `.longarm/phone/${sentName(f.name)}`, f).then((r) => r.path)} />
      )}
    </div>
  )
}
