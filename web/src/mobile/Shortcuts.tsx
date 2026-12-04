import { useCallback, useEffect, useState } from 'react'
import { IconClose } from '../components/icons'
import { mobileApi } from './api'
import type { Mods } from './keys'

// The key bar's own keys (docs/mobile.md): single keys or combinations the
// user adds - Ctrl+R, F5, Ctrl+Shift+T - shown at the end of the toolbar,
// for the terminal and the desktop alike. Kept by the core (mobileApi.prefs
// "shortcuts", JSON) as the theme is.

export interface Shortcut {
  /** a named key (keys.ts KEYS: esc, f5, up...) or a character ("r", "/") */
  key: string
  /** "ctrl,alt,shift,win", any of them */
  mods: string
}

const MOD_ORDER = ['ctrl', 'alt', 'shift', 'win'] as const
const MOD_LABEL: Record<string, string> = { ctrl: 'Ctrl', alt: 'Alt', shift: 'Shift', win: 'Win' }

/** the named keys the editor offers, with their labels */
export const NAMED: [string, string][] = [
  ['esc', 'Esc'],
  ['tab', 'Tab'],
  ['enter', 'Enter'],
  ['backspace', 'Bksp'],
  ['del', 'Del'],
  ['ins', 'Ins'],
  ['home', 'Home'],
  ['end', 'End'],
  ['pgup', 'PgUp'],
  ['pgdn', 'PgDn'],
  ['up', '↑'],
  ['down', '↓'],
  ['left', '←'],
  ['right', '→'],
  ...Array.from({ length: 12 }, (_, i): [string, string] => [`f${i + 1}`, `F${i + 1}`]),
]

/** "Ctrl+Shift+T", "F5", "Ctrl+Space" */
export function shortcutLabel(s: Shortcut): string {
  const mods = MOD_ORDER.filter((m) => s.mods.split(',').includes(m)).map((m) => MOD_LABEL[m])
  const named = NAMED.find(([k]) => k === s.key)?.[1]
  const key = named ?? (s.key === ' ' ? 'Space' : s.key.toUpperCase())
  return [...mods, key].join('+')
}

export function modsOf(s: Shortcut): Mods {
  const has = (m: string) => s.mods.split(',').includes(m) || undefined
  return { ctrl: has('ctrl'), alt: has('alt'), shift: has('shift'), win: has('win') }
}

export function parseShortcuts(json: string | undefined): Shortcut[] {
  try {
    const v = JSON.parse(json ?? '[]')
    return Array.isArray(v) ? v.filter((x) => typeof x?.key === 'string' && x.key && typeof x?.mods === 'string') : []
  } catch {
    return []
  }
}

/** the user's keys, kept by the core */
export function useShortcuts(): [Shortcut[], (list: Shortcut[]) => void] {
  const [list, setList] = useState<Shortcut[]>([])
  useEffect(() => {
    mobileApi
      .prefs()
      .then((p) => setList(parseShortcuts(p.shortcuts)))
      .catch(() => {}) // an older core: none
  }, [])
  const set = useCallback((l: Shortcut[]) => {
    setList(l)
    mobileApi.setPrefs({ shortcuts: l.length ? JSON.stringify(l) : '' }).catch(() => {})
  }, [])
  return [list, set]
}

/** The editor: the keys there are (✕ removes one), and a new one - modifiers, then a key. */
export function ShortcutEditor({ list, set, desktop, onClose }: { list: Shortcut[]; set: (l: Shortcut[]) => void; desktop?: boolean; onClose: () => void }) {
  const [mods, setMods] = useState<string[]>([])
  const [key, setKey] = useState('')
  const toggle = (m: string) => setMods((cur) => (cur.includes(m) ? cur.filter((x) => x !== m) : [...cur, m]))
  const next: Shortcut = { key, mods: MOD_ORDER.filter((m) => mods.includes(m)).join(',') }
  const add = () => {
    if (!key) return
    if (!list.some((s) => s.key === next.key && s.mods === next.mods)) set([...list, next])
    setKey('')
    setMods([])
  }
  return (
    <div className="m-shortcuts">
      <div className="m-sheet-head">
        <b>Your keys</b>
        <span className="muted small">at the end of the toolbar</span>
        <span className="m-spacer" />
        <button className="m-icon small" aria-label="Close" onClick={onClose}>
          <IconClose size={14} />
        </button>
      </div>
      {list.length > 0 && (
        <div className="m-chips">
          {list.map((s, i) => (
            <span key={i} className="m-chip m-chip-del">
              {shortcutLabel(s)}
              <button aria-label={`Remove ${shortcutLabel(s)}`} onClick={() => set(list.filter((_, j) => j !== i))}>
                <IconClose size={11} />
              </button>
            </span>
          ))}
        </div>
      )}
      <div className="m-chips">
        {MOD_ORDER.filter((m) => desktop || m !== 'win').map((m) => (
          <button key={m} className={`m-chip${mods.includes(m) ? ' on' : ''}`} onClick={() => toggle(m)}>
            {MOD_LABEL[m]}
          </button>
        ))}
        <input
          className="m-shortcut-char"
          aria-label="A character key"
          placeholder="a key"
          maxLength={1}
          value={NAMED.some(([k]) => k === key) ? '' : key}
          onChange={(e) => setKey(e.target.value.toLowerCase())}
          autoCapitalize="off"
          autoCorrect="off"
          spellCheck={false}
        />
      </div>
      <div className="m-chips">
        {NAMED.map(([k, label]) => (
          <button key={k} className={`m-chip small${key === k ? ' on' : ''}`} onClick={() => setKey(key === k ? '' : k)}>
            {label}
          </button>
        ))}
      </div>
      <div className="m-sheet-actions">
        <span className="mono">{key ? shortcutLabel(next) : 'Pick a key'}</span>
        <span className="m-spacer" />
        <button className="m-btn small primary" disabled={!key} onClick={add}>
          Add
        </button>
      </div>
    </div>
  )
}
