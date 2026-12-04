import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { IconClose, IconKeyboard, IconPointer, IconSettings, IconTouch, IconWindows } from '../components/icons'
import { mobileApi } from './api'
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
}

export interface DeskState {
  mode?: 'trackpad' | 'touch'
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
  const [sheet, setSheet] = useState(false)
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
  // the viewer sizes this view to the bar's height
  useEffect(() => {
    const el = root.current
    if (!el) return
    const tell = () => post({ t: 'height', h: Math.ceil(el.getBoundingClientRect().height) })
    const ro = new ResizeObserver(tell)
    ro.observe(el)
    tell()
    return () => ro.disconnect()
  }, [])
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
  const option = (name: string, on: boolean) => {
    optimistic((i) => ({ ...i, options: { ...i.options, [name]: on } }))
    post({ t: 'option', name, on })
  }

  const info = state.info ?? {}
  const can = (x: string) => !!info.can?.includes(x)
  const touch = state.mode === 'touch'
  const keyboardOn = kb !== 'none'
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
    <div className="m-desk" ref={root}>
      {sheet && (
        <div className="m-sheet">
          <div className="m-sheet-head">
            <b>Settings</b>
            <span className="muted small">{worker}</span>
            <span className="m-spacer" />
            <button className="m-icon small" aria-label="Close the settings" onClick={() => setSheet(false)}>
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
          <div className="m-sheet-actions">
            <button className="m-btn small" onClick={() => post({ t: 'cad' })}>
              Ctrl+Alt+Del
            </button>
            <span className="m-spacer" />
            <button className="m-btn small danger" onClick={() => post({ t: 'close' })}>
              Disconnect
            </button>
          </div>
        </div>
      )}
      <KeyBar keys={keys} ime={ime} desktop api={api} onMode={onMode} />
      {/* the keyboard up: no tabs (its hide button brings them back) - room for the picture */}
      {!keyboardOn && (
      <nav className="m-tabs">
        {tab(touch ? 'Touch' : 'Trackpad', touch ? <IconTouch size={20} /> : <IconPointer size={20} />, false, () => post({ t: 'mode' }))}
        {tab('All windows', <IconWindows size={20} />, false, () => post({ t: 'key', key: 'tab', mods: 'win' }))}
        {tab('Keyboard', <IconKeyboard size={20} />, keyboardOn, () => {
          setSheet(false)
          if (keyboardOn) api.current?.hide()
          else api.current?.show()
        })}
        {tab('Settings', <IconSettings size={20} />, sheet, () => {
          if (!sheet) api.current?.hide()
          setSheet(!sheet)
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
