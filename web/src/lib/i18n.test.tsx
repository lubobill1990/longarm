import { act, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { en } from '../i18n/en'
import { LOCALES, matchLocale, Rich, setLocale, useI18n, type Locale } from './i18n'

const translations = import.meta.glob<{ default: Record<string, string> }>('../i18n/*.ts', { eager: true })

// what a translation must keep: {placeholders} and the markup tags, as a sorted list
const shape = (s: string) => [...(s.match(/\{\w+\}|<\/?(b|code|em)>/g) ?? [])].sort().join(' ')

describe('i18n', () => {
  afterEach(async () => {
    await act(() => setLocale('en'))
    localStorage.clear()
  })

  it('matches browser language tags to the supported locales', () => {
    const cases: [string, Locale | undefined][] = [
      ['en-US', 'en'],
      ['zh', 'zh-CN'],
      ['zh-CN', 'zh-CN'],
      ['zh-Hans-SG', 'zh-CN'],
      ['zh-TW', 'zh-TW'],
      ['zh-Hant-HK', 'zh-TW'],
      ['zh_HK', 'zh-TW'],
      ['ja-JP', 'ja'],
      ['pt-PT', 'pt-BR'],
      ['de-AT', 'de'],
      ['fr-CA', 'fr'],
      ['nl-NL', undefined],
      ['', undefined],
    ]
    for (const [tag, want] of cases) expect(matchLocale(tag), tag).toBe(want)
  })

  it('has every message, with the same placeholders and markup, in every language', () => {
    for (const [l] of LOCALES) {
      if (l === 'en') continue
      const file = translations[`../i18n/${l}.ts`]
      expect(file, `i18n/${l}.ts`).toBeDefined()
      const m = file.default
      expect(Object.keys(m).sort(), l).toEqual(Object.keys(en).sort())
      for (const [k, v] of Object.entries(en)) {
        expect(m[k].trim().length || k === 'hero.titleAfter', `${l} ${k} is empty`).toBeTruthy()
        expect(shape(m[k]), `${l} ${k}`).toBe(shape(v))
      }
    }
  })

  it('renders markup from the message, never from a value', () => {
    render(<Rich k="start.sub" vars={{ host: '<b>evil</b>' }} />)
    expect(document.querySelector('b')?.textContent).toBe('<b>evil</b>')
  })

  it('switches language and falls back to English', async () => {
    function Probe() {
      const { t, locale } = useI18n()
      return <p data-testid="probe">{`${locale}|${t('nav.install')}|${t('final.signInTo', { host: 'h' })}`}</p>
    }
    render(<Probe />)
    expect(screen.getByTestId('probe').textContent).toBe('en|Install|Sign in to h')
    await act(() => setLocale('de', true))
    expect(screen.getByTestId('probe').textContent).toMatch(/^de\|/)
    expect(screen.getByTestId('probe').textContent).not.toContain('Sign in to')
    expect(document.documentElement.lang).toBe('de')
    expect(localStorage.getItem('longarm.lang')).toBe('de')
  })
})
