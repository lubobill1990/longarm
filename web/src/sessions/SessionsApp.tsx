import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError } from '../api/http'
import { sessionsApi, type Agent, type AgentSession, type AgentSessionList, type AgentState } from '../api/sessions'
import { ErrorBox, Toasts, useAction, useToast } from '../components/common'
import { ConfirmHost } from '../components/confirm'
import { installAppBehaviour, pageHidden } from '../tray/appShell'
import { useTheme } from '../tray/theme'
import { useNow } from '../tray/PoolTab'
import { ConversationView } from './ConversationView'
import { NewSessionDialog, startedItem } from './NewSessionDialog'
import { AGENT_LABEL, SessionList } from './SessionList'
import { SessionTabs, termTabId, type Tab, type TermRef } from './SessionTabs'
import { SteerBox } from './SteerBox'
import { trayApi } from '../api/local'
import {
  agentOf,
  fontKey,
  olderWorker,
  plainTerminal,
  restarted,
  rowsOf,
  sessionEnded,
  TerminalList,
  TermPanel,
  useHub,
  useMachines,
  useMachineTerms,
  useTermFont,
  useWheelFont,
} from './Terminals'
import { TerminalView } from './TerminalView'
import { framed, TitleBar } from './TitleBar'
import '../tray/tokens.css'
import '../tray/tray.css'
import './sessions.css'

/** How often the list is refreshed. */
const LIST_MS = 5000
/** At most this many tabs keep their terminal's WebSocket. */
export const MAX_CONNECTED = 6

export interface HashTarget {
  worker?: string
  agent?: Agent
  key?: string
  /** a job (its id or a unique start or end of it; longarm ui open sessions --job) */
  job?: string
  /** a Longarm session's name (longarm ui open sessions --session; the tray's Attach: a terminal) */
  session?: string
  /** start session (a shell) when the worker has none of that name - as longarm attach does (the tray's Attach) */
  create?: boolean
}

/** #worker=..&agent=..&key=..&job=..&session=..&create=1 (the tray's /trayapi/sessions/open, longarm ui open sessions). */
export function parseHash(hash: string): HashTarget {
  const p = new URLSearchParams(hash.replace(/^#/, ''))
  const agent = p.get('agent')
  return {
    worker: p.get('worker') || undefined,
    agent: agent === 'claude' || agent === 'copilot' ? agent : undefined,
    key: p.get('key') || undefined,
    job: p.get('job') || undefined,
    session: p.get('session') || undefined,
    create: p.get('create') === '1' || undefined,
  }
}

/**
 * The listed session a hash names: by its key, else the job's (a unique
 * start or end of its id will do), else the Longarm session of that name -
 * on the hash's worker when it names one. undefined: not (yet) listed.
 */
export function findTarget(items: AgentSession[], t: HashTarget): AgentSession | undefined {
  if (t.key) return items.find((x) => x.key === t.key)
  const here = items.filter((x) => !t.worker || x.worker === t.worker)
  if (t.job) {
    const exact = here.find((x) => x.job === t.job)
    if (exact) return exact
    const w = t.job.toLowerCase()
    const partial = here.filter((x) => x.job && (x.job.toLowerCase().startsWith(w) || x.job.toLowerCase().endsWith(w)))
    return new Set(partial.map((x) => x.job)).size === 1 ? partial[0] : undefined
  }
  if (t.session) return here.find((x) => x.where === 'longarm' && x.session === t.session)
  return undefined
}

/**
 * The same session: the same key, or the same Longarm session or steerable
 * job (its key changes when the transcript appears).
 */
export function sameSession(a: AgentSession, b: AgentSession): boolean {
  if (a.key === b.key) return true
  if (a.worker !== b.worker || a.where !== b.where) return false
  if (a.where === 'job') return !!a.job && a.job === b.job && !!(a.steer || b.steer)
  return !!a.session && a.session === b.session && a.where === 'longarm'
}

/** The terminal of s: its Longarm session, or a running steerable job (job: the name is its id). */
export function terminalOf(s: AgentSession): { name: string; job: boolean } | undefined {
  if (s.where === 'longarm' && s.session) return { name: s.session, job: false }
  if (s.where === 'job' && s.job && s.steer) return { name: s.job, job: true }
  return undefined
}

const STEER_LABEL: Record<string, string> = {
  starting: 'starting',
  working: 'working',
  needs_you: 'needs you',
  idle: 'answered; ends when quiet',
  finishing: 'finishing',
}

/** The tabs whose terminal stays connected: the active one and the most recently shown others. */
export function connectedTabs(recent: string[], active?: string, max = MAX_CONNECTED): Set<string> {
  const ids = active ? [active, ...recent.filter((id) => id !== active)] : recent
  return new Set(ids.slice(0, max))
}

function useHash(): HashTarget & { seq: number } {
  const [h, setH] = useState(() => ({ ...parseHash(location.hash), seq: 0 }))
  useEffect(() => {
    const on = () => setH((old) => ({ ...parseHash(location.hash), seq: old.seq + 1 }))
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])
  return h
}

/**
 * The Sessions window (/sessions): on the left the machines' plain
 * terminals and the Claude Code / Copilot CLI sessions of the user's
 * workers, on the right one tab per opened terminal or session - a
 * terminal, or an agent's terminal (live, in a Longarm session) or its
 * conversation, and a steer box.
 */
export function SessionsApp() {
  useTheme()
  useEffect(() => installAppBehaviour(), [])
  return (
    <Toasts>
      <ConfirmHost />
      <Sessions />
    </Toasts>
  )
}

function Sessions() {
  const target = useHash()
  const now = useNow()
  const toast = useToast()
  // a hash naming a terminal (the tray's Attach) opens it among all the machines: no filter
  const scopeOf = (t: HashTarget) => ({ worker: t.session && !t.agent ? undefined : t.worker, agent: t.agent })
  const [scope, setScope] = useState<{ worker?: string; agent?: Agent }>(() => scopeOf(target))
  const [all, setAll] = useState(false)
  const [list, setList] = useState<AgentSessionList>()
  // older pages (transcripts before the first page's window) and the next one's cursor
  const [olderPages, setOlderPages] = useState<AgentSession[]>([])
  const [older, setOlder] = useState<string>()
  const [loadingOlder, setLoadingOlder] = useState(false)
  const pagedRef = useRef(false)
  const [error, setError] = useState<string>()
  const [filter, setFilter] = useState('')
  const [tabs, setTabs] = useState<Tab[]>([])
  const [active, setActive] = useState<string>()
  const [recent, setRecent] = useState<string[]>([])
  const [dialog, setDialog] = useState(false)
  const [renaming, setRenaming] = useState<string>()
  const [font, setFont] = useTermFont()
  const [inFrame] = useState(framed)
  const pending = useRef<HashTarget | undefined>(target)
  const activeRef = useRef(active)
  activeRef.current = active
  const tabsRef = useRef(tabs)
  tabsRef.current = tabs

  // the machines and their terminals: the online ones, and any a tab or the hash names (an admin worker)
  const machines = useMachines()
  const windows = new Set(machines.filter((m) => m.windows).map((m) => m.name))
  const termWorkers = [...new Set([...machines.map((m) => m.name), ...(target.session && target.worker ? [target.worker] : [])])]
  const shown = scope.worker ? termWorkers.filter((w) => w === scope.worker) : termWorkers
  const hub = useHub()
  const hubRef = useRef(hub)
  hubRef.current = hub
  const [lists, reloadTerms] = useMachineTerms(termWorkers, hub, all)

  // the tray switched hubs: /local/longarm now reaches the other one - the
  // tabs opened on the first close (their re-attach, rename or stop would
  // reach a same-named session there)
  useEffect(() => {
    if (hub === undefined) return
    const stale = tabsRef.current.filter((t) => t.hub !== undefined && t.hub !== hub)
    if (!stale.length) return
    closeRef.current(stale.map((t) => t.id))
    toast(`The tray uses another hub now: ${stale.length} tab${stale.length > 1 ? 's' : ''} of the one before closed`)
  }, [hub]) // eslint-disable-line react-hooks/exhaustive-deps

  // a new hash: its filter, and the session it names once the list has it
  useEffect(() => {
    setScope(scopeOf(target))
    pending.current = target
  }, [target.seq]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    let gone = false
    setOlderPages([])
    setOlder(undefined)
    pagedRef.current = false
    let t: ReturnType<typeof setTimeout> | undefined
    // the next refresh LIST_MS after this one answered: a slow worker (the
    // list waits up to 15 s for each) never stacks requests up
    // while the window is hidden (closed: the tray hides it) no lists are asked for
    const next = () => (pageHidden() ? (t = setTimeout(next, LIST_MS)) : load())
    const load = () =>
      sessionsApi
        .list({ ...scope, all })
        .then((l) => {
          if (gone) return
          setList(l)
          if (!pagedRef.current) setOlder(l.older) // once older pages are shown, their cursor rules
          setError(undefined)
        })
        .catch((e) => !gone && setError(e instanceof Error ? e.message : String(e)))
        .finally(() => {
          if (!gone) t = setTimeout(next, LIST_MS)
        })
    load()
    return () => {
      gone = true
      clearTimeout(t)
    }
  }, [scope.worker, scope.agent, all]) // eslint-disable-line react-hooks/exhaustive-deps

  const select = useCallback((id: string) => {
    setActive(id)
    setRecent((r) => [id, ...r.filter((x) => x !== id)])
    setTabs((ts) => ts.map((t) => (t.id === id && t.badge ? { ...t, badge: false } : t)))
  }, [])

  const open = useCallback(
    (s: AgentSession) => {
      const have = tabsRef.current.find((t) => t.item && sameSession(t.item, s))
      if (!have) setTabs((ts) => [...ts, { id: s.key, item: s, hub: hubRef.current }])
      select(have?.id ?? s.key)
    },
    [select],
  )

  // a plain terminal: its tab (one per session; a session of the name
  // started again since - another created - is attached anew)
  const openTerm = useCallback(
    (term: TermRef) => {
      const id = termTabId(term)
      const have = tabsRef.current.find((t) => t.id === id)
      if (!have) setTabs((ts) => [...ts, { id, term, hub: hubRef.current }])
      else if (have.term && term.created && term.created !== have.term.created) patchTerm(id, restarted(have.term, term.created, term.title))
      select(id)
    },
    [select],
  )

  const newTerm = useCallback(
    async (worker: string, name?: string) => {
      try {
        // a size close to the window's: the terminal resizes it when it attaches
        const s = await sessionsApi.start(worker, { name, cols: 120, rows: 32 })
        openTerm({ worker, session: s.name, title: s.title, created: s.created_at })
        reloadTerms(worker)
      } catch (e) {
        // a worker too old to start one from here: Windows Terminal, as before
        if (olderWorker(e)) return attachOutside(worker, name)
        toast(`New terminal on ${worker}: ${e instanceof Error ? e.message : String(e)}`, true)
      }
    },
    [openTerm, reloadTerms, toast], // eslint-disable-line react-hooks/exhaustive-deps
  )
  // longarm attach in Windows Terminal (an older worker)
  const attachOutside = (worker: string, name?: string) =>
    trayApi
      .attach(worker, name)
      .then(() => toast(`${worker} has an older Longarm: opened longarm attach in Windows Terminal`))
      .catch((e) => toast(`${worker}: ${e instanceof Error ? e.message : String(e)}`, true))

  const close = (ids: string[]) => {
    const ts = tabsRef.current
    const gone = new Set(ids)
    const i = ts.findIndex((t) => t.id === active)
    const rest = ts.filter((t) => !gone.has(t.id))
    setTabs(rest)
    setRecent((r) => r.filter((x) => !gone.has(x)))
    if (active && gone.has(active)) {
      const after = ts.slice(i + 1).find((t) => !gone.has(t.id)) ?? [...ts.slice(0, i)].reverse().find((t) => !gone.has(t.id))
      setActive(after?.id)
    }
  }
  const closeRef = useRef(close)
  closeRef.current = close

  const patchTerm = useCallback((id: string, patch: Partial<TermRef>) => {
    setTabs((ts) => ts.map((t) => (t.id === id && t.term ? { ...t, term: { ...t.term, ...patch } } : t)))
  }, [])
  // a terminal tab's Copy all text (the tab's right-click menu)
  const copiers = useRef(new Map<string, () => void>())
  const copyText = useCallback((id: string, fn: (() => void) | undefined) => {
    if (fn) copiers.current.set(id, fn)
    else copiers.current.delete(id)
  }, [])

  // Ctrl+Shift+T: a new terminal on the open tab's machine (else the hash's,
  // the only one); Ctrl+Shift+W: the open tab closed
  const keyState = useRef({ newTerm, termWorkers, active, worker: target.worker })
  keyState.current = { newTerm, termWorkers, active, worker: target.worker }
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!e.ctrlKey || !e.shiftKey || e.altKey || e.metaKey) return
      const k = e.key.toLowerCase()
      if (k !== 't' && k !== 'w') return
      e.preventDefault()
      e.stopPropagation()
      const st = keyState.current
      const tab = tabsRef.current.find((t) => t.id === st.active)
      if (k === 'w') {
        if (tab) closeRef.current([tab.id])
        return
      }
      const w = tab ? (tab.term?.worker ?? tab.item?.worker) : (st.worker ?? (st.termWorkers.length === 1 ? st.termWorkers[0] : undefined))
      if (w) void st.newTerm(w)
      else toast('New terminal: pick a machine (+ beside it on the left)')
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [toast])

  // the list's rows refresh the open tabs; a session turning "waiting" in the background gets a badge
  useEffect(() => {
    const items = list?.items ?? []
    setTabs((ts) =>
      ts.map((t) => {
        if (!t.item) return t
        const s = items.find((x) => sameSession(t.item, x))
        if (!s) return t
        const badge = t.badge || (t.id !== activeRef.current && s.state === 'waiting' && t.item.state !== 'waiting')
        return { ...t, item: s, badge }
      }),
    )
    const want = pending.current
    const hit = want && findTarget(items, want)
    if (hit) {
      pending.current = undefined
      if (plainTerminal(hit) && hit.session) openTerm({ worker: hit.worker, session: hit.session, title: hit.title === 'shell' ? undefined : hit.title })
      else open(hit)
    }
  }, [list, open, openTerm])

  // a hash naming a worker's session: a plain terminal opens at once (an
  // agent's waits for the agent list); create: started when missing (the
  // tray's Attach, as longarm attach)
  useEffect(() => {
    const want = pending.current
    if (!want?.session || !want.worker || want.key || want.job) return
    const { worker, session: name } = want
    let gone = false
    sessionsApi
      .get(worker, name)
      .then(async (s) => {
        if (gone || pending.current !== want) return
        if (sessionEnded(s)) {
          if (!want.create) return
          pending.current = undefined
          return void newTerm(worker, name)
        }
        if (agentOf(s.argv)) {
          // an agent's: its agent tab, from this worker's list (the
          // default list leaves out workers of other owners), else its
          // terminal as a plain one
          const l = await sessionsApi.list({ worker, all: true }).catch(() => undefined)
          if (gone || pending.current !== want) return
          pending.current = undefined
          const hit = findTarget(l?.items ?? [], want)
          if (hit) return open(hit)
        } else pending.current = undefined
        openTerm({ worker, session: name, title: s.title, created: s.created_at })
      })
      .catch((e) => {
        if (gone || pending.current !== want) return
        if (e instanceof ApiError && e.status === 404) {
          if (!want.create) return
          pending.current = undefined
          return void newTerm(worker, name)
        }
        pending.current = undefined
        // a worker too old for these calls: longarm attach in Windows Terminal, as before
        if (olderWorker(e) && want.create) return void attachOutside(worker, name)
        toast(`${name} on ${worker}: ${e instanceof Error ? e.message : String(e)}`, true)
      })
    return () => {
      gone = true
    }
  }, [target.seq]) // eslint-disable-line react-hooks/exhaustive-deps

  // the terminals' lists: a tab whose session was started again since (another created) attaches anew
  useEffect(() => {
    for (const t of tabsRef.current) {
      if (!t.term) continue
      const s = lists[t.term.worker]?.sessions?.find((x) => x.name === t.term!.session)
      if (s?.created_at && s.created_at !== t.term.created) patchTerm(t.id, restarted(t.term, s.created_at, s.title))
    }
  }, [lists, patchTerm])

  const loadOlder = useCallback(() => {
    if (!older || loadingOlder) return
    setLoadingOlder(true)
    sessionsApi
      .list({ ...scope, all, until: older })
      .then((l) => {
        pagedRef.current = true
        setOlderPages((have) => [...have, ...(l.items ?? []).filter((s) => !have.some((h) => h.key === s.key))])
        setOlder(l.older)
      })
      .catch((e) => setError(e instanceof Error ? e.message : String(e)))
      .finally(() => setLoadingOlder(false))
  }, [older, loadingOlder, scope, all])

  // output in a background tab, or a state from its conversation
  const mark = useCallback((id: string, c: { badge?: boolean; state?: AgentState }) => {
    setTabs((ts) => {
      const t = ts.find((x) => x.id === id)
      if (!t) return ts
      if (!t.item) return t.badge || !c.badge || id === activeRef.current ? ts : ts.map((x) => (x === t ? { ...t, badge: true } : x))
      const state = c.state ?? t.item.state
      const bg = id !== activeRef.current
      const badge = !!t.badge || (bg && (!!c.badge || (state === 'waiting' && t.item.state !== 'waiting')))
      if (badge === !!t.badge && state === t.item.state) return ts
      return ts.map((x) => (x === t ? { ...t, badge, item: { ...t.item, state } } : x))
    })
  }, [])

  const connected = connectedTabs(recent, active)
  const first = list?.items ?? []
  // plain terminals are in the Terminals part above, not here
  const items = [...first, ...olderPages.filter((s) => !first.some((f) => f.key === s.key))].filter((s) => !plainTerminal(s))
  const workers = [...new Set([...(scope.worker ? [scope.worker] : []), ...machines.map((m) => m.name), ...items.map((s) => s.worker)])].sort()
  const activeTab = tabs.find((t) => t.id === active)
  // the brand and New session, the tabs: in the tray's window (frameless on
  // Windows) they are its title bar, else the column's head and the tabs
  // above the open one
  const head = (
    <div className="sessions-head">
      <img className="brand-mark" src="/favicon.png" alt="" aria-hidden="true" />
      <span className="title">Sessions</span>
      <span className="spacer" />
      <button className="sm primary" onClick={() => setDialog(true)}>
        New session
      </button>
    </div>
  )
  const tabStrip = (
    <SessionTabs
      tabs={tabs}
      active={active}
      onSelect={select}
      onClose={close}
      onOrder={(ids) => setTabs((ts) => ids.map((id) => ts.find((t) => t.id === id)!).filter(Boolean))}
      onRename={(id) => {
        select(id)
        setRenaming(id)
      }}
      onCopyText={(id) => copiers.current.get(id)?.()}
    />
  )
  return (
    <div className={`sessions ${inFrame ? 'framed' : ''}`} data-testid="sessions">
      {inFrame && (
        <TitleBar>
          {head}
          {tabStrip}
        </TitleBar>
      )}
      <aside className="sessions-side">
        {!inFrame && head}
        <div className="sessions-scope">
          {scope.worker && (
            <span className="pill chip" data-testid="scope-worker">
              {scope.worker}
              <button className="link" aria-label="all workers" onClick={() => setScope((s) => ({ ...s, worker: undefined }))}>
                ×
              </button>
            </span>
          )}
          {scope.agent && (
            <span className="pill chip" data-testid="scope-agent">
              {AGENT_LABEL[scope.agent]}
              <button className="link" aria-label="all agents" onClick={() => setScope((s) => ({ ...s, agent: undefined }))}>
                ×
              </button>
            </span>
          )}
          <label className="small muted sessions-all">
            <input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} /> Ended too
          </label>
        </div>
        <input className="slist-filter" type="search" placeholder="Filter terminals and sessions" aria-label="filter sessions" value={filter} onChange={(e) => setFilter(e.target.value)} />
        <TerminalList
          machines={shown}
          lists={lists}
          all={all}
          fallback={(w) => rowsOf(list?.items ?? [], w)}
          filter={filter}
          selected={activeTab?.term ? activeTab.id : undefined}
          onOpen={openTerm}
          onNew={(w) => newTerm(w)}
          now={now}
        />
        <div className="sessions-part">Agent sessions</div>
        <ErrorBox error={error} />
        {!list && !error ? (
          <div className="muted small slist-empty">loading sessions…</div>
        ) : (
          <SessionList
            items={items}
            unreachable={list?.unreachable}
            filter={filter}
            selected={activeTab?.item?.key}
            onOpen={open}
            now={now}
            older={older ? { loading: loadingOlder, load: loadOlder } : undefined}
          />
        )}
      </aside>
      <main className="sessions-main">
        {!inFrame && tabStrip}
        {tabs.length === 0 && <div className="sessions-empty muted">Pick a terminal or a session on the left, or start a new one.</div>}
        {tabs.map((t) =>
          t.term ? (
            <TermPanel
              key={t.id}
              id={t.id}
              term={t.term}
              hub={t.hub}
              windows={windows.has(t.term.worker)}
              visible={t.id === active}
              connected={connected.has(t.id)}
              font={font}
              setFont={setFont}
              renaming={renaming === t.id}
              onRenaming={(on) => setRenaming(on ? t.id : undefined)}
              onRenamed={() => reloadTerms(t.term!.worker)}
              onTerm={(patch) => patchTerm(t.id, patch)}
              onBadge={() => mark(t.id, { badge: true })}
              onClose={() => {
                close([t.id])
                reloadTerms(t.term!.worker)
              }}
              copyText={copyText}
            />
          ) : (
            <TabPanel
              key={t.id}
              tab={t}
              item={t.item}
              visible={t.id === active}
              connected={connected.has(t.id)}
              windows={windows.has(t.item.worker)}
              font={font}
              setFont={setFont}
              onOpen={open}
              onMark={(c) => mark(t.id, c)}
            />
          ),
        )}
      </main>
      {dialog && (
        <NewSessionDialog
          workers={workers}
          initial={scope}
          onClose={() => setDialog(false)}
          onStarted={(s) => {
            setDialog(false)
            open(s)
          }}
        />
      )}
    </div>
  )
}

/**
 * Why "Continue here" can't resume s ("" = it can): a live Copilot CLI
 * conversation can't be forked; a running job takes no input (claude -p /
 * copilot -p); a Copilot job's conversation is in the job's private
 * COPILOT_HOME, which a new session doesn't see.
 */
export function continueBlocked(s: AgentSession): string {
  if (s.where === 'desktop' && s.agent === 'copilot') return "Copilot CLI can't copy a conversation that is still open: continue here once it has ended there"
  if (s.where === 'job' && s.steer) return 'a steerable Longarm job: steer it here; continue here once it has ended'
  if (s.where === 'job' && s.state !== 'ended') return 'a Longarm job (non-interactive): continue here once it has ended'
  if (s.where === 'job' && s.agent === 'copilot') return "the conversation is in the job's private Copilot home, which a new session can't resume"
  return ''
}

/**
 * One session's tab: Terminal | Conversation for a Longarm session (the
 * terminal first) with the steer box; the conversation only, with
 * "Continue here", for an agent outside Longarm or a transcript.
 */
function TabPanel({
  tab,
  item: s,
  visible,
  connected,
  windows,
  font,
  setFont,
  onOpen,
  onMark,
}: {
  tab: Tab
  item: AgentSession
  visible: boolean
  connected: boolean
  /** the worker is Windows (ConPTY) */
  windows: boolean
  font: number
  setFont: (n: number) => void
  onOpen: (s: AgentSession) => void
  onMark: (c: { badge?: boolean; state?: AgentState }) => void
}) {
  const term = terminalOf(s)
  const body = useRef<HTMLDivElement>(null)
  useWheelFont(body, font, setFont)
  const fontRef = useRef({ font, setFont })
  fontRef.current = { font, setFont }
  const keys = useCallback((e: KeyboardEvent) => fontKey(e, fontRef.current.font, fontRef.current.setFont), [])
  const inLongarm = !!term
  const [view, setView] = useState<'terminal' | 'conversation'>(inLongarm ? 'terminal' : 'conversation')
  const [ended, setEnded] = useState(false)
  const { run, busy } = useAction()
  const cont = () =>
    run(async () => {
      const agent = s.agent as Agent
      const started = await sessionsApi.start(s.worker, { agent, resume: s.id, fork: s.where === 'desktop', cwd: s.project_dir })
      onOpen(startedItem(s.worker, agent, started, s.id))
    })
  const blocked = continueBlocked(s)
  const showTerm = inLongarm && view === 'terminal'
  return (
    <section className="tabpanel" role="tabpanel" hidden={!visible} data-testid={`panel-${tab.id}`}>
      <div className="tabpanel-bar">
        {inLongarm && (
          <div className="seg" role="group" aria-label="view">
            <button className={`sm ${view === 'terminal' ? 'on' : ''}`} aria-pressed={view === 'terminal'} onClick={() => setView('terminal')}>
              Terminal
            </button>
            <button className={`sm ${view === 'conversation' ? 'on' : ''}`} aria-pressed={view === 'conversation'} onClick={() => setView('conversation')}>
              Conversation
            </button>
          </div>
        )}
        <span className="small muted tabpanel-where">
          {s.worker}
          {s.session
            ? ` · session ${s.session}`
            : s.where === 'job' && s.steer
              ? ` · Longarm job ${s.job_name || s.job} (steerable: ${STEER_LABEL[s.steer] ?? s.steer})`
              : s.where === 'job'
                ? ` · Longarm job ${s.job_name || s.job} (read-only)`
              : s.where === 'desktop'
                ? ' · outside Longarm (read-only)'
                : ' · transcript'}
          {s.project_dir ? ` · ${s.project_dir}` : ''}
        </span>
        <span className="spacer" />
        {!inLongarm && s.agent && s.id && (
          <button
            className="sm primary"
            disabled={busy || !!blocked}
            data-testid="continue-here"
            title={
              blocked ||
              (s.where === 'desktop'
                ? 'resume a copy (--fork-session) in a Longarm session: the original stays open'
                : 'resume it in a Longarm session')
            }
            onClick={cont}
          >
            Continue here
          </button>
        )}
      </div>
      <div className="tabpanel-body" ref={body}>
        {term && connected && (
          <div className="tabpanel-term" hidden={!showTerm}>
            <TerminalView
              worker={s.worker}
              session={term.name}
              job={term.job}
              visible={visible && showTerm}
              windowsPty={windows}
              fontSize={font}
              keys={keys}
              onOutput={() => !visible && !tab.badge && onMark({ badge: true })}
              onExit={() => {
                setEnded(true)
                onMark({ state: 'ended' })
              }}
            />
          </div>
        )}
        {inLongarm && !connected && showTerm && <div className="sessions-empty muted">detached (re-attaches when shown)</div>}
        {visible && !showTerm && <ConversationView item={s} onState={(state) => onMark({ state })} />}
      </div>
      {term && <SteerBox worker={s.worker} session={term.name} job={term.job} disabled={ended || s.state === 'ended'} />}
    </section>
  )
}
