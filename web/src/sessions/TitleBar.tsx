import { useEffect, useState, type MouseEvent, type ReactNode } from 'react'
import { trayApi } from '../api/local'
import { wailsMessage } from '../lib/wails'

/**
 * In the tray's Sessions window, which on Windows is frameless (WebView2):
 * the page draws the title bar. Not in a browser (it has its own) nor in a
 * macOS / Linux window (native frames).
 */
export function framed(): boolean {
  return !!(window as unknown as { chrome?: { webview?: unknown } }).chrome?.webview
}

// what a press on the bar leaves to the element under it
const INTERACTIVE = 'button, input, select, textarea, a, [draggable="true"], [role="tab"], .ctx-backdrop'

/** A press on the bar itself (not a control, not a scrollbar). */
function onBar(e: MouseEvent): boolean {
  const el = e.target as HTMLElement
  if (e.button !== 0 || el.closest(INTERACTIVE)) return false
  const { offsetX = 0, offsetY = 0 } = e.nativeEvent
  return offsetX <= el.clientWidth && offsetY <= el.clientHeight
}

/**
 * The Sessions window's title bar (docs/agent-sessions-ui.md section 5):
 * its content (children) across the top, the window's minimise,
 * maximise / restore and close at the right. The bar moves the window
 * (Wails' "wails:drag" once the pressed mouse moves, as Wails' own runtime
 * does: a double click still reaches the page and maximises or restores);
 * the window's edges resize it (Edges). Close hides the window.
 */
export function TitleBar({ children }: { children: ReactNode }) {
  const [maximised, setMaximised] = useState(false)
  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined
    const ask = () => trayApi.sessionsWindow().then((s) => setMaximised(s.maximised), () => {})
    // maximised or restored by Windows too (Win+Up, snapping): it resizes
    const onResize = () => {
      clearTimeout(t)
      t = setTimeout(ask, 150)
    }
    ask()
    window.addEventListener('resize', onResize)
    return () => {
      clearTimeout(t)
      window.removeEventListener('resize', onResize)
    }
  }, [])
  const act = (action: 'minimise' | 'toggle-maximise' | 'close') =>
    trayApi.sessionsWindowAction(action).then((s) => setMaximised(s.maximised), () => {})
  return (
    <>
      <header
        className={`sessions-titlebar ${maximised ? 'maximised' : ''}`}
        data-testid="titlebar"
        onMouseDown={(e) => onBar(e) && dragOnMove()}
        onDoubleClick={(e) => onBar(e) && act('toggle-maximise')}
      >
        {children}
        <span className="titlebar-fill" />
        <div className="wincaps">
          <button className="wincap" aria-label="Minimize" title="Minimize" onClick={() => act('minimise')}>
            <svg width="10" height="10" viewBox="0 0 10 10" aria-hidden="true" shapeRendering="crispEdges">
              <path d="M0 5.5h10" />
            </svg>
          </button>
          <button className="wincap" aria-label={maximised ? 'Restore' : 'Maximize'} title={maximised ? 'Restore' : 'Maximize'} onClick={() => act('toggle-maximise')}>
            {maximised ? (
              <svg width="10" height="10" viewBox="0 0 10 10" aria-hidden="true" shapeRendering="crispEdges">
                <path d="M0.5 2.5h7v7h-7z M2.5 2.5v-2h7v7h-2" />
              </svg>
            ) : (
              <svg width="10" height="10" viewBox="0 0 10 10" aria-hidden="true" shapeRendering="crispEdges">
                <path d="M0.5 0.5h9v9h-9z" />
              </svg>
            )}
          </button>
          <button className="wincap close" aria-label="Close" title="Close" onClick={() => act('close')}>
            <svg width="10" height="10" viewBox="0 0 10 10" aria-hidden="true">
              <path d="M0.5 0.5l9 9M9.5 0.5l-9 9" />
            </svg>
          </button>
        </div>
      </header>
      {!maximised && <Edges />}
    </>
  )
}

/**
 * dragOnMove: a press on the bar drags the window once the mouse moves,
 * wherever it moves (it may leave the bar at once); a release or the
 * window losing the focus first ends the gesture - so a later selection in
 * the terminal that passes over the bar never moves the window.
 */
function dragOnMove() {
  const end = () => {
    window.removeEventListener('mousemove', move, true)
    window.removeEventListener('mouseup', end, true)
    window.removeEventListener('blur', end)
  }
  const move = (e: globalThis.MouseEvent) => {
    end()
    if (e.buttons & 1) wailsMessage('wails:drag')
  }
  window.addEventListener('mousemove', move, true)
  window.addEventListener('mouseup', end, true)
  window.addEventListener('blur', end)
}

// the window's edges and corners: Wails' edge names (its runtime's, which
// webview_window_windows.go edgeMap maps to the sizing border)
const EDGES = ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw'] as const

/**
 * Edges resize the frameless window: the webview covers all of it, so a
 * press on a thin strip along an edge asks Wails to size the window from
 * there ("wails:resize:<edge>-resize", as Wails' runtime does).
 */
function Edges() {
  return (
    <>
      {EDGES.map((d) => (
        <div
          key={d}
          className={`win-edge ${d}`}
          aria-hidden="true"
          data-testid={`edge-${d}`}
          onMouseDown={(e) => {
            if (e.button !== 0) return
            e.preventDefault()
            e.stopPropagation()
            wailsMessage(`wails:resize:${d}-resize`)
          }}
        />
      ))}
    </>
  )
}
