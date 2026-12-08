// xterm.js behind a small interface: TerminalView uses only this module,
// so the tests replace it (jsdom has no canvas).
import { FitAddon } from '@xterm/addon-fit'
import { Terminal, type IModes, type ITheme } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'

export interface Term {
  write(data: Uint8Array | string): void
  /** clears the screen and the scrollback (before a replay); the program's input modes stay unless the replay sets them (inputModes) */
  reset(): void
  /** keyboard input as bytes (typed text UTF-8 encoded; mouse reports as is) */
  onInput(fn: (b: Uint8Array<ArrayBuffer>) => void): void
  /** fits the terminal to its element: the new size */
  fit(): { cols: number; rows: number }
  size(): { cols: number; rows: number }
  focus(): void
  /** the program asked for bracketed paste (a paste goes between marks) */
  bracketedPaste?(): boolean
  /** another font size (px); fit() after it for the new cols / rows */
  setFontSize?(px: number): void
  /** the view is scrolled up from the latest output (the scrollback); fn: when that changes */
  onScrolledUp?(fn: (up: boolean) => void): void
  scrollToBottom?(): void
  /** the text: what the screen shows, and all of it (the scrollback too), lines trimmed at their ends */
  text?(): { screen: string; all: string }
  dispose(): void
}

/** A token of tokens.css as xterm wants it (a colour or a font list). */
function token(el: HTMLElement, name: string, fallback: string): string {
  return getComputedStyle(el).getPropertyValue(name).trim() || fallback
}

/** The clipboard side of a terminal (xterm's selection and paste). */
export interface ClipboardTerm {
  hasSelection(): boolean
  getSelection(): string
  clearSelection(): void
  paste(text: string): void
}

/**
 * Copy and paste as Windows Terminal does (the window has no context
 * menu): Ctrl+Shift+C / Ctrl+Shift+V always; Ctrl+C copies when text is
 * selected (else it reaches the program: an interrupt); Ctrl+V pastes
 * (bracketed when the program asked for it). Returns false for a key it
 * handled, so xterm doesn't send it.
 */
export function clipboardKey(term: ClipboardTerm, e: KeyboardEvent, clip: Clipboard | undefined = navigator.clipboard): boolean {
  if (e.type !== 'keydown' || !e.ctrlKey || e.altKey || e.metaKey || !clip) return true
  const key = e.key.toLowerCase()
  if (key === 'c' && (e.shiftKey || term.hasSelection())) {
    if (term.hasSelection()) {
      void clip.writeText(term.getSelection())
      term.clearSelection()
    }
    e.preventDefault()
    return false
  }
  if (key === 'v') {
    void clip.readText().then((t) => t && term.paste(t))
    e.preventDefault()
    return false
  }
  return true
}

// the 16 ANSI colours on a light background (xterm's own are for a dark
// one: its white and yellow text would not show)
const LIGHT_ANSI: ITheme = {
  black: '#000000',
  red: '#cd3131',
  green: '#107c10',
  yellow: '#949800',
  blue: '#0451a5',
  magenta: '#bc05bc',
  cyan: '#0598bc',
  white: '#555555',
  brightBlack: '#666666',
  brightRed: '#cd3131',
  brightGreen: '#14ce14',
  brightYellow: '#b5ba00',
  brightBlue: '#0451a5',
  brightMagenta: '#bc05bc',
  brightCyan: '#0598bc',
  brightWhite: '#a5a5a5',
}

/** The terminal's colours from the theme's tokens (tokens.css: <html data-theme>). */
export function termTheme(el: HTMLElement): ITheme {
  const light = document.documentElement.dataset.theme === 'light'
  return {
    background: token(el, '--log-bg', '#151413'),
    foreground: token(el, '--log-text', '#d9d5ce'),
    cursor: token(el, '--accent', '#4fc2b3'),
    selectionBackground: token(el, '--accent-soft', 'rgba(79, 194, 179, 0.3)'),
    ...(light ? LIGHT_ANSI : {}),
  }
}

/**
 * One finger scrolls (the phone app) as a mouse wheel does in a desktop
 * terminal: a program that asked for the mouse (Claude Code, Copilot CLI -
 * on either screen, and only while they ask) gets wheel reports at the
 * cell under the finger; otherwise the scrollback on the normal screen,
 * arrow keys on the alternate one (vim, less). A tap is a click for a program
 * that asked for the mouse (Claude Code, Copilot CLI): tapClick.
 */
export function touchScroll(el: HTMLElement, term: Terminal, send: (s: string) => void, pinch?: Pinch) {
  el.style.touchAction = 'none' // the page doesn't scroll under it
  let lastY: number | undefined
  let acc = 0
  let start: { x: number; y: number; t: number } | undefined // a tap, until the finger moves
  let at: { x: number; y: number } | undefined // where the finger went down: the wheel's cell
  let span0 = 0 // two fingers: their first distance (a pinch: the font size)
  // a fling: the finger's speed (px/ms) over its last moves goes on, slowing
  let moves: { y: number; t: number }[] = []
  let fling = 0
  const step = (dy: number) => {
    acc += dy
    const cell = (term.element?.clientHeight ?? 0) / Math.max(term.rows, 1) || 16
    const lines = Math.trunc(acc / cell) // > 0: the finger went down - back in time
    if (lines === 0) return
    acc -= lines * cell
    const screen = term.element?.querySelector('.xterm-screen')
    scrollBy(term, lines, send, screen && at ? cellAt(term, screen.getBoundingClientRect(), at.x, at.y) : undefined)
  }
  el.addEventListener(
    'touchstart',
    (e) => {
      cancelAnimationFrame(fling)
      lastY = e.touches.length === 1 ? e.touches[0].clientY : undefined
      acc = 0
      moves = lastY === undefined ? [] : [{ y: lastY, t: performance.now() }]
      start = e.touches.length === 1 ? { x: e.touches[0].clientX, y: e.touches[0].clientY, t: Date.now() } : undefined
      at = start
      if (e.touches.length === 2 && pinch) {
        span0 = span(e.touches)
        pinch('start', 1)
      }
    },
    { passive: true },
  )
  el.addEventListener(
    'touchmove',
    (e) => {
      if (e.touches.length === 2 && span0 > 0 && pinch) {
        e.preventDefault()
        pinch('move', span(e.touches) / span0)
        return
      }
      if (lastY === undefined || e.touches.length !== 1) return
      e.preventDefault()
      const y = e.touches[0].clientY
      if (start && Math.hypot(e.touches[0].clientX - start.x, y - start.y) > TAP_SLOP) start = undefined
      const dy = y - lastY
      lastY = y
      const now = performance.now()
      moves.push({ y, t: now })
      while (moves.length > 2 && now - moves[0].t > 100) moves.shift()
      step(dy)
    },
    { passive: false },
  )
  el.addEventListener(
    'touchend',
    (e) => {
      // a fling: what the finger did in its last ~100 ms goes on, slowing
      if (lastY !== undefined && !start && e.touches.length === 0 && moves.length > 1) {
        const a = moves[0]
        const b = moves[moves.length - 1]
        let v = b.t > a.t && performance.now() - b.t < 60 ? (b.y - a.y) / (b.t - a.t) : 0
        let t0 = performance.now()
        const go = (t: number) => {
          const dt = Math.min(t - t0, 32)
          t0 = t
          step(v * dt)
          v *= Math.pow(0.95, dt / 16)
          if (Math.abs(v) > 0.05) fling = requestAnimationFrame(go)
        }
        if (Math.abs(v) > 0.3) fling = requestAnimationFrame(go)
      }
      lastY = undefined
      if (span0 > 0 && e.touches.length < 2) {
        span0 = 0
        pinch?.('end', 1)
      }
      const p = e.changedTouches[0]
      if (start && p && e.touches.length === 0 && Date.now() - start.t < TAP_MS) {
        const screen = term.element?.querySelector('.xterm-screen')
        if (screen) tapClick(term, screen.getBoundingClientRect(), p.clientX, p.clientY, send)
      }
      start = undefined
    },
    { passive: true },
  )
}

/** Pinch: two fingers on the terminal - their distance over the first one (the phone app's font size). */
export type Pinch = (phase: 'start' | 'move' | 'end', scale: number) => void

const span = (t: TouchList) => Math.hypot(t[0].clientX - t[1].clientX, t[0].clientY - t[1].clientY) || 1

const TAP_SLOP = 10 // px a tap may move
const TAP_MS = 500

/**
 * tapClick: a left click at the cell under (x, y) for a program that asked
 * for the mouse - SGR reports, press and release (X10 mode: the press). The
 * terminal's own mouse handling is off with its input (disableStdin).
 */
export function tapClick(
  term: Pick<Terminal, 'cols' | 'rows' | 'modes'>,
  r: { left: number; top: number; width: number; height: number },
  x: number,
  y: number,
  send: (s: string) => void,
): boolean {
  const mode = term.modes.mouseTrackingMode
  if (mode === 'none' || !r.width || !r.height) return false
  const { col, row } = cellAt(term, r, x, y)
  send(`\x1b[<0;${col};${row}M` + (mode === 'x10' ? '' : `\x1b[<0;${col};${row}m`))
  return true
}

/** cellAt: the cell (1-based) under (x, y) in the screen's rectangle r. */
export function cellAt(term: Pick<Terminal, 'cols' | 'rows'>, r: { left: number; top: number; width: number; height: number }, x: number, y: number) {
  const clamp = (v: number, max: number) => Math.min(Math.max(v, 1), max)
  return {
    col: clamp(Math.floor(((x - r.left) / r.width) * term.cols) + 1, term.cols),
    row: clamp(Math.floor(((y - r.top) / r.height) * term.rows) + 1, term.rows),
  }
}

/** scrollBy: lines > 0 up (older), < 0 down; at: the cell for wheel reports (1;1 without). */
export function scrollBy(term: Pick<Terminal, 'buffer' | 'modes' | 'scrollLines'>, lines: number, send: (s: string) => void, at?: { col: number; row: number }) {
  const n = Math.abs(lines)
  if (term.modes.mouseTrackingMode !== 'none') {
    const c = at ?? { col: 1, row: 1 }
    send(`\x1b[<${lines > 0 ? 64 : 65};${c.col};${c.row}M`.repeat(n)) // SGR wheel up / down
    return
  }
  if (term.buffer.active.type === 'normal') {
    term.scrollLines(-lines)
    return
  }
  const app = term.modes.applicationCursorKeysMode
  send((lines > 0 ? (app ? '\x1bOA' : '\x1b[A') : app ? '\x1bOB' : '\x1b[B').repeat(n))
}

const MOUSE_MODES = { none: 0, x10: 9, vt200: 1000, drag: 1002, any: 1003 }
const MOUSE_ENCODINGS: Record<string, number> = { SGR: 1006, SGR_PIXELS: 1016 }

/** What starts a worker's replay that restores the session's modes (attach.ModesMark): an APC string, xterm ignores it. */
export const MODES_MARK = '\x1b_longarm-modes\x1b\\'

/** startsWith: whether d begins with the ASCII string s. */
function startsWith(d: Uint8Array | string, s: string): boolean {
  if (typeof d === 'string') return d.startsWith(s)
  if (d.length < s.length) return false
  for (let i = 0; i < s.length; i++) if (d[i] !== s.charCodeAt(i)) return false
  return true
}

/**
 * keptModes: a terminal's writes after a reset - the modes kept from
 * before it go first unless the first write (the replay) starts with
 * MODES_MARK.
 */
export function keptModes(write: (d: Uint8Array | string) => void) {
  let kept: string | undefined
  return {
    reset: (modes: string) => (kept = modes),
    write: (d: Uint8Array | string) => {
      if (kept !== undefined && !startsWith(d, MODES_MARK) && kept) write(kept)
      kept = undefined
      write(d)
    },
  }
}

/**
 * inputModes: what puts a terminal just reset back into the program's input
 * modes - its mouse reporting (and the reports' encoding), bracketed paste,
 * focus reports, application cursor keys and keypad. A reconnect resets the
 * terminal before the replay, and a program sets these once (Claude Code
 * its mouse): a replay whose start no longer has those sequences would
 * leave the swipes and taps reaching nothing. Workers start the replay
 * with the session's modes (internal/shim/modes.go), after MODES_MARK:
 * those are right (the program may have changed them while this terminal
 * was away), these only go before a replay without the mark (a session an
 * older worker started). The replay that follows still changes them as
 * the program did.
 */
export function inputModes(
  m: Pick<IModes, 'mouseTrackingMode' | 'bracketedPasteMode' | 'sendFocusMode' | 'applicationCursorKeysMode' | 'applicationKeypadMode'>,
  encoding?: string,
): string {
  const set = (n: number) => `\x1b[?${n}h`
  let s = ''
  if (m.applicationCursorKeysMode) s += set(1)
  if (m.applicationKeypadMode) s += '\x1b='
  if (m.mouseTrackingMode !== 'none') s += set(MOUSE_MODES[m.mouseTrackingMode])
  // the encoding is set apart from the mouse (a program may turn it on first)
  if (encoding && MOUSE_ENCODINGS[encoding]) s += set(MOUSE_ENCODINGS[encoding])
  if (m.sendFocusMode) s += set(1004)
  if (m.bracketedPasteMode) s += set(2004)
  return s
}

export function createTerminal(el: HTMLElement, opts: { touch?: boolean; fontSize?: number; pinch?: Pinch } = {}): Term {
  const term = new Terminal({
    fontFamily: token(el, '--mono', 'monospace'),
    fontSize: opts.fontSize ?? (opts.touch ? 12 : 13),
    // touch (the phone app): the soft keyboard types into an input of its
    // own (mobile/KeyInput) - xterm's hidden textarea mangles composition
    // input on Android (letters doubled) and pops the keyboard on every tap
    disableStdin: !!opts.touch,
    scrollback: 5000,
    cursorBlink: true,
    // touch: xterm never has the focus (the phone's keyboard types into an
    // input of its own) - a solid cursor, not the hollow one of a terminal
    // that isn't typed into
    cursorInactiveStyle: opts.touch ? 'block' : 'outline',
    theme: termTheme(el),
  })
  // the colours follow the theme (Settings > Appearance, the phone app's switch)
  const themed = new MutationObserver(() => (term.options.theme = termTheme(el)))
  themed.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
  const fit = new FitAddon()
  term.loadAddon(fit)
  term.open(el)
  // xterm draws the cursor once it had the focus or input; a phone's
  // terminal never has either (the key bar types): shown from the start
  const showCursor = () => (term as unknown as { _core?: { _showCursor?: () => void } })._core?._showCursor?.()
  if (opts.touch) showCursor()
  term.attachCustomKeyEventHandler((e) => clipboardKey(term, e))
  const kept = keptModes((d) => term.write(d))
  const utf8 = new TextEncoder()
  const inputs: ((b: Uint8Array<ArrayBuffer>) => void)[] = []
  if (opts.touch) touchScroll(el, term, (s) => inputs.forEach((fn) => fn(utf8.encode(s))), opts.pinch)
  if (opts.touch) {
    // xterm focuses its hidden textarea on a tap: on a phone that brings up
    // the keyboard - the key bar's button does that (mobile/KeyBar)
    const ta = term.textarea
    if (ta) {
      ta.setAttribute('inputmode', 'none')
      ta.readOnly = true
      ta.disabled = true // xterm's own focus() calls can't take it
      ta.tabIndex = -1
      ta.addEventListener('focus', () => ta.blur())
    }
  }
  return {
    write: kept.write,
    reset: () => {
      const enc = (term as unknown as { _core?: { coreMouseService?: { activeEncoding?: string } } })._core?.coreMouseService?.activeEncoding
      kept.reset(inputModes(term.modes, enc))
      term.reset()
      if (opts.touch) showCursor()
    },
    onInput: (fn) => {
      inputs.push(fn)
      term.onData((s) => fn(utf8.encode(s)))
      // onBinary: one byte per char (mouse reports in X10 mode)
      term.onBinary((s) => fn(Uint8Array.from(s, (c) => c.charCodeAt(0) & 0xff)))
    },
    fit: () => {
      fit.fit()
      return { cols: term.cols, rows: term.rows }
    },
    size: () => ({ cols: term.cols, rows: term.rows }),
    focus: () => term.focus(),
    bracketedPaste: () => term.modes.bracketedPasteMode,
    setFontSize: (px) => {
      if (term.options.fontSize !== px) term.options.fontSize = px
    },
    onScrolledUp: (fn) => {
      let up = false
      const check = () => {
        const b = term.buffer.active
        const now = b.type === 'normal' && b.viewportY < b.baseY
        if (now !== up) fn((up = now))
      }
      term.onScroll(check)
      term.onWriteParsed(check)
    },
    scrollToBottom: () => term.scrollToBottom(),
    text: () => {
      const b = term.buffer.active
      const lines = (from: number, to: number) => {
        const out: string[] = []
        for (let i = from; i < to; i++) {
          const l = b.getLine(i)
          if (!l) continue
          // a wrapped line goes on the line before (one line as the program wrote it)
          if (l.isWrapped && out.length) out[out.length - 1] += l.translateToString(true)
          else out.push(l.translateToString(true))
        }
        return out.join('\n').replace(/\s+$/, '')
      }
      return { screen: lines(b.viewportY, b.viewportY + term.rows), all: lines(0, b.length) }
    },
    dispose: () => {
      themed.disconnect()
      term.dispose()
    },
  }
}
