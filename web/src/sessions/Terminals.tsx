// The Sessions window's plain terminals (docs/agent-sessions-ui.md section
// 5.4): every online machine with its Longarm sessions that aren't an
// agent's (those are in the session list), New terminal per machine, and a
// terminal tab's bar - its name, the font size, the connection, Copy all,
// Open in Windows Terminal, Stop. As the phone app's terminals.
import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError } from '../api/http'
import { longarmApi, trayApi } from '../api/local'
import { sessionsApi, type AgentSession, type LongarmSession } from '../api/sessions'
import { ErrorBox, useAction, useToast } from '../components/common'
import { ask } from '../components/confirm'
import { IconChevron, IconMore, IconPlus, IconTerminal } from '../components/icons'
import { useDismiss } from '../lib/dismiss'
import { fmtAgo, fmtRate, since } from '../lib/format'
import { isAdminNode } from '../lib/machines'
import type { TermRef } from './SessionTabs'
import { TerminalView, type Traffic } from './TerminalView'

/** How often an open machine's terminals are listed again. */
const LIST_MS = 8000
/** How often the machines are. */
const MACHINES_MS = 30000

/** The agent a command line runs (claude / copilot by the program's name), else "" - cmd/longarm's agentOf. */
export function agentOf(argv?: string[]): string {
  const b = (argv?.[0] ?? '').split(/[\\/]/).pop()!.toLowerCase().replace(/\.(exe|cmd)$/, '')
  return b === 'claude' || b === 'copilot' ? b : ''
}

/** The program a session runs by its short name (pwsh, bash); "shell": the worker user's. */
export function programOf(s: LongarmSession): string {
  return ((s.argv ?? [])[0] ?? 'shell').split(/[\\/]/).pop()!.replace(/\.exe$/i, '')
}

/** A row of the agent list that is a plain terminal (a Longarm session without an agent): listed here, not there. */
export const plainTerminal = (s: AgentSession) => s.where === 'longarm' && !s.agent

export const sessionEnded = (s: LongarmSession) => !!s.ended_at || s.state === 'JOB_STATE_SUCCEEDED' || s.state === 'JOB_STATE_FAILED'

/** The terminals listed for a machine: running ones, not an agent's, the newest first. */
export function plainSessions(ss: LongarmSession[]): LongarmSession[] {
  return ss.filter((s) => !sessionEnded(s) && !agentOf(s.argv)).sort((a, b) => (b.created_at ?? '').localeCompare(a.created_at ?? ''))
}

/** Whether a terminal matches the filter box (its name, title, machine, program). */
export function termMatches(worker: string, s: LongarmSession, q: string): boolean {
  const t = q.trim().toLowerCase()
  if (!t) return true
  return [s.name, s.title, worker, programOf(s), s.dir].some((v) => v?.toLowerCase().includes(t))
}

/** An online machine to open terminals on (the tray's machines: its session workers). */
export interface TermMachine {
  name: string
  /** its sessions run behind ConPTY */
  windows: boolean
}

/** The online machines (the pool the tray shows), admin workers left out. */
export function useMachines(): TermMachine[] {
  const [machines, setMachines] = useState<TermMachine[]>([])
  useEffect(() => {
    let gone = false
    const load = () =>
      longarmApi
        .pool(false)
        .then((p) => {
          if (gone) return
          const ms = (p.workers ?? [])
            .filter((w) => w.state === 'online' && !isAdminNode(w.node))
            .map((w) => ({ name: w.name, windows: (w.node?.os ?? '').toLowerCase() === 'windows' }))
            .sort((a, b) => a.name.localeCompare(b.name))
          setMachines((cur) => (JSON.stringify(cur) === JSON.stringify(ms) ? cur : ms))
        })
        .catch(() => {}) // the daemon away: the list stays (the session list says so)
    load()
    const t = setInterval(() => !document.hidden && load(), MACHINES_MS)
    return () => {
      gone = true
      clearInterval(t)
    }
  }, [])
  return machines
}

export interface MachineTerms {
  sessions?: LongarmSession[]
  error?: string
}

// the lists last seen, across the window's life and its next opening: a
// machine shows its terminals at once while they're asked again
const CACHE_KEY = 'longarm.sessions.terminals'
let cache: Record<string, LongarmSession[]> = (() => {
  try {
    return JSON.parse(localStorage.getItem(CACHE_KEY) ?? '{}') as Record<string, LongarmSession[]>
  } catch {
    return {}
  }
})()

/** Why a machine's terminals can't be listed: an older Longarm on this computer (its daemon has no list), or the error. */
export function listError(e: unknown): string {
  if (e instanceof ApiError && e.status === 405) return 'update Longarm on this computer to list them here'
  return e instanceof Error ? e.message : String(e)
}

/** The Longarm sessions of the workers (the cached list first), listed again every LIST_MS while the window is seen. */
export function useMachineTerms(workers: string[]): [Record<string, MachineTerms>, (worker: string) => void] {
  const [lists, setLists] = useState<Record<string, MachineTerms>>(() =>
    Object.fromEntries(workers.filter((w) => cache[w]).map((w) => [w, { sessions: cache[w] }])),
  )
  const key = [...new Set(workers)].sort().join('\n')
  const load = useCallback((w: string) => {
    sessionsApi
      .sessions(w)
      .then((ss) => {
        cache = { ...cache, [w]: ss }
        try {
          localStorage.setItem(CACHE_KEY, JSON.stringify(cache))
        } catch {
          /* full: the next window asks again */
        }
        setLists((l) => ({ ...l, [w]: { sessions: ss } }))
      })
      .catch((e) => setLists((l) => ({ ...l, [w]: { sessions: l[w]?.sessions, error: listError(e) } })))
  }, [])
  useEffect(() => {
    const ws = key ? key.split('\n') : []
    setLists((l) => ({ ...Object.fromEntries(ws.filter((w) => cache[w]).map((w) => [w, { sessions: cache[w] }])), ...l }))
    const all = () => ws.forEach(load)
    all()
    const t = setInterval(() => !document.hidden && all(), LIST_MS)
    const onVisible = () => !document.hidden && all()
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      clearInterval(t)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [key, load])
  return [lists, load]
}

// the machines folded away (a click on the name), kept
const FOLDED_KEY = 'longarm.sessions.folded'
const loadFolded = (): string[] => {
  try {
    return JSON.parse(localStorage.getItem(FOLDED_KEY) ?? '[]') as string[]
  } catch {
    return []
  }
}

/**
 * The left column's Terminals: each online machine with its terminals
 * (the title its users gave, else the name; the program; since when) and
 * New terminal there. A machine's name folds it.
 */
export function TerminalList({
  machines,
  lists,
  filter,
  selected,
  onOpen,
  onNew,
  now = Date.now(),
}: {
  machines: string[]
  lists: Record<string, MachineTerms>
  filter: string
  /** the open tab's terminal (worker/session/name) */
  selected?: string
  onOpen: (t: TermRef) => void
  onNew: (worker: string) => Promise<void>
  now?: number
}) {
  const [folded, setFolded] = useState(loadFolded)
  const [starting, setStarting] = useState('')
  const fold = (w: string) =>
    setFolded((f) => {
      const next = f.includes(w) ? f.filter((x) => x !== w) : [...f, w]
      localStorage.setItem(FOLDED_KEY, JSON.stringify(next))
      return next
    })
  return (
    <div className="tlist" data-testid="terminal-list">
      <div className="sessions-part">Terminals</div>
      {machines.length === 0 && <div className="muted small slist-empty">No machine online.</div>}
      {machines.map((w) => {
        const l = lists[w]
        const ss = plainSessions(l?.sessions ?? []).filter((s) => termMatches(w, s, filter))
        const open = !folded.includes(w)
        if (filter.trim() && !ss.length && !w.toLowerCase().includes(filter.trim().toLowerCase())) return null
        return (
          <div key={w} className="tlist-machine" data-testid={`machine-${w}`}>
            <div className="tlist-mrow">
              <button className="link tlist-mname" aria-expanded={open} onClick={() => fold(w)}>
                <IconChevron size={12} className={open ? 'open' : ''} aria-hidden="true" />
                {w}
                {!open && ss.length > 0 && <span className="muted small"> · {ss.length}</span>}
              </button>
              <span className="spacer" />
              <button
                className="icon-btn tlist-new"
                aria-label={`New terminal on ${w}`}
                title={`New terminal on ${w} (Ctrl+Shift+T: on the open tab's machine)`}
                disabled={starting === w}
                onClick={() => {
                  setStarting(w)
                  onNew(w).finally(() => setStarting(''))
                }}
              >
                <IconPlus size={14} />
              </button>
            </div>
            {open && (
              <>
                {!l && <div className="muted small tlist-note">connecting…</div>}
                {l?.error && !l.sessions && <div className="small amber tlist-note">{l.error}</div>}
                {l?.sessions && ss.length === 0 && !filter && <div className="muted small tlist-note">no terminals: + starts one</div>}
                {ss.map((s) => {
                  const id = `${w}/session/${s.name}`
                  const t = s.started_at ?? s.created_at
                  return (
                    <button
                      key={s.name}
                      className={`slist-item ${selected === id ? 'active' : ''}`}
                      data-testid={`term-${id}`}
                      aria-current={selected === id || undefined}
                      title={[s.title && `${s.title} (${s.name})`, (s.argv ?? []).join(' ') || 'the shell', s.dir, s.attached ? `${s.attached} attached` : '']
                        .filter(Boolean)
                        .join('\n')}
                      onClick={() => onOpen({ worker: w, session: s.name, title: s.title })}
                    >
                      <IconTerminal size={14} aria-hidden="true" />
                      <span className="slist-title">{s.title || s.name}</span>
                      <span className="tlist-prog muted small">{programOf(s)}</span>
                      <span className="slist-time muted small">{t ? fmtAgo(since(t, now)) : ''}</span>
                    </button>
                  )
                })}
              </>
            )}
          </div>
        )
      })}
    </div>
  )
}

// ---------------------------------------------------------------- the font size

export const FONT = { min: 8, max: 28, def: 13 }
const FONT_KEY = 'longarm.sessions.termFont'
const clampFont = (n: number) => Math.min(FONT.max, Math.max(FONT.min, Math.round(n)))

/** The terminals' font size: one for the window's terminals, kept. */
export function useTermFont(): [number, (n: number) => void] {
  const [size, setSize] = useState(() => clampFont(Number(localStorage.getItem(FONT_KEY)) || FONT.def))
  const set = useCallback((n: number) => {
    const v = clampFont(n)
    setSize(v)
    if (v === FONT.def) localStorage.removeItem(FONT_KEY)
    else localStorage.setItem(FONT_KEY, String(v))
  }, [])
  return [size, set]
}

/**
 * The font size by key (as Windows Terminal): Ctrl+= / Ctrl++ bigger,
 * Ctrl+- smaller, Ctrl+0 the default. False: handled.
 */
export function fontKey(e: KeyboardEvent, font: number, setFont: (n: number) => void): boolean {
  if (!e.ctrlKey || e.altKey || e.metaKey || e.shiftKey || !['=', '+', '-', '0'].includes(e.key)) return true
  if (e.type === 'keydown') setFont(e.key === '0' ? FONT.def : font + (e.key === '-' ? -1 : 1))
  e.preventDefault()
  return false
}

/** Ctrl+wheel over el: the font size (the page doesn't zoom). */
export function useWheelFont(el: React.RefObject<HTMLElement | null>, font: number, setFont: (n: number) => void) {
  const cur = useRef({ font, setFont })
  cur.current = { font, setFont }
  useEffect(() => {
    const node = el.current
    if (!node) return
    const on = (e: WheelEvent) => {
      if (!e.ctrlKey) return
      e.preventDefault()
      e.stopPropagation()
      cur.current.setFont(cur.current.font + (e.deltaY < 0 ? 1 : -1))
    }
    node.addEventListener('wheel', on, { passive: false, capture: true })
    return () => node.removeEventListener('wheel', on, { capture: true })
  }, [el])
}

/** A duration: 4:05, 1:02:03. */
export function clock(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000))
  const p = (n: number) => String(n).padStart(2, '0')
  return s >= 3600 ? `${Math.floor(s / 3600)}:${p(Math.floor(s / 60) % 60)}:${p(s % 60)}` : `${Math.floor(s / 60)}:${p(s % 60)}`
}

/** Bytes, short: 812 B, 4.2 KB, 1.3 MB. */
export function bytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(n < 10240 ? 1 : 0)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

/** What a rename's failure says: an older worker can't keep a title. */
export function renameError(e: unknown): string {
  const m = e instanceof Error ? e.message : String(e)
  return /unimplemented|not implemented|unknown method/i.test(m) ? 'This computer needs a newer Longarm to rename its sessions.' : m
}

// ---------------------------------------------------------------- a terminal's tab

/**
 * A plain terminal's tab: its bar (the name - click to rename -, the
 * machine and directory, ⋯) and the terminal. Ctrl+= / Ctrl+- / Ctrl+0 and
 * Ctrl+wheel the font size, Ctrl+Shift+R draws it again.
 */
export function TermPanel({
  id,
  term,
  windows,
  visible,
  connected,
  font,
  setFont,
  renaming,
  onRenamed,
  onRenaming,
  onTerm,
  onBadge,
  onClose,
  copyText,
}: {
  id: string
  term: TermRef
  windows: boolean
  visible: boolean
  connected: boolean
  font: number
  setFont: (n: number) => void
  /** the name's field is open (the tab's menu: Rename) */
  renaming: boolean
  onRenaming: (on: boolean) => void
  /** a new title (the worker keeps it), or the directory the shell said */
  onTerm: (patch: Partial<TermRef>) => void
  onRenamed?: () => void
  onBadge: () => void
  /** the tab goes (Stop) */
  onClose: () => void
  /** set to a function copying the terminal's text (the tab's menu) */
  copyText: (id: string, fn: (() => void) | undefined) => void
}) {
  const toast = useToast()
  const { run } = useAction()
  const [menu, setMenu] = useState(false)
  const [name, setName] = useState(term.title ?? '')
  const [error, setError] = useState<string>()
  const [ended, setEnded] = useState<number>()
  const traffic = useRef<Traffic>(undefined)
  const textOf = useRef<() => { screen: string; all: string }>(undefined)
  const repaint = useRef<() => void>(undefined)
  const body = useRef<HTMLDivElement>(null)
  useWheelFont(body, font, setFont)

  // its title as the worker has it (the list may not have been asked yet)
  useEffect(() => {
    sessionsApi
      .get(term.worker, term.session)
      .then((s) => s.title !== undefined && s.title !== (term.title ?? '') && onTerm({ title: s.title }))
      .catch(() => {})
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [term.worker, term.session])
  useEffect(() => setName(term.title ?? ''), [term.title, renaming])

  const copyAll = useCallback(() => {
    const t = textOf.current?.().all ?? ''
    navigator.clipboard
      ?.writeText(t)
      .then(() => toast(`Copied ${t.split('\n').length} lines`))
      .catch(() => toast('No clipboard here', true))
  }, [toast])
  useEffect(() => {
    copyText(id, copyAll)
    return () => copyText(id, undefined)
  }, [id, copyAll, copyText])

  const save = async () => {
    const t = name.trim()
    if (t === (term.title ?? '')) return onRenaming(false)
    setError(undefined)
    try {
      const s = await sessionsApi.setTitle(term.worker, term.session, t)
      onTerm({ title: s.title ?? '' })
      onRenaming(false)
      onRenamed?.()
    } catch (e) {
      setError(renameError(e))
    }
  }
  const stop = async () => {
    setMenu(false)
    if (!(await ask(`Stop ${term.title || term.session} on ${term.worker}? Its program gets Ctrl-C, then is ended.`, { ok: 'Stop', danger: true }))) return
    await run(async () => {
      await sessionsApi.stop(term.worker, term.session)
      onClose()
    })
  }
  const fontRef = useRef({ font, setFont })
  fontRef.current = { font, setFont }
  const keys = useCallback((e: KeyboardEvent) => {
    if (e.ctrlKey && e.shiftKey && !e.altKey && e.key.toLowerCase() === 'r') {
      if (e.type === 'keydown') repaint.current?.()
      e.preventDefault()
      return false
    }
    return fontKey(e, fontRef.current.font, fontRef.current.setFont)
  }, [])

  const title = term.title || term.session
  return (
    <section className="tabpanel" role="tabpanel" hidden={!visible} data-testid={`panel-${id}`}>
      <div className="tabpanel-bar">
        {renaming ? (
          <span className="term-rename">
            <input
              autoFocus
              value={name}
              maxLength={80}
              placeholder={term.session}
              aria-label="the terminal's name"
              onChange={(e) => setName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') save()
                if (e.key === 'Escape') onRenaming(false)
              }}
            />
            <button className="sm primary" onClick={save}>
              Save
            </button>
            <button className="sm" onClick={() => onRenaming(false)}>
              Cancel
            </button>
          </span>
        ) : (
          <button className="link term-title" title={`Rename (the session stays ${term.session}: longarm attach ${term.worker} --session ${term.session})`} onClick={() => onRenaming(true)}>
            {title}
          </button>
        )}
        <span className="small muted tabpanel-where">
          {term.worker}
          {term.title ? ` · session ${term.session}` : ''}
          {term.cwd ? ` · ${term.cwd}` : ''}
        </span>
        <span className="spacer" />
        <TermMenu
          open={menu}
          onOpen={setMenu}
          traffic={traffic}
          font={font}
          setFont={setFont}
          items={[
            ['Rename…', () => onRenaming(true)],
            ['Copy all text', copyAll],
            ['Open in Windows Terminal', () => run(() => trayApi.attach(term.worker, term.session), `opening longarm attach ${term.worker} --session ${term.session}`)],
          ]}
          onStop={ended === undefined ? stop : undefined}
        />
      </div>
      <ErrorBox error={error} />
      <div className="tabpanel-body" ref={body}>
        {connected ? (
          <div className="tabpanel-term">
            <TerminalView
              worker={term.worker}
              session={term.session}
              visible={visible}
              windowsPty={windows}
              fontSize={font}
              traffic={traffic}
              textOf={textOf}
              repaint={repaint}
              keys={keys}
              onCwd={(cwd) => cwd !== term.cwd && onTerm({ cwd })}
              onOutput={() => !visible && onBadge()}
              onExit={setEnded}
            />
          </div>
        ) : (
          <div className="sessions-empty muted">detached (re-attaches when shown)</div>
        )}
      </div>
    </section>
  )
}

/** The ⋯ of a terminal's bar: the font size, the connection (time, data and rate both ways), the items, Stop. */
function TermMenu({
  open,
  onOpen,
  traffic,
  font,
  setFont,
  items,
  onStop,
}: {
  open: boolean
  onOpen: (open: boolean) => void
  traffic: React.RefObject<Traffic | undefined>
  font: number
  setFont: (n: number) => void
  items: [string, () => void][]
  onStop?: () => void
}) {
  const ref = useDismiss<HTMLSpanElement>(open, () => onOpen(false))
  // the connection's numbers: sampled every second while the menu is open
  const [, tick] = useState(0)
  const last = useRef({ rx: 0, tx: 0, t: 0, rxRate: 0, txRate: 0 })
  useEffect(() => {
    if (!open) return
    const sample = () => {
      const tr = traffic.current
      const now = Date.now()
      const l = last.current
      if (tr && l.t) {
        const dt = Math.max(now - l.t, 1) / 1000
        l.rxRate = (tr.rx - l.rx) / dt
        l.txRate = (tr.tx - l.tx) / dt
      }
      last.current = { ...l, rx: tr?.rx ?? 0, tx: tr?.tx ?? 0, t: now }
      tick((n) => n + 1)
    }
    sample()
    const t = setInterval(sample, 1000)
    return () => clearInterval(t)
  }, [open, traffic])
  const tr = traffic.current
  return (
    <span ref={ref} className="menuwrap term-menuwrap">
      <button className="icon-btn" aria-label="Terminal: name, font size, connection, copy text" aria-haspopup="menu" aria-expanded={open} onClick={() => onOpen(!open)}>
        <IconMore size={16} />
      </button>
      {open && (
        <div className="term-menu" role="menu" data-testid="term-menu">
          <div className="term-menu-label">Font size</div>
          <div className="term-menu-row">
            <button className="sm" aria-label="Smaller" disabled={font <= FONT.min} onClick={() => setFont(font - 1)}>
              A−
            </button>
            <span className="mono term-font">{font}</span>
            <button className="sm" aria-label="Bigger" disabled={font >= FONT.max} onClick={() => setFont(font + 1)}>
              A+
            </button>
            <button className="link small" disabled={font === FONT.def} onClick={() => setFont(FONT.def)}>
              Reset
            </button>
          </div>
          <div className="muted small term-menu-note">Ctrl+= / Ctrl+- / Ctrl+0, or Ctrl+wheel</div>
          <div className="term-menu-label">Connection</div>
          <div className="term-menu-stats" data-testid="term-traffic">
            <span>
              <b>{tr?.since ? clock(Date.now() - tr.since) : '–'}</b> connected
            </span>
            <span>
              <b>↓ {bytes(tr?.rx ?? 0)}</b> in · {fmtRate(last.current.rxRate)}
            </span>
            <span>
              <b>↑ {bytes(tr?.tx ?? 0)}</b> out · {fmtRate(last.current.txRate)}
            </span>
          </div>
          <div className="term-menu-sep" />
          {items.map(([label, run]) => (
            <button
              key={label}
              role="menuitem"
              className="term-menu-item"
              onClick={() => {
                onOpen(false)
                run()
              }}
            >
              {label}
            </button>
          ))}
          {onStop && (
            <button role="menuitem" className="term-menu-item danger" onClick={onStop}>
              Stop…
            </button>
          )}
        </div>
      )}
    </span>
  )
}
