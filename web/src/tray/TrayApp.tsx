import { useEffect, useState, type KeyboardEvent, type ReactNode } from 'react'
import { longarmApi, longarmdApi, trayApi, type Account, type TrayInfo } from '../api/local'
import type { HubLink, PoolView } from '../api/types'
import { ErrorBox, FirewallWarning, Toasts, useAction, usePoll } from '../components/common'
import { ConfirmHost } from '../components/confirm'
import { OverlayScroll } from '../components/OverlayScroll'
import { ClientJobs, Forwards, Settings, transportLabel } from './ClientTab'
import { PoolTab, SourceBar, useNow } from './PoolTab'
import { poolMachines } from '../lib/machines'
import { WorkerTab } from './WorkerTab'
import { AccountTab } from './AccountTab'
import { UpdateBanner } from './UpdateBanner'
import { HubSwitch } from './Hubs'
import { VersionChip } from './VersionInfo'
import { wailsMessage } from '../lib/wails'
import { ContextMenu, installAppBehaviour } from './appShell'
import { IconChip, IconClose, IconForward, IconLink, IconLinkBroken, IconPin, IconServers, IconSettings, IconTerminal, IconUser } from '../components/icons'
import { useTheme } from './theme'
import { Banner } from './ui'
import './tokens.css'
import './tray.css'

type Tab = 'pool' | 'jobs' | 'forwards' | 'worker' | 'settings' | 'account'

const TAB_ICON: Record<Tab, (p: { size?: number }) => ReactNode> = {
  pool: IconServers,
  jobs: IconTerminal,
  forwards: IconForward,
  worker: IconChip,
  settings: IconSettings,
  account: IconUser,
}

/**
 * longarm-tray's popup: tabs by installed
 * role. The pool view streams from longarm daemon (/local/longarm/v1/pool/watch).
 */
export function TrayApp() {
  const [info, setInfo] = useState<TrayInfo>()
  const [infoErr, setInfoErr] = useState<string>()
  const [tab, setTab] = useState<Tab>(() => (new URLSearchParams(location.search).get('tab') as Tab) || 'pool')
  // longarm ui open (internal/uipage): ?add=1 opens "Add a machine", ?job=ID
  // that job in My jobs - once, not on every visit of the tab
  const [startAdding, setStartAdding] = useState(() => new URLSearchParams(location.search).get('add') === '1')
  const [openJob, setOpenJob] = useState(() => new URLSearchParams(location.search).get('job') || undefined)
  const [pool, setPool] = useState<PoolView>()
  const [poolErr, setPoolErr] = useState<string>()
  const [reload, setReload] = useState(0)
  const [theme, setTheme] = useTheme()
  // an app, not a browser page: links to the system browser, no file drops
  useEffect(() => installAppBehaviour(), [])
  useEffect(() => {
    const load = () =>
      trayApi
        .info()
        .then((i) => {
          setInfo(i)
          setInfoErr(undefined)
        })
        .catch((e) => setInfoErr(String(e.message ?? e)))
    load()
    const t = setInterval(load, 5000)
    return () => clearInterval(t)
  }, [reload])
  const clientUp = !!info?.client.running
  const polling = new URLSearchParams(location.search).has('poll')
  useEffect(() => {
    setPool(undefined) // (another hub shown: none of its workers yet)
    if (!clientUp) {
      // the daemon stopped (Sign out, "Send jobs" removed): its workers are not shown any more
      setPool(undefined)
      setPoolErr(undefined)
      return
    }
    if (polling) {
      // ?poll=1: plain requests instead of a stream (headless screenshots)
      const load = () =>
        longarmApi
          .pool()
          .then((v) => {
            setPool(v)
            setPoolErr(undefined)
          })
          .catch((e) => setPoolErr(String(e.message ?? e)))
      load()
      const t = setInterval(load, 2000)
      return () => clearInterval(t)
    }
    const s = longarmApi.watchPool(
      (v) => {
        setPool(v)
        setPoolErr(undefined)
      },
      (e) => e && setPoolErr(e),
    )
    return () => s.close()
  }, [clientUp, info?.hub]) // another hub shown: its daemon's stream
  // a worker-only machine has no workers list: the title bar shows this
  // worker's own link to the hub instead (longarmd's status)
  const workerOnly = !!info && !info.roles.client && info.roles.worker
  const ws = usePoll(() => (workerOnly ? longarmdApi.status() : Promise.resolve(undefined)), workerOnly ? 5000 : 0, [workerOnly])
  const workerHub = workerOnly && !ws.error ? (ws.data?.hub ?? {}) : undefined
  const tabs: [Tab, string][] = []
  if (!info || info.roles.client) tabs.push(['pool', 'Workers'], ['jobs', 'My jobs'], ['forwards', 'Forwards'])
  if (info?.roles.worker) tabs.push(['worker', 'This worker'])
  // every machine: updates, appearance, diagnostics (the client's own cards hide without it)
  tabs.push(['settings', 'Settings'])
  if (info?.account) tabs.push(['account', 'Account'])
  // not signed in yet: the account tab (Sign in) first
  const needSignIn = !!info?.account?.needed
  const asked = new URLSearchParams(location.search).has('tab')
  const want = needSignIn && !asked && tab === 'pool' ? 'account' : tab
  const cur = tabs.some(([t]) => t === want) ? want : (tabs[0]?.[0] ?? 'pool')
  const now = useNow()
  // machines, not workers: a session worker and its admin worker count once
  const machines = poolMachines(pool?.workers ?? [], now)
  const online = machines.active.filter((m) => m.state === 'online').length
  // tabs as a roving tab stop: arrows, Home and End move between them
  const onTabKey = (e: KeyboardEvent<HTMLButtonElement>) => {
    const i = tabs.findIndex(([t]) => t === cur)
    const next = { ArrowRight: i + 1, ArrowDown: i + 1, ArrowLeft: i - 1, ArrowUp: i - 1, Home: 0, End: tabs.length - 1 }[e.key]
    if (next === undefined || !tabs.length) return
    e.preventDefault()
    const [t] = tabs[(next + tabs.length) % tabs.length]
    setTab(t)
    document.getElementById(`tab-${t}`)?.focus()
  }
  const curLabel = tabs.find(([t]) => t === cur)?.[1]
  // the tab bar scrolls sideways if the labels don't fit (wide fonts): keep the current tab in view
  useEffect(() => {
    document.getElementById(`tab-${cur}`)?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [cur])
  return (
    <Toasts>
      <ConfirmHost />
      <ContextMenu />
      <div className="tray">
        {/* fixed: the title bar, the tabs (a rail in a wide window) and the pool's source line; only .body scrolls */}
        <header className="tray-head" data-testid="tray-head">
          <TitleBar
            info={info}
            pool={pool}
            online={online}
            total={machines.active.length + machines.offline.length}
            workerHub={workerHub}
            onHubChange={() => setReload((n) => n + 1)}
          />
        </header>
        <nav className="tray-nav" aria-label="Sections">
          <div className="tabs" role="tablist">
            {tabs.map(([t, label]) => {
              const Icon = TAB_ICON[t]
              return (
                <button
                  key={t}
                  id={`tab-${t}`}
                  role="tab"
                  aria-selected={cur === t}
                  aria-controls="tray-panel"
                  tabIndex={cur === t ? 0 : -1}
                  className={`tab ${cur === t ? 'active' : ''}`}
                  onClick={() => setTab(t)}
                  onKeyDown={onTabKey}
                >
                  <Icon size={16} />
                  <span className="tab-label">{label}</span>
                </button>
              )
            })}
          </div>
        </nav>
        <main className="tray-main">
          {cur === 'pool' && pool && <SourceBar pool={pool} now={now} />}
          <OverlayScroll className="body" id="tray-panel" role="tabpanel" aria-labelledby={`tab-${cur}`}>
            <div className="page">
              <h1 className="page-title">{curLabel}</h1>
              <div className="banners">
                <ErrorBox error={infoErr} />
                <UpdateBanner />
                {needSignIn && cur !== 'account' && (
                  <Banner
                    tone="warn"
                    testId="signin-banner"
                    action={
                      <button className="primary" onClick={() => setTab('account')}>
                        Sign in
                      </button>
                    }
                  >
                    {signInNeedText(info?.account)}
                  </Banner>
                )}
                {info && info.roles.client && !info.client.running && cur !== 'worker' && cur !== 'account' && !needSignIn && <DaemonDown info={info} />}
                {cur !== 'worker' && <ClientFirewall pool={pool} info={info} />}
              </div>
              {cur === 'pool' && (
                <PoolTab
                  pool={pool}
                  error={poolErr}
                  info={info}
                  onNavigate={(t) => setTab(t as Tab)}
                  startAdding={startAdding}
                  onStartedAdding={() => setStartAdding(false)}
                />
              )}
              {cur === 'jobs' && clientUp && <ClientJobs openJob={openJob} onOpenedJob={() => setOpenJob(undefined)} />}
              {cur === 'forwards' && clientUp && <Forwards workers={(pool?.workers ?? []).map((w) => w.name)} />}
              {cur === 'settings' && <Settings client={!info || info.roles.client} clientUp={clientUp} theme={theme} onTheme={setTheme} />}
              {cur === 'worker' && info && <WorkerTab info={info} onNavigate={(t) => setTab(t as Tab)} />}
              {cur === 'account' && info && <AccountTab info={info} onChange={() => setReload((n) => n + 1)} />}
            </div>
          </OverlayScroll>
        </main>
      </div>
    </Toasts>
  )
}

/**
 * The daemon's firewall problem: a Block rule always (it defeats every
 * direct path), a missing allow rule once legs are relayed (as longarm pool).
 */
/** The sign-in banner: what waits for a sign-in ("Not signed in yet" only when nothing is). */
export function signInNeedText(acct?: Account): string {
  const n = acct?.need
  if (!acct?.signed_in || !n) return 'Not signed in yet.'
  if (acct.client_refused || acct.worker_refused) return 'The hub no longer accepts this machine: sign in again.'
  const parts = [n.client && 'this device', n.worker && 'the worker', n.admin_worker && 'the admin worker'].filter(Boolean) as string[]
  if (!parts.length) return 'Not signed in yet.'
  const list = parts.length > 1 ? parts.slice(0, -1).join(', ') + ' and ' + parts[parts.length - 1] : parts[0]
  return `${list[0].toUpperCase()}${list.slice(1)} ${parts.length > 1 ? 'wait' : 'waits'} for your sign-in.`
}

function ClientFirewall({ pool, info }: { pool?: PoolView; info?: TrayInfo }) {
  const fw = pool?.firewall
  const relayed = relayedWorkers(pool)
  if (!fw || fw.ok || (!(fw.blocking ?? []).length && !relayed.length)) return null
  return (
    <FirewallWarning
      fw={fw}
      relayed={relayed}
      installDir={info?.install_dir}
      onAllow={info?.firewall_fix ? () => trayApi.firewallAllow('client') : undefined}
    />
  )
}

/** Workers with a leg that is up over a relay ("wa (longnet relay-udp)"). */
function relayedWorkers(pool?: PoolView): string[] {
  const relayKinds = ['relay', 'derp', 'peer-relay']
  return (pool?.workers ?? []).flatMap((w) => {
    const legs = (w.link?.legs ?? []).filter((l) => l.up && relayKinds.includes(l.kind ?? '')).map((l) => l.label)
    return legs.length ? [`${w.name} (${legs.join(', ')})`] : []
  })
}

/**
 * A worker-only machine's title bar pill: this worker's own link to the hub
 * (no workers list to count without a client).
 */
function WorkerHubPill({ link }: { link: HubLink }) {
  const [cls, text, state] = !link.address
    ? ['', 'not signed in', 'none']
    : link.connected
      ? ['ok', 'connected', 'connected']
      : link.refused
        ? ['bad', 'refused', 'refused']
        : ['bad', 'unavailable', 'unavailable']
  const tip = [
    link.address ? `This worker's hub ${link.address}: ${text}` : 'This worker is not signed in to a hub',
    link.error && !link.connected ? link.error : '',
    link.refused ? 'The hub no longer accepts this worker: sign in again (Account tab)' : '',
    'Turn on "Send jobs" (Account tab) to see your other workers here',
  ]
    .filter(Boolean)
    .join('\n')
  return (
    <span className={`count-pill ${cls}`} title={tip} data-testid="worker-hub-pill" data-state={state}>
      <span className="count-dot" aria-hidden="true" />
      <span>this worker</span>
      {link.address && (
        <span className={`count-hub ${link.connected ? 'up' : 'down'}`}>
          · hub {link.connected ? <IconLink aria-label="connected" /> : <IconLinkBroken aria-label={text} />}
        </span>
      )}
    </span>
  )
}

function TitleBar({
  info,
  pool,
  online,
  total,
  workerHub,
  onHubChange,
}: {
  info?: TrayInfo
  pool?: PoolView
  online: number
  total: number
  /** a worker-only machine: its worker's hub link instead of the workers count */
  workerHub?: HubLink
  /** another hub shown (HubSwitch) */
  onHubChange?: () => void
}) {
  const [pinned, setPinned] = useState(false)
  useEffect(() => {
    if (info) setPinned(info.pinned)
  }, [info?.pinned]) // eslint-disable-line react-hooks/exhaustive-deps
  const allUp = total > 0 && online === total
  // the hub's state next to the count; where the live data comes from and
  // the transport policy in its tooltip (SourceBar shows a problem)
  const hub = pool?.hub
  const src = pool?.source ?? 'none'
  const tip = [
    `${online} of ${total} workers online`,
    hub?.address ? `Hub ${hub.address} ${hub.connected ? 'connected' : 'unavailable'}` : 'No hub',
    src === 'hub' ? 'Live data through the hub' : src === 'direct' ? 'Live data straight from the workers' : src === 'mixed' ? 'Live data through the hub and straight from workers' : 'No live data',
    pool?.transport ? `Connection to workers: ${transportLabel(pool.transport)} (Settings)` : '',
  ]
    .filter(Boolean)
    .join('\n') // one fact a line (TooltipHost keeps the breaks)
  return (
    <div
      className="titlebar"
      onMouseDown={(e) => {
        // drag the frameless popup by its title bar (Wails)
        if (e.button === 0 && !(e.target as HTMLElement).closest('button, select, .ver-pop')) wailsMessage('wails:drag')
      }}
    >
      <img className="brand-mark" src="/favicon.png" alt="" aria-hidden="true" />
      <span className="title">Longarm</span>
      <VersionChip info={info} pool={pool} />
      <HubSwitch info={info} onChange={onHubChange} />
      {workerHub ? (
        <WorkerHubPill link={workerHub} />
      ) : (
        <span className={`count-pill ${total === 0 ? '' : allUp ? 'ok' : online ? 'warn' : 'bad'}`} title={tip} data-testid="count-pill">
          <span className="count-dot" aria-hidden="true" />
          <span data-testid="online-count">
            {online}/{total} online
          </span>
          {hub?.address && (
            // a chain link to the hub: whole and green while connected, parted and red when not
            <span className={`count-hub ${hub.connected ? 'up' : 'down'}`} data-testid="count-hub" data-state={hub.connected ? 'connected' : 'unavailable'}>
              · hub {hub.connected ? <IconLink aria-label="connected" /> : <IconLinkBroken aria-label="unavailable" />}
            </span>
          )}
        </span>
      )}
      <span className="spacer" />
      <button
        className={`icon-btn ${pinned ? 'on' : ''}`}
        title={pinned ? 'stays open until closed (click: hide when another window is clicked)' : 'hides when another window is clicked (click: keep it open)'}
        aria-label="pin"
        aria-pressed={pinned}
        onClick={() => trayApi.pin(!pinned).then((r) => setPinned(r.pinned))}
      >
        <IconPin />
      </button>
      <button className="icon-btn" aria-label="close" title="close" onClick={() => trayApi.hide()}>
        <IconClose />
      </button>
    </div>
  )
}

function DaemonDown({ info }: { info: TrayInfo }) {
  const { run, busy } = useAction()
  return (
    <Banner
      tone="error"
      testId="daemon-down"
      action={
        <button disabled={busy} onClick={() => run(() => trayApi.startDaemon(), 'longarm daemon started')}>
          Start it
        </button>
      }
    >
      longarm daemon is not running{info.client.error ? ` (${info.client.error})` : ''}.
    </Banner>
  )
}
