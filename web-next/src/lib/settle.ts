/* ════════════════════════════════════════════════
   Hold a fast-changing value back until it stops
   changing (DAN-589). Dragging the archive timeline
   across a day of 1,440 stills passes through a new
   frame every few pixels; the viewer shows each one's
   time at once but only asks for the images of the
   position the drag rests on. Pure (timers injected),
   unit-tested.
   ════════════════════════════════════════════════ */

/** How long a drag must rest on a frame before its images are asked for. */
export const SCRUB_SETTLE_MS = 120

export interface SettleTimers {
  set: (fn: () => void, ms: number) => unknown
  clear: (handle: unknown) => void
}

const browserTimers: SettleTimers = {
  set: (fn, ms) => setTimeout(fn, ms),
  clear: (handle) => clearTimeout(handle as ReturnType<typeof setTimeout>),
}

/**
 * Calls `onSettle` with the last value pushed once no other value has been
 * pushed for `delay` ms. `flush()` settles the pending value now (the drag
 * ended), `cancel()` forgets it.
 */
export class Settler<T> {
  private handle: unknown = null
  private pending: { value: T } | null = null

  constructor(
    private delay: number,
    private onSettle: (value: T) => void,
    private timers: SettleTimers = browserTimers,
  ) {}

  push(value: T): void {
    this.pending = { value }
    if (this.handle !== null) this.timers.clear(this.handle)
    this.handle = this.timers.set(() => this.flush(), this.delay)
  }

  flush(): void {
    if (this.handle !== null) this.timers.clear(this.handle)
    this.handle = null
    const pending = this.pending
    this.pending = null
    if (pending) this.onSettle(pending.value)
  }

  cancel(): void {
    if (this.handle !== null) this.timers.clear(this.handle)
    this.handle = null
    this.pending = null
  }
}

/**
 * Passes on at most one value every `interval` ms: the first at once, then
 * the latest of each interval at its end (leading and trailing). A moving
 * drag's position, so the small copy of where it is now is asked for a few
 * times a second rather than once per still passed.
 */
export class Throttler<T> {
  private handle: unknown = null
  private pending: { value: T } | null = null

  constructor(
    private interval: number,
    private onValue: (value: T) => void,
    private timers: SettleTimers = browserTimers,
  ) {}

  push(value: T): void {
    if (this.handle === null) {
      this.onValue(value)
      this.arm()
    } else {
      this.pending = { value }
    }
  }

  private arm(): void {
    this.handle = this.timers.set(() => {
      this.handle = null
      const pending = this.pending
      this.pending = null
      if (pending) {
        this.onValue(pending.value)
        this.arm()
      }
    }, this.interval)
  }

  cancel(): void {
    if (this.handle !== null) this.timers.clear(this.handle)
    this.handle = null
    this.pending = null
  }
}
