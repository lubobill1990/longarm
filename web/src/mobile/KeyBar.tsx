import { useEffect, useRef, useState, type MutableRefObject, type ReactNode } from 'react'
import { IconArrow, IconBackspace, IconClose, IconCompose, IconEnter, IconImage, IconKeyboard, IconKeyboardSwitch, IconPaste, IconPlus } from '../components/icons'
import type { KeyTarget, Mods } from './keys'
import { modsOf, ShortcutEditor, shortcutLabel, useShortcuts } from './Shortcuts'

// The keyboard on a phone (docs/mobile.md), for the terminal and - in the
// native viewer's DeskBar - the remote desktop (keys: what it types into):
//
// - the phone's own keyboard types straight into the terminal (the toolbar's
//   keyboard button brings it up; a tap on the terminal doesn't): an
//   invisible input sends what is typed as it goes (an IME's composition -
//   pinyin - when it is committed) and keeps itself empty;
// - a toolbar over it: arrows, Enter, Esc, Tab, Ctrl for the next key,
//   Ctrl+C, paste (these scroll sideways; a tap keeps the phone's keyboard
//   up); at its right end a compose box (type or paste a whole text, send
//   it at once), the app's own keyboard, hide; the user's own keys and +
//   to add them at the end of the keys (Shortcuts.tsx);
// - the app's own keyboard, two pages to swipe between - signs, digits and
//   letters; Esc, F1-F12, Ins / Del, Home / End, PgUp / PgDn, arrows - with
//   Ctrl, Shift and Alt (the desktop: and Win) for the next key (Lock:
//   until tapped again).
//
// The desktop's shows nothing while hidden (its tab bar has the keyboard
// button: api.show).

export type KeyMode = 'none' | 'system' | 'keys' | 'compose' | 'shortcuts'
type Mode = KeyMode

export interface KeyBarApi {
  show(): void
  hide(): void
}

// a sentinel in the input: Backspace on an empty input sends no event on
// some Android keyboards
const SENTINEL = ' '

export function KeyBar({
  keys,
  ime,
  desktop,
  api,
  onMode,
  upload,
}: {
  keys: KeyTarget
  ime: MutableRefObject<HTMLInputElement | null>
  desktop?: boolean
  api?: MutableRefObject<KeyBarApi | undefined>
  onMode?: (m: KeyMode) => void
  /** an image to the worker (the terminal): its path there, pasted - Claude Code and Copilot CLI take an image by its path */
  upload?: (f: File) => Promise<string>
}) {
  const [mode, setModeState] = useState<Mode>('none')
  const [mods, setMods] = useState<Mods>({})
  const [locked, setLocked] = useState<Mods>({}) // a double tap: held until tapped again
  const [caps, setCaps] = useState(false)
  const [text, setText] = useState('')
  const [pasteHint, setPasteHint] = useState(false) // compose opened for a paste the page can't read itself
  const [shortcuts, setShortcuts] = useShortcuts()
  const imageInput = useRef<HTMLInputElement>(null)
  const [sending, setSending] = useState('')
  const sendImages = async (files: FileList | null) => {
    if (!files || !upload) return
    for (const f of Array.from(files)) {
      setSending(`sending ${f.name}…`)
      try {
        const p = await upload(f)
        keys.paste(p + ' ')
        setSending('')
      } catch (e) {
        setSending(`${f.name}: ${e instanceof Error ? e.message : String(e)}`)
      }
    }
  }
  const modsRef = useRef(mods)
  modsRef.current = mods
  const lockedRef = useRef(locked)
  lockedRef.current = locked
  const lastTap = useRef({ k: '', t: 0 })
  const modeRef = useRef(mode)
  modeRef.current = mode
  // the mode now (the ref at once: a button's refocus reads it before the render)
  const setMode = (m: Mode) => {
    modeRef.current = m
    setModeState(m)
  }
  useEffect(() => onMode?.(mode), [mode, onMode])

  /** the modifiers for this key: a tapped one lasts this key, a locked one stays */
  const take = (): Mods => {
    const m = modsRef.current
    const l = lockedRef.current
    lastTap.current = { k: '', t: 0 } // a key between: two taps aren't a double
    if ((['ctrl', 'alt', 'shift', 'win'] as const).some((k) => m[k] && !l[k])) setMods({ ...l })
    return m
  }
  // a modifier as on a phone's keyboard: a tap for the next key, a double
  // tap locks it, a tap when it's on turns it off
  const toggle = (k: keyof Mods) => {
    const now = Date.now()
    const double = lastTap.current.k === k && now - lastTap.current.t < 400
    lastTap.current = { k, t: double ? 0 : now }
    const on = double || !(modsRef.current[k] || lockedRef.current[k])
    const lock = double
    modsRef.current = { ...modsRef.current, [k]: on }
    lockedRef.current = { ...lockedRef.current, [k]: lock }
    setMods(modsRef.current)
    setLocked(lockedRef.current)
  }
  // on as the finger comes down (held or let go, it is on), not when it lifts
  const mod = (label: string, k: keyof Mods) => btn(label, () => toggle(k), { on: mods[k], cls: locked[k] ? 'locked' : undefined, title: 'A tap: for the next key. A double tap: locked.', press: true })

  // the invisible input: what the phone's keyboard types
  useEffect(() => {
    const el = ime.current
    if (!el) return
    let composing = false
    const reset = () => {
      el.value = SENTINEL
      el.setSelectionRange(1, 1)
    }
    const typed = (s: string) => {
      keys.text(s, take())
    }
    const onBefore = (e: InputEvent) => {
      if (composing || e.isComposing) return
      switch (e.inputType) {
        case 'insertText':
        case 'insertReplacementText':
          if (e.data) typed(e.data)
          break
        case 'insertLineBreak':
        case 'insertParagraph':
          keys.key('enter', {})
          break
        case 'deleteContentBackward':
          keys.key('backspace', take())
          break
        case 'insertFromPaste':
        case 'insertFromDrop':
          return // the paste event
        default:
          return
      }
      e.preventDefault()
      reset()
    }
    const onKey = (e: KeyboardEvent) => {
      if (composing || e.isComposing) return
      const named: Record<string, string> = { Enter: 'enter', Escape: 'esc', Tab: 'tab', ArrowUp: 'up', ArrowDown: 'down', ArrowLeft: 'left', ArrowRight: 'right', Home: 'home', End: 'end', PageUp: 'pgup', PageDown: 'pgdn', Delete: 'del' }
      const k = named[e.key]
      if (!k) return
      keys.key(k, { ...take(), ctrl: e.ctrlKey || undefined, alt: e.altKey || undefined, shift: e.shiftKey || undefined })
      e.preventDefault()
    }
    const onCompStart = () => (composing = true)
    const onCompEnd = (e: CompositionEvent) => {
      composing = false
      if (e.data) typed(e.data)
      setTimeout(reset, 0) // after the keyboard committed it
    }
    const onInput = () => {
      // what beforeinput didn't take (older WebViews): send it, empty the field
      if (composing) return
      const v = el.value.startsWith(SENTINEL) ? el.value.slice(SENTINEL.length) : el.value
      if (v) typed(v)
      else if (el.value === '') keys.key('backspace', take()) // the sentinel went: a Backspace
      reset()
    }
    const onPaste = (e: ClipboardEvent) => {
      const t = e.clipboardData?.getData('text')
      if (t) keys.paste(t)
      e.preventDefault()
    }
    const onFocus = () => {
      reset()
      setMode('system')
    }
    // The keyboard goes by the key bar's buttons only (they change the mode
    // first): a blur while it is up - a tap that took the focus (iOS, the
    // terminal's own hidden textarea) - takes the focus back at once, in
    // the same tap, so the keyboard stays. Not when the app goes away.
    const onBlur = () => {
      if (modeRef.current !== 'system') return
      if (document.visibilityState === 'visible' && el.isConnected) {
        el.focus()
        if (document.activeElement === el) return
      }
      setMode('none')
    }
    el.addEventListener('beforeinput', onBefore)
    el.addEventListener('keydown', onKey)
    el.addEventListener('compositionstart', onCompStart)
    el.addEventListener('compositionend', onCompEnd)
    el.addEventListener('input', onInput)
    el.addEventListener('paste', onPaste)
    el.addEventListener('focus', onFocus)
    el.addEventListener('blur', onBlur)
    return () => {
      el.removeEventListener('beforeinput', onBefore)
      el.removeEventListener('keydown', onKey)
      el.removeEventListener('compositionstart', onCompStart)
      el.removeEventListener('compositionend', onCompEnd)
      el.removeEventListener('input', onInput)
      el.removeEventListener('paste', onPaste)
      el.removeEventListener('focus', onFocus)
      el.removeEventListener('blur', onBlur)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ime, keys])

  const key = (name: string) => () => keys.key(name, take())
  const char = (lower: string, upper: string) => () => {
    const m = take()
    const shifted = !!m.shift !== (caps && /^[a-z]$/.test(lower))
    keys.char(lower, upper, { ...m, shift: shifted })
  }
  const systemKeyboard = () => {
    setMode('system')
    ime.current?.focus()
  }
  const appKeyboard = () => {
    setMode('keys') // first: the blur that follows is ours
    ime.current?.blur()
  }
  const hide = () => {
    setMode('none') // first: the blur that follows is ours
    ime.current?.blur()
  }
  if (api) api.current = { show: () => systemKeyboard(), hide: () => hide() }
  const pasteClipboard = async () => {
    try {
      const t = await navigator.clipboard.readText()
      if (t) keys.paste(t)
    } catch {
      setPasteHint(true)
      setMode('compose') // no clipboard access here: paste into the box
    }
  }

  // a button that doesn't take the focus (the phone's keyboard stays up:
  // no focus moves on pointer or mouse down - iOS moves it on the latter -
  // and should it go anyway, it comes back); an icon's is round
  // (opts.round), a word's a rounded rectangle
  // opts.press: it acts as the finger comes down, not on the click after it
  // lifts (a modifier); a keyboard's Enter / Space still clicks it
  const btn = (label: string, onClick: () => void, opts: { on?: boolean; wide?: number; cls?: string; title?: string; icon?: ReactNode; round?: boolean; press?: boolean } = {}) => (
    <button
      key={label + (opts.cls ?? '')}
      className={`m-key${opts.on ? ' on' : ''}${opts.round ? ' round' : ''}${opts.cls ? ' ' + opts.cls : ''}`}
      style={opts.wide ? { flex: opts.wide } : undefined}
      title={opts.title}
      aria-label={opts.icon ? label : undefined}
      onPointerDown={(e) => {
        e.preventDefault()
        if (opts.press && e.button === 0) act(onClick)
      }}
      onMouseDown={(e) => e.preventDefault()}
      onClick={(e) => {
        if (opts.press && e.detail !== 0) return // done on the press (a keyboard's click has no detail)
        act(onClick)
      }}
    >
      {opts.icon ?? label}
    </button>
  )
  // a key's action; the phone's keyboard stays up when it was
  const act = (onClick: () => void) => {
    const keep = modeRef.current === 'system'
    onClick()
    if (keep && modeRef.current === 'system' && document.activeElement !== ime.current) ime.current?.focus()
  }
  const arrow = (dir: 'up' | 'down' | 'left' | 'right', round = false) => btn(dir, key(dir), { icon: <IconArrow dir={dir} size={18} />, round, cls: round ? '' : 'ar' })
  const back = (wide?: number) => btn('Backspace', key('backspace'), { icon: <IconBackspace size={20} />, wide, cls: 'bs' })
  const modsRow = (
    <div className="m-krow">
      {mod('Ctrl', 'ctrl')}
      {mod('Shift', 'shift')}
      {mod('Alt', 'alt')}
      {desktop && mod('Win', 'win')}
    </div>
  )
  const up = mods.shift
  const signs: [string, string][] = [
    ['-', '_'],
    ['=', '+'],
    ['[', '{'],
    [']', '}'],
    ['\\', '|'],
    [';', ':'],
    ["'", '"'],
    [',', '<'],
    ['.', '>'],
    ['/', '?'],
  ]
  const digits: [string, string][] = [
    ['1', '!'],
    ['2', '@'],
    ['3', '#'],
    ['4', '$'],
    ['5', '%'],
    ['6', '^'],
    ['7', '&'],
    ['8', '*'],
    ['9', '('],
    ['0', ')'],
  ]
  const letters = (row: string) =>
    row.split('').map((c) => {
      const big = !!up !== caps
      return btn(big ? c.toUpperCase() : c, char(c, c.toUpperCase()), { cls: 'ch' })
    })
  const dual = (pairs: [string, string][]) => pairs.map(([l, u]) => btn(up ? u : l, char(l, u), { cls: 'ch' }))

  return (
    <div className="m-keybar" data-mode={mode} data-bare={desktop && mode === 'none' ? '' : undefined}>
      <input
        ref={ime}
        className="m-ime"
        aria-label={desktop ? 'desktop input' : 'terminal input'}
        autoCapitalize="off"
        autoCorrect="off"
        autoComplete="off"
        spellCheck={false}
        enterKeyHint="enter"
        defaultValue={SENTINEL}
      />
      {upload && <input ref={imageInput} type="file" accept="image/*" multiple hidden onChange={(e) => {
        void sendImages(e.target.files)
        e.target.value = ''
      }} />}
      {sending && <div className="m-sending muted small">{sending}</div>}
      {mode === 'shortcuts' && <ShortcutEditor list={shortcuts} set={setShortcuts} desktop={desktop} onClose={() => setMode('none')} />}
      {mode === 'compose' && (
        // a bubble: the text, cancel at its bottom left, send at its bottom right
        <div className="m-compose">
          <textarea autoFocus value={text} onChange={(e) => setText(e.target.value)} placeholder={pasteHint ? 'Paste here: touch and hold, then Paste' : desktop ? 'Type or paste, then send it to the desktop' : 'Type or paste, then send it to the terminal'} rows={3} />
          <div className="m-compose-actions">
            <button className="m-icon small" aria-label="Cancel" onClick={() => {
              setPasteHint(false)
              setMode('none')
            }}>
              <IconClose size={14} />
            </button>
            <span className="m-spacer" />
            {/* Insert: the text alone (look it over, Enter runs it); Send: and Enter */}
            <button
              className="m-btn small"
              disabled={!text}
              onClick={() => {
                keys.paste(text)
                setText('')
                setPasteHint(false)
                systemKeyboard() // on typing (Enter runs it)
              }}
            >
              Insert
            </button>
            <button
              className="m-btn small primary"
              disabled={!text}
              onClick={() => {
                keys.paste(text)
                keys.key('enter', {})
                setText('')
                setPasteHint(false)
                setMode('none')
              }}
            >
              Send ↵
            </button>
          </div>
        </div>
      )}
      {!(desktop && mode === 'none') && (
      <div className="m-keys">
        {/* the scroller is taller than its clip: iOS shows its scroll bar anyway */}
        <div className="m-keys-clip">
          <div className="m-keys-scroll">
            {arrow('up')}
            {arrow('down')}
            {arrow('left')}
            {arrow('right')}
            {btn('Enter', key('enter'), { icon: <IconEnter size={18} /> })}
            {btn('Esc', key('esc'))}
            {btn('Tab', key('tab'))}
            {mod('Ctrl', 'ctrl')}
            {desktop && mod('Win', 'win')}
            {btn('Ctrl+C', () => keys.key('c', { ctrl: true }))}
            {shortcuts.map((sc) => btn(shortcutLabel(sc), () => keys.key(sc.key, modsOf(sc)), { cls: 'mine' }))}
            {btn('Compose', () => setMode(mode === 'compose' ? 'none' : 'compose'), { icon: <IconCompose size={19} />, round: true, on: mode === 'compose', title: 'Compose: type or paste a text, send it at once' })}
            {btn('Paste', pasteClipboard, { icon: <IconPaste size={18} />, round: true, title: "Paste the phone's clipboard" })}
            {upload && btn('Image', () => imageInput.current?.click(), { icon: <IconImage size={18} />, round: true, title: 'An image from the phone: sent to the computer, its path pasted (Claude Code, Copilot CLI take it)' })}
            {btn('Your keys', () => {
              setMode(mode === 'shortcuts' ? 'none' : 'shortcuts') // first: the blur that follows is ours
              ime.current?.blur()
            }, { icon: <IconPlus size={18} />, round: true, on: mode === 'shortcuts', title: 'Add your own keys: a key or a combination (Ctrl+R, F5…)' })}
          </div>
        </div>
        <div className="m-keys-fixed">
          {btn('Switch keyboard', mode === 'keys' ? systemKeyboard : appKeyboard, { icon: <IconKeyboardSwitch size={20} />, round: true, on: mode === 'keys', title: "The phone's keyboard / the function keys" })}
          {mode !== 'none'
            ? btn('Hide the keyboard', hide, { icon: <IconKeyboard chevron="down" size={20} />, round: true })
            : btn('Show the keyboard', systemKeyboard, { icon: <IconKeyboard chevron="up" size={20} />, round: true })}
        </div>
      </div>
      )}
      {mode === 'keys' && (
        <div className="m-kpages">
          <div className="m-kpage">
            {modsRow}
            <div className="m-krow">{dual(signs)}</div>
            <div className="m-krow">{dual(digits)}</div>
            <div className="m-krow">{letters('qwertyuiop')}</div>
            <div className="m-krow">
              {letters('asdfghjkl')}
              {back(1.4)}
            </div>
            <div className="m-krow">
              {letters('zxcvbnm')}
              {btn('Space', char(' ', ' '), { wide: 3 })}
              {btn('Enter', key('enter'), { wide: 2 })}
            </div>
          </div>
          <div className="m-kpage">
            {modsRow}
            <div className="m-krow">
              {btn('Esc', key('esc'))}
              {btn('Tab', key('tab'))}
              {btn(up ? '~' : '`', char('`', '~'))}
              {btn('Caps', () => setCaps((c) => !c), { on: caps })}
              {btn('Ins', key('ins'))}
              {btn('Del', key('del'))}
            </div>
            <div className="m-krow">
              {btn('F1', key('f1'))}
              {btn('F2', key('f2'))}
              {btn('F3', key('f3'))}
              {btn('Home', key('home'))}
              {arrow('up')}
              {btn('End', key('end'))}
            </div>
            <div className="m-krow">
              {btn('F4', key('f4'))}
              {btn('F5', key('f5'))}
              {btn('F6', key('f6'))}
              {arrow('left')}
              {arrow('down')}
              {arrow('right')}
            </div>
            <div className="m-krow">
              {btn('F7', key('f7'))}
              {btn('F8', key('f8'))}
              {btn('F9', key('f9'))}
              {btn('PgUp', key('pgup'))}
              {btn('PgDn', key('pgdn'))}
              {back()}
            </div>
            <div className="m-krow">
              {btn('F10', key('f10'))}
              {btn('F11', key('f11'))}
              {btn('F12', key('f12'))}
              {btn('Space', char(' ', ' '), { wide: 1 })}
              {btn('Enter', key('enter'), { wide: 2 })}
            </div>
          </div>
        </div>
      )}
      {mode === 'keys' && <div className="m-kdots muted small">swipe for the other page</div>}
    </div>
  )
}
