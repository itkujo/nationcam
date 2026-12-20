import { useEffect, useRef, useState } from 'react'
import { Throttler } from '@/lib/settle'

/**
 * `value` at most once every `interval` ms while `active` (see `Throttler`);
 * null while not active. The archive viewer's moving drag position.
 */
export function useThrottled<T>(
  value: T,
  interval: number,
  active: boolean,
): T | null {
  const [out, setOut] = useState<T | null>(null)
  const ref = useRef<Throttler<T> | null>(null)
  if (ref.current === null) ref.current = new Throttler<T>(interval, setOut)

  useEffect(() => {
    if (active) {
      ref.current!.push(value)
    } else {
      ref.current!.cancel()
      setOut(null)
    }
  }, [value, active])

  useEffect(() => () => ref.current?.cancel(), [])

  return active ? out : null
}
