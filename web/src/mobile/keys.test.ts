import { describe, expect, it } from 'vitest'
import { encodeChar, encodeKey, modify, pasteText, desktopKeys, terminalKeys, type DeskInput } from './keys'

describe('modify', () => {
  it('Ctrl makes control codes', () => {
    expect(modify('c', true, false)).toBe('\x03')
    expect(modify('C', true, false)).toBe('\x03')
    expect(modify('[', true, false)).toBe('\x1b')
    expect(modify(' ', true, false)).toBe('\x00')
  })
  it('Alt prefixes ESC', () => {
    expect(modify('b', false, true)).toBe('\x1bb')
    expect(modify('x', true, true)).toBe('\x1b\x18')
  })
  it('leaves text alone without modifiers, and multi-character text with Ctrl', () => {
    expect(modify('hi', false, false)).toBe('hi')
    expect(modify('hi', true, false)).toBe('hi')
  })
})

describe('encodeKey', () => {
  it('sends the plain sequences', () => {
    expect(encodeKey('up')).toBe('\x1b[A')
    expect(encodeKey('f1')).toBe('\x1bOP')
    expect(encodeKey('f5')).toBe('\x1b[15~')
    expect(encodeKey('esc')).toBe('\x1b')
  })
  it('adds the modifier parameter as xterm does', () => {
    expect(encodeKey('up', { ctrl: true })).toBe('\x1b[1;5A')
    expect(encodeKey('right', { shift: true })).toBe('\x1b[1;2C')
    expect(encodeKey('f1', { alt: true })).toBe('\x1b[1;3P')
    expect(encodeKey('del', { ctrl: true, shift: true })).toBe('\x1b[3;6~')
    expect(encodeKey('tab', { shift: true })).toBe('\x1b[Z')
    expect(encodeKey('esc', { alt: true })).toBe('\x1b\x1b')
  })
  it('knows nothing of other names', () => {
    expect(encodeKey('win')).toBe('')
  })
})

describe('encodeChar and pasteText', () => {
  it('picks the shifted sign and applies Ctrl', () => {
    expect(encodeChar('1', '!', { shift: true })).toBe('!')
    expect(encodeChar('c', 'C', { ctrl: true })).toBe('\x03')
  })
  it('pastes line ends as Enter, bracketed when asked', () => {
    expect(pasteText('a\r\nb\nc', false)).toBe('a\rb\rc')
    expect(pasteText('x', true)).toBe('\x1b[200~x\x1b[201~')
  })
})

describe('key targets', () => {
  it('the terminal: escape sequences, Ctrl+C its control code, a bracketed paste', () => {
    const out: string[] = []
    const k = terminalKeys((s) => out.push(s), () => true)
    k.key('c', { ctrl: true })
    k.key('up', {})
    k.text('a', { alt: true })
    k.paste('x\ny')
    expect(out).toEqual(['\x03', '\x1b[A', '\x1ba', '\x1b[200~x\ry\x1b[201~'])
  })
  it('the desktop: keys by name, text as text, a held modifier makes it a key', () => {
    const out: DeskInput[] = []
    const k = desktopKeys((m) => out.push(m))
    k.key('tab', { win: true })
    k.text('hé', {})
    k.text('C', { ctrl: true })
    k.char('1', '!', { shift: true })
    k.char('a', 'A', { alt: true })
    k.key('del', { ctrl: true, alt: true })
    k.key('del', { ctrl: true })
    expect(out).toEqual([
      { t: 'key', key: 'tab', mods: 'win' },
      { t: 'text', s: 'hé' },
      { t: 'key', key: 'c', mods: 'ctrl,shift' },
      { t: 'text', s: '!' },
      { t: 'key', key: 'a', mods: 'alt' },
      { t: 'cad' }, // Windows takes Ctrl+Alt+Del only as the secure attention sequence
      { t: 'key', key: 'del', mods: 'ctrl' },
    ])
  })
})
