import { describe, expect, it, vi } from 'vitest'
import { clipboardKey, desktopKey, imeDouble, inputModes, keepInside, keptModes, MODES_MARK, oscCwd, pasteMenu, scrollBy, tapClick, type ClipboardTerm } from './terminal'

function setup(selection = '') {
  const term: ClipboardTerm & { pasted: string[] } = {
    pasted: [],
    hasSelection: () => selection !== '',
    getSelection: () => selection,
    clearSelection: () => {
      selection = ''
    },
    paste(t) {
      this.pasted.push(t)
    },
  }
  const clip = { writeText: vi.fn(async () => {}), readText: vi.fn(async () => 'pasted text') } as unknown as Clipboard
  return { term, clip }
}

const key = (k: string, mods: { ctrl?: boolean; shift?: boolean } = {}) =>
  new KeyboardEvent('keydown', { key: k, ctrlKey: mods.ctrl ?? true, shiftKey: mods.shift ?? false })

describe('terminal clipboard keys', () => {
  it('Ctrl+C copies a selection and is not sent; without a selection it reaches the program', () => {
    const { term, clip } = setup('some output')
    expect(clipboardKey(term, key('c'), clip)).toBe(false)
    expect(clip.writeText).toHaveBeenCalledWith('some output')
    expect(term.hasSelection()).toBe(false)
    expect(clipboardKey(term, key('c'), clip)).toBe(true) // now an interrupt
  })

  it('Ctrl+Shift+C never interrupts, even without a selection', () => {
    const { term, clip } = setup()
    expect(clipboardKey(term, key('C', { shift: true }), clip)).toBe(false)
    expect(clip.writeText).not.toHaveBeenCalled()
  })

  it('Ctrl+V and Ctrl+Shift+V paste through xterm', async () => {
    const { term, clip } = setup()
    expect(clipboardKey(term, key('v'), clip)).toBe(false)
    expect(clipboardKey(term, key('V', { shift: true }), clip)).toBe(false)
    await vi.waitFor(() => expect(term.pasted).toEqual(['pasted text', 'pasted text']))
  })

  it('other keys, key-ups and no clipboard pass through', () => {
    const { term, clip } = setup('x')
    expect(clipboardKey(term, key('d'), clip)).toBe(true)
    expect(clipboardKey(term, key('c', { ctrl: false }), clip)).toBe(true)
    expect(clipboardKey(term, new KeyboardEvent('keyup', { key: 'c', ctrlKey: true }), clip)).toBe(true)
    expect(clipboardKey(term, key('c'), undefined)).toBe(true)
  })
})

describe('scrollBy (one finger on the phone)', () => {
  const fake = (type: 'normal' | 'alternate', mouse = 'none', app = false) => {
    const scrolled: number[] = []
    const term = {
      buffer: { active: { type } },
      modes: { mouseTrackingMode: mouse, applicationCursorKeysMode: app },
      scrollLines: (n: number) => scrolled.push(n),
    } as unknown as Parameters<typeof scrollBy>[0]
    return { term, scrolled }
  }
  it('scrolls the scrollback on the normal screen', () => {
    const { term, scrolled } = fake('normal')
    const sent: string[] = []
    scrollBy(term, 3, (s) => sent.push(s))
    expect(scrolled).toEqual([-3])
    expect(sent).toEqual([])
  })
  it('sends wheel reports to a program that asked for the mouse', () => {
    const { term } = fake('alternate', 'any')
    const sent: string[] = []
    scrollBy(term, -2, (s) => sent.push(s))
    expect(sent).toEqual(['\x1b[<65;1;1M\x1b[<65;1;1M'])
  })
  it('sends wheel reports on the normal screen too while the program asks for the mouse (Claude Code), at the cell given', () => {
    const { term, scrolled } = fake('normal', 'vt200')
    const sent: string[] = []
    scrollBy(term, 1, (s) => sent.push(s), { col: 12, row: 7 })
    expect(sent).toEqual(['\x1b[<64;12;7M'])
    expect(scrolled).toEqual([])
  })
  it('sends arrow keys to a full-screen program otherwise', () => {
    const sent: string[] = []
    scrollBy(fake('alternate').term, 1, (s) => sent.push(s))
    scrollBy(fake('alternate', 'none', true).term, -1, (s) => sent.push(s))
    expect(sent).toEqual(['\x1b[A', '\x1bOB'])
  })
})

describe('tapClick (a tap on the phone)', () => {
  const term = (mode: string) => ({ cols: 80, rows: 24, modes: { mouseTrackingMode: mode } }) as unknown as Parameters<typeof tapClick>[0]
  const r = { left: 10, top: 20, width: 800, height: 480 } // 10 x 20 px cells

  it('clicks the cell under the finger when the program asked for the mouse', () => {
    const sent: string[] = []
    expect(tapClick(term('vt200'), r, 10 + 35, 20 + 45, (s) => sent.push(s))).toBe(true)
    expect(sent).toEqual(['\x1b[<0;4;3M\x1b[<0;4;3m'])
  })
  it('keeps to the screen and sends only the press in X10 mode', () => {
    const sent: string[] = []
    tapClick(term('x10'), r, 9999, 0, (s) => sent.push(s))
    expect(sent).toEqual(['\x1b[<0;80;1M'])
  })
  it('sends nothing to a program that did not ask', () => {
    const sent: string[] = []
    expect(tapClick(term('none'), r, 50, 50, (s) => sent.push(s))).toBe(false)
    expect(sent).toEqual([])
  })
})

describe('the computer keys', () => {
  it('Shift+Enter types Meta+Enter (a new line in Claude Code); a printable key waits for keypress (IMEs)', () => {
    const sent: string[] = []
    const ev = (type: string, k: string, shift = false) => new KeyboardEvent(type, { key: k, shiftKey: shift })
    expect(desktopKey(ev('keydown', 'Enter', true), (s) => sent.push(s))).toBe(false)
    expect(sent).toEqual(['\x1b\r'])
    expect(desktopKey(ev('keydown', 'Enter'), (s) => sent.push(s))).toBe(true)
    expect(desktopKey(ev('keydown', 'x'), (s) => sent.push(s))).toBe(false)
    expect(desktopKey(ev('keypress', 'x'), (s) => sent.push(s))).toBe(true)
    expect(desktopKey(ev('keydown', 'ArrowUp'), (s) => sent.push(s))).toBe(true)
    expect(sent).toHaveLength(1)
  })

  it("drops an IME's double commit, not a held key's repeats", () => {
    const last = { s: '，', at: 1000 }
    expect(imeDouble(last, '，', 1010, 995)).toBe(true) // right after a key the IME took
    expect(imeDouble(last, '，', 1010, -Infinity)).toBe(false) // no IME: a repeat
    expect(imeDouble(last, '，', 1040, 995)).toBe(false) // too late for a double
    expect(imeDouble({ s: 'a', at: 1000 }, 'a', 1010, 995)).toBe(false) // ASCII
  })

  it('a right click without a selection offers Paste, never pastes at once', () => {
    const paste = vi.fn()
    pasteMenu(10, 20, paste)
    const menu = document.querySelector('[data-testid="paste-menu"]')!
    expect(paste).not.toHaveBeenCalled()
    ;(menu.querySelector('button') as HTMLButtonElement).click()
    expect(paste).toHaveBeenCalledOnce()
    expect(document.querySelector('[data-testid="paste-menu"]')).toBeNull()
    pasteMenu(10, 20, paste)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(document.querySelector('[data-testid="paste-menu"]')).toBeNull()
    expect(paste).toHaveBeenCalledOnce()
  })

  it('reads the directory a shell says (OSC 9;9, OSC 7)', () => {
    expect(oscCwd(9, '9;"C:\\src\\app"')).toBe('C:\\src\\app')
    expect(oscCwd(9, '9;C:\\src')).toBe('C:\\src')
    expect(oscCwd(9, '4;1;50')).toBe('') // progress, not a directory
    expect(oscCwd(7, 'file://box/home/me/my%20app')).toBe('/home/me/my app')
    expect(oscCwd(7, 'file://box/C:/src/app')).toBe('C:\\src\\app')
    expect(oscCwd(7, 'not a url')).toBe('')
  })
})

describe('inputModes (kept over a reconnect)', () => {
  const off = { mouseTrackingMode: 'none', bracketedPasteMode: false, sendFocusMode: false, applicationCursorKeysMode: false, applicationKeypadMode: false } as const
  it("puts a reset terminal back into Claude Code's modes: mouse (SGR), focus, bracketed paste", () => {
    expect(inputModes({ ...off, mouseTrackingMode: 'drag', sendFocusMode: true, bracketedPasteMode: true }, 'SGR')).toBe('\x1b[?1002h\x1b[?1006h\x1b[?1004h\x1b[?2004h')
    expect(inputModes({ ...off, mouseTrackingMode: 'any', applicationCursorKeysMode: true, applicationKeypadMode: true }, 'DEFAULT')).toBe('\x1b[?1h\x1b=\x1b[?1003h')
  })
  it('keeps the encoding without the mouse; nothing for a terminal in none of them', () => {
    expect(inputModes(off, 'SGR')).toBe('\x1b[?1006h')
    expect(inputModes(off, 'DEFAULT')).toBe('')
  })
  it("go before a replay only when the worker's doesn't start with its own (MODES_MARK)", () => {
    const out: (string | Uint8Array)[] = []
    const k = keptModes((d) => out.push(d))
    k.reset('\x1b[?1002h')
    k.write(new TextEncoder().encode(MODES_MARK + 'screen')) // an updated worker: its modes are right
    k.write('live')
    expect(out.map((d) => (typeof d === 'string' ? d : new TextDecoder().decode(d)))).toEqual([MODES_MARK + 'screen', 'live'])
    out.length = 0
    k.reset('\x1b[?1002h')
    k.write('screen') // an older worker
    k.write('live')
    expect(out).toEqual(['\x1b[?1002h', 'screen', 'live'])
  })
})

describe("an IME's composition near the right edge", () => {
  it('moves left to end at the edge, all of it shown; never past the left edge', async () => {
    // the screen at x 20..220 on the page; the view's left is relative to a box at x 10
    const screen = document.createElement('div')
    screen.getBoundingClientRect = () => ({ left: 20, right: 220 }) as DOMRect
    const view = document.createElement('div')
    let w = 60
    view.getBoundingClientRect = () => {
      const left = 10 + (parseFloat(view.style.left) || 0)
      return { left, right: left + w } as DOMRect
    }
    keepInside(view, screen)
    const placed = async (left: number) => {
      view.className = 'composition-view active'
      view.style.left = `${left}px`
      await new Promise((r) => setTimeout(r, 0)) // the observer runs
      return parseFloat(view.style.left)
    }
    expect(await placed(100)).toBe(100) // fits: where xterm put it
    expect(await placed(180)).toBe(150) // "qingti" at the edge: now ends at 220
    w = 300
    expect(await placed(180)).toBe(10) // wider than the screen: from its left edge
  })
})
