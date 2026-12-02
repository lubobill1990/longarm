import { useState } from 'react'
import { hubApi } from '../api/hub'
import type { TrafficHistory, TrafficHistoryRow } from '../api/types'
import { ErrorBox, usePoll } from '../components/common'
import { fmtBytes } from '../lib/format'

// the kinds of traffic the hub counts (internal/hub/traffichistory.go)
const KINDS: [string, string][] = [
  ['grpc', 'fleet API'],
  ['relay', 'relay'],
  ['http', 'web'],
]

const PERIODS = [1, 7, 30, 90]

/** Bytes per kind of the rows that share a key. */
function byKey(rows: TrafficHistoryRow[], key: (r: TrafficHistoryRow) => string) {
  const m = new Map<string, { out: Record<string, number>; total: number; totalIn: number }>()
  for (const r of rows) {
    const k = key(r)
    let a = m.get(k)
    if (!a) {
      a = { out: {}, total: 0, totalIn: 0 }
      m.set(k, a)
    }
    const kind = r.kind ?? ''
    a.out[kind] = (a.out[kind] ?? 0) + r.bytes_out
    a.total += r.bytes_out
    a.totalIn += r.bytes_in
  }
  return m
}

/** What a GB the hub sends costs, as "$0.12" (none without a price). */
function usd(bytes: number, h?: TrafficHistory): string {
  const p = h?.egress_usd_per_gb
  return p ? `$${((bytes / 1e9) * p).toFixed(2)}` : ''
}

/**
 * The hub's traffic history (GET /api/traffic/history): what it sent and
 * received per day and kind, per user (administrators), per machine and
 * per method or page. A user sees the bytes attributed to them - their
 * workers, devices and panel logins; an administrator everybody's, other
 * users' machines only as "(other users)" with multi-tenancy.
 */
export function TrafficPage({ admin }: { admin: boolean }) {
  const [days, setDays] = useState(30)
  const daily = usePoll(() => hubApi.trafficHistory(days, 'day', ['kind']), 60000, [days])
  const users = usePoll(
    () => (admin ? hubApi.trafficHistory(days, 'all', ['user', 'kind']) : Promise.resolve(undefined)),
    60000,
    [days, admin],
  )
  const nodes = usePoll(() => hubApi.trafficHistory(days, 'all', ['node', 'kind']), 60000, [days])
  const details = usePoll(() => hubApi.trafficHistory(days, 'all', ['kind', 'detail']), 60000, [days])
  const d = daily.data
  const perDay = [...byKey(d?.rows ?? [], (r) => r.t.slice(0, 10)).entries()].sort((a, b) => b[0].localeCompare(a[0])) // newest first
  const perUser = [...byKey(users.data?.rows ?? [], (r) => r.user ?? '').entries()].sort((a, b) => b[1].total - a[1].total)
  const perNode = [...byKey(nodes.data?.rows ?? [], (r) => r.node ?? '').entries()]
    .sort((a, b) => b[1].total - a[1].total)
    .slice(0, 20)
  const perDetail = (details.data?.rows ?? []).slice().sort((a, b) => b.bytes_out - a.bytes_out).slice(0, 20)
  const kindCells = (out: Record<string, number>) => KINDS.map(([k]) => <td key={k}>{fmtBytes(out[k] ?? 0)}</td>)
  const priced = !!d?.egress_usd_per_gb
  return (
    <div>
      <div className="page-title">
        <h1>Traffic</h1>
        <span className="muted small">
          {admin ? "the hub's traffic, per user" : 'what your machines and logins sent through the hub'} (UTC days; the last
          minute is not in it yet)
        </span>
        <span className="spacer" />
        <label className="small">
          last{' '}
          <select aria-label="period" value={days} onChange={(e) => setDays(Number(e.target.value))}>
            {PERIODS.map((p) => (
              <option key={p} value={p}>
                {p === 1 ? '24 hours' : `${p} days`}
              </option>
            ))}
          </select>
        </label>
      </div>
      <ErrorBox error={daily.error ?? users.error ?? nodes.error ?? details.error} />
      {d && (
        <p data-testid="traffic-total">
          Sent <b>{fmtBytes(d.bytes_out)}</b>, received <b>{fmtBytes(d.bytes_in)}</b>
          {priced && (
            <>
              {' '}
              - egress about <b>{usd(d.bytes_out, d)}</b> at ${d.egress_usd_per_gb}/GB
            </>
          )}
          .
        </p>
      )}
      <p className="muted small">
        Sent is what the hub sends - what a cloud's egress costs. Fleet API: the machines' connections to the hub; relay:
        connections between machines that found no direct path; web: this panel, sign-in and downloads. Direct connections
        between machines don't pass the hub and are not here.
      </p>

      <h3 className="muted">Per day (sent)</h3>
      <table className="grid" data-testid="traffic-days">
        <thead>
          <tr>
            <th>day</th>
            {KINDS.map(([k, l]) => (
              <th key={k}>{l}</th>
            ))}
            <th>sent</th>
            <th>received</th>
            {priced && <th>cost</th>}
          </tr>
        </thead>
        <tbody>
          {perDay.length === 0 && d && (
            <tr>
              <td colSpan={priced ? 7 : 6} className="muted">
                No traffic in this period.
              </td>
            </tr>
          )}
          {perDay.map(([day, a]) => (
            <tr key={day} data-testid={`traffic-day-${day}`}>
              <td className="mono">{day}</td>
              {kindCells(a.out)}
              <td>
                <b>{fmtBytes(a.total)}</b>
              </td>
              <td>{fmtBytes(a.totalIn)}</td>
              {priced && <td>{usd(a.total, d)}</td>}
            </tr>
          ))}
        </tbody>
      </table>

      {admin && (
        <>
          <h3 className="muted" style={{ marginTop: 24 }}>
            Per user (sent)
          </h3>
          <table className="grid" data-testid="traffic-users">
            <thead>
              <tr>
                <th>user</th>
                {KINDS.map(([k, l]) => (
                  <th key={k}>{l}</th>
                ))}
                <th>sent</th>
                <th>received</th>
                {priced && <th>cost</th>}
              </tr>
            </thead>
            <tbody>
              {perUser.map(([u, a]) => (
                <tr key={u || '-'} data-testid={`traffic-user-${u || 'none'}`}>
                  <td>{u || <span className="muted">no user (shared workers, pages before sign-in)</span>}</td>
                  {kindCells(a.out)}
                  <td>
                    <b>{fmtBytes(a.total)}</b>
                  </td>
                  <td>{fmtBytes(a.totalIn)}</td>
                  {priced && <td>{usd(a.total, d)}</td>}
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}

      <h3 className="muted" style={{ marginTop: 24 }}>
        {admin ? 'Machines' : 'Your machines'}
      </h3>
      <table className="grid" data-testid="traffic-nodes">
        <thead>
          <tr>
            <th>machine</th>
            {KINDS.slice(0, 2).map(([k, l]) => (
              <th key={k}>{l}</th>
            ))}
            <th>sent</th>
            <th>received</th>
          </tr>
        </thead>
        <tbody>
          {perNode
            .filter(([n]) => n !== '')
            .map(([n, a]) => (
              <tr key={n}>
                <td className="mono">{n}</td>
                {KINDS.slice(0, 2).map(([k]) => (
                  <td key={k}>{fmtBytes(a.out[k] ?? 0)}</td>
                ))}
                <td>
                  <b>{fmtBytes(a.total)}</b>
                </td>
                <td>{fmtBytes(a.totalIn)}</td>
              </tr>
            ))}
        </tbody>
      </table>

      <h3 className="muted" style={{ marginTop: 24 }}>
        What it is (API methods, web pages)
      </h3>
      <table className="grid" data-testid="traffic-details">
        <thead>
          <tr>
            <th>kind</th>
            <th>method / page</th>
            <th>sent</th>
            <th>received</th>
          </tr>
        </thead>
        <tbody>
          {perDetail.map((r) => (
            <tr key={`${r.kind}/${r.detail}`}>
              <td>{KINDS.find(([k]) => k === r.kind)?.[1] ?? r.kind}</td>
              <td className="mono">{r.detail || '–'}</td>
              <td>
                <b>{fmtBytes(r.bytes_out)}</b>
              </td>
              <td>{fmtBytes(r.bytes_in)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
