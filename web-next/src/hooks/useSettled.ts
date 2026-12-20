import { useEffect, useRef, useState } from 'react'
import { Settler } from '@/lib/settle'

/**
 * `value`, held back while `defer` is true until it has stopped changing for
 * `delay` ms (see `Settler`). With `defer` false it is `value` itself, at
 * once: the archive viewer defers only while the timeline is being dragged,
 * so playback, clicks and arrow keys load their frame straight away.
 */
export function useSettled<T>(value: T, delay: number, defer: boolean): T {
  const [settled, setSettled] = useState(value)
  const settlerRef = useRef<Settler<T> | null>(null)
  if (settlerRef.current === null) {
    settlerRef.current = new Settler<T>(delay, setSettled)
  }

  useEffect(() => {
    const settler = settlerRef.current!
    if (defer) {
      settler.push(value)
    } else {
      settler.cancel()
      setSettled(value)
    }
  }, [value, defer])

  useEffect(() => () => settlerRef.current?.cancel(), [])

  return defer ? settled : value
}
