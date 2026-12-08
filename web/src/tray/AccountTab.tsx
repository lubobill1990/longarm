import { useEffect, useState } from 'react'
import {
  longarmApi,
  trayApi,
  type Account,
  type AccountRoles,
  type AdminStatus,
  type RolesState,
  type SignInConfirm,
  type SignInHeld,
  type SignInState,
  type SignInTargets,
  type TrayInfo,
} from '../api/local'
import { ask } from '../components/confirm'
import { ErrorBox, useAction } from '../components/common'
import { IconExternal, IconFeedback, IconUser } from '../components/icons'
import { feedbackURL } from '../lib/feedback'
import { Banner } from './ui'
import { HubsCard, RemoveHub } from './Hubs'

/**
 * longarm-tray's account tab: "Sign in" (one code, one
 * approval for this device, the worker and the admin worker; it starts by
 * itself after an install), then who is signed in, the worker's state,
 * what this computer does (send jobs / run jobs / admin commands, changed
 * with one administrator prompt and one approval), Sign out, Open panel.
 */
export function AccountTab({ info, onChange }: { info: TrayInfo; onChange?: () => void }) {
  const acct = info.account
  const [st, setSt] = useState<SignInState>()
  const [err, setErr] = useState<string>()
  const running = st?.state === 'running'
  useEffect(() => {
    let stop = false
    const load = () =>
      trayApi
        .signinState()
        .then((s) => {
          if (stop) return
          setSt((prev) => {
            if (prev?.state === 'running' && s.state !== 'running') onChange?.()
            return s
          })
          setErr(undefined)
        })
        .catch((e) => !stop && setErr(String(e.message ?? e)))
    load()
    const t = setInterval(load, running ? 1000 : 3000)
    return () => {
      stop = true
      clearInterval(t)
    }
  }, [running]) // eslint-disable-line react-hooks/exhaustive-deps
  // the result banners' ×: forgotten by the tray too (else the next poll brings it back)
  const dismiss = () => trayApi.signinDismiss().then(setSt, (e) => setErr(String(e.message ?? e)))
  if (!acct) return <div className="muted">This longarm-tray has no sign-in (update it).</div>
  return (
    <div data-testid="account-tab">
      <ErrorBox error={err} />
      {running && st ? (
        <SignInProgress st={st} />
      ) : (
        <>
          {st?.state === 'done' && st.result && acct.signed_in && (
            <Banner tone="ok" onClose={dismiss}>
              <span data-testid="signin-done">{st.result.summary}</span>
            </Banner>
          )}
          {(st?.state === 'error' || st?.state === 'canceled') && (
            <Banner tone={st.state === 'canceled' ? 'info' : 'error'} onClose={dismiss}>
              <span data-testid="signin-error">{st.state === 'canceled' ? 'Sign-in canceled.' : `Sign-in failed: ${st.error ?? ''}`}</span>
            </Banner>
          )}
          {st?.state === 'confirm' && st.confirm ? (
            <ConfirmReplaceCard cf={st.confirm} onDone={setSt} />
          ) : acct.needed ? (
            <SignInCard acct={acct} onStarted={setSt} />
          ) : (
            <>
              <AccountCard acct={acct} info={info} onChange={onChange} onStarted={setSt} />
              {/* a build with one hub (multi_hub false): no hub list, nothing to add */}
              {info.hub && info.multi_hub !== false && (
                <HubsCard
                  info={info}
                  onChange={onChange}
                  onStarted={(s) => {
                    setSt(s)
                    onChange?.()
                  }}
                />
              )}
            </>
          )}
          {/* a hub not signed in to (yet): it can go from here; signed in, the Hubs card has Remove */}
          {acct.needed && info.hub && info.hub !== 'default' && <RemoveHub hub={info.hub} onChange={onChange} />}
        </>
      )}
      {acct.roles && <RolesCard acct={acct} info={info} cur={acct.roles} busy={running} onChange={onChange} />}
    </div>
  )
}

export function targetText(t: SignInTargets) {
  const parts: string[] = []
  if (t.client) parts.push('this device (acts as you)')
  if (t.worker) parts.push('your worker on this machine')
  if (t.admin_worker) parts.push('the admin worker (runs as SYSTEM)')
  return parts.join(', ')
}

/** "Mon 2 Nov, 14:05" */
export function when(iso?: string) {
  if (!iso) return ''
  const d = new Date(iso)
  return d.toLocaleString(undefined, { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
}

function SignInCard({ acct, onStarted }: { acct: Account; onStarted: (s: SignInState) => void }) {
  const { run, busy } = useAction()
  const [hub, setHub] = useState('')
  const [labels, setLabels] = useState('')
  const [more, setMore] = useState(false)
  const needHub = !acct.hub
  // what is not signed in (a valid device or worker is left as it is); another hub: everything
  const onlyNeeded = !hub && acct.needed && !!acct.need
  const what = onlyNeeded && acct.need ? acct.need : acct.targets
  const refused = [acct.client_refused && 'this device', acct.worker_refused && 'your worker here'].filter(Boolean).join(' and ')
  return (
    <section className="wcard signin-card" data-testid="signin-card">
      <div className="signin-hero">
        <h2 className="card-title">{acct.expired || refused ? 'Sign in again' : 'Sign in'}</h2>
      </div>
      {acct.expired && !refused && (
        <Banner tone="warn">
          <span data-testid="signin-expired">Your sign-in expired on {when(acct.expires)}: sign in again.</span>
        </Banner>
      )}
      {refused && (
        <Banner tone="warn">
          <span data-testid="signin-refused">The hub no longer accepts {refused} (removed, or its certificate revoked): sign in again.</span>
        </Banner>
      )}
      <p className="lead">
        One code and one approval in your browser sign in {targetText(what)}
        {acct.hub ? (
          <>
            {' '}
            at <span className="mono">{acct.hub}</span>
          </>
        ) : null}
        .
      </p>
      {(needHub || more) && (
        <div className="form-grid">
          <label>hub</label>
          <input aria-label="hub address" placeholder={acct.hub || 'longarm.example.com'} value={hub} onChange={(e) => setHub(e.target.value)} />
          {acct.targets.worker && (
            <>
              <label>worker labels</label>
              <input aria-label="worker labels" placeholder="pool=devbox (optional)" value={labels} onChange={(e) => setLabels(e.target.value)} />
            </>
          )}
        </div>
      )}
      <p className="button-row">
        <button
          className="primary lg"
          data-testid="signin-start"
          disabled={busy || (needHub && !hub)}
          onClick={async () => {
            const r = await run(() => trayApi.signinStart(hub, labels, false, onlyNeeded))
            if (r) onStarted(r)
          }}
        >
          Sign in
        </button>
        {!needHub && !more && (
          <button className="link" onClick={() => setMore(true)}>
            Another hub, labels…
          </button>
        )}
      </p>
      {acct.run_mode === 'session' && acct.targets.worker && (
        <p className="muted small">
          The worker runs as you while you are logged on (also with the remote desktop disconnected); it stops at logoff or reboot until you log on
          again.
        </p>
      )}
    </section>
  )
}

/** "admin/alice-pc (user alice)" */
export function heldText(h: SignInHeld) {
  let s = `${h.kind === 'worker' ? 'worker' : 'device'} ${h.identity}`
  if (h.user && !h.identity.endsWith('/' + h.user)) s += h.kind === 'worker' ? ` (owner ${h.user})` : ` (user ${h.user})`
  if (!h.same_hub && h.hub) s += ` at ${h.hub}`
  if (h.expired) s += ', expired'
  return s
}

/**
 * This machine is signed in already (a join code, another account, another
 * hub): say what signing in changes, never replace it silently.
 */
function ConfirmReplaceCard({ cf, onDone }: { cf: SignInConfirm; onDone: (s: SignInState) => void }) {
  const { run, busy } = useAction()
  const same = cf.current.filter((h) => h.same_hub)
  const other = cf.current.filter((h) => !h.same_hub)
  return (
    <section className="wcard signin-card" data-testid="signin-confirm">
      <div className="signin-hero">
        <h2 className="card-title">{cf.other_hub ? 'Signed in to another hub' : 'Signed in already'}</h2>
      </div>
      <p className="lead">This machine is signed in as:</p>
      <ul className="small" data-testid="signin-confirm-current">
        {cf.current.map((h, i) => (
          <li key={i} className="mono">
            {heldText(h)}
          </li>
        ))}
      </ul>
      <p className="small">
        Signing in at <span className="mono">{cf.hub}</span> with your account makes this machine yours as that account: the device acts as you and
        the worker becomes yours.
      </p>
      {same.length > 0 && (
        <p className="small">
          What is listed above is removed from the hub when you approve (this machine proves it holds those certificates). A worker keeps its
          name; its sharing stays only if you approve as its owner. A worker or device of another account is <b>not</b> moved to you: it is
          removed, and nothing of it (sharing, jobs, admin rights) becomes yours. The approval page shows this again.
        </p>
      )}
      {other.length > 0 && (
        <p className="small" data-testid="signin-confirm-other-hub">
          The enrollment at another hub is replaced on this machine only: it stays listed at that hub until someone removes it there.
        </p>
      )}
      {cf.admin_worker_stays && (
        <p className="small muted" data-testid="signin-confirm-admin">
          The admin worker stays as it is (its owner keeps it). To make it this account&apos;s, disable it below and turn &quot;Admin
          commands&quot; on again.
        </p>
      )}
      <p className="button-row">
        <button
          className="primary"
          data-testid="signin-replace"
          disabled={busy}
          onClick={async () => {
            const r = await run(() => trayApi.signinStart(cf.request.hub ?? '', cf.request.labels ?? '', true))
            if (r) onDone(r)
          }}
        >
          {cf.other_hub ? `Switch to ${cf.hub} and sign in` : 'Replace and sign in'}
        </button>
        <button
          disabled={busy}
          onClick={async () => {
            await run(() => trayApi.signinCancel())
            onDone({ state: 'idle', targets: { client: false, worker: false, admin_worker: false } })
          }}
        >
          Keep as it is
        </button>
      </p>
    </section>
  )
}

/**
 * The running sign-in: the code large (also on the clipboard: the tray
 * copies it), Copy, the /link page. The popup stays open meanwhile.
 */
function SignInProgress({ st }: { st: SignInState }) {
  const { run, busy } = useAction()
  const [copied, setCopied] = useState(false)
  const c = st.code
  return (
    <section className="wcard signin-card" data-testid="signin-progress">
      <div className="signin-hero">
        <h2 className="card-title">Sign in</h2>
      </div>
      {c ? (
        <>
          <p className="lead">
            Your browser opened{' '}
            <a
              href={c.url}
              onClick={(e) => {
                e.preventDefault()
                trayApi.open(c.url)
              }}
            >
              {c.url}
            </a>
            . Sign in there (Microsoft, Google, Apple or GitHub account) and enter this code:
          </p>
          <div className="signin-codebox">
            <div className="signin-code mono" data-testid="signin-code">
              {c.code}
            </div>
          </div>
          <p className="button-row">
            <button
              className="primary"
              data-testid="signin-copy"
              onClick={() =>
                copyText(c.code).then(
                  () => setCopied(true),
                  () => setCopied(false),
                )
              }
            >
              {copied ? 'Copied' : 'Copy code'}
            </button>
            <button onClick={() => trayApi.open(c.url)}>Open the page again</button>
          </p>
          <p className="muted small">
            The code is also on your clipboard. Check that the page names this machine ({c.host}) and what it signs in: {targetText(st.targets)}
            {c.admin_worker ? '. The admin worker runs commands as SYSTEM' : ''}. The code expires at {new Date(c.expires).toLocaleTimeString()}. This
            window stays open until you are signed in.
          </p>
        </>
      ) : (
        <p className="muted small">
          <span className="spinner" aria-hidden="true" /> Contacting the hub {st.hub}…
        </p>
      )}
      <ol className="steps small" data-testid="signin-steps">
        {(st.steps ?? []).slice(-5).map((s, i, a) => (
          <li key={i} className={i === a.length - 1 ? 'current' : 'done'}>
            {s}
          </li>
        ))}
      </ol>
      <div className="button-row end">
        <button className="danger" disabled={busy} onClick={() => run(() => trayApi.signinCancel())}>
          Cancel
        </button>
      </div>
    </section>
  )
}

/** Copies text: the clipboard API, else a selected textarea (older WebViews). */
export async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    return
  } catch {
    const ta = document.createElement('textarea')
    ta.value = text
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    ta.remove()
    if (!ok) throw new Error('copy failed')
  }
}

function AccountCard({
  acct,
  info,
  onChange,
  onStarted,
}: {
  acct: Account
  info: TrayInfo
  onChange?: () => void
  onStarted?: (s: SignInState) => void
}) {
  const { run, busy } = useAction()
  // the signed-in hub's links (its /healthz, via the update check)
  const [links, setLinks] = useState<{ feedback?: string; repo?: string }>({})
  // this computer as a device of the hub ("user/alice-laptop": its role and name)
  const [device, setDevice] = useState<string>()
  useEffect(() => {
    // another account (Switch account) or a new certificate: not the old device's name
    setDevice(undefined)
    if (!acct.signed_in || !info.client.running) return
    longarmApi.status().then(
      (s) => setDevice(s.identity),
      () => {},
    )
  }, [acct.signed_in, acct.hub, acct.user, acct.expires, info.client.running])
  useEffect(() => {
    trayApi.update().then(
      (u) => setLinks({ feedback: u.feedback_url, repo: u.repo_url }),
      () => {},
    )
  }, [acct.hub])
  return (
    <section className="wcard" data-testid="account-card">
      <div className="account-head">
        <span className="avatar" aria-hidden="true">
          {acct.user ? acct.user.slice(0, 1).toUpperCase() : <IconUser />}
        </span>
        <div className="account-who">
          <div className="name">{acct.signed_in ? `Signed in${acct.user ? ` as ${acct.user}` : ''}` : 'Not signed in'}</div>
          {acct.hub && (
            // one line: a long address ends in "…" (the whole one on hover); the icon opens the hub's home page
            <div className="hub-line small muted" data-testid="account-hub">
              <span>hub</span>
              <span className="mono hub-addr" title={acct.hub}>
                {acct.hub}
              </span>
              {info.hub_url && (
                <button className="icon-btn hub-open" aria-label="open the hub" title="open the hub's home page" onClick={() => trayApi.openPanel('/')}>
                  <IconExternal />
                </button>
              )}
            </div>
          )}
        </div>
        <span className={`pill ${acct.signed_in ? 'ok' : 'warn'}`}>{acct.signed_in ? 'signed in' : 'signed out'}</span>
        {feedbackURL(links.feedback, links.repo) && (
          <button
            className="icon-btn"
            data-testid="account-feedback"
            aria-label="feedback"
            title="Feedback and bug reports"
            onClick={() => trayApi.open(feedbackURL(links.feedback, links.repo)).catch(() => {})}
          >
            <IconFeedback />
          </button>
        )}
      </div>
      {acct.signed_in && device && (
        <div className="small muted" data-testid="account-device">
          This device: <span className="mono">{device}</span>
        </div>
      )}
      {acct.signed_in && acct.expires && <div className="small muted">Sign-in valid until {when(acct.expires)} (renews by itself)</div>}
      <p className="button-row">
        {acct.signed_in && acct.hub && (
          // signed in already: signing in again is switching to another account
          <button
            data-testid="signin-again"
            disabled={busy}
            title="Sign in again as another account (Microsoft, Google, Apple or GitHub): this machine becomes that account's"
            onClick={async () => {
              const r = await run(() => trayApi.signinStart())
              if (r) onStarted?.(r)
            }}
          >
            Switch account…
          </button>
        )}
        {acct.signed_in && (
          <button
            className="danger"
            disabled={busy}
            onClick={async () => {
              const q = 'Sign out? This device and your worker here leave the hub (running jobs keep running). The admin worker stays.'
              if (!(await ask(q, { ok: 'Sign out', danger: true }))) return
              run(() => trayApi.signout(), 'signed out').then(() => onChange?.())
            }}
          >
            Sign out
          </button>
        )}
      </p>
    </section>
  )
}

/** What the change does, in words (shown before the administrator prompt). */
export function rolesChangeText(cur: AccountRoles, want: AccountRoles) {
  const parts: string[] = []
  if (want.client && !cur.client) parts.push('add the client (send jobs)')
  if (!want.client && cur.client) parts.push('remove the client: this device leaves the hub')
  if (want.worker && !cur.worker) parts.push('add your worker (runs jobs as you, starts at your logon)')
  if (!want.worker && cur.worker) parts.push('remove the worker: it leaves the hub, running jobs end')
  if (want.admin_worker && !cur.admin_worker) parts.push('add the admin worker (administrator commands as SYSTEM, only you)')
  if (!want.admin_worker && cur.admin_worker) parts.push('remove the admin worker')
  return parts
}

/**
 * "This computer: [x] send jobs [x] run jobs [ ] admin commands": a change
 * takes one administrator prompt (it changes what the installer recorded,
 * so uninstall and upgrades keep up), then one approval signs the added
 * roles in.
 */
function RolesCard({ acct, info, cur, busy, onChange }: { acct: Account; info: TrayInfo; cur: AccountRoles; busy: boolean; onChange?: () => void }) {
  const [want, setWant] = useState<AccountRoles>(cur)
  const [st, setSt] = useState<RolesState>()
  const { run, busy: posting } = useAction()
  const applying = st?.state === 'applying'
  useEffect(() => {
    if (!applying) setWant(cur)
  }, [cur.client, cur.worker, cur.admin_worker]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!applying) return
    const t = setInterval(
      () =>
        trayApi
          .rolesState()
          .then((s) => {
            setSt(s)
            if (s.state !== 'applying') onChange?.()
          })
          .catch(() => {}),
      1000,
    )
    return () => clearInterval(t)
  }, [applying]) // eslint-disable-line react-hooks/exhaustive-deps
  const legacyAdmin = cur.admin_worker && !cur.worker // an install from before "admin worker only with a worker"
  const changes = rolesChangeText(cur, want)
  const editable = acct.roles_editable && !busy && !applying
  const set = (k: keyof AccountRoles, v: boolean) => {
    const n = { ...want, [k]: v }
    if (k === 'worker' && !v && !legacyAdmin) n.admin_worker = false
    setWant(n)
  }
  return (
    <section className="wcard" data-testid="roles-card">
      <h3 className="card-title">This computer</h3>
      <label className="check">
        <input type="checkbox" checked={want.client} disabled={!editable} onChange={(e) => set('client', e.target.checked)} />
        <span>
          <b>Send jobs</b> (client): run commands on your workers from here
        </span>
        {cur.client && <RoleState ok={info.client.running} text={info.client.running ? 'running' : 'not running'} />}
      </label>
      <label className="check">
        <input type="checkbox" data-testid="role-worker" checked={want.worker} disabled={!editable} onChange={(e) => set('worker', e.target.checked)} />
        <span>
          <b>Run jobs</b> (worker): this computer runs your jobs, as you, from your logon (no password)
          {acct.run_mode === 'service' ? <span className="muted"> · a Windows service here</span> : null}
        </span>
        {cur.worker && (
          <RoleState ok={info.worker.running} text={info.worker.running ? 'running' : `not running${info.worker.error ? ` (${info.worker.error})` : ''}`} />
        )}
      </label>
      <label className="check">
        <input
          type="checkbox"
          checked={want.admin_worker}
          disabled={!editable || (!want.worker && !legacyAdmin)}
          onChange={(e) => set('admin_worker', e.target.checked)}
        />
        <span>
          <b>Admin commands</b> (admin worker): run administrator commands remotely, even before anyone logs on (as SYSTEM, only you)
          {!want.worker && !legacyAdmin ? <span className="muted"> · needs "run jobs"</span> : null}
        </span>
        {cur.admin_worker && acct.admin?.enabled && <RoleState ok={!!acct.admin.signed_in} text={adminStateText(acct.admin)} />}
      </label>
      {cur.admin_worker && acct.admin?.enabled && (acct.admin.pending || acct.admin.error) && (
        <div className="small muted" data-testid="admin-card">
          {acct.admin.pending ? 'The admin worker waits for your sign-in. ' : ''}
          <ErrorBox error={acct.admin.error} />
        </div>
      )}
      {acct.cloud_pc && !cur.worker && (
        <div className="small muted" data-testid="cloud-pc-hint">
          This looks like a Cloud PC or Dev Box ({acct.cloud_pc}): such machines usually run jobs.
        </div>
      )}
      {acct.roles_note && <div className="small muted">{acct.roles_note}</div>}
      {st?.state === 'error' && <Banner tone="error">{st.error}</Banner>}
      {st?.state === 'done' && st.message && <Banner tone="ok">{st.message}</Banner>}
      {applying && (
        <div className="small muted">
          <span className="spinner" aria-hidden="true" /> Confirm the administrator prompt…
        </div>
      )}
      {changes.length > 0 && !applying && (
        <>
          <p className="small">This will {changes.join('; ')}. An administrator prompt follows; then one approval in your browser signs in what was added.</p>
          <p className="button-row">
            <button
              className="primary"
              data-testid="roles-apply"
              disabled={!editable || posting || (!want.client && !want.worker)}
              onClick={() => run(() => trayApi.rolesChange(want)).then((r) => r && setSt(r))}
            >
              Apply
            </button>
            <button onClick={() => setWant(cur)}>Undo</button>
          </p>
        </>
      )}
    </section>
  )
}

/** A role's state on its row's right: running, not running, the admin worker's service state. */
/** The admin worker's row: its sign-in first (a running service waiting for one is not "running"). */
export function adminStateText(a: AdminStatus): string {
  if (a.pending) return 'waits for sign-in'
  if (a.error) return 'sign-in failed'
  return a.state ?? 'unknown'
}

function RoleState({ ok, text }: { ok: boolean; text: string }) {
  return <span className={`pill ${ok ? 'ok' : 'warn'} role-state`}>{text}</span>
}

