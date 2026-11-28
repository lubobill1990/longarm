import { describe, expect, it } from 'vitest'
import { encodeChar, encodeKey, modify, pasteText } from './keys'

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