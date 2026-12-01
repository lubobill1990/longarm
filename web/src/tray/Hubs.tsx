import { useState } from 'react'
import { trayApi, type SignInState, type TrayInfo } from '../api/local'
import { useAction, usePoll } from '../components/common'
import { ask } from '../components/confirm'

/**
 * Several hubs (docs/multi-hub.md): the hub the popup shows, in the title
 * bar once there is more than one. Every hub signed in to stays connected
 * (its longarm daemon runs); switching only changes what is shown - and
 * longarm's current hub, as `longarm hub use` does.
 */
export function HubSwitch({ info, onChange }: { info?: TrayInfo; onChange?: () => void }) {
  const hubs = usePoll(() => trayApi.hubs(), 10000, [info?.hub])
  const { run, busy } = useAction()
  const list = hubs.data ?? []
  if (!info?.hub || list.length < 2) return null
  return (
    <select
      className="hub-select"
      aria-label="hub"
      data-testid="hub-select"
      title="The hub shown (every hub signed in to stays connected)"
      value={info.hub}
      disabled={busy}
      onChange={async (e) => {
        const name = e.target.value
        if (await run(() => trayApi.hubUse(name))) onChange?.()
      }}
    >
      {list.map((h) => (
        <option key={h.name} value={h.name}>
          {h.name}
          {h.address ? ` · ${h.address.replace(/:7443$/, '')}` : ' · not signed in'}
        </option>
      ))}
    </select>
  )
}

/**
 * "Remove this hub…" on the Account tab of a hub other than the machine's:
 * this device leaves it (its sign-in there is revoked), its daemon stops
 * and the hub is forgotten; the machine's hub is shown after.
 */
export function RemoveHub({ hub, onChange }: { hub: string; onChange?: () => void }) {
  const { run, busy } = useAction()
  return (
    <p className="button-row">
      <button
        className="danger"
        data-testid="remove-hub"
        disabled={busy}
        onClick={async () => {
          const q = `Remove the hub "${hub}"? This device leaves it - its sign-in there is revoked - and the tray forgets it. Its workers keep running.`
          if (!(await ask(q, { ok: 'Remove', danger: true }))) return
          if (await run(() => trayApi.hubRemove(hub), `removed the hub ${hub}`)) onChange?.()
        }}
      >
        Remove this hub…
      </button>
    </p>
  )
}

/**
 * "Add a hub":another hub this machine's client signs in to (a company's
 * next to your own); the worker stays with the machine's hub. The sign-in
 * starts at once, shown like any other.
 */
export function AddHubCard({ onStarted }: { onStarted: (s: SignInState) => void }) {
  const { run, busy } = useAction()
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const [hub, setHub] = useState('')
  const validName = /^[a-z0-9][a-z0-9-]{0,31}$/.test(name)
  if (!open)
    return (
      <p className="button-row">
        <button data-testid="add-hub" onClick={() => setOpen(true)}>
          Add another hub…
        </button>
      </p>
    )
  return (
    <section className="wcard" data-testid="add-hub-card">
      <h2 className="card-title">Add another hub</h2>
      <p className="lead">
        This device signs in there too and stays connected to both; the title bar switches between them. This machine's worker stays with its hub.
      </p>
      <div className="form-grid">
        <label>name</label>
        <input aria-label="hub name" placeholder="work" value={name} onChange={(e) => setName(e.target.value.toLowerCase())} />
        <label>hub</label>
        <input aria-label="new hub address" placeholder="longarm.example.com" value={hub} onChange={(e) => setHub(e.target.value)} />
      </div>
      {name && !validName && <p className="muted">A name is lower-case letters, digits and dashes.</p>}
      <p className="button-row">
        <button
          className="primary"
          data-testid="add-hub-start"
          disabled={busy || !validName || !hub.trim()}
          onClick={async () => {
            const r = await run(() => trayApi.hubAdd(name, hub.trim()))
            if (r) onStarted(r)
          }}
        >
          Sign in
        </button>
        <button disabled={busy} onClick={() => setOpen(false)}>
          Cancel
        </button>
      </p>
    </section>
  )
}
