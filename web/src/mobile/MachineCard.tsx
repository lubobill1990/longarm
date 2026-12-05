import type { MetricsSnapshot } from '../api/types'
import { IconDesktop, IconTerminal } from '../components/icons'
import { fmtBytes, fmtRate, gb, num } from '../lib/format'
import { fmtLastSeen, type PoolMachine } from '../lib/machines'

// A machine on the phone (docs/mobile.md): its state, the latest numbers -
// no charts: the phone asks only while the app is open, so a chart would
// mostly show its last few seconds - the agents running there, and the
// terminal and the desktop as buttons; a tap on the card opens it too. An
// offline machine: its state only.

const STATE_COLOR: Record<string, string> = {
  online: 'var(--green)',
  connecting: 'var(--amber)',
  updating: 'var(--amber)',
  offline: 'var(--faint)',
}

export function MachineCard({ m, now, terminal, desktop }: { m: PoolMachine; now: number; terminal: (w: string) => void; desktop?: (w: string) => void }) {
  const w = m.session ?? m.primary
  const node = w.node
  const met = node?.metrics
  const age = met?.time ? (now - Date.parse(met.time)) / 1000 : undefined
  const version = (node?.version ?? '').replace(/^v/, '')
  const online = m.state === 'online'
  const name = m.session?.name
  // the whole card opens the machine (its sessions); its buttons go straight on
  const open = name && online ? () => terminal(name) : undefined
  return (
    <div className="m-card m-machine" data-state={m.state} data-open={open ? '' : undefined} onClick={open}>
      <div className="m-mhead">
        <span className="m-dot" style={{ background: STATE_COLOR[m.state] ?? 'var(--faint)' }} title={m.state} />
        <span className="m-name">{m.key}</span>
        {version && <span className="m-ver muted small mono">v{version}</span>}
      </div>
      {met && online && <Numbers met={met} />}
      {!online && <div className="muted small">{m.state === 'offline' ? `offline · last seen ${fmtLastSeen(m.offlineFor)} ago` : m.state}</div>}
      {online && name && (
        <div className="m-mfoot">
          {met && <Agents met={met} />}
          {/* numbers that stopped coming: said so (fresh ones need no word) */}
          {age !== undefined && age >= 90 && <span className="muted small">updated {fmtLastSeen(age)} ago</span>}
          <span className="m-spacer" />
          <button
            className="m-btn small"
            onClick={(e) => {
              e.stopPropagation()
              terminal(name)
            }}
          >
            <IconTerminal size={16} /> Terminal
          </button>
          {desktop && (
            <button
              className="m-btn small"
              onClick={(e) => {
                e.stopPropagation()
                desktop(name)
              }}
            >
              <IconDesktop size={16} /> Desktop
            </button>
          )}
        </div>
      )}
    </div>
  )
}

/** The agents running there (Claude Code 9, Copilot CLI 3): in the card's foot. */
function Agents({ met }: { met: MetricsSnapshot }) {
  const agents = Object.entries(met.agents ?? {}).filter(([, a]) => (a?.sessions ?? 0) > 0)
  const name: Record<string, string> = { claude: 'Claude', copilot: 'Copilot' }
  if (!agents.length) return null
  return (
    <span className="m-agents small">
      {agents.map(([k, a]) => (
        <span key={k} className="m-agent" style={{ color: `var(--${k}, var(--text-2))` }}>
          {name[k] ?? k} <b>{a?.sessions}</b>
        </span>
      ))}
    </span>
  )
}

function Numbers({ met }: { met: MetricsSnapshot }) {
  const cpu = Math.round(met.cpu_percent ?? 0)
  const memTotal = num(met.mem_total_bytes)
  const mem = memTotal ? (num(met.mem_used_bytes) / memTotal) * 100 : 0 // the share the card shows (not of a Dynamic Memory ceiling)
  const diskTotal = num(met.disk_total_bytes)
  const disk = diskTotal ? Math.round((1 - num(met.disk_free_bytes) / diskTotal) * 100) : undefined
  return (
    <div className="m-nums">
      <Num label="CPU" value={`${cpu}%`} pct={cpu} />
      <Num label="Memory" value={`${gb(met.mem_used_bytes).toFixed(1)} / ${gb(met.mem_total_bytes).toFixed(0)} GB`} pct={mem} />
      {/* the bar is the share used: so is the number (the free space after it) */}
      {disk !== undefined && <Num label="Disk" value={`${disk}% · ${fmtBytes(met.disk_free_bytes)} free`} pct={disk} />}
      <Num label="Network" value={`↓ ${fmtRate(num(met.net_rx_bytes_per_sec))}  ↑ ${fmtRate(num(met.net_tx_bytes_per_sec))}`} />
    </div>
  )
}

/** A number with its label and, for a share, a thin bar under it (amber over 70 %, red over 90 %). */
function Num({ label, value, pct }: { label: string; value: string; pct?: number }) {
  const color = pct === undefined ? '' : pct > 90 ? 'var(--c-red)' : pct > 70 ? 'var(--c-amber)' : 'var(--c-green)'
  return (
    <div className="m-num">
      <div className="muted small">{label}</div>
      <div className="m-numv mono">{value}</div>
      {pct !== undefined && (
        <div className="m-bar">
          <span style={{ width: `${Math.min(100, Math.max(2, pct))}%`, background: color }} />
        </div>
      )}
    </div>
  )
}
