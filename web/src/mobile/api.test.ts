import { describe, expect, it } from 'vitest'
import { sentName } from './api'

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
