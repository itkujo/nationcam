/** How the cache reaches the browser; swapped out in the unit test. */
export interface ImageCacheDeps {
  /** Fetches one image as a blob (with the bearer token). Rejects on failure.
   *  `signal` is aborted once the image is no longer wanted: the request
   *  should be cancelled then. */
  load: (path: string, signal: AbortSignal) => Promise<Blob>
  createObjectURL: (blob: Blob) => string
  revokeObjectURL: (url: string) => void
  /** Decodes the image behind an object URL before it counts as ready
   *  (`img.decode()`), so swapping it onto the screen never shows a blank or
   *  half-drawn picture. Rejects when the bytes are not a picture. Optional:
   *  without it an image is ready as soon as it has downloaded. */
  decode?: (url: string) => Promise<void>
}

type Entry =
  | { state: 'pending'; controller: AbortController; url?: string }
  | { state: 'failed' }
  | { state: 'ready'; url: string }

/**
 * A small set of images held as decoded object URLs, for a viewer that
 * scrubs through many archived stills (`SnapshotStrip`, public and member,
 * and `ArchiveLightbox`; the loader decides whether a bearer is sent). `want()` names the paths needed right now: missing ones
 * are fetched, and once the cache holds more than `max` entries the least
 * recently wanted ones are dropped and their object URLs revoked. A path that
 * is still loading when a `want()` no longer names it is dropped at once and
 * its request aborted (a fast scrub across a day leaves no queue of frames
 * nobody looks at any more), and never gets an object URL. A path
 * whose load failed is reported by `failures()` and stays failed until
 * `retry()` or until it is dropped.
 * `dispose()` revokes everything.
 */
export class ImageCache {
  /** Insertion order is recency: a wanted path is re-inserted at the end. */
  private entries = new Map<string, Entry>()
  private disposed = false

  constructor(
    private deps: ImageCacheDeps,
    private max: number,
    /** Called whenever the set of ready URLs or of failed paths changes. */
    private onChange: () => void,
  ) {}

  want(paths: ReadonlyArray<string>): void {
    if (this.disposed) return
    const wanted = new Set(paths)
    let changed = false

    for (const path of paths) {
      const existing = this.entries.get(path)
      if (existing) {
        this.entries.delete(path)
        this.entries.set(path, existing)
        continue
      }
      this.start(path)
    }

    // Loads nobody wants any more are cancelled, not left to finish.
    for (const [path, entry] of [...this.entries]) {
      if (entry.state !== 'pending' || wanted.has(path)) continue
      this.entries.delete(path)
      this.drop(entry)
    }

    for (const [path, entry] of this.entries) {
      if (this.entries.size <= this.max) break
      if (wanted.has(path)) continue
      this.entries.delete(path)
      if (entry.state === 'ready') {
        this.deps.revokeObjectURL(entry.url)
        changed = true
      }
    }
    if (changed) this.onChange()
  }

  /**
   * Try a failed path again. Does nothing for a path that is loading, loaded
   * or not held: a failure is never retried on its own, so a frame that is
   * really missing costs one request, not one per scrub step.
   */
  retry(path: string): void {
    if (this.disposed || this.entries.get(path)?.state !== 'failed') return
    this.entries.delete(path)
    this.start(path)
    this.onChange()
  }

  private start(path: string): void {
    const controller = new AbortController()
    const entry: Entry = { state: 'pending', controller }
    this.entries.set(path, entry)
    const failed = () => {
      if (this.entries.get(path) !== entry) return
      this.entries.set(path, { state: 'failed' })
      this.onChange()
    }
    this.deps.load(path, controller.signal).then((blob) => {
      // Dropped (or disposed) while loading: no object URL to leak.
      if (this.entries.get(path) !== entry) return
      const url = this.deps.createObjectURL(blob)
      // Held on the pending entry so a drop while decoding revokes it.
      entry.url = url
      const decoded = this.deps.decode ? this.deps.decode(url) : null
      const ready = () => {
        if (this.entries.get(path) !== entry) return
        this.entries.set(path, { state: 'ready', url })
        this.onChange()
      }
      if (!decoded) return ready()
      decoded.then(ready, () => {
        if (this.entries.get(path) === entry) this.deps.revokeObjectURL(url)
        failed()
      })
    }, failed)
  }

  /** Cancel a load; revoke its object URL if it was being decoded. */
  private drop(entry: Entry): void {
    if (entry.state !== 'pending') return
    entry.controller.abort()
    if (entry.url) this.deps.revokeObjectURL(entry.url)
  }

  /** The object URL for a path, once it has loaded. */
  url(path: string): string | undefined {
    const entry = this.entries.get(path)
    return entry?.state === 'ready' ? entry.url : undefined
  }

  /** Every loaded path → object URL. */
  snapshot(): Map<string, string> {
    const out = new Map<string, string>()
    for (const [path, entry] of this.entries) {
      if (entry.state === 'ready') out.set(path, entry.url)
    }
    return out
  }

  /** Every held path whose load failed. */
  failures(): Set<string> {
    const out = new Set<string>()
    for (const [path, entry] of this.entries) {
      if (entry.state === 'failed') out.add(path)
    }
    return out
  }

  dispose(): void {
    this.disposed = true
    for (const entry of this.entries.values()) {
      if (entry.state === 'ready') this.deps.revokeObjectURL(entry.url)
      if (entry.state === 'pending') this.drop(entry)
    }
    this.entries.clear()
  }
}
