import { Fragment, useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { localUpdateApi, longarmApi, trayApi, traySettingsApi } from '../api/local'
import type { FleetJob, Job } from '../api/types'
import { ask } from '../components/confirm'
import { ErrorBox, LoadMore, LogView, StatePill, useAction, usePoll } from '../components/common'
import { IconForward, IconTerminal } from '../components/icons'
import { fmtTime, isActive } from '../lib/format'
import { useJobPages } from '../lib/jobpages'
import { AgentSkill } from './AgentSkill'
import type { ThemePref } from './theme'
import { EmptyState, Section, Skeleton } from './ui'

/** How many pages openJob may load looking for its job (10 jobs each). */
const FIND_PAGES = 20

/**
 * My jobs: the jobs this computer started (longarm jobs --mine, what the
 * job notifications are about), with their output and kill. There is no
 * "everyone" switch: the hub shows a user only its own and team-shared jobs
 * (an administrator too: docs/security.md "What admins see"), so a wider
 * list would only add this user's jobs from other computers and other
 * people's shared ones; longarm jobs --all lists those.
 *
 * A page at a time: the newest 10 (kept current every 3 s while shown),
 * older ones by "Load older jobs" or scrolling to it. Rows are summaries;
 * a job's details (command, times, output) come when it is opened, right
 * under its row, so a long list never sends you to the bottom for them; a
 * second click closes.
 *
 * openJob (longarm ui open jobs --job ID): that job's details open once
 * the list has it (its id, or a unique start or end of it, or its name);
 * onOpenedJob says it did. Not loaded yet: older pages load until it turns
 * up (at most FIND_PAGES); not there either: a note says so, and it opens
 * if it turns up (a job just submitted).
 */
export function ClientJobs({ openJob, onOpenedJob }: { openJob?: string; onOpenedJob?: () => void } = {}) {
  // "": every worker; else the jobs that run on that one (the hub filters)
  const [only, setOnly] = useState('')
  const jobs = useJobPages((before) => longarmApi.jobs({ mine: true, summary: true, worker: only, before }), [only])
  const { refresh } = jobs
  useEffect(() => {
    const t = setInterval(() => !document.hidden && refresh(), 3000)
    return () => clearInterval(t)
  }, [refresh])
  const [open, setOpen] = useState<string>()
  const [missing, setMissing] = useState<string>()
  const searched = useRef(0)
  useEffect(() => {
    if (!openJob || !jobs.loaded || jobs.loading) return
    const j = findJob(jobs.list, openJob)
    if (j) {
      setOpen(`${j.worker}/${j.job.spec.id}`)
      setMissing(undefined)
      searched.current = 0
      onOpenedJob?.()
    } else if (jobs.next && searched.current < FIND_PAGES) {
      searched.current++
      jobs.more()
    } else {
      setMissing(openJob)
    }
  }, [openJob, jobs.list, jobs.loaded, jobs.loading]) // eslint-disable-line react-hooks/exhaustive-deps
  const { run, busy } = useAction()
  // the workers seen so far: a filtered list shows only its own
  const [seen, setSeen] = useState<string[]>([])
  useEffect(() => {
    setSeen((old) => {
      const all = [...new Set([...old, ...jobs.list.map((j) => j.worker)])].sort()
      return all.length === old.length ? old : all
    })
  }, [jobs.list])
  const workers = [...new Set([...seen, ...(only ? [only] : [])])].sort()
  const shown = jobs.list
  const data = jobs.loaded ? jobs.list : undefined
  return (
    <div>
      <div className="toolbar">
        <span className="muted small" data-testid="jobs-scope">
          Started from this computer
        </span>
        <span className="spacer" />
        {workers.length > 1 || only ? (
          <select className="sm" aria-label="worker" data-testid="jobs-worker" value={only} onChange={(e) => setOnly(e.target.value)}>
            <option value="">All workers</option>
            {workers.map((w) => (
              <option key={w} value={w}>
                {w}
              </option>
            ))}
          </select>
        ) : null}
      </div>
      <ErrorBox error={jobs.error} />
      {missing && (
        <p className="muted small" data-testid="job-missing">
          No job <span className="mono">{missing}</span> among this computer&apos;s jobs (yet).
        </p>
      )}
      <table className="grid list small" data-testid="my-jobs">
        <tbody>
          {shown.map((j) => {
            const key = `${j.worker}/${j.job.spec.id}`
            const name = j.job.spec.name || j.job.spec.id.slice(-8)
            const isOpen = open === key
            const toggle = () => setOpen(isOpen ? undefined : key)
            return (
              <Fragment key={key}>
                <tr
                  className={`clickable ${isOpen ? 'selected' : ''}`}
                  tabIndex={0}
                  aria-expanded={isOpen}
                  aria-label={`${name} on ${j.worker}: ${isOpen ? 'hide' : 'show'} its output`}
                  onClick={toggle}
                  onKeyDown={(e) => {
                    if ((e.key === 'Enter' || e.key === ' ') && e.target === e.currentTarget) {
                      e.preventDefault()
                      toggle()
                    }
                  }}
                >
                  <td className="mono strong">{name}</td>
                  <td className="muted">
                    {/* one line: a long name ends in "…", the whole one on hover */}
                    <span className="clip" title={j.worker}>
                      {j.worker}
                    </span>
                  </td>
                  <td className="nowrap">
                    <StatePill state={j.job.state} />
                    {/* a code only when it says something: "done" is 0 */ j.job.has_exit_code && (j.job.exit_code ?? 0) !== 0 ? <span className="mono muted"> exit {j.job.exit_code}</span> : ''}
                  </td>
                  <td className="muted nowrap hide-narrow">{fmtTime(j.job.created_at)}</td>
                  <td className="actions-cell">
                    {isActive(j.job.state) && (
                      <button
                        className="danger sm"
                        disabled={busy}
                        onClick={async (e) => {
                          e.stopPropagation()
                          if (!(await ask(killQuestion(j.job, j.worker), { ok: 'Kill', danger: true }))) return
                          run(() => longarmApi.kill(j.job.spec.id, j.worker), 'killed').then(jobs.refresh)
                        }}
                      >
                        Kill
                      </button>
                    )}
                  </td>
                </tr>
                {isOpen && <ClientJobDetail summary={j.job} worker={j.worker} />}
              </Fragment>
            )
          })}
          {data === undefined && !jobs.error && (
            <tr className="placeholder">
              <td colSpan={5}>
                <Skeleton lines={3} label="loading jobs…" />
              </td>
            </tr>
          )}
          {data !== undefined && data.length === 0 && only && (
            <tr className="placeholder">
              <td colSpan={5}>
                <EmptyState compact icon={<IconTerminal size={20} />} title={`No jobs on ${only}`} />
              </td>
            </tr>
          )}
          {data !== undefined && data.length === 0 && !only && (
            <tr className="placeholder">
              <td colSpan={5}>
                <EmptyState compact icon={<IconTerminal size={20} />} title="No jobs from this computer yet">
                  <span className="mono">longarm run &lt;worker&gt; -- &lt;command&gt;</span>
                </EmptyState>
              </td>
            </tr>
          )}
        </tbody>
      </table>
      {jobs.next && <LoadMore loading={jobs.loading} onLoad={jobs.more} label="Load older jobs" />}
    </div>
  )
}

/**
 * The job want names in jobs: the same id, else the only one whose id
 * starts or ends with want (case-insensitively; the tray shows the last 8
 * characters), else the first with that name.
 */
export function findJob(jobs: FleetJob[], want: string): FleetJob | undefined {
  const w = want.toLowerCase()
  const exact = jobs.find((j) => j.job.spec.id === want)
  if (exact) return exact
  const partial = jobs.filter((j) => {
    const id = j.job.spec.id.toLowerCase()
    return id.startsWith(w) || id.endsWith(w)
  })
  if (partial.length === 1) return partial[0]
  return jobs.find((j) => j.job.spec.name === want)
}

/** "Kill job build (alice) on box?": what a kill confirmation names. */
export function killQuestion(job: Job, worker?: string): string {
  const name = job.spec.name || job.spec.id.slice(-8)
  const owner = job.spec.owner || job.spec.submitted_by
  return `Kill job ${name}${owner ? ` (${owner})` : ''}${worker ? ` on ${worker}` : ''}? It stops at once; its output so far is kept.`
}

/**
 * A job's details as a row right under the job's own row (My jobs, Jobs on
 * this worker): the command, where and when, the reason, then its output
 * (children). It scrolls into view when it opens.
 */
export function JobDetailRow({ job, worker, colSpan, children }: { job: Job; worker?: string; colSpan: number; children: ReactNode }) {
  const ref = useRef<HTMLTableRowElement>(null)
  useEffect(() => {
    ref.current?.scrollIntoView?.({ block: 'nearest' })
  }, [])
  const owner = job.spec.owner || job.spec.submitted_by
  return (
    <tr className="row-detail" ref={ref} data-testid="job-detail">
      <td colSpan={colSpan}>
        <dl className="facts small">
          <dt>command</dt>
          <dd className="mono">{(job.spec.argv ?? []).join(' ') || '—'}</dd>
          {worker && (
            <>
              <dt>worker</dt>
              <dd>{worker}</dd>
            </>
          )}
          {owner && (
            <>
              <dt>owner</dt>
              <dd>{owner}</dd>
            </>
          )}
          <dt>started</dt>
          <dd>
            {fmtTime(job.created_at)}
            {job.ended_at ? ` · ended ${fmtTime(job.ended_at)}` : ''}
          </dd>
          {job.reason && (
            <>
              <dt>reason</dt>
              <dd>{job.reason}</dd>
            </>
          )}
          <dt>id</dt>
          <dd className="mono">{job.spec.id}</dd>
        </dl>
        {children}
      </td>
    </tr>
  )
}

/**
 * An open job of My jobs: the list has its summary, the details (command,
 * owner) come from GET /v1/jobs/{id}, polled while it is open; the summary
 * shows until they arrive (or when an older daemon has no such route).
 */
function ClientJobDetail({ summary, worker }: { summary: Job; worker: string }) {
  const full = usePoll(() => longarmApi.job(summary.spec.id, worker), 3000, [summary.spec.id, worker])
  return (
    <JobDetailRow colSpan={5} job={full.data?.job ?? summary} worker={worker}>
      <ClientJobLogs id={summary.spec.id} worker={worker} />
    </JobDetailRow>
  )
}

function ClientJobLogs({ id, worker }: { id: string; worker: string }) {
  const openStream = useCallback(
    (onChunk: Parameters<typeof longarmApi.logs>[2], onDone: Parameters<typeof longarmApi.logs>[3]) => longarmApi.logs(id, worker, onChunk, onDone),
    [id, worker],
  )
  return <LogView open={openStream} />
}

/** Port forwards hosted by longarm daemon (longarm forward --bg / --list / --stop). */
export function Forwards({ workers }: { workers: string[] }) {
  const fw = usePoll(longarmApi.forwards, 3000)
  const { run, busy } = useAction()
  const [worker, setWorker] = useState('')
  const [target, setTarget] = useState('')
  return (
    <div>
      <form
        className="forward-form"
        onSubmit={async (e) => {
          e.preventDefault()
          const r = await run(() => longarmApi.startForward(worker || workers[0], target), (f) => `forwarding ${f.local_addr}`)
          if (r) {
            setTarget('')
            fw.reload()
          }
        }}
      >
        <select aria-label="forward worker" value={worker || workers[0] || ''} onChange={(e) => setWorker(e.target.value)}>
          {workers.map((w) => (
            <option key={w}>{w}</option>
          ))}
        </select>
        <input aria-label="target port" placeholder="Port, e.g. 3000" value={target} onChange={(e) => setTarget(e.target.value)} />
        <button className="primary" disabled={busy || !target || !workers.length}>
          Forward
        </button>
      </form>
      <ErrorBox error={fw.error} />
      <table className="grid list small" data-testid="forwards">
        <tbody>
          {(fw.data ?? []).map((f) => (
            <tr key={f.local_addr}>
              <td className="dot-cell">
                <span className="dot" style={{ background: f.error ? 'var(--red)' : 'var(--green)' }} />
              </td>
              <td>
                <div className="fw-addr">
                  <button className="link mono" title="open in the browser" onClick={() => trayApi.open(f.url ?? '')}>
                    {f.local_addr}
                  </button>
                  <span className="fw-target">
                    → {f.worker}:{f.target}
                  </span>
                </div>
              </td>
              <td className="muted nowrap">{f.connections ?? 0} conns</td>
              <td>
                {f.error && (
                  <span className="pill bad" title={f.error}>
                    {f.error}
                  </span>
                )}
              </td>
              <td className="actions-cell">
                <button className="sm" disabled={busy} onClick={() => run(() => longarmApi.stopForward(f.local_addr ?? ''), 'stopped').then(fw.reload)}>
                  Stop
                </button>
              </td>
            </tr>
          ))}
          {fw.data === undefined && !fw.error && (
            <tr className="placeholder">
              <td colSpan={5}>
                <Skeleton lines={2} label="loading forwards…" />
              </td>
            </tr>
          )}
          {fw.data !== undefined && fw.data.length === 0 && (
            <tr className="placeholder">
              <td colSpan={5}>
                <EmptyState compact icon={<IconForward size={20} />} title="No forwards">
                  A worker&apos;s port on this computer: pick a worker and a port above, or <span className="mono">longarm forward</span>.
                </EmptyState>
              </td>
            </tr>
          )}
        </tbody>
      </table>
    </div>
  )
}

const POLICIES: [string, string][] = [
  ['race', 'Automatic (recommended): try every way at once, keep the first that connects'],
  ['tailscale', 'Prefer Tailscale'],
  ['longnet', "Prefer Longarm's network: direct when possible, else through the hub's relay"],
  ['tcp', 'Prefer a plain TCP connection'],
]

/** A transport policy in a few words ("automatic"): the title bar's tooltip, the source row. */
export function transportLabel(t?: string): string {
  return { race: 'automatic', tailscale: 'Tailscale first', longnet: "Longarm's network first", tcp: 'plain TCP first' }[t ?? ''] ?? t ?? ''
}

/**
 * Settings: appearance, transport policy (longarm transport), notifications, updates, the agent skill, diagnostics (logs, telemetry).
 * client: this computer sends jobs (without: no notifications, agent skill or transport - a worker-only machine).
 */
export function Settings({
  client = true,
  clientUp = true,
  theme,
  onTheme,
}: {
  client?: boolean
  clientUp?: boolean
  theme?: ThemePref
  onTheme?: (t: ThemePref) => Promise<void>
}) {
  return (
    // what people change most first; the technical ones (transport, diagnostics) last
    <div className="settings">
      <AutoUpdate />
      {client && <TraySettingsView part="notifications" />}
      {client && <AgentSkill />}
      {theme && onTheme && <Appearance theme={theme} onTheme={onTheme} />}
      {client && clientUp && <TransportPolicy />}
      <TraySettingsView part="diagnostics" />
      <Licenses />
    </div>
  )
}

/** Longarm's license and the licenses of what it includes (internal/notices), loaded when first opened. */
export function Licenses() {
  const [text, setText] = useState<string>()
  const [error, setError] = useState<string>()
  const asked = useRef(false)
  return (
    <Section card title="Licenses" testId="licenses">
      <p className="muted small">Longarm is open source under the MIT License. It includes open-source software under the licenses listed here.</p>
      <details
        onToggle={(e) => {
          if (!(e.target as HTMLDetailsElement).open || asked.current) return
          asked.current = true
          trayApi.licenses().then(
            (t) => setText(String(t)),
            (err) => setError(err instanceof Error ? err.message : String(err)),
          )
        }}
      >
        <summary>Show the licenses</summary>
        {error ? (
          <ErrorBox error={error} />
        ) : (
          <pre className="licenses-text" data-testid="licenses-text">
            {text ?? 'loading…'}
          </pre>
        )}
      </details>
    </Section>
  )
}

/** Release channels, most tested first (docs/ci-cd.md "Release channels"). */
export const CHANNELS: [string, string, string][] = [
  ['stable', 'Stable', 'Releases only'],
  ['preview', 'Preview', 'Release candidates too, before everybody gets them'],
  ['dev', 'Dev', 'Every change merged to main: the newest, least tested'],
]

/**
 * Updates of this machine (the Longarm Update service of a Windows MSI
 * install; absent elsewhere): the release channel it follows (stable by
 * default) and automatic updates (off by default), both changed by the
 * machine's owner or an administrator only - never by the hub.
 */
export function AutoUpdate() {
  const st = usePoll(localUpdateApi.status, 0)
  const { run, busy } = useAction()
  const u = st.data
  if (!u?.service) return null
  const newer = u.available && u.available !== u.installed ? ` · ${u.available} available` : ''
  const channel = u.channel || 'stable'
  const owner = u.can_set_auto ? '' : " (only this machine's owner or an administrator can change this)"
  return (
    <Section card title="Updates" testId="auto-update">
      <div className="field-inline">
        <div className="field-help">
          Longarm {u.installed ?? '…'}
          {newer}
        </div>
        {newer && (
          // the newer release of this channel, now (the service installs it; running jobs keep running)
          <button
            className="primary sm"
            data-testid="update-now"
            disabled={busy || !u.can_set_auto}
            onClick={() => run(() => trayApi.installUpdate(u.available!), `installing Longarm ${u.available}`).then(() => st.reload())}
          >
            Update now
          </button>
        )}
      </div>
      <div className="field-inline">
        <div>
          <div className="field-label" id="channel-label">
            Release channel
          </div>
          <div className="field-help" data-testid="channel-help">
            {CHANNELS.find(([c]) => c === channel)?.[2] ?? channel}
            {owner}. Moving to a more tested channel takes effect with its next release.
          </div>
        </div>
        <div className="segmented" role="radiogroup" aria-labelledby="channel-label">
          {CHANNELS.map(([c, label]) => (
            <label key={c} className={channel === c ? 'is-active' : ''}>
              <input
                type="radio"
                name="channel"
                className="sr-only"
                value={c}
                checked={channel === c}
                disabled={busy || !u.can_set_auto}
                onChange={() => run(() => localUpdateApi.setChannel(c), `release channel: ${label}`).then((r) => r && st.setData(r))}
              />
              {label}
            </label>
          ))}
        </div>
      </div>
      <label className="switch-row">
        <input
          type="checkbox"
          className="switch"
          aria-label="automatic updates"
          checked={!!u.auto}
          disabled={busy || !u.can_set_auto}
          onChange={(e) =>
            run(() => localUpdateApi.setAuto(e.target.checked), e.target.checked ? 'automatic updates on' : 'automatic updates off').then(
              (r) => r && st.setData(r),
            )
          }
        />
        <span>
          <span className="field-label">Install new releases automatically</span>
          <span className="field-help">
            Every {u.auto_interval_hours ?? 6} h, once no job started for 5 minutes, from the {channel} channel
            {owner}
          </span>
        </span>
      </label>
      {u.last && (
        <p className="field-help" data-testid="last-update">
          Last update: {u.last.from} → {u.last.to}: {u.last.ok ? 'installed' : `failed (${u.last.error ?? ''})`}
        </p>
      )}
    </Section>
  )
}

const THEMES: [ThemePref, string][] = [
  ['system', 'System'],
  ['light', 'Light'],
  ['dark', 'Dark'],
]

/** System / Light / Dark: a segmented choice (radio buttons: the arrow keys move it). */
function Appearance({ theme, onTheme }: { theme: ThemePref; onTheme: (t: ThemePref) => Promise<void> }) {
  const { run } = useAction()
  return (
    <Section card title="Appearance" testId="appearance">
      <div className="field-inline">
        <div>
          <div className="field-label" id="theme-label">
            Theme
          </div>
          <div className="field-help">System follows Windows&apos; light or dark app mode.</div>
        </div>
        <div className="segmented" role="radiogroup" aria-labelledby="theme-label">
          {THEMES.map(([t, label]) => (
            <label key={t} className={theme === t ? 'is-active' : ''}>
              <input type="radio" name="theme" className="sr-only" value={t} checked={theme === t} onChange={() => run(() => onTheme(t))} />
              {label}
            </label>
          ))}
        </div>
      </div>
    </Section>
  )
}

function TransportPolicy() {
  const s = usePoll(longarmApi.settings, 0)
  const { run, busy } = useAction()
  const [choice, setChoice] = useState<string>()
  const current = choice ?? s.data?.transport ?? 'race'
  return (
    <Section card title="Connection to workers" testId="transport">
      <div className="field-help">How this computer reaches your workers. Automatic suits almost everyone.</div>
      <div className="radio-list">
        {POLICIES.map(([b, label]) => (
          <label key={b} className={`radio-row ${current === b ? 'is-checked' : ''}`}>
            <input
              type="radio"
              name="transport"
              value={b}
              checked={current === b}
              disabled={busy}
              onChange={() => {
                setChoice(b) // optimistic; the daemon's answer follows
                run(() => longarmApi.setTransport(b), `transport ${b}`).then((r) => setChoice(r?.transport ?? s.data?.transport))
              }}
            />
            <span className="radio-label">{label}</span>
          </label>
        ))}
      </div>
      <p className="muted small">
        Same as <span className="mono">longarm transport {current}</span>
      </p>
    </Section>
  )
}

/** The tray's own settings, one card: notifications (near the top) or diagnostics (near the end). */
function TraySettingsView({ part }: { part: 'notifications' | 'diagnostics' }) {
  const st = usePoll(traySettingsApi.get, 0)
  const { run, busy } = useAction()
  const s = st.data
  const set = (v: Parameters<typeof traySettingsApi.set>[0], ok: string) => run(() => traySettingsApi.set(v), ok).then((r) => r && st.setData(r))
  return (
    <>
      {part === 'notifications' && (
      <Section card title="Notifications" testId="notifications">
        <ErrorBox error={st.error} />
        <label className="switch-row">
          <input
            type="checkbox"
            className="switch"
            aria-label="notify about my workers"
            checked={!!s && !s.mute_workers}
            disabled={!s || busy}
            onChange={(e) => set({ mute_workers: !e.target.checked }, e.target.checked ? 'worker notifications on' : 'worker notifications off')}
          />
          <span>
            <span className="field-label">My workers</span>
            <span className="field-help">Offline / back online, memory low, link relayed</span>
          </span>
        </label>
        <label className="switch-row">
          <input
            type="checkbox"
            className="switch"
            aria-label="notify about my jobs"
            checked={!!s && !s.mute_jobs}
            disabled={!s || busy}
            onChange={(e) => set({ mute_jobs: !e.target.checked }, e.target.checked ? 'job notifications on' : 'job notifications off')}
          />
          <span>
            <span className="field-label">My jobs</span>
            <span className="field-help">Done, failed, killed, lost</span>
          </span>
        </label>
        <p className="muted small">Only your own workers and the jobs you started notify; other people&apos;s machines never do.</p>
      </Section>
      )}
      {/* versions: the Updates card and the title bar; the hub and this device: the Account tab */}
      {part === 'diagnostics' && (
      <Section card title="Diagnostics" testId="this-client">
        <label className="switch-row">
          <input
            type="checkbox"
            className="switch"
            aria-label="telemetry"
            checked={!!s && !s.telemetry_disabled && !s.telemetry_env_off}
            disabled={!s || busy || !!s?.telemetry_env_off}
            onChange={(e) => set({ telemetry_disabled: !e.target.checked }, e.target.checked ? 'telemetry on' : 'telemetry off (queue dropped)')}
          />
          <span>
            <span className="field-label">Send anonymous telemetry</span>
            <span className="field-help">
              Errors, timings; no names, commands or output{s?.telemetry_env_off ? ' - off: LONGARM_TELEMETRY=0' : ''}
            </span>
          </span>
        </label>
        <div className="button-row">
          {s?.client_logs && (
            <button disabled={busy} onClick={() => run(() => traySettingsApi.openFolder('client-logs'))}>
              Open logs folder
            </button>
          )}
          <button
            disabled={busy}
            title="longarm diag: logs, versions, configuration and a connectivity probe, with names and secrets removed; nothing is uploaded"
            onClick={() => run(() => traySettingsApi.collectDiag(), (r) => `diagnostics saved: ${r.zip}`)}
          >
            {busy ? 'Working…' : 'Collect diagnostics'}
          </button>
        </div>
      </Section>
      )}
    </>
  )
}
