import { useEffect, useRef, useState } from 'react'

/**
 * Confirmations drawn by the page, not the webview: WebView2's native
 * confirm() is a window of its own ("127.0.0.1:7490 says") that does not
 * fit the tray's popup. ask() shows a dialog when a ConfirmHost is mounted
 * (the tray, the Sessions window), else falls back to window.confirm (the
 * panel in a browser, tests). askText() is the same for prompt(): a line
 * of text to type.
 */
export interface AskOptions {
  /** the confirming button's text (default OK) */
  ok?: string
  /** a destructive action: the button in red */
  danger?: boolean
}

export interface AskTextOptions extends AskOptions {
  /** the field's placeholder */
  placeholder?: string
}

interface Pending extends AskTextOptions {
  message: string
  /** askText: the field's text to start with (undefined: ask(), no field) */
  text?: string
  resolve: (answer: string | null) => void
}

let show: ((p: Pending) => void) | undefined

export function ask(message: string, opts: AskOptions = {}): Promise<boolean> {
  if (!show) return Promise.resolve(window.confirm(message))
  return new Promise((resolve) => show!({ ...opts, message, resolve: (a) => resolve(a !== null) }))
}

/** A line of text (initial: what the field starts with); null = canceled. */
export function askText(message: string, initial = '', opts: AskTextOptions = {}): Promise<string | null> {
  if (!show) return Promise.resolve(window.prompt(message, initial))
  return new Promise((resolve) => show!({ ...opts, message, text: initial, resolve }))
}

/** Renders ask()'s and askText()'s dialog; mount once per window. */
export function ConfirmHost() {
  const [p, setP] = useState<Pending>()
  const [text, setText] = useState('')
  const okRef = useRef<HTMLButtonElement>(null)
  const inputRef = useRef<HTMLInputElement>(null)
  useEffect(() => {
    show = (next) =>
      setP((cur) => {
        cur?.resolve(null) // a newer question replaces an open one
        setText(next.text ?? '')
        return next
      })
    return () => {
      show = undefined
    }
  }, [])
  useEffect(() => {
    if (!p) return
    if (p.text !== undefined) inputRef.current?.select()
    else okRef.current?.focus()
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') answer(false)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [p]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!p) return null
  function answer(yes: boolean) {
    p?.resolve(yes ? (p.text !== undefined ? text : '') : null)
    setP(undefined)
  }
  return (
    <div className="ask-backdrop" data-testid="ask" onMouseDown={(e) => e.target === e.currentTarget && answer(false)}>
      <form
        className="ask"
        role="alertdialog"
        aria-modal="true"
        aria-describedby="ask-message"
        onSubmit={(e) => {
          e.preventDefault()
          answer(true)
        }}
      >
        <p id="ask-message" className="ask-message">
          {p.message}
        </p>
        {p.text !== undefined && (
          <input
            ref={inputRef}
            className="ask-input"
            data-testid="ask-input"
            aria-label={p.message}
            placeholder={p.placeholder}
            value={text}
            onChange={(e) => setText(e.target.value)}
          />
        )}
        <div className="ask-buttons">
          <button type="button" onClick={() => answer(false)}>
            Cancel
          </button>
          <button type="submit" ref={okRef} className={p.danger ? 'danger-solid' : 'primary'}>
            {p.ok ?? 'OK'}
          </button>
        </div>
      </form>
    </div>
  )
}
