import { describe, expect, it } from 'vitest'
import { phoneHref, phoneProblem, stripPhone } from './phone'

// Mirrors phoneCases in api/internal/handler/phone_test.go, case for case.
const cases: Array<[string, boolean]> = [
  ['5551234567', true],
  ['555-123-4567', true],
  ['(555) 123-4567', true],
  ['555.123.4567', true],
  [' 555 123 4567 ', true],
  ['+1 555 123 4567', true],
  ['+44 20 7946 0958', true],
  ['+1 (555) 123-4567', true],
  ['1-555-123-4567', true],
  ['123456789012345', true],
  ['+123456789012345', true],
  ['', false],
  ['   ', false],
  ['555-1234', false],
  ['123456789', false],
  ['1234567890123456', false],
  ['+1234567890123456', false],
  ['1111111111', false],
  ['0000000000', false],
  ['+11111111111', false],
  ['555-CALL-NOW', false],
  ['555 123 4567 ext 5', false],
  ['555 123 4567x5', false],
  ['++15551234567', false],
  ['1+5551234567', false],
  ['+', false],
  ['abcdefghij', false],
  ['555/123/4567', false],
  ['555_123_4567', false],
  ['٥٥٥١٢٣٤٥٦٧', false],
]

describe('phoneProblem', () => {
  it.each(cases)('%j valid=%s', (input, valid) => {
    expect(phoneProblem(input) === null).toBe(valid)
  })
})

describe('stripPhone / phoneHref', () => {
  it('removes formatting and keeps one leading +', () => {
    expect(stripPhone(' +1 (555) 123-4567 ')).toBe('+15551234567')
    expect(phoneHref('(555) 123-4567')).toBe('tel:5551234567')
  })
})
