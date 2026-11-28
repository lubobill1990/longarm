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
