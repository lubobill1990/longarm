import { useEffect, useRef, useState, type MutableRefObject } from 'react'
import { attachSession, type AttachHandlers, type Attachment } from '../api/sessions'
import { createTerminal, type Pinch, type Term } from './terminal'

/** A terminal's connection counts: since when (ms; 0: not yet), bytes received and sent. */
export interface Traffic {
  since: number
  rx: number
  tx: number
}

/** Re-attach delays (ms) after a lost connection; the last one repeats. */
export const BACKOFF = [500, 1000, 2000, 5000, 10000]

type Status = { kind: 'connecting' } | { kind: 'live' } | { kind: 'retry'; why: string } | { kind: 'exit'; code: number }

/**
 * A Longarm session's terminal: xterm.js over the attach WebSocket (binary
 * frames both ways, resize on fit). The session's replay restores the
 * screen on every (re)connect; a lost connection re-attaches with backoff
 * (at once when the network or the page comes back; keys typed meanwhile
 * wait and go then); typing sets the session's size to this terminal's
 * again (another attached terminal may have changed it); the program's end shows "session ended (code N)".
 * The session hears a new size once it settles (a panel opened and closed
 * at once sends nothing: each resize redraws a full-screen program).
 * Unmounting detaches.
 */
export function TerminalView({
  worker,
  session,
  job,
  visible,
  onOutput,
  onExit,
  touch,
  send,
  bracketed,
  fontSize,
  pinch,
  traffic,
  textOf,
  windowsPty,
  keys,
  onCwd,
  repaint,
}: {
  worker: string
  session: string
  /** session is a steerable job's id */
  job?: boolean
  visible: boolean
  /** output arrived (badges on background tabs) */
  onOutput?: () => void
  onExit?: (code: number) => void
  /** the phone app: keys come from its own input (send), not xterm's */
  touch?: boolean
  /** set to a function that types into the session (the phone's key bar and input) */
  send?: MutableRefObject<((b: Uint8Array<ArrayBuffer>) => void) | undefined>
  /** set to a function that says whether the program wants bracketed paste (the phone's paste) */
  bracketed?: MutableRefObject<(() => boolean) | undefined>
  /** the font size (px; the phone app's setting) */
  fontSize?: number
  /** two fingers on the terminal (the phone app: the font size) */
  pinch?: Pinch
  /** set to the connection's counts: since (ms, the first attach), bytes received and sent (the phone's header) */
  traffic?: MutableRefObject<Traffic | undefined>
  /** set to a function reading the terminal's text (the phone's Copy text) */
  textOf?: MutableRefObject<(() => { screen: string; all: string }) | undefined>
  /** the worker is Windows (ConPTY: the Sessions window's terminals) */
  windowsPty?: boolean
  /** a key for the page first (false: handled; the Sessions window's font size, repaint) */
  keys?: (e: KeyboardEvent) => boolean
  /** the shell said its directory (OSC 9;9, OSC 7) */
  onCwd?: (dir: string) => void
  /** set to a function that has the program draw its screen again (a size a column narrower, then back) */
  repaint?: MutableRefObject<(() => void) | undefined>
}) {
  const more = useRef({ keys, onCwd })
  more.current = { keys, onCwd }
  const el = useRef<HTMLDivElement>(null)
  const term = useRef<Term>(undefined)
  const conn = useRef<Attachment>(undefined)
  const [status, setStatus] = useState<Status>({ kind: 'connecting' })
  const cb = useRef({ onOutput, onExit })
  cb.current = { onOutput, onExit }
  const pinchRef = useRef(pinch)
  pinchRef.current = pinch
  const fitRef = useRef<() => void>(undefined)
  const [up, setUp] = useState(false) // scrolled up from the latest output
  const [slow, setSlow] = useState(false) // connecting for a while: said so
  useEffect(() => {
    if (status.kind !== 'connecting') return setSlow(false)
    const t = setTimeout(() => setSlow(true), 400)
    return () => clearTimeout(t)
  }, [status.kind])

  useEffect(() => {
    const t = createTerminal(el.current!, {
      touch,
      fontSize,
      pinch: (phase, scale) => pinchRef.current?.(phase, scale),
      windowsPty,
      keys: keys && ((e) => more.current.keys?.(e) ?? true),
      onCwd: onCwd && ((d) => more.current.onCwd?.(d)),
    })
    term.current = t
    let stopped = false
    let tries = 0
    let timer: ReturnType<typeof setTimeout> | undefined
    t.onScrolledUp?.(setUp)
    const tr: Traffic = { since: 0, rx: 0, tx: 0 }
    if (textOf) textOf.current = () => t.text?.() ?? { screen: '', all: '' }
    if (repaint)
      repaint.current = () => {
        t.refresh?.()
        const { cols, rows } = t.size()
        if (!live || !conn.current) return
        conn.current.resize(Math.max(cols - 1, 2), rows)
        setTimeout(() => conn.current?.resize(cols, rows), 40)
      }
    if (traffic) traffic.current = tr
    // keys while it reconnects: kept (a little), sent once it's back
    let live = false
    let queued: Uint8Array<ArrayBuffer>[] = []
    // the session has one size, the last one an attached terminal sent: a
    // computer's attached too, it may be its width - the one typed into sets
    // it again (at most every 2 s; the same size changes nothing), else
    // Claude Code lays out its input for the other width and it runs off
    let asserted = 0
    const input = (b: Uint8Array<ArrayBuffer>) => {
      if (live && conn.current) {
        if (Date.now() - asserted > 2000) {
          const sz = t.size()
          conn.current.resize(sz.cols, sz.rows)
          asserted = Date.now()
        }
        tr.tx += b.length
        return conn.current.input(b)
      }
      if (queued.reduce((n, q) => n + q.length, 0) < 4096) queued.push(b)
    }
    t.onInput(input)
    if (send) send.current = input
    if (bracketed) bracketed.current = () => !!t.bracketedPaste?.()
    const connect = () => {
      const { cols, rows } = t.size()
      live = false
      setStatus((s) => (s.kind === 'retry' ? s : { kind: 'connecting' }))
      const handlers: AttachHandlers = {
        onData: (b) => {
          tr.rx += b.length
          t.write(b)
          cb.current.onOutput?.()
        },
        onControl: (c) => {
          if (c.type === 'started') {
            // the replay follows: start from a clean screen
            if (!tr.since) tr.since = Date.now()
            t.reset()
            tries = 0
            // the size it was fitted to while connecting
            const sz = t.size()
            conn.current?.resize(sz.cols, sz.rows)
            live = true
            for (const q of queued) conn.current?.input(q)
            queued = []
            setStatus({ kind: 'live' })
          } else if (c.type === 'exit') {
            stopped = true
            setStatus({ kind: 'exit', code: c.code })
            cb.current.onExit?.(c.code)
          } else if (c.type === 'error') {
            setStatus({ kind: 'retry', why: c.message })
          }
        },
        onClose: (code) => {
          conn.current = undefined
          live = false
          if (stopped) return
          const delay = BACKOFF[Math.min(tries++, BACKOFF.length - 1)]
          setStatus((s) => (s.kind === 'retry' ? s : { kind: 'retry', why: code === 1008 ? 'too slow, re-attaching' : 'connection lost' }))
          timer = setTimeout(connect, delay)
        },
      }
      conn.current = attachSession(worker, session, cols, rows, handlers, job)
    }
    connect()
    // the network or the page back (another app, the phone unlocked): try now, not after the backoff
    const now = () => {
      if (stopped || conn.current || document.hidden) return
      clearTimeout(timer)
      tries = 0
      connect()
    }
    window.addEventListener('online', now)
    document.addEventListener('visibilitychange', now)
    return () => {
      stopped = true
      window.removeEventListener('online', now)
      document.removeEventListener('visibilitychange', now)
      clearTimeout(timer)
      conn.current?.close()
      conn.current = undefined
      t.dispose()
      term.current = undefined
    }
  }, [worker, session, job])

  // fit to the element when shown and when it resizes; tell the session the new size
  useEffect(() => {
    if (!visible) return
    // the terminal fits at once; the session hears the size once it settles
    let sent = term.current?.size()
    let later: ReturnType<typeof setTimeout> | undefined
    const fit = () => {
      const t = term.current
      if (!t || !el.current?.clientWidth) return
      t.fit()
      clearTimeout(later)
      later = setTimeout(() => {
        const { cols, rows } = t.size()
        if (cols !== sent?.cols || rows !== sent?.rows) conn.current?.resize(cols, rows)
        sent = { cols, rows }
      }, 200)
    }
    fitRef.current = fit
    fit()
    if (!touch) term.current?.focus()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(fit)
    ro.observe(el.current!)
    return () => {
      ro.disconnect()
      clearTimeout(later)
    }
  }, [visible])

  // another font size: other cols / rows
  useEffect(() => {
    if (fontSize === undefined || !term.current?.setFontSize) return
    term.current.setFontSize(fontSize)
    fitRef.current?.()
  }, [fontSize])

  return (
    <div className="term-wrap" data-testid="terminal" data-status={status.kind}>
      <div className="term" ref={el} />
      {status.kind === 'exit' && (
        <div className="term-overlay" data-testid="term-ended">
          session ended (code {status.code})
        </div>
      )}
      {status.kind === 'retry' && (
        <div className="term-overlay subtle" data-testid="term-retry">
          <span className="term-spin" aria-hidden="true" /> Reconnecting… <span className="term-why">{status.why}</span>
        </div>
      )}
      {status.kind === 'connecting' && slow && (
        <div className="term-overlay subtle" data-testid="term-connecting">
          <span className="term-spin" aria-hidden="true" /> Connecting…
        </div>
      )}
      {up && touch && (
        <button className="term-bottom" aria-label="To the latest output" onClick={() => term.current?.scrollToBottom?.()}>
          ↓
        </button>
      )}
    </div>
  )
}
