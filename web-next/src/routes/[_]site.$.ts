import { createFileRoute } from '@tanstack/react-router'
import {
  SITE_RESPONSE_HEADERS,
  siteServerFetch,
  visitorFromHeaders,
} from '@/lib/v1/siteServer'
import { isSitePath } from '@/lib/v1/siteRoutes'

/**
 * `/_site/*`: how a browser that is not signed in reads the public catalogue
 * (DAN-584). `/api/v1` has no anonymous access, so the web server makes the
 * call as the website itself: it adds its own credential (`SITE_API_KEY`,
 * which never leaves the server) and says which visitor the call is for, so
 * the API can rate-limit per visitor.
 *
 * Only the Catalogue operations in `lib/v1/siteRoutes.ts` are forwarded:
 * anything else is 404. Nothing the browser sent is passed on except the
 * path, the query string and, for the two public writes, the JSON body. The
 * answer's status, body and rate-limit headers go back unchanged.
 */
async function forward({ request }: { request: Request }): Promise<Response> {
  const url = new URL(request.url)
  const path = url.pathname.slice('/_site'.length)
  if (!isSitePath(request.method, path)) {
    return Response.json(
      { error: { code: 'not_found', message: 'not found' } },
      { status: 404 },
    )
  }

  const init: RequestInit = { method: request.method, redirect: 'manual' }
  if (request.method === 'POST') {
    // The API caps a public form at 16 KB; a body is small enough to hold.
    const body = await request.text()
    if (body) {
      init.body = body
      init.headers = {
        'Content-Type':
          request.headers.get('content-type') ?? 'application/json',
      }
    }
  }

  const upstream = await siteServerFetch(
    `${path}${url.search}`,
    init,
    visitorFromHeaders(request.headers),
  )
  const headers = new Headers()
  for (const name of SITE_RESPONSE_HEADERS) {
    const value = upstream.headers.get(name)
    if (value) headers.set(name, value)
  }
  // Map tiles and letters are large and come uncompressed from the API
  // (DAN-646); nothing else forwarded here is.
  if (path.startsWith('/catalogue/map/') && upstream.ok && upstream.body) {
    headers.set('vary', 'Accept-Encoding')
    if (/\bgzip\b/.test(request.headers.get('accept-encoding') ?? '')) {
      headers.set('content-encoding', 'gzip')
      return new Response(
        upstream.body.pipeThrough(new CompressionStream('gzip')),
        { status: upstream.status, headers },
      )
    }
  }
  return new Response(upstream.body, { status: upstream.status, headers })
}

export const Route = createFileRoute('/_site/$')({
  server: {
    handlers: {
      GET: forward,
      POST: forward,
      // Not in the list for any path, so these answer 404 here instead of
      // falling through to a rendered page.
      PUT: forward,
      PATCH: forward,
      DELETE: forward,
    },
  },
})
