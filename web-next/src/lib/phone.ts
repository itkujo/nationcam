/**
 * The phone rule for the public forms (DAN-644). The API applies the same
 * rule (`phoneProblem` in api/internal/handler/submission.go) and is the
 * authority; this only saves a round trip. Both have table tests over the
 * same cases, so change them together.
 */

export const PHONE_MIN_DIGITS = 10
export const PHONE_MAX_DIGITS = 15

/** Spaces, dashes, dots and parentheses removed; any leading + and the rest kept. */
export function stripPhone(raw: string): string {
  return raw.trim().replace(/[\s\-.()]/g, '')
}

/** The number for a `tel:` link: formatting gone, one leading + kept. */
export function phoneHref(raw: string): string {
  return `tel:${stripPhone(raw)}`
}

/** The message to show, or null when the phone is acceptable. */
export function phoneProblem(raw: string): string | null {
  if (raw.trim() === '') return 'Enter a phone number.'
  const stripped = stripPhone(raw)
  const digits = stripped.startsWith('+') ? stripped.slice(1) : stripped
  const invalid = 'Enter a valid phone number (10 to 15 digits).'
  if (!/^[0-9]+$/.test(digits)) return invalid
  if (digits.length < PHONE_MIN_DIGITS || digits.length > PHONE_MAX_DIGITS) {
    return invalid
  }
  if (/^(\d)\1*$/.test(digits)) return invalid
  return null
}
