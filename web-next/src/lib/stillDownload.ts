/* ════════════════════════════════════════════════
   Saving an archived still (DAN-634): the file name
   says which camera and when, and the blob is handed
   to the browser as a download.
   ════════════════════════════════════════════════ */

/**
 * "North Gate", ".../2026-07-01/0900.jpg" → "north-gate-2026-07-01-0900.jpg".
 * The day and time come from the frame's address, which every archive URL
 * ends with (`/{YYYY-MM-DD}/{HHMM}.jpg`), public or member.
 */
export function stillFileName(title: string, frameUrl: string): string {
  const [day, file] = frameUrl.split('?')[0].split('/').slice(-2)
  const name =
    title
      .normalize('NFKD')
      .replace(/[̀-ͯ]/g, '')
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '')
      .slice(0, 60)
      .replace(/-+$/, '') || 'nationcam'
  const time = ((file as string | undefined) ?? '').replace(/\.jpg$/i, '')
  return [name, day, time].filter(Boolean).join('-') + '.jpg'
}

/** Hand `blob` to the browser as a download called `name`. */
export function saveBlob(blob: Blob, name: string): void {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  document.body.appendChild(a)
  a.click()
  a.remove()
  // Some browsers start the download after this task: revoke a little later.
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
}
