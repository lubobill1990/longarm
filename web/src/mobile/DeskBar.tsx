import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { IconBack, IconClose, IconDesktop, IconKeyboard, IconKeyboardSwitch, IconMore, IconPiP, IconPointer, IconRotate, IconSettings, IconTouch, IconUpload, IconWindows } from '../components/icons'
import { mobileApi, sentName } from './api'
import { KeyBar, type KeyBarApi, type KeyMode } from './KeyBar'
import { desktopKeys, type DeskInput } from './keys'

// The native desktop viewer's bar (docs/mobile.md): a web view of its own
// along the bottom of the picture (#/desk/<worker>), so its keyboard is
// the terminal's (KeyBar: the phone's keyboard, the toolbar, the app's
// keyboard, compose). Four fingers swiped sideways switch screens or
// workspaces, up all windows, down the desktop (the viewer sends the swipe). A tab bar - the touch mode, all windows (Task View),
// the keyboard, settings; hidden while the keyboard is up - and the settings sheet: picture quality, the
// display, privacy mode, lock when leaving, Ctrl+Alt+Del, disconnect.
//
// It talks to the viewer by messages (post: WKScriptMessageHandler
// "longarmDesk" on iOS, the LongarmDesk JavaScript interface on Android);
// the viewer calls window.longarmDesk(state) with the touch mode and the
// desktop's settings (the core's DesktopInfo), and sizes the view to the
// height posted.

export interface DeskInfo {
  displays?: { index: number; name: string; width: number; height: number }[]
  display?: number
  can?: string[]
  options?: Record<string, boolean>
  quality?: string
  level?: string
  presets?: [string, string][]
  /** the worker's OS (NodeInfo.os): windows, darwin, linux */
  os?: string
  /** the limits over the quality (the core's prefs deskHeight, deskKbps): lines, kbit/s; 0 none */
  maxHeight?: number
  maxKbps?: number
}

/** The settings sheet's limits: the picture's lines at most, the stream's kbit/s at most (0: none). */
const HEIGHTS: [number, string][] = [[0, 'Full'], [1440, '1440p'], [1080, '1080p'], [720, '720p'], [540, '540p']]
const KBPS: [number, string][] = [[0, 'No limit'], [8000, '8 Mbit/s'], [4000, '4 Mbit/s'], [2000, '2 Mbit/s'], [1000, '1 Mbit/s'], [500, '500 kbit/s']]

export interface DeskState {
  mode?: 'trackpad' | 'touch'
  /** the phone is held sideways: the tabs go to a column on the right */
  landscape?: boolean
  info?: DeskInfo
  /** an event, not state: four fingers swiped sideways (1: to the left - the next; -1: back) */
  swipe?: number
  /** an event: four fingers swiped up (1: all windows, Win+Tab) or down (-1: the desktop, Win+D) */
  swipeUp?: number
}

type DeskMessage =
  | DeskInput
  | { t: 'ready' }
  | { t: 'height'; h: number }
  | { t: 'mode' }
  | { t: 'quality'; preset: string }
  | { t: 'option'; name: string; on: boolean }
  | { t: 'display'; index: number }
  | { t: 'cad' }
  | { t: 'keyboard' }
  | { t: 'side'; w: number }
  | { t: 'rotate' }
  | { t: 'pip' }
  | { t: 'note'; text: string }
  | { t: 'close' }

declare global {
  interface Window {
    longarmDesk?: (s: DeskState) => void
    LongarmDesk?: { post(json: string): void }
    webkit?: { messageHandlers?: Record<string, { postMessage(m: unknown): void }> }
  }
}

/** post: a message to the native viewer. */
export function post(m: DeskMessage) {
  const ios = window.webkit?.messageHandlers?.longarmDesk
  if (ios) ios.postMessage(m)
  else window.LongarmDesk?.post(JSON.stringify(m))
}

export function DeskBar({ worker }: { worker: string }) {
  const [state, setState] = useState<DeskState>({})
  // what is open over the tabs: the actions row, the system's shortcuts, the settings
  const [panel, setPanel] = useState<'none' | 'actions' | 'shortcuts' | 'settings'>('none')
  const [kb, setKb] = useState<KeyMode>('none')
  const ime = useRef<HTMLInputElement>(null)
  const api = useRef<KeyBarApi>(undefined)
  const root = useRef<HTMLDivElement>(null)
  const keys = useMemo(() => desktopKeys(post), [])

  // the page shows through to the picture
  useLayoutEffect(() => {
    document.documentElement.classList.add('m-desk-page')
    return () => document.documentElement.classList.remove('m-desk-page')
  }, [])
  // the viewer's state, merged; it sends it again on ready
  useEffect(() => {
    window.longarmDesk = (s) => {
      if (s.swipe) return swipeRef.current(s.swipe)
      if (s.swipeUp) {
        // as a Windows touchpad's four fingers: up all windows, down the desktop
        post(s.swipeUp > 0 ? { t: 'key', key: 'tab', mods: 'win' } : { t: 'key', key: 'd', mods: 'win' })
        post({ t: 'note', text: s.swipeUp > 0 ? 'All windows' : 'The desktop (again: the windows back)' })
        return
      }
      setState((cur) => ({ ...cur, ...s, info: s.info ?? cur.info }))
    }
    post({ t: 'ready' })
    return () => {
      window.longarmDesk = undefined
    }
  }, [])
  // sideways with nothing open, the tabs are a column on the right (the
  // picture keeps the height); the viewer sizes this view to the bar: its
  // width as a column, else its height along the bottom
  const side = !!state.landscape && kb === 'none' && panel === 'none'
  const sideRef = useRef(side)
  sideRef.current = side
  useEffect(() => {
    const el = root.current
    if (!el) return
    const tell = () => {
      const r = el.getBoundingClientRect()
      post(sideRef.current ? { t: 'side', w: Math.ceil(r.width) } : { t: 'height', h: Math.ceil(r.height) })
    }
    const ro = new ResizeObserver(tell)
    ro.observe(el)
    tell()
    return () => ro.disconnect()
  }, [side])
  const onMode = useCallback((m: KeyMode) => {
    setKb(m)
    // Android's WebView doesn't raise the keyboard for a script's focus: the viewer does
    if (m === 'system') post({ t: 'keyboard' })
  }, [])
  // a setting shows at once; the desktop's Info confirms it
  const optimistic = (change: (i: DeskInfo) => DeskInfo) => setState((cur) => ({ ...cur, info: change(cur.info ?? {}) }))
  // four fingers swipe between screens (when there are several) or
  // workspaces (Win+Ctrl+arrow): the setting, kept by the core
  const [four, setFour] = useState<'screens' | 'workspaces'>('screens')
  useEffect(() => {
    mobileApi
      .prefs()
      .then((p) => p.fourFingers === 'workspaces' && setFour('workspaces'))
      .catch(() => {})
  }, [])
  const chooseFour = (v: 'screens' | 'workspaces') => {
    setFour(v)
    mobileApi.setPrefs({ fourFingers: v === 'screens' ? '' : v }).catch(() => {})
  }
  const swipeRef = useRef<(dir: number) => void>(() => {})
  swipeRef.current = (dir) => {
    const ds = state.info?.displays ?? []
    if (four === 'screens' && ds.length > 1) {
      const at = Math.max(0, ds.findIndex((d) => d.index === state.info?.display))
      const n = (at + dir + ds.length) % ds.length
      optimistic((i) => ({ ...i, display: ds[n].index }))
      post({ t: 'display', index: ds[n].index })
      post({ t: 'note', text: `Screen ${n + 1} of ${ds.length}` })
      return
    }
    post({ t: 'key', key: dir > 0 ? 'right' : 'left', mods: 'ctrl,win' })
    post({ t: 'note', text: dir > 0 ? 'Next workspace' : 'Previous workspace' })
  }
  // Send file: from the phone to the computer's Downloads (a time added to
  // the name: nothing there is overwritten); notes over the picture say how it goes
  const fileInput = useRef<HTMLInputElement>(null)
  const sendFiles = async (files: FileList | null) => {
    const list = Array.from(files ?? [])
    for (const [i, f] of list.entries()) {
      post({ t: 'note', text: `Sending ${f.name}${list.length > 1 ? ` (${i + 1} of ${list.length})` : ''}…` })
      try {
        const r = await mobileApi.upload(worker, `Downloads/${sentName(f.name)}`, f)
        post({ t: 'note', text: `Saved to ${r.path}` })
      } catch (e) {
        post({ t: 'note', text: `${f.name} not sent: ${e instanceof Error ? e.message : String(e)}` })
      }
    }
  }
  const option = (name: string, on: boolean) => {
    optimistic((i) => ({ ...i, options: { ...i.options, [name]: on } }))
    post({ t: 'option', name, on })
  }

  const info = state.info ?? {}
  const can = (x: string) => !!info.can?.includes(x)
  // a limit: kept by the core (prefs), which asks the open desktop for it at once
  const limit = (l: { maxHeight?: number; maxKbps?: number }) => {
    optimistic((i) => ({ ...i, ...l }))
    const p: Record<string, string> = {}
    if (l.maxHeight !== undefined) p.deskHeight = l.maxHeight ? String(l.maxHeight) : ''
    if (l.maxKbps !== undefined) p.deskKbps = l.maxKbps ? String(l.maxKbps) : ''
    mobileApi.setPrefs(p).catch(() => {})
  }
  const touch = state.mode === 'touch'
  const keyboardOn = kb !== 'none'
  // a button of the actions row: an icon (or keys) over its name
  const action = (label: string, icon: React.ReactNode, act: () => void, cls?: string, key?: string) => (
    <button key={key ?? label} className={`m-action${cls ? ' ' + cls : ''}`} onPointerDown={(e) => e.preventDefault()} onClick={act}>
      <span className="m-action-icon">{icon}</span>
      <span>{label}</span>
    </button>
  )
  const tab = (label: string, icon: React.ReactNode, on: boolean, act: () => void) => (
    <button
      className={`m-tab${on ? ' on' : ''}`}
      onPointerDown={(e) => e.preventDefault()}
      onMouseDown={(e) => e.preventDefault()}
      onClick={act}
    >
      {icon}
      <span>{label}</span>
    </button>
  )

  return (
    <div className={`m-desk${side ? ' side' : ''}`} ref={root}>
      {panel === 'settings' && (
        <div className="m-sheet">
          <div className="m-sheet-head">
            <b>Settings</b>
            <span className="muted small">{worker}</span>
            <span className="m-spacer" />
            <button className="m-icon small" aria-label="Close the settings" onClick={() => setPanel('none')}>
              <IconClose size={14} />
            </button>
          </div>
          {can('quality') && (info.presets?.length ?? 0) > 0 && (
            <div className="m-sheet-row">
              <div className="m-sheet-label">
                Picture quality{info.quality === 'auto' && info.level ? <span className="muted"> · now {info.level}</span> : null}
              </div>
              <div className="m-chips">
                {info.presets!.map(([name, label]) => (
                  <button key={name} className={`m-chip${info.quality === name ? ' on' : ''}`} title={label} onClick={() => {
                      optimistic((i) => ({ ...i, quality: name, level: '' }))
                      post({ t: 'quality', preset: name })
                    }}>
                    {name.charAt(0).toUpperCase() + name.slice(1)}
                  </button>
                ))}
              </div>
            </div>
          )}
          {can('limits') && (
            <>
              <div className="m-sheet-row">
                <div className="m-sheet-label">Resolution <span className="muted">· at most, over the quality</span></div>
                <div className="m-chips">
                  {HEIGHTS.map(([h, label]) => (
                    <button key={h} className={`m-chip${(info.maxHeight ?? 0) === h ? ' on' : ''}`} onClick={() => limit({ maxHeight: h })}>
                      {label}
                    </button>
                  ))}
                </div>
              </div>
              <div className="m-sheet-row">
                <div className="m-sheet-label">Bandwidth <span className="muted">· at most</span></div>
                <div className="m-chips">
                  {KBPS.map(([k, label]) => (
                    <button key={k} className={`m-chip${(info.maxKbps ?? 0) === k ? ' on' : ''}`} onClick={() => limit({ maxKbps: k })}>
                      {label}
                    </button>
                  ))}
                </div>
              </div>
            </>
          )}
          {(info.displays?.length ?? 0) > 1 && (
            <div className="m-sheet-row">
              <div className="m-sheet-label">Display</div>
              <div className="m-chips">
                {info.displays!.map((d) => (
                  <button key={d.index} className={`m-chip${info.display === d.index ? ' on' : ''}`} onClick={() => post({ t: 'display', index: d.index })}>
                    {d.index + 1} · {d.width}×{d.height}
                  </button>
                ))}
              </div>
            </div>
          )}
          {can('privacy') && (
            <Toggle label="Privacy mode" note="The worker's own screen shows black" on={!!info.options?.privacy} set={(on) => option('privacy', on)} />
          )}
          <div className="m-sheet-row">
            <div className="m-sheet-label">
              Four fingers, swiped sideways <span className="muted">· {four === 'screens' && (info.displays?.length ?? 0) < 2 ? 'one screen here: workspaces' : 'switch'}</span>
            </div>
            <div className="m-chips">
              <button className={`m-chip${four === 'screens' ? ' on' : ''}`} onClick={() => chooseFour('screens')}>
                Screens
              </button>
              <button className={`m-chip${four === 'workspaces' ? ' on' : ''}`} onClick={() => chooseFour('workspaces')}>
                Workspaces
              </button>
            </div>
          </div>
          {can('lock_on_leave') && (
            <Toggle label="Lock when I leave" note="The worker locks when this viewer disconnects" on={!!info.options?.lock_on_leave} set={(on) => option('lock_on_leave', on)} />
          )}
        </div>
      )}
      {panel === 'actions' && (
        <div className="m-actions-row" role="toolbar" aria-label="Actions">
          {action('Exit', <IconClose size={20} />, () => post({ t: 'close' }), 'danger')}
          {action('Rotate', <IconRotate size={20} />, () => post({ t: 'rotate' }))}
          {action('Floating window', <IconPiP size={20} />, () => {
            setPanel('none')
            post({ t: 'pip' })
          })}
          {(info.displays?.length ?? 0) > 1 && action('Next screen', <IconDesktop size={20} />, () => swipeRef.current(1))}
          {action('Send file', <IconUpload size={20} />, () => fileInput.current?.click())}
          {action('Shortcuts', <IconKeyboardSwitch size={20} />, () => setPanel('shortcuts'))}
          {action('Settings', <IconSettings size={20} />, () => setPanel('settings'))}
        </div>
      )}
      {panel === 'shortcuts' && (
        <div className="m-actions-row" role="toolbar" aria-label="System shortcuts">
          {action('Back', <IconBack size={20} />, () => setPanel('actions'))}
          {shortcutsFor(info.os).map((s) => action(s.label, <span className="m-sc-keys">{s.keys}</span>, () => (s.cad ? post({ t: 'cad' }) : post({ t: 'key', key: s.key, mods: s.mods })), undefined, s.label))}
        </div>
      )}
      <input ref={fileInput} type="file" multiple hidden onChange={(e) => {
        void sendFiles(e.target.files)
        e.target.value = ''
      }} />
      <KeyBar keys={keys} ime={ime} desktop api={api} onMode={onMode} />
      {/* the keyboard up: no tabs (its hide button brings them back) - room for the picture */}
      {!keyboardOn && (
      <nav className={`m-tabs${side ? ' side' : ''}`}>
        {tab(touch ? 'Touch' : 'Trackpad', touch ? <IconTouch size={20} /> : <IconPointer size={20} />, false, () => post({ t: 'mode' }))}
        {tab('All windows', <IconWindows size={20} />, false, () => post({ t: 'key', key: 'tab', mods: 'win' }))}
        {tab('Keyboard', <IconKeyboard size={20} />, keyboardOn, () => {
          setPanel('none')
          if (keyboardOn) api.current?.hide()
          else api.current?.show()
        })}
        {tab('Actions', <IconMore size={20} />, panel !== 'none', () => {
          if (panel === 'none') api.current?.hide()
          setPanel(panel === 'none' ? 'actions' : 'none')
        })}
      </nav>
      )}
    </div>
  )
}

function Toggle({ label, note, on, set }: { label: string; note: string; on: boolean; set: (on: boolean) => void }) {
  return (
    <label className="m-toggle">
      <span>
        <span>{label}</span>
        <span className="muted small">{note}</span>
      </span>
      <input type="checkbox" className="switch" checked={on} onChange={(e) => set(e.target.checked)} />
    </label>
  )
}

interface SysShortcut {
  label: string
  /** how it reads: the keys */
  keys: string
  key: string
  mods: string
  /** Ctrl+Alt+Del: the secure attention sequence, not keys */
  cad?: boolean
}

/**
 * shortcutsFor: the system shortcuts of the worker's OS (NodeInfo.os) - on
 * a Mac the Windows key is Command, Alt is Option (internal/screen
 * mackeys.go).
 */
export function shortcutsFor(os?: string): SysShortcut[] {
  const k = (label: string, keys: string, key: string, mods = ''): SysShortcut => ({ label, keys, key, mods })
  if (os === 'darwin')
    return [
      k('Spotlight', '⌘ Space', 'space', 'win'),
      k('Switch app', '⌘ Tab', 'tab', 'win'),
      k('Mission Control', '⌃ ↑', 'up', 'ctrl'),
      k('Close window', '⌘ W', 'w', 'win'),
      k('Quit app', '⌘ Q', 'q', 'win'),
      k('Force quit', '⌥⌘ Esc', 'esc', 'alt,win'),
      k('Screenshot', '⇧⌘ 4', '4', 'shift,win'),
      k('Lock screen', '⌃⌘ Q', 'q', 'ctrl,win'),
    ]
  if (os === 'linux')
    return [
      k('Activities', 'Super', 'win'),
      k('Switch window', 'Alt Tab', 'tab', 'alt'),
      k('Close window', 'Alt F4', 'f4', 'alt'),
      k('Terminal', 'Ctrl Alt T', 't', 'ctrl,alt'),
      k('Lock screen', 'Super L', 'l', 'win'),
    ]
  return [
    { label: 'Ctrl+Alt+Del', keys: 'Ctrl Alt Del', key: '', mods: '', cad: true },
    k('Task Manager', 'Ctrl ⇧ Esc', 'esc', 'ctrl,shift'),
    k('Switch window', 'Alt Tab', 'tab', 'alt'),
    k('Close window', 'Alt F4', 'f4', 'alt'),
    k('Desktop', 'Win D', 'd', 'win'),
    k('Explorer', 'Win E', 'e', 'win'),
    k('Run', 'Win R', 'r', 'win'),
    k('Screenshot', 'Win ⇧ S', 's', 'shift,win'),
    k('Lock', 'Win L', 'l', 'win'),
    k('Settings', 'Win I', 'i', 'win'),
  ]
}
