import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { FleetJob } from '../api/types'

/** A page of job summaries (GET /api/jobs, the daemon's /v1/jobs): next continues ("" = the last). */
export interface JobPage {
  jobs: FleetJob[]
  next: string
}

export const jobKey = (j: FleetJob) => `${j.worker}/${j.job.spec.id}`

/** Newest first: created_at, then id (the hub's order). */
export const newestFirst = (a: FleetJob, b: FleetJob) =>
  (b.job.created_at ?? '').localeCompare(a.job.created_at ?? '') || b.job.spec.id.localeCompare(a.job.spec.id)

/**
 * Jobs a page at a time: the newest page when deps change, more() for the
 * next (older) one, refresh() to update the newest page without dropping
 * the older ones loaded, upsert() for live job events (a job newer than the
 * oldest loaded one, or one already in the list).
 */
export function useJobPages(fetchPage: (before?: string) => Promise<JobPage>, deps: unknown[]) {
  const [rows, setRows] = useState<Record<string, FleetJob>>({})
  const [next, setNext] = useState('')
  const [loading, setLoading] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState<string>()
  const gen = useRef(0) // deps changes: answers for older ones are dropped
  const pages = useRef(0)
  const fetchRef = useRef(fetchPage)
  fetchRef.current = fetchPage

  const load = useCallback(async (before?: string) => {
    const g = gen.current
    setLoading(true)
    try {
      const p = await fetchRef.current(before)
      if (g !== gen.current) return
      setRows((old) => ({ ...old, ...Object.fromEntries(p.jobs.map((j) => [jobKey(j), j])) }))
      if (before || pages.current <= 1) setNext(p.next) // a refresh of the newest page keeps the cursor of older pages
      if (before) pages.current++
      else pages.current = Math.max(pages.current, 1)
      setError(undefined)
      setLoaded(true)
    } catch (e) {
      if (g === gen.current) setError(e instanceof Error ? e.message : String(e))
    } finally {
      if (g === gen.current) setLoading(false)
    }
  }, [])

  useEffect(() => {
    gen.current++
    pages.current = 0
    setRows({})
    setNext('')
    setLoaded(false)
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps)

  const list = useMemo(() => Object.values(rows).sort(newestFirst), [rows])
  // read by upsert, which event subscriptions keep: the current values
  const edge = useRef({ next, oldest: list[list.length - 1] as FleetJob | undefined })
  edge.current = { next, oldest: list[list.length - 1] }
  const upsert = useCallback(
    (j: FleetJob) =>
      setRows((old) => {
        const k = jobKey(j)
        const { next: more, oldest } = edge.current
        const inside = k in old || !more || !oldest || newestFirst(j, oldest) <= 0
        return inside ? { ...old, [k]: j } : old
      }),
    [],
  )
  return {
    list,
    next,
    loading,
    loaded,
    error,
    more: useCallback(() => next && !loading && load(next), [next, loading, load]),
    refresh: useCallback(() => load(), [load]),
    upsert,
  }
}
