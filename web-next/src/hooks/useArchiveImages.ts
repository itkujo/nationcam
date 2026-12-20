import { useCallback, useEffect, useRef, useState } from 'react'
import { ImageCache } from '@/lib/imageCache'

export interface ArchiveImages {
  /** Loaded and decoded path → object URL. */
  urls: ReadonlyMap<string, string>
  /** Paths whose load failed. They stay failed until `retry`. */
  failed: ReadonlySet<string>
  /** Fetch a failed path again; does nothing for any other path. */
  retry: (path: string) => void
}

/** How the images are fetched: with the signed-in member's bearer token
 *  (`/api/v1/cameras/...` and `/api/private/...` frames), or as they are
 *  (`/api/snapshots/...`, the public archive). */
export type ImageSource = { getToken: () => Promise<string | null> } | 'public'

const NO_IMAGES: ReadonlyMap<string, string> = new Map()
const NO_FAILURES: ReadonlySet<string> = new Set()

/**
 * Several archived stills at once, as decoded object URLs keyed by path, for
 * a viewer that scrubs through a day of frames (`SnapshotStrip`) or steps
 * through them (`ArchiveLightbox`). Pass the paths wanted right now (the
 * frame on screen and its neighbours): they are fetched, decoded
 * (`img.decode()`) and only then reported, so a picture is swapped onto the
 * screen whole. At most `max` are kept, the least recently wanted dropped
 * and revoked first, all of them on unmount; a fetch whose path is no longer
 * wanted is aborted. A fetch that fails is reported in `failed` rather than
 * retried silently: the caller shows that and offers `retry`.
 */
export function useArchiveImages(
  paths: ReadonlyArray<string>,
  source: ImageSource,
  max = 64,
): ArchiveImages {
  const [urls, setUrls] = useState<ReadonlyMap<string, string>>(NO_IMAGES)
  const [failed, setFailed] = useState<ReadonlySet<string>>(NO_FAILURES)
  const cacheRef = useRef<ImageCache | null>(null)
  const sourceRef = useRef(source)
  sourceRef.current = source
  const bearer = source !== 'public'

  // One cache per mount; its cleanup revokes every object URL.
  useEffect(() => {
    const cache: ImageCache = new ImageCache(
      {
        load: async (path, signal) => {
          const src = sourceRef.current
          const token = src === 'public' ? null : await src.getToken()
          return fetchBlob(path, token, signal)
        },
        createObjectURL: (blob) => URL.createObjectURL(blob),
        revokeObjectURL: (url) => URL.revokeObjectURL(url),
        decode: decodeImage,
      },
      max,
      () => {
        setUrls(cache.snapshot())
        setFailed(cache.failures())
      },
    )
    cacheRef.current = cache
    return () => {
      cacheRef.current = null
      cache.dispose()
      setUrls(NO_IMAGES)
      setFailed(NO_FAILURES)
    }
  }, [bearer, max])

  const key = paths.join('\n')
  useEffect(() => {
    cacheRef.current?.want(key === '' ? [] : key.split('\n'))
  }, [key, bearer, max])

  const retry = useCallback((path: string) => {
    cacheRef.current?.retry(path)
  }, [])

  return { urls, failed, retry }
}

/** Decode the picture behind `url` so it draws at once when shown. */
async function decodeImage(url: string): Promise<void> {
  const img = new Image()
  img.src = url
  await img.decode()
}

/**
 * One image as a blob, cancelled by `signal` once the viewer has moved past
 * it: with the bearer header when there is a token (the request
 * `fetchPrivateImage` in lib/api.ts makes), plainly otherwise. An error for
 * any status that is not ok.
 */
async function fetchBlob(
  url: string,
  token: string | null,
  signal: AbortSignal,
): Promise<Blob> {
  const headers: Record<string, string> = {}
  if (token) headers['Authorization'] = `Bearer ${token}`
  const res = await fetch(url, { headers, signal })
  if (!res.ok) throw new Error(`image: ${res.status}`)
  return res.blob()
}
