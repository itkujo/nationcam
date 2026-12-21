import { describe, expect, it } from 'vitest'
import { memberLabel } from './members'

describe('memberLabel', () => {
  const label = (name: string, email: string) =>
    memberLabel({ user_id: 'user_2', name, email })

  it('shows the name with the email under it', () => {
    expect(label('Dana Reyes', 'dana@example.net')).toEqual({
      title: 'Dana Reyes',
      detail: 'dana@example.net',
      known: true,
    })
    expect(label('Dana Reyes', '').detail).toBe('')
  })

  it('falls back to the email, once, and then to the id', () => {
    const only = { title: 'dana@example.net', detail: '', known: true }
    expect(label('', 'dana@example.net')).toEqual(only)
    expect(label('dana@example.net', 'dana@example.net')).toEqual(only)
    expect(label('', '')).toEqual({ title: 'user_2', detail: '', known: false })
  })
})
