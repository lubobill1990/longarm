// xterm.js behind a small interface: TerminalView uses only this module,
// so the tests replace it (jsdom has no canvas).
import { FitAddon } from '@xterm/addon-fit'
import { Unicode11Addon } from '@xterm/addon-unicode11'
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
  /** draws the screen again (garbled glyphs) */
  refresh?(): void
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

/** What createTerminal takes besides the element. */
export interface TermOptions {
  touch?: boolean
  fontSize?: number
  pinch?: Pinch
  /** the worker is Windows: its sessions run behind ConPTY, which redraws the screen itself on a resize */
  windowsPty?: boolean
  /** a key for the page first (false: handled, xterm doesn't send it) */
  keys?: (e: KeyboardEvent) => boolean
  /** the shell said its directory (OSC 9;9 as Windows Terminal, OSC 7 as bash / fish) */
  onCwd?: (dir: string) => void
}

/**
 * The computer's keys beyond the clipboard (as Windows Terminal and plumb):
 * Shift+Enter types Meta+Enter - a new line in Claude Code's prompt, not a
 * send; a printable key goes from keypress, not keydown - with Microsoft
 * Pinyin in WebView2 the key that starts a composition sometimes comes as a
 * plain keydown and was sent as well as composed ("现在x需要"); a key the
 * IME takes never gets a keypress. False: handled (or left to keypress).
 */
export function desktopKey(e: KeyboardEvent, input: (s: string) => void): boolean {
  if (e.shiftKey && !e.ctrlKey && !e.altKey && !e.metaKey && e.key === 'Enter') {
    if (e.type === 'keydown') input('\x1b\r')
    e.preventDefault()
    return false
  }
  if (e.type === 'keydown' && e.key.length === 1 && !e.ctrlKey && !e.altKey && !e.metaKey && !e.isComposing) return false
  return true
}

/** The directory an OSC 9;9 ("9;C:\path", quoted or not) or OSC 7 (file://host/path) names; "" for another OSC 9. */
export function oscCwd(ident: 7 | 9, data: string): string {
  if (ident === 9) return data.startsWith('9;') ? data.slice(2).replace(/^"(.*)"$/, '$1') : ''
  try {
    const p = decodeURIComponent(new URL(data).pathname)
    return /^\/[a-z]:/i.test(p) ? p.slice(1).replace(/\//g, '\\') : p
  } catch {
    return ''
  }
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
 * Whether s (now, ms) is an IME's double commit of the last input: the
 * same non-ASCII text within 30 ms, right after a key the IME took (imeAt:
 * its keydown, keyCode 229).
 */
export function imeDouble(last: { s: string; at: number }, s: string, now: number, imeAt: number): boolean {
  return s === last.s && now - last.at < 30 && now - imeAt < 100 && /[^\x00-\x7f]/.test(s)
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

export function createTerminal(el: HTMLElement, opts: TermOptions = {}): Term {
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
    // behind ConPTY (a Windows worker): rows a resize adds come from below,
    // as ConPTY's own redraw expects - not the scrollback pulled down, which
    // put lines on the screen twice
    windowsPty: opts.windowsPty ? { backend: 'conpty' } : undefined,
    // term.unicode (below) is a proposed API
    allowProposedApi: true,
  })
  // Unicode 11 widths, as Claude Code and other TUIs draw emoji, CJK and their
  // symbols (xterm.js counts by Unicode 6: such a line came out shifted)
  term.loadAddon(new Unicode11Addon())
  term.unicode.activeVersion = '11'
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
  const kept = keptModes((d) => term.write(d))
  const utf8 = new TextEncoder()
  const inputs: ((b: Uint8Array<ArrayBuffer>) => void)[] = []
  term.attachCustomKeyEventHandler(
    (e) => clipboardKey(term, e) && (opts.keys?.(e) ?? true) && (!!opts.touch || desktopKey(e, (s) => term.input(s, true))),
  )
  const onCwd = opts.onCwd
  if (onCwd) {
    term.parser.registerOscHandler(9, (d) => {
      const dir = oscCwd(9, d)
      if (dir) onCwd(dir)
      return !!dir
    })
    term.parser.registerOscHandler(7, (d) => {
      const dir = oscCwd(7, d)
      if (dir) onCwd(dir)
      return true
    })
  }
  // when a key last went to the IME (keyCode 229): its double commit follows
  let imeAt = -Infinity
  if (!opts.touch) {
    desktopMouseAndIme(el, term)
    term.textarea?.addEventListener('keydown', (e) => e.keyCode === 229 && (imeAt = performance.now()), true)
  }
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
      // with an IME a punctuation key (keyCode 229, no composition) comes
      // twice, from the textarea and from the input event, ms apart (plumb):
      // the second one goes - only right after such a key, so a held key's
      // repeats (no IME) all go through
      let last = { s: '', at: 0 }
      term.onData((s) => {
        const now = performance.now()
        if (!opts.touch && imeDouble(last, s, now, imeAt)) return // last stays: a third one is a new key
        last = { s, at: now }
        fn(utf8.encode(s))
      })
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
    refresh: () => term.refresh(0, term.rows - 1),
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

/** A small menu at x, y with Paste (the tray's .ctx-menu); a click elsewhere, Escape or the window's blur closes it. */
export function pasteMenu(x: number, y: number, paste: () => void) {
  const back = document.createElement('div')
  back.className = 'ctx-backdrop'
  back.dataset.testid = 'paste-menu'
  const ul = document.createElement('ul')
  ul.className = 'ctx-menu'
  ul.setAttribute('role', 'menu')
  ul.style.left = `${x}px`
  ul.style.top = `${y}px`
  const li = document.createElement('li')
  li.setAttribute('role', 'menuitem')
  const b = document.createElement('button')
  b.textContent = 'Paste'
  li.append(b)
  ul.append(li)
  back.append(ul)
  const close = () => {
    back.remove()
    document.removeEventListener('keydown', onKey, true)
    window.removeEventListener('blur', close)
  }
  const onKey = (e: KeyboardEvent) => {
    if (e.key !== 'Escape') return
    e.preventDefault()
    close()
  }
  back.addEventListener('mousedown', (e) => e.target === back && close())
  back.addEventListener('contextmenu', (e) => {
    e.preventDefault()
    close()
  })
  b.addEventListener('click', () => {
    close()
    paste()
  })
  document.addEventListener('keydown', onKey, true)
  window.addEventListener('blur', close)
  document.body.append(back)
  b.focus()
}

/**
 * A computer's terminal (as Windows Terminal): a right click copies the
 * selection, else offers Paste - unless the program asked for the mouse (Claude
 * Code does: the click is its; Shift+right click offers Paste anyway). And two
 * IME fixes from plumb: xterm's hidden textarea keeps what an IME
 * committed until Enter, and its composition helper re-sends slices of it
 * ("typed two characters, a paragraph appeared") - emptied once input
 * settles; a long composition near the right edge scrolled the terminal
 * sideways.
 */
function desktopMouseAndIme(el: HTMLElement, term: Terminal) {
  el.addEventListener('contextmenu', (e) => {
    e.preventDefault()
    e.stopPropagation()
    const clip = navigator.clipboard
    if (term.hasSelection()) {
      void clip?.writeText(term.getSelection())
      term.clearSelection()
      term.focus()
    } else if (term.modes.mouseTrackingMode === 'none' || e.shiftKey) {
      // never pasted at once (a stray right click or the Menu key would run
      // a clipboard ending in a newline): a menu with Paste, through xterm's
      // paste (bracketed when the program asked for it)
      pasteMenu(e.clientX, e.clientY, () => {
        void clip
          ?.readText()
          .then((t) => t && term.paste(t))
          .catch(() => {})
        term.focus()
      })
    } else term.focus()
  })
  // (the sideways scroll: .term's overflow: clip, sessions.css)
  const ta = term.textarea
  if (!ta) return
  // these listeners come after xterm's (term.open): their setTimeout(0)
  // runs after the ones its composition helper queued for the same event
  let composing = false
  let pending = 0
  const settle = () => {
    pending++
    setTimeout(() => {
      if (--pending === 0 && !composing && ta.value) ta.value = ''
    }, 0)
  }
  ta.addEventListener('compositionstart', () => (composing = true))
  ta.addEventListener('compositionend', () => {
    composing = false
    settle()
  })
  ta.addEventListener('keydown', settle)
  ta.addEventListener('input', settle)
  const view = el.querySelector<HTMLElement>('.composition-view')
  const screen = el.querySelector<HTMLElement>('.xterm-screen')
  if (view && screen) keepInside(view, screen)
}

/**
 * keepInside: xterm draws what an IME is composing (the pinyin typed so
 * far) at the cursor and leaves it there - near the right edge all but its
 * first letters were cut off. Each time xterm places it, a composition
 * that would end past the screen's right edge moves left by as much (never
 * past its left edge). Measured on the page, not from style.left and
 * widths: the view and the screen sit in different boxes (plumb's version
 * compared with its host's width and still lost the last letters).
 */
export function keepInside(view: HTMLElement, screen: HTMLElement) {
  const fit = () => {
    if (!view.classList.contains('active')) return // shown only while composing
    const v = view.getBoundingClientRect()
    const sc = screen.getBoundingClientRect()
    const over = Math.min(v.right - sc.right, v.left - sc.left) // past the right edge; no further than the left
    if (over <= 0.5) return // inside (the change below comes back here: inside then)
    view.style.left = `${(parseFloat(view.style.left) || 0) - over}px`
  }
  new MutationObserver(fit).observe(view, { attributes: true, attributeFilter: ['style', 'class'], childList: true, characterData: true, subtree: true })
}
