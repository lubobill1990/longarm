import { describe, expect, it } from 'vitest'
import { hubPage, sentName } from './api'

describe('hubPage (the hub website, outside the app)', () => {
  it('is https on the hub host, without the gRPC port', () => {
    expect(hubPage('hub.example.com:7443', '/privacy')).toBe('https://hub.example.com/privacy')
    expect(hubPage('longarm.dev', '/account/delete')).toBe('https://longarm.dev/account/delete')
    expect(hubPage('https://longarm.dev/', '/privacy')).toBe('https://longarm.dev/privacy')
    expect(hubPage('[2001:db8::1]:7443', '/privacy')).toBe('https://[2001:db8::1]/privacy')
  })
  it('is nothing without a hub', () => {
    expect(hubPage('', '/privacy')).toBe('')
    expect(hubPage(undefined, '/privacy')).toBe('')
  })
})

describe('sentName (a file from the phone)', () => {
  const at = new Date(2026, 11, 5, 9, 4, 7)
  it('keeps the name and extension, adds the time', () => {
    expect(sentName('IMG_1234.HEIC', at)).toBe('IMG_1234-20261205-090407.HEIC')
    expect(sentName('notes', at)).toBe('notes-20261205-090407')
  })
  it('replaces what no OS takes in a name', () => {
    expect(sentName('a/b:c*?.png', at)).toBe('a_b_c__-20261205-090407.png')
    expect(sentName('', at)).toBe('file-20261205-090407')
  })
})
