import type { AccountMember } from '@/lib/types'

/**
 * How a member is written on screen: their name, else their email address,
 * else the id the sign-in system gives them (someone who has not signed in
 * since names were first kept). `detail` is the email under a name, or ''.
 */
export function memberLabel(
  m: Pick<AccountMember, 'user_id' | 'name' | 'email'>,
): { title: string; detail: string; known: boolean } {
  if (m.name) {
    return {
      title: m.name,
      detail: m.email === m.name ? '' : m.email,
      known: true,
    }
  }
  if (m.email) return { title: m.email, detail: '', known: true }
  return { title: m.user_id, detail: '', known: false }
}
