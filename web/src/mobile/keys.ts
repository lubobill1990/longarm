// Keys for a terminal from a phone: what the toolbar and the app's own
// keyboard send, with Ctrl / Alt / Shift applied (xterm's encodings).

export const KEYS: Record<string, string> = {
  esc: '\x1b',
  tab: '\t',
  enter: '\r',
  backspace: '\x7f',
  up: '\x1b[A',
  down: '\x1b[B',
  right: '\x1b[C',
  left: '\x1b[D',
  home: '\x1b[H',
  end: '\x1b[F',
  ins: '\x1b[2~',
  del: '\x1b[3~',
  pgup: '\x1b[5~',
  pgdn: '\x1b[6~',
  f1: '\x1bOP',
  f2: '\x1bOQ',
  f3: '\x1bOR',
  f4: '\x1bOS',
  f5: '\x1b[15~',
  f6: '\x1b[17~',
  f7: '\x1b[18~',
  f8: '\x1b[19~',
  f9: '\x1b[20~',
  f10: '\x1b[21~',
  f11: '\x1b[23~',
  f12: '\x1b[24~',
}

export interface Mods {
  ctrl?: boolean
  alt?: boolean
  shift?: boolean
  /** the Windows key (the desktop's key bar) */
  win?: boolean
}

/** text with Ctrl / Alt held: Ctrl+letter is its control code (Ctrl+C = 0x03), Alt prefixes ESC. */
export function modify(text: string, ctrl: boolean, alt: boolean): string {
  if (!text) return text
  let s = text
  if (ctrl && s.length === 1) {
    const c = s.toUpperCase().charCodeAt(0)
    if (c >= 64 && c <= 95) s = String.fromCharCode(c - 64) // @ A-Z [ \ ] ^ _
    else if (s === ' ') s = '\x00'
    else if (s === '?') s = '\x7f'
  }
  if (alt) s = '\x1b' + s
  return s
}

/**
 * A named key with modifiers, as xterm sends it: arrows, Home / End and
 * F1-F4 as CSI 1;m X, the ~ keys as CSI n;m ~ (m = 1 + Shift + 2·Alt +
 * 4·Ctrl); Shift+Tab is CSI Z; Esc, Tab, Enter and Backspace take Alt as an
 * ESC prefix.
 */
export function encodeKey(name: string, m: Mods = {}): string {
  const base = KEYS[name]
  if (base === undefined) return ''
  const code = 1 + (m.shift ? 1 : 0) + (m.alt ? 2 : 0) + (m.ctrl ? 4 : 0)
  if (name === 'tab' && m.shift) return (m.alt ? '\x1b' : '') + '\x1b[Z'
  if (base.length === 1) {
    if (m.ctrl && name === 'backspace') return (m.alt ? '\x1b' : '') + '\x08'
    return (m.alt ? '\x1b' : '') + base
  }
  if (code === 1) return base
  let x = /^\x1b(?:\[|O)([A-DHFPQRS])$/.exec(base)
  if (x) return `\x1b[1;${code}${x[1]}`
  x = /^\x1b\[(\d+)~$/.exec(base)
  if (x) return `\x1b[${x[1]};${code}~`
  return base
}

/** A printable key of the app's keyboard with modifiers: Shift picks its upper sign, Ctrl / Alt as modify. */
export function encodeChar(lower: string, upper: string, m: Mods = {}): string {
  return modify(m.shift ? upper : lower, !!m.ctrl, !!m.alt)
}

/** Text pasted into a terminal: line ends as Enter, inside bracketed-paste marks when the program asked for them. */
export function pasteText(text: string, bracketed: boolean): string {
  const t = text.replace(/\r\n?/g, '\n').replace(/\n/g, '\r')
  return bracketed ? `\x1b[200~${t}\x1b[201~` : t
}

/**
 * What the key bar types into (KeyBar): a terminal (escape sequences,
 * terminalKeys) or the remote desktop (keys by name and text, the native
 * viewer's DeskBar).
 */
export interface KeyTarget {
  /** text the phone's keyboard typed (an IME's when committed), with the one-key modifiers */
  text(s: string, m: Mods): void
  /** a named key (KEYS: esc, f5, up...) or a character's key ("c") with modifiers */
  key(name: string, m: Mods): void
  /** a key of the app's keyboard: lower, or upper with Shift */
  char(lower: string, upper: string, m: Mods): void
  /** a whole text: the compose box, a paste */
  paste(text: string): void
}

/** The terminal's keys: xterm's encodings; a paste bracketed when the program asked (bracketed()). */
export function terminalKeys(send: (s: string) => void, bracketed: () => boolean): KeyTarget {
  return {
    text: (s, m) => send(modify(s, !!m.ctrl, !!m.alt)),
    key: (name, m) => send(name.length === 1 ? encodeChar(name, name.toUpperCase(), m) : encodeKey(name, m)),
    char: (lower, upper, m) => send(encodeChar(lower, upper, m)),
    paste: (t) => send(pasteText(t, bracketed())),
  }
}

/** A message to the native desktop viewer (DeskBar): a key by name with modifiers, or text. */
export type DeskInput = { t: 'key'; key: string; mods: string } | { t: 'text'; s: string } | { t: 'cad' }

const modNames = (m: Mods) => (['ctrl', 'alt', 'shift', 'win'] as const).filter((k) => m[k]).join(',')

/**
 * The remote desktop's keys: named keys go as key presses (the core's scan
 * codes); text as Unicode - but a character typed with Ctrl / Alt / Win is
 * its key with them (Ctrl+C copies). Ctrl+Alt+Del is the secure attention
 * sequence: Windows ignores it as pressed keys.
 */
export function desktopKeys(post: (m: DeskInput) => void): KeyTarget {
  const held = (m: Mods) => !!(m.ctrl || m.alt || m.win)
  const key = (name: string, m: Mods) =>
    (name === 'del' || name === 'delete') && m.ctrl && m.alt ? post({ t: 'cad' }) : post({ t: 'key', key: name, mods: modNames(m) })
  const text = (s: string, m: Mods) => {
    if (!held(m)) return s && post({ t: 'text', s })
    for (const c of s) key(c.toLowerCase(), c !== c.toLowerCase() ? { ...m, shift: true } : m)
  }
  return {
    text,
    key,
    char: (lower, upper, m) => (held(m) ? key(lower, m) : text(m.shift ? upper : lower, {})),
    paste: (t) => post({ t: 'text', s: t.replace(/\r\n?/g, '\n') }),
  }
}
