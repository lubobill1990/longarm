import { describe, expect, it } from 'vitest'
import { modsOf, parseShortcuts, shortcutLabel } from './Shortcuts'

describe('the key bar’s own keys', () => {
  it('labels a key with its modifiers in a fixed order', () => {
    expect(shortcutLabel({ key: 't', mods: 'shift,ctrl' })).toBe('Ctrl+Shift+T')
    expect(shortcutLabel({ key: 'f5', mods: '' })).toBe('F5')
    expect(shortcutLabel({ key: ' ', mods: 'ctrl' })).toBe('Ctrl+Space')
    expect(shortcutLabel({ key: 'up', mods: 'alt' })).toBe('Alt+↑')
  })
  it('reads the kept list, dropping what is not a key', () => {
    expect(parseShortcuts('[{"key":"r","mods":"ctrl"},{"key":"","mods":""},{"x":1}]')).toEqual([{ key: 'r', mods: 'ctrl' }])
    expect(parseShortcuts('nope')).toEqual([])
    expect(parseShortcuts(undefined)).toEqual([])
  })
  it('gives the modifiers to press', () => {
    expect(modsOf({ key: 'c', mods: 'ctrl,win' })).toEqual({ ctrl: true, alt: undefined, shift: undefined, win: true })
  })
})
