import type { ReactNode, SVGProps } from 'react'

/** Minimal 16 px stroke icons (currentColor), the desktop apps' icon style. */
type P = SVGProps<SVGSVGElement> & { size?: number }

function Svg({ size = 16, children, ...rest }: P & { children: ReactNode }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.4}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      focusable="false"
      {...rest}
    >
      {children}
    </svg>
  )
}

/** Workers: stacked machines. */
export const IconServers = (p: P) => (
  <Svg {...p}>
    <rect x="2.5" y="2.75" width="11" height="4.5" rx="1.25" />
    <rect x="2.5" y="8.75" width="11" height="4.5" rx="1.25" />
    <path d="M5 5h.01M5 11h.01" strokeWidth={2} />
  </Svg>
)

/** My jobs: a terminal prompt. */
export const IconTerminal = (p: P) => (
  <Svg {...p}>
    <rect x="2" y="2.75" width="12" height="10.5" rx="1.75" />
    <path d="m4.75 6.25 2 1.75-2 1.75M8.5 10h2.75" />
  </Svg>
)

/** Forwards: arrows both ways. */
export const IconForward = (p: P) => (
  <Svg {...p}>
    <path d="M2.75 5.5h9.5m0 0L10 3.25M12.25 5.5 10 7.75M13.25 10.5h-9.5m0 0L6 8.25M3.75 10.5 6 12.75" />
  </Svg>
)

/** This worker: a chip. */
export const IconChip = (p: P) => (
  <Svg {...p}>
    <rect x="4" y="4" width="8" height="8" rx="1.5" />
    <path d="M6.5 1.75V4M9.5 1.75V4M6.5 12v2.25M9.5 12v2.25M1.75 6.5H4M1.75 9.5H4M12 6.5h2.25M12 9.5h2.25" />
  </Svg>
)

export const IconSettings = (p: P) => (
  <Svg {...p}>
    <circle cx="8" cy="8" r="2" />
    <path d="M8 1.75v1.5M8 12.75v1.5M14.25 8h-1.5M3.25 8h-1.5M12.42 3.58l-1.06 1.06M4.64 11.36l-1.06 1.06M12.42 12.42l-1.06-1.06M4.64 4.64 3.58 3.58" />
  </Svg>
)

export const IconUser = (p: P) => (
  <Svg {...p}>
    <circle cx="8" cy="5.5" r="2.75" />
    <path d="M2.75 13.75c.6-2.5 2.7-4 5.25-4s4.65 1.5 5.25 4" />
  </Svg>
)

export const IconPin = (p: P) => (
  <Svg {...p}>
    <path d="M6 2.25h4M6.75 2.25v4L4.5 8.75v1h7v-1L9.25 6.25v-4M8 9.75v4" />
  </Svg>
)

export const IconClose = (p: P) => (
  <Svg {...p}>
    <path d="m4 4 8 8M12 4l-8 8" />
  </Svg>
)

/** Add: a plus. */
export const IconPlus = (p: P) => (
  <Svg {...p}>
    <path d="M8 3v10M3 8h10" />
  </Svg>
)

export const IconMore = (p: P) => (
  <Svg {...p}>
    <path d="M3.5 8h.01M8 8h.01M12.5 8h.01" strokeWidth={2.4} />
  </Svg>
)

export const IconExternal = (p: P) => (
  <Svg {...p} size={p.size ?? 12}>
    <path d="M6.5 3.25h-3.25v9.5h9.5V9.5M9.25 3.25h3.5v3.5M12.5 3.5 7.5 8.5" />
  </Svg>
)

/** A filled shield with a check (a worker card's state, end-to-end encrypted). */
export const IconShield = (p: P) => (
  <Svg {...p}>
    <path d="M8 1.5 13.25 3.4v3.9c0 3.15-2.15 5.75-5.25 6.95C4.9 13.05 2.75 10.45 2.75 7.3V3.4L8 1.5z" fill="currentColor" />
    <path d="M5.6 7.9 7.3 9.55 10.5 6.3" stroke="var(--surface, #fff)" strokeWidth={1.6} />
  </Svg>
)

/** A chain link (the hub connected); IconLinkBroken: the link parted. */
export const IconLink = (p: P) => (
  <Svg {...p} size={p.size ?? 13}>
    <path d="M6.6 9.4 9.4 6.6" />
    <path d="M7.6 4.6 8.9 3.3a2.6 2.6 0 0 1 3.8 3.8L11.4 8.4" />
    <path d="M8.4 11.4 7.1 12.7a2.6 2.6 0 0 1-3.8-3.8L4.6 7.6" />
  </Svg>
)

export const IconLinkBroken = (p: P) => (
  <Svg {...p} size={p.size ?? 13}>
    <path d="M7.6 4.6 8.9 3.3a2.6 2.6 0 0 1 3.8 3.8L11.4 8.4" />
    <path d="M8.4 11.4 7.1 12.7a2.6 2.6 0 0 1-3.8-3.8L4.6 7.6" />
    <path d="M10.5 10.5l1.6 1.6M5.5 5.5 3.9 3.9" />
  </Svg>
)

/** A speech bubble: user voice (feedback, bug reports). */
export const IconFeedback = (p: P) => (
  <Svg {...p}>
    <path d="M3 3.5h10a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1H8.2L5 14v-2.5H3a1 1 0 0 1-1-1v-6a1 1 0 0 1 1-1z" />
    <path d="M5 6.5h6M5 8.75h4" />
  </Svg>
)

export const IconAlert = (p: P) => (
  <Svg {...p}>
    <path d="M8 2.5 14 13H2L8 2.5z" />
    <path d="M8 6.5v3M8 11.25h.01" />
  </Svg>
)

export const IconInfo = (p: P) => (
  <Svg {...p}>
    <circle cx="8" cy="8" r="5.75" />
    <path d="M8 7.25v3.5M8 5.25h.01" />
  </Svg>
)

export const IconCheck = (p: P) => (
  <Svg {...p}>
    <circle cx="8" cy="8" r="5.75" />
    <path d="m5.5 8.25 1.75 1.75 3.25-3.5" />
  </Svg>
)

export const IconDownload = (p: P) => (
  <Svg {...p}>
    <path d="M8 2.5v7.5m0 0L5 7m3 3 3-3M3 12.5h10" />
  </Svg>
)

// ---------------------------------------------------------------- the phone app's keys

/** Compose: a speech bubble with text - type a whole text, send it. */
export const IconCompose = (p: P) => (
  <Svg {...p}>
    <path d="M3.25 2.75h9.5a1.25 1.25 0 0 1 1.25 1.25v6a1.25 1.25 0 0 1-1.25 1.25H7.5L4.5 13.5v-2.25H3.25A1.25 1.25 0 0 1 2 10V4a1.25 1.25 0 0 1 1.25-1.25Z" />
    <path d="M5 5.75h6M5 8.25h3.5" />
  </Svg>
)

const keys = 'M4 5.25h.01M6.25 5.25h.01M8.5 5.25h.01M10.75 5.25h.01'

/** Switch keyboards: a keyboard, two arrows at its corner. */
export const IconKeyboardSwitch = (p: P) => (
  <Svg {...p}>
    <rect x="1.75" y="2.5" width="11" height="7" rx="1.25" />
    <path d={keys} strokeWidth={1.8} />
    <path d="M4.5 7.5h5" />
    <path d="M9.25 12h5m-1.5-1.5 1.5 1.5-1.5 1.5M14.25 14.75h-5m1.5-1.5-1.5 1.5 1.5 1.5" strokeWidth={1.2} />
  </Svg>
)

/** The keyboard, with a chevron: down hides it, up shows it. */
export const IconKeyboard = ({ chevron, ...p }: P & { chevron?: 'up' | 'down' }) => (
  <Svg {...p}>
    <rect x="1.5" y="2" width="13" height="8" rx="1.5" />
    <path d={keys.replace(/5\.25/g, '5')} strokeWidth={1.8} />
    <path d="M12.75 5h.01" strokeWidth={1.8} />
    <path d="M4.75 7.5h6.5" />
    {chevron === 'down' && <path d="m5.75 12.25 2.25 2 2.25-2" />}
    {chevron === 'up' && <path d="m5.75 14.25 2.25-2 2.25 2" />}
  </Svg>
)

/** An arrow key: up, turned for the others. */
export const IconArrow = ({ dir = 'up', ...p }: P & { dir?: 'up' | 'down' | 'left' | 'right' }) => (
  <Svg {...p} style={{ transform: `rotate(${{ up: 0, right: 90, down: 180, left: 270 }[dir]}deg)` }}>
    <path d="M8 13V3.25M4.25 7 8 3.25 11.75 7" />
  </Svg>
)

/** Paste: a clipboard. */
export const IconPaste = (p: P) => (
  <Svg {...p}>
    <rect x="3" y="3" width="10" height="11" rx="1.5" />
    <path d="M6 3V2.25h4V3.75H6Z" />
    <path d="M5.5 7.5h5M5.5 10h3.5" />
  </Svg>
)

/** Backspace. */
export const IconBackspace = (p: P) => (
  <Svg {...p}>
    <path d="M5.5 3.5h7.75A1.25 1.25 0 0 1 14.5 4.75v6.5a1.25 1.25 0 0 1-1.25 1.25H5.5L1.5 8Z" />
    <path d="m7.5 6 4 4m0-4-4 4" />
  </Svg>
)

/** Back: a chevron. */
export const IconBack = (p: P) => (
  <Svg {...p}>
    <path d="M10 3 5 8l5 5" />
  </Svg>
)

/** The theme: the phone's (half), light (sun), dark (moon). */
export const IconTheme = ({ theme, ...p }: P & { theme: 'system' | 'light' | 'dark' }) => (
  <Svg {...p}>
    {theme === 'light' && (
      <>
        <circle cx="8" cy="8" r="2.75" />
        <path d="M8 1.75v1.5M8 12.75v1.5M1.75 8h1.5M12.75 8h1.5M3.6 3.6l1.05 1.05M11.35 11.35l1.05 1.05M3.6 12.4l1.05-1.05M11.35 4.65l1.05-1.05" />
      </>
    )}
    {theme === 'dark' && <path d="M13.25 9.75A5.5 5.5 0 0 1 6.25 2.75a5.5 5.5 0 1 0 7 7Z" />}
    {theme === 'system' && (
      <>
        <circle cx="8" cy="8" r="5.75" />
        <path d="M8 2.25v11.5A5.75 5.75 0 0 0 8 2.25Z" fill="currentColor" />
      </>
    )}
  </Svg>
)

/** The remote desktop: a monitor. */
export const IconDesktop = (p: P) => (
  <Svg {...p}>
    <rect x="1.75" y="2.5" width="12.5" height="8.5" rx="1.25" />
    <path d="M6 13.75h4M8 11v2.75" />
  </Svg>
)

/** Enter: the return arrow. */
export const IconEnter = (p: P) => (
  <Svg {...p}>
    <path d="M13 3.5v4.25a1.5 1.5 0 0 1-1.5 1.5H3.5" />
    <path d="M6 6.5 3.25 9.25 6 12" />
  </Svg>
)

/** The trackpad: a mouse pointer. */
export const IconPointer = (p: P) => (
  <Svg {...p}>
    <path d="M4 2.5v10l2.6-2.4 1.9 4 1.7-.8-1.9-3.9H12Z" />
  </Svg>
)

/** Direct touch: a finger's tap. */
export const IconTouch = (p: P) => (
  <Svg {...p}>
    <path d="M6.5 8V3.25a1.25 1.25 0 0 1 2.5 0V7.5l3 .75a1.5 1.5 0 0 1 1.1 1.7l-.6 3.55H6.75L4.2 10.2a1.1 1.1 0 0 1 1.55-1.55L6.5 9.4" />
  </Svg>
)

/** All windows (Task View): windows side by side. */
export const IconWindows = (p: P) => (
  <Svg {...p}>
    <rect x="1.75" y="3" width="5.5" height="4.25" rx="0.75" />
    <rect x="8.75" y="3" width="5.5" height="4.25" rx="0.75" />
    <rect x="1.75" y="8.75" width="5.5" height="4.25" rx="0.75" />
    <rect x="8.75" y="8.75" width="5.5" height="4.25" rx="0.75" />
  </Svg>
)

/** Rotate: a phone turned, with an arrow. */
export const IconRotate = (p: P) => (
  <Svg {...p}>
    <rect x="5.25" y="1.75" width="5.5" height="9" rx="1" />
    <path d="M2.75 9.5a5.5 5.5 0 0 0 9.4 3.4M13.25 6.5a5.5 5.5 0 0 0-1-2.9" />
    <path d="m12.15 10.75.1 2.25-2.25.1" />
  </Svg>
)

/** An image: a picture with a sun and hills. */
export const IconImage = (p: P) => (
  <Svg {...p}>
    <rect x="2" y="2.75" width="12" height="10.5" rx="1.5" />
    <circle cx="5.75" cy="6.25" r="1.1" />
    <path d="m2.5 12 3.75-3.5 2.5 2.25 2-1.75 2.75 2.5" />
  </Svg>
)

/** Send a file: an arrow up out of a tray. */
export const IconUpload = (p: P) => (
  <Svg {...p}>
    <path d="M8 10.5V2.75M4.75 6 8 2.75 11.25 6" />
    <path d="M2.75 10v2a1.25 1.25 0 0 0 1.25 1.25h8A1.25 1.25 0 0 0 13.25 12v-2" />
  </Svg>
)

/** The floating window: a small picture over a big one. */
export const IconPiP = (p: P) => (
  <Svg {...p}>
    <rect x="1.75" y="2.75" width="12.5" height="10.5" rx="1.5" />
    <rect x="8" y="8" width="4.75" height="3.75" rx="0.75" fill="currentColor" stroke="none" />
  </Svg>
)

/** A chevron: a row that opens a page. */
export const IconChevron = (p: P) => (
  <Svg {...p}>
    <path d="M6 3.5 10.5 8 6 12.5" />
  </Svg>
)

/** Exit: out of a door. */
export const IconExit = (p: P) => (
  <Svg {...p}>
    <path d="M9.5 2.75h-5.5a1.25 1.25 0 0 0-1.25 1.25v8a1.25 1.25 0 0 0 1.25 1.25h5.5" />
    <path d="M7 8h7M11.5 5.5 14 8l-2.5 2.5" />
  </Svg>
)

/** The desktop shown: a screen with its icons, the windows gone. */
export const IconShowDesktop = (p: P) => (
  <Svg {...p}>
    <rect x="1.75" y="2.25" width="12.5" height="9" rx="1.5" />
    <path d="M5.5 14h5" />
    <rect x="4" y="4.5" width="1.5" height="1.5" rx="0.3" fill="currentColor" stroke="none" />
    <rect x="4" y="7.25" width="1.5" height="1.5" rx="0.3" fill="currentColor" stroke="none" />
    <rect x="6.75" y="4.5" width="1.5" height="1.5" rx="0.3" fill="currentColor" stroke="none" />
  </Svg>
)
