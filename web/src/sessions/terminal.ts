// xterm.js behind a small interface: TerminalView uses only this module,
// so the tests replace it (jsdom has no canvas).
import { FitAddon } from '@xterm/addon-fit'
import { Terminal } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'

export interface Term {
  write(data: Uint8Array | string): void
  /** clears the screen and the scrollback (before a replay) */
  reset(): void
  /** keyboard input as bytes (typed text UTF-8 encoded; mouse reports as is) */
  onInput(fn: (b: Uint8Array<ArrayBuffer>) => void): void
  /** fits the terminal to its element: the new size */
  fit(): { cols: number; rows: number }
  size(): { cols: number; rows: number }
  focus(): void
  /** the program asked for bracketed paste (a paste goes between marks) */
  bracketedPaste?(): boolean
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

/**
 * One finger scrolls (the phone app): the scrollback on the normal screen;
 * a full-screen program (the alternate screen: vim, less, Claude Code)
 * gets wheel reports when it asked for the mouse, else arrow keys - what a
 * mouse wheel does in a desktop terminal.
 */
export function touchScroll(el: HTMLElement, term: Terminal, send: (s: string) => void) {
  el.style.touchAction = 'none' // the page doesn't scroll under it
  let lastY: number | undefined
  let acc = 0
  el.addEventListener(
    'touchstart',
    (e) => {
      lastY = e.touches.length === 1 ? e.touches[0].clientY : undefined
      acc = 0
    },
    { passive: true },
  )
  el.addEventListener(
    'touchmove',
    (e) => {
      if (lastY === undefined || e.touches.length !== 1) return
      e.preventDefault()
      const y = e.touches[0].clientY
      acc += y - lastY
      lastY = y
      const cell = (term.element?.clientHeight ?? 0) / Math.max(term.rows, 1) || 16
      const lines = Math.trunc(acc / cell) // > 0: the finger went down - back in time
      if (lines === 0) return
      acc -= lines * cell
      scrollBy(term, lines, send)
    },
    { passive: false },
  )
  el.addEventListener('touchend', () => (lastY = undefined), { passive: true })
}

/** scrollBy: lines > 0 up (older), < 0 down. */
export function scrollBy(term: Pick<Terminal, 'buffer' | 'modes' | 'scrollLines'>, lines: number, send: (s: string) => void) {
  if (term.buffer.active.type === 'normal') {
    term.scrollLines(-lines)
    return
  }
  const n = Math.abs(lines)
  if (term.modes.mouseTrackingMode !== 'none') {
    send(`\x1b[<${lines > 0 ? 64 : 65};1;1M`.repeat(n)) // SGR wheel up / down
    return
  }
  const app = term.modes.applicationCursorKeysMode
  send((lines > 0 ? (app ? '\x1bOA' : '\x1b[A') : app ? '\x1bOB' : '\x1b[B').repeat(n))
}

export function createTerminal(el: HTMLElement, opts: { touch?: boolean } = {}): Term {
  const term = new Terminal({
    fontFamily: token(el, '--mono', 'monospace'),
    fontSize: opts.touch ? 12 : 13,
    // touch (the phone app): the soft keyboard types into an input of its
    // own (mobile/KeyInput) - xterm's hidden textarea mangles composition
    // input on Android (letters doubled) and pops the keyboard on every tap
    disableStdin: !!opts.touch,
    scrollback: 5000,
    cursorBlink: true,
    theme: {
      background: token(el, '--log-bg', '#151413'),
      foreground: token(el, '--log-text', '#d9d5ce'),
      cursor: token(el, '--accent', '#4fc2b3'),
      selectionBackground: token(el, '--accent-soft', 'rgba(79, 194, 179, 0.3)'),
    },
  })
  const fit = new FitAddon()
  term.loadAddon(fit)
  term.open(el)
  term.attachCustomKeyEventHandler((e) => clipboardKey(term, e))
  const utf8 = new TextEncoder()
  const inputs: ((b: Uint8Array<ArrayBuffer>) => void)[] = []
  if (opts.touch) touchScroll(el, term, (s) => inputs.forEach((fn) => fn(utf8.encode(s))))
  return {
    write: (d) => term.write(d),
    reset: () => term.reset(),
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
    dispose: () => term.dispose(),
  }
}
