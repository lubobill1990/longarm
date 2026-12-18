import { useEffect, useState } from 'react'
import { ErrorBox, usePoll } from '../components/common'
import { mobileApi, phoneOp, type PhoneState } from './api'

// This phone as a worker (Android; docs/android.md "The app"): install and
// test apps on it, see its screen, from any machine with longarm - no cable.
// longarmd runs as the shell user, reached through the phone's own wireless
// debugging: pair once, then Start. The native side (PhoneWorker.java) does
// the work and reports to the core; this page asks the core (GET
// /mapi/phone) - every second while something is under way.

const OP_LABEL: Record<string, string> = { pair: 'Pairing', start: 'Starting', stop: 'Stopping', leave: 'Removing' }

/** How the phone's worker is, in a few words. */
export function phoneSummary(p: PhoneState): { label: string; tone: 'ok' | 'warn' | 'off' } {
  if (!p.name) return { label: p.paired ? 'Paired · not started yet' : 'Not set up', tone: 'off' }
  if (!p.running) return { label: 'Stopped', tone: 'off' }
  if (p.node?.online) return { label: 'Running · online', tone: 'ok' }
  return { label: 'Running · not seen by the hub yet', tone: 'warn' }
}

/** The card at the top of the machines on Android: this phone, and a way to set it up. */
export function PhoneCard({ onOpen }: { onOpen: () => void }) {
  const ph = usePoll(mobileApi.phone, 5000)
  const p = ph.data
  if (!p?.android) return null
  const s = phoneSummary(p)
  return (
    <div className="m-card m-phone-card">
      <span className="m-phone-text">
        <span className="m-name">This phone{p.name ? ` · ${p.name}` : ''}</span>
        <span className={`small m-phone-${s.tone}`}>{s.label}</span>
        {!p.name && <span className="muted small">Install and test apps on it, and see its screen, from your computer - no cable.</span>}
      </span>
      <button className="m-btn" onClick={onOpen}>
        {p.name ? 'Settings' : 'Set up'}
      </button>
    </div>
  )
}

/** The page (#/phone): pair, name, start; then the worker's state, settings, stop, remove. */
export function PhoneBody() {
  const [fast, setFast] = useState(false)
  const ph = usePoll(mobileApi.phone, fast ? 1000 : 4000)
  const p = ph.data
  const busy = !!p?.op && !p.op.done && Date.now() - Date.parse(p.op.at ?? '') < 120_000
  useEffect(() => setFast(busy), [busy])
  const [name, setName] = useState('')
  const [error, setError] = useState<string>()
  useEffect(() => {
    if (p && !name) setName(p.name || p.suggestedName || 'phone')
  }, [p, name])
  if (!p) return ph.error ? <ErrorBox error={ph.error} /> : <p className="muted">…</p>
  if (!p.android) return <p className="muted">Only an Android phone can be a worker.</p>

  const run = (op: 'pair' | 'start' | 'stop' | 'leave') => {
    setError(undefined)
    setFast(true)
    phoneOp(op)
    setTimeout(ph.reload, 300)
  }
  const start = async () => {
    setError(undefined)
    try {
      if (!p.name) await mobileApi.phoneJoin(name.trim())
      run('start')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }
  const set = async (s: { startAtBoot?: boolean; wifiOff?: boolean }) => {
    try {
      await mobileApi.setPhone(s)
      ph.reload()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }
  const op = p.op
  const s = phoneSummary(p)
  const opError = op?.done && op.error ? op.error : undefined
  return (
    <>
      <div className="m-card m-phone-status">
        <div className="m-name">{p.name || p.model || 'This phone'}</div>
        <div className={`small m-phone-${s.tone}`}>{s.label}</div>
        {p.node?.version && <div className="muted small">longarmd {p.node.version}</div>}
        {p.name && <div className="muted small">Use it from a computer: longarm exec {p.name} -- pm install …, longarm desktop {p.name}</div>}
      </div>

      {busy && op && (
        <div className="m-card m-phone-op" role="status">
          <span className="m-spin" />
          <span>
            {OP_LABEL[op.op] ?? op.op}
            {op.phase ? `: ${op.phase}` : '…'}
          </span>
        </div>
      )}
      <ErrorBox error={error ?? opError} />
      {opError && op?.output && (
        <details className="small">
          <summary>Output</summary>
          <pre className="mono">{op.output}</pre>
        </details>
      )}

      {!p.supported ? (
        <div className="m-card">
          <p>
            Android {p.sdk ? `(API ${p.sdk}) ` : ''}before 12 can't start the worker from the app. Start it from a computer with adb once after each restart:
          </p>
          <AdbCommand p={p} />
        </div>
      ) : (
        <>
          <section className="m-card m-phone-step">
            <div className="m-name">1. Pair with wireless debugging {p.paired && <span className="m-phone-ok">✓</span>}</div>
            <p className="muted small">
              Once. Longarm opens Developer options (no Developer options? Settings → About phone → tap the build number seven times). Turn on Wireless debugging, tap
              "Pair device with pairing code" and type the code into Longarm's notification. The phone must be on Wi-Fi.
            </p>
            <button className={`m-btn${p.paired ? '' : ' primary'}`} disabled={busy} onClick={() => run('pair')}>
              {p.paired ? 'Pair again' : 'Pair'}
            </button>
          </section>

          <section className="m-card m-phone-step">
            <div className="m-name">2. {p.name ? 'The worker' : 'Start the worker'}</div>
            {!p.name && (
              <label className="m-field">
                <span>Its name</span>
                <input value={name} onChange={(e) => setName(e.target.value)} autoCapitalize="off" autoCorrect="off" spellCheck={false} disabled={busy} />
              </label>
            )}
            <div className="m-sheet-actions">
              <button className="m-btn primary" disabled={busy || !p.paired || !name.trim()} onClick={start}>
                {p.name ? (p.running ? 'Restart' : 'Start') : 'Join and start'}
              </button>
              {p.name && p.running && (
                <button className="m-btn" disabled={busy} onClick={() => run('stop')}>
                  Stop
                </button>
              )}
            </div>
            {!p.paired && <p className="muted small">Pair first.</p>}
          </section>

          {p.name && (
            <section className="m-card m-phone-step">
              <Toggle
                label="Start when the phone starts"
                note="A restart ends the worker; with this on, Longarm starts it again (wireless debugging on for a moment). Works after the first start."
                on={!!p.startAtBoot}
                set={(on) => set({ startAtBoot: on })}
              />
              <Toggle
                label="Wireless debugging off after"
                note="Turn it off once the worker runs: the worker keeps running. Off, nothing else on the network can try to pair."
                on={!!p.wifiOff}
                set={(on) => set({ wifiOff: on })}
              />
            </section>
          )}
        </>
      )}

      <details className="m-card small">
        <summary>From a computer</summary>
        <p className="muted">
          The same with adb, from a computer this phone is connected to{p.name ? '' : ' - once it joined: longarm worker add on the computer prints the longarmd join to run first (adb shell, in the same folder)'}:
        </p>
        <AdbCommand p={p} />
        <p className="muted">
          Xiaomi phones: for apps installed through Longarm that are new to the phone, turn on Developer options → Install via USB.
        </p>
      </details>

      {p.name && (
        <p className="m-foot">
          <button
            className="m-link small danger"
            disabled={busy}
            onClick={() => {
              if (confirm(`Remove ${p.name} from the hub? Its certificates are revoked and its data here goes; set it up again to come back.`)) run('leave')
            }}
          >
            Remove this phone from the hub
          </button>
        </p>
      )}
    </>
  )
}

function AdbCommand({ p }: { p: PhoneState }) {
  if (!p.adbCommand) return null
  return (
    <div className="m-phone-cmd">
      <code className="mono small">{p.adbCommand}</code>
      <button className="m-btn" onClick={() => navigator.clipboard?.writeText(p.adbCommand ?? '')}>
        Copy
      </button>
    </div>
  )
}

function Toggle({ label, note, on, set }: { label: string; note: string; on: boolean; set: (on: boolean) => void }) {
  return (
    <label className="m-toggle m-row">
      <span>
        <span>{label}</span>
        <span className="muted small">{note}</span>
      </span>
      <input type="checkbox" className="switch" checked={on} onChange={(e) => set(e.target.checked)} />
    </label>
  )
}
