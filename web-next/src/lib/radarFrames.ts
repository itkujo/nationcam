/** The radar map's frames, fetched and unpacked once each and kept as long as
 *  they are on the list (DAN-646). */
export class RadarFrames<T extends { close: () => void }> {
  /** By address. The map's radar layer reads this directly. */
  readonly pictures = new Map<string, T>()
  readonly failed = new Set<string>()
  private loading = new Set<string>()
  private wanted: ReadonlyArray<string> = []
  private disposed = false

  constructor(
    private load: (url: string) => Promise<T>,
    private changed: () => void,
    private atOnce = 4,
  ) {}

  /** The frames to have, first ones first. One that is no longer named is let
   *  go of. A frame that failed is not asked for again until `retry`. */
  want(urls: ReadonlyArray<string>): void {
    this.wanted = urls
    const keep = new Set(urls)
    for (const [url, picture] of this.pictures)
      if (!keep.has(url)) {
        picture.close()
        this.pictures.delete(url)
      }
    for (const url of this.failed) if (!keep.has(url)) this.failed.delete(url)
    this.next()
  }

  retry(): void {
    this.failed.clear()
    this.next()
  }

  dispose(): void {
    this.disposed = true
    for (const picture of this.pictures.values()) picture.close()
    this.pictures.clear()
  }

  private next(): void {
    for (const url of this.wanted) {
      if (this.loading.size >= this.atOnce) return
      if (
        this.pictures.has(url) ||
        this.failed.has(url) ||
        this.loading.has(url)
      )
        continue
      this.loading.add(url)
      this.load(url).then(
        (picture) => this.done(url, picture),
        () => this.done(url, null),
      )
    }
  }

  private done(url: string, picture: T | null): void {
    this.loading.delete(url)
    if (this.disposed || !this.wanted.includes(url)) {
      picture?.close()
      if (!this.disposed) this.next()
      return
    }
    if (picture) this.pictures.set(url, picture)
    else this.failed.add(url)
    this.next()
    this.changed()
  }
}
