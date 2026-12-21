import type {
  CustomLayerInterface,
  CustomRenderMethodInput,
  Map as MapLibre,
} from 'maplibre-gl'
import type { WindGrid } from '@/lib/wind'
import { mercator } from '@/lib/radarMap'
import {
  MOST_PARTICLES,
  NO_WIND,
  WIND_ZERO,
  crowdedShare,
  particleCount,
  spawnArea,
  windScale,
} from '@/lib/wind'

// Wind as flowing particles (DAN-651). The idea, a cloud of points that the
// graphics card itself moves through a picture of the wind and now and then
// drops somewhere new, is from mapbox/webgl-wind (ISC); keeping the particles
// inside the view, so that zooming in does not thin them out, from
// sakitam-fdd/wind-layer (MIT). The code is our own; none of theirs is in it.
//
// Both of those leave trails by fading a picture of the screen, which smears
// when the map moves. Here a trail is a line through the places a particle
// was at, kept as places on the map: it moves and grows with the ground.
//
// The places are in buffers, one for each moment, used in a ring. A frame
// writes the newest from the one before (transform feedback, so nothing comes
// back to the processor) and draws the lines from each to the next.

/** A particle: x and y in Mercator from the anchor, its age in seconds, and
 *  the wind there in m/s, below 0 where there is none. */
const FLOATS = 4
/** Moments a trail goes through, and the seconds between two of them. */
const MOMENTS = 14
const STEP = 0.09
/** The width of a trail, in pixels of the page. */
const WIDTH = 1.4

const MOVE_VERTEX = `#version 300 es
precision highp float;
precision highp int;
precision highp sampler2D;
layout(location = 0) in vec4 a_was;
out vec4 v_now;
uniform sampler2D u_wind;
uniform vec4 u_bounds;   // of the grid: west and width in Mercator, north and south in degrees
uniform ivec2 u_size;    // of the grid, in pixels
uniform float u_step_ms;
uniform vec2 u_anchor;
uniform vec4 u_area;     // where particles live, from the anchor
uniform float u_seconds, u_scale, u_crowded;
uniform bool u_zooming;
uniform uint u_moment;

// Stirs the bits of a number (the last step of MurmurHash3, public domain).
uint stirred(uint n) {
  n ^= n >> 16u; n *= 0x85ebca6bu;
  n ^= n >> 13u; n *= 0xc2b2ae35u;
  return n ^ (n >> 16u);
}
// From 0 to 1, for this particle: one of four at each moment.
float random(uint moment, uint which) {
  return float(stirred(uint(gl_VertexID) + stirred(moment * 4u + which)) >> 8u) / 16777216.0;
}

// The same sums as windAt in lib/wind.ts. The last number is 0 for no wind.
vec3 wind(vec2 at) {
  float across = fract(u_anchor.x + at.x - u_bounds.x) / u_bounds.y;
  float lat = degrees(atan(sinh(radians(180.0) * (1.0 - 2.0 * (u_anchor.y + at.y)))));
  float down = (u_bounds.z - lat) / (u_bounds.z - u_bounds.w);
  if (across > 1.0 || down < 0.0 || down > 1.0) return vec3(0.0);
  vec2 p = vec2(across, down) * vec2(u_size) - 0.5;
  ivec2 i = ivec2(floor(p));
  vec2 f = fract(p);
  vec3 sum = vec3(0.0);
  for (int y = 0; y < 2; y++) for (int x = 0; x < 2; x++) {
    ivec2 q = clamp(i + ivec2(x, y), ivec2(0), u_size - 1);
    vec2 uv = round(255.0 * vec2(
      texelFetch(u_wind, q, 0).r, texelFetch(u_wind, q + ivec2(0, u_size.y), 0).r));
    if (uv.x == ${NO_WIND}.0 || uv.y == ${NO_WIND}.0) continue;
    float part = (x == 0 ? 1.0 - f.x : f.x) * (y == 0 ? 1.0 - f.y : f.y);
    sum += vec3((uv - ${WIND_ZERO}.0) * u_step_ms, 1.0) * part;
  }
  return sum.z < 0.5 ? vec3(0.0) : vec3(sum.xy / sum.z, 1.0);
}

void main() {
  vec2 chance = vec2(random(u_moment, 0u), random(u_moment, 1u));
  float life = 2.0 + 3.0 * random(0u, 3u);
  vec2 at = a_was.xy;
  float age = a_was.z + u_seconds;
  vec2 inside = (at - u_area.xy) / u_area.zw;
  bool drop = age > life || random(u_moment, 2u) < u_crowded;
  bool left = inside != clamp(inside, 0.0, 1.0);
  bool again = drop || left;
  if (drop || (left && u_zooming)) at = u_area.xy + chance * u_area.zw;
  // One that left the view comes in at the other side: after a pan the new
  // strip of map is as full as the rest. (In a zoom the edges close in, and
  // they would gather there.)
  else if (left) at = u_area.xy + fract(inside) * u_area.zw;
  if (again) age = 0.0;
  vec3 w = wind(at);
  // Where there is no wind a particle waits out its life unseen: were it
  // moved at once, they would all crowd where there is some.
  bool blows = w.z > 0.0 && (again || a_was.w >= 0.0);
  if (blows && !again) at += vec2(w.x, -w.y) * u_scale * u_seconds;
  v_now = vec4(at, age, blows ? length(w.xy) : -1.0);
}`

const MOVE_FRAGMENT = `#version 300 es
void main() {}`

const DRAW_VERTEX = `#version 300 es
precision highp float;
layout(location = 0) in vec4 a_from;
layout(location = 1) in vec4 a_to;
uniform mat4 u_matrix;
uniform vec2 u_screen, u_fade;
uniform float u_half;
out float v_alpha, v_side;
void main() {
  vec4 from = u_matrix * vec4(a_from.xy, 0.0, 1.0);
  vec4 to = u_matrix * vec4(a_to.xy, 0.0, 1.0);
  vec2 along = (to.xy / to.w - from.xy / from.w) * u_screen;
  // One that started again since is younger: that is a jump, not a line.
  bool line = a_to.z > a_from.z && min(a_from.w, a_to.w) >= 0.0 && length(along) > 0.0;
  bool end = gl_VertexID > 1;
  v_side = (gl_VertexID % 2 == 0 ? 1.0 : -1.0) * (u_half + 1.0);
  v_alpha = (end ? u_fade.y : u_fade.x)
    * mix(0.3, 0.95, smoothstep(1.0, 14.0, end ? a_to.w : a_from.w));
  gl_Position = end ? to : from;
  if (line) gl_Position.xy +=
    normalize(vec2(-along.y, along.x)) * v_side * 2.0 / u_screen * gl_Position.w;
  else gl_Position = vec4(2.0, 2.0, 2.0, 1.0);
}`

const DRAW_FRAGMENT = `#version 300 es
precision highp float;
uniform float u_half;
in float v_alpha, v_side;
out vec4 color;
void main() {
  float alpha = v_alpha * clamp(u_half + 0.5 - abs(v_side), 0.0, 1.0);
  color = vec4(0.95, 0.95, 0.93, 1.0) * alpha;
}`

export type Wind = {
  grid: WindGrid
  /** The picture's pixels as they are: made with `colorSpaceConversion:
   *  'none'` and `premultiplyAlpha: 'none'`. The layer closes it. */
  picture: ImageBitmap
}

/**
 * Flowing wind as a layer of a MapLibre map. It draws nothing until it has a
 * wind, and nothing, without an error, where the browser cannot. It moves
 * only while the map is on screen; for someone who asked for less motion it
 * draws the same trails standing still, anew after each move of the map.
 */
export class WindLayer implements CustomLayerInterface {
  readonly id = 'wind'
  readonly type = 'custom' as const
  readonly renderingMode = '2d' as const

  private map: MapLibre | null = null
  private move: Program | null = null
  private draw: Program | null = null
  private moments: Array<WebGLBuffer> = []
  /** For each moment: reading it, and the lines from it to the next. */
  private reads: Array<WebGLVertexArrayObject> = []
  private lines: Array<WebGLVertexArrayObject> = []
  /** How large the world was at each moment, in pixels. */
  private worlds: Array<number> = []
  private texture: WebGLTexture | null = null
  private grid: WindGrid | null = null
  private arrived: Wind | null = null

  /** Places are counted from here, near the view: a number that only holds
   *  seven digits is too coarse for the whole world at street level. */
  private anchor: [number, number] = [0, 0]
  /** The moment being written, counted from the start, and how far it is. */
  private moment = 1
  private seconds = 0
  private last: number | null = null
  private onScreen = true
  private lessMotion: MediaQueryList | null = null
  /** The still trails are of another view, or of an older wind. */
  private stale = true
  private stopListening: () => void = () => {}

  /** The wind to show from now on; null for none. */
  setWind(wind: Wind | null): void {
    this.arrived?.picture.close()
    this.arrived = wind
    if (!wind) this.grid = null
    this.redo()
  }

  onAdd(map: MapLibre, gl: WebGL2RenderingContext): void {
    try {
      this.move = build(gl, MOVE_VERTEX, MOVE_FRAGMENT, 'v_now')
      this.draw = build(gl, DRAW_VERTEX, DRAW_FRAGMENT)
    } catch {
      return // `map` stays null, and nothing is ever drawn
    }
    this.map = map
    const { lng, lat } = map.getCenter()
    this.anchor = mercator(lng, lat)

    // Older than any gets: the first step gives every one a place.
    const old = new Float32Array(MOST_PARTICLES * FLOATS).fill(1e6)
    this.moments = Array.from({ length: MOMENTS }, () => {
      const buffer = gl.createBuffer()
      gl.bindBuffer(gl.ARRAY_BUFFER, buffer)
      gl.bufferData(gl.ARRAY_BUFFER, old, gl.DYNAMIC_COPY)
      return buffer
    })
    this.worlds = this.moments.map(() => worldSize(map))
    this.reads = this.moments.map((from) => arrays(gl, [from], 0))
    this.lines = this.moments.map((from, i) =>
      arrays(gl, [from, this.moments[(i + 1) % MOMENTS]], 1),
    )
    gl.bindBuffer(gl.ARRAY_BUFFER, null)

    this.lessMotion = matchMedia('(prefers-reduced-motion: reduce)')
    const redo = () => this.redo()
    const seen = new IntersectionObserver((entries) => {
      this.onScreen = entries[entries.length - 1].isIntersecting
      map.triggerRepaint()
    })
    seen.observe(map.getContainer())
    this.lessMotion.addEventListener('change', redo)
    map.on('moveend', redo)
    this.stopListening = () => {
      seen.disconnect()
      this.lessMotion?.removeEventListener('change', redo)
      map.off('moveend', redo)
    }
  }

  onRemove(_map: MapLibre, gl: WebGL2RenderingContext): void {
    // First, so that nothing below asks a map that is going away to draw.
    this.map = null
    this.stopListening()
    this.setWind(null)
    for (const v of [...this.reads, ...this.lines]) gl.deleteVertexArray(v)
    for (const b of this.moments) gl.deleteBuffer(b)
    gl.deleteTexture(this.texture)
    gl.deleteProgram(this.move?.program ?? null)
    gl.deleteProgram(this.draw?.program ?? null)
    this.texture = null
  }

  /** Before the map draws: take a new wind, and move the particles. */
  prerender(gl: WebGL2RenderingContext): void {
    if (!this.map) return
    if (this.arrived) this.upload(gl, this.arrived)
    if (!this.grid) return

    if (this.lessMotion?.matches) {
      // Whole trails at once, when the map has come to rest.
      if (!this.stale || this.map.isMoving()) return
      this.stale = false
      for (let i = 0; i < MOMENTS; i++) this.finishMoment(gl)
      this.seconds = 0
      this.step(gl, 0)
      return
    }
    // A hidden tab gets no frames; after a pause it goes on where it was.
    const now = performance.now()
    if (this.onScreen && this.last !== null)
      this.seconds += Math.min((now - this.last) / 1000, STEP)
    this.last = this.onScreen ? now : null
    if (this.seconds >= STEP) {
      this.finishMoment(gl)
      this.seconds -= STEP
    }
    this.step(gl, this.seconds)
  }

  render(gl: WebGL2RenderingContext, input: CustomRenderMethodInput): void {
    if (!this.map || !this.grid || !this.draw) return
    const { program, at } = this.draw
    const { width, height } = this.map.getCanvas()
    const { clientWidth, clientHeight } = this.map.getContainer()
    gl.useProgram(program)
    gl.uniformMatrix4fv(
      at.u_matrix,
      false,
      movedTo(input.defaultProjectionData.mainMatrix, this.anchor),
    )
    gl.uniform2f(at.u_screen, width, height)
    gl.uniform1f(at.u_half, (WIDTH * this.map.getPixelRatio()) / 2)
    gl.disable(gl.CULL_FACE)

    const count = particleCount(clientWidth, clientHeight)
    const world = worldSize(this.map)
    const part = this.seconds / STEP
    // The oldest first, so that the bright ends lie on top.
    for (let back = MOMENTS - 1; back > 0; back--) {
      const from = (this.moment - back + MOMENTS) % MOMENTS
      // After a zoom, old trails are too long or too short for the wind.
      const zoomed = Math.abs(Math.log2(world / this.worlds[from]))
      const fade = (steps: number) =>
        Math.max(0, 1 - Math.max(0, steps) / (MOMENTS - 1)) *
        Math.max(0, 1 - zoomed)
      gl.uniform2f(at.u_fade, fade(back - 1 + part), fade(back - 2 + part))
      gl.bindVertexArray(this.lines[from])
      gl.drawArraysInstanced(gl.TRIANGLE_STRIP, 0, 4, count)
    }
    gl.bindVertexArray(null)

    if (this.onScreen && !this.lessMotion?.matches) this.map.triggerRepaint()
  }

  private redo(): void {
    this.stale = true
    this.map?.triggerRepaint()
  }

  private finishMoment(gl: WebGL2RenderingContext): void {
    this.step(gl, STEP)
    this.moment++
  }

  /** Writes the newest moment: `seconds` after the one before it. */
  private step(gl: WebGL2RenderingContext, seconds: number): void {
    if (!this.map || !this.grid || !this.move) return
    const { program, at } = this.move
    const { bounds, width_px, height_px, step_ms } = this.grid
    const before = (this.moment - 1) % MOMENTS
    const newest = this.moment % MOMENTS
    const world = worldSize(this.map)
    this.worlds[newest] = world
    const view = this.map.getBounds()
    const [x, y, w, h] = spawnArea({
      west: view.getWest(),
      south: view.getSouth(),
      east: view.getEast(),
      north: view.getNorth(),
    })

    gl.useProgram(program)
    gl.activeTexture(gl.TEXTURE0)
    gl.bindTexture(gl.TEXTURE_2D, this.texture)
    gl.uniform1i(at.u_wind, 0)
    gl.uniform4f(
      at.u_bounds,
      mercator(bounds.west, 0)[0],
      (bounds.east - bounds.west) / 360,
      bounds.north,
      bounds.south,
    )
    gl.uniform2i(at.u_size, width_px, height_px)
    gl.uniform1f(at.u_step_ms, step_ms)
    gl.uniform2f(at.u_anchor, ...this.anchor)
    gl.uniform4f(at.u_area, x - this.anchor[0], y - this.anchor[1], w, h)
    gl.uniform1f(at.u_seconds, seconds)
    gl.uniform1f(at.u_scale, windScale(world))
    gl.uniform1f(at.u_crowded, crowdedShare(this.worlds[before], world))
    gl.uniform1i(at.u_zooming, world === this.worlds[before] ? 0 : 1)
    gl.uniform1ui(at.u_moment, this.moment)

    gl.bindVertexArray(this.reads[before])
    gl.bindBufferBase(gl.TRANSFORM_FEEDBACK_BUFFER, 0, this.moments[newest])
    gl.enable(gl.RASTERIZER_DISCARD)
    gl.beginTransformFeedback(gl.POINTS)
    gl.drawArrays(gl.POINTS, 0, MOST_PARTICLES)
    gl.endTransformFeedback()
    gl.disable(gl.RASTERIZER_DISCARD)
    gl.bindBufferBase(gl.TRANSFORM_FEEDBACK_BUFFER, 0, null)
    gl.bindVertexArray(null)
  }

  private upload(gl: WebGL2RenderingContext, wind: Wind): void {
    this.arrived = null
    this.grid = wind.grid
    this.texture ??= gl.createTexture()
    gl.activeTexture(gl.TEXTURE0)
    gl.bindTexture(gl.TEXTURE_2D, this.texture)
    // Read pixel by pixel: the shader blends, and leaves out "no value".
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.NEAREST)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.NEAREST)
    uploadWind(gl, wind.picture)
  }
}

/** Puts a wind's picture into the bound texture, and closes it. */
export function uploadWind(
  gl: WebGL2RenderingContext,
  picture: ImageBitmap,
): void {
  numbersToCard(gl, () =>
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.R8, gl.RED, gl.UNSIGNED_BYTE, picture),
  )
  picture.close()
}

/** The pixels are numbers: nothing may convert, flip or multiply them. */
export function numbersToCard(
  gl: WebGL2RenderingContext,
  upload: () => void,
): void {
  gl.pixelStorei(gl.UNPACK_ALIGNMENT, 1)
  gl.pixelStorei(gl.UNPACK_FLIP_Y_WEBGL, false)
  gl.pixelStorei(gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL, false)
  gl.pixelStorei(gl.UNPACK_COLORSPACE_CONVERSION_WEBGL, gl.NONE)
  upload()
  gl.pixelStorei(
    gl.UNPACK_COLORSPACE_CONVERSION_WEBGL,
    gl.BROWSER_DEFAULT_WEBGL,
  )
  gl.pixelStorei(gl.UNPACK_ALIGNMENT, 4)
}

/** The whole world's width on this map, in pixels of the page. */
const worldSize = (map: MapLibre) => 512 * 2 ** map.getZoom()

/** The map's matrix for places counted from `anchor`. */
function movedTo(m: ArrayLike<number>, [x, y]: [number, number]) {
  const out = Float32Array.from(m)
  for (let i = 0; i < 4; i++) out[12 + i] = m[i] * x + m[4 + i] * y + m[12 + i]
  return out
}

/** Attributes 0, 1, … read from `buffers`: a new particle for every vertex,
 *  or, with a divisor of 1, for every line. */
function arrays(
  gl: WebGL2RenderingContext,
  buffers: Array<WebGLBuffer>,
  divisor: 0 | 1,
) {
  const array = gl.createVertexArray()
  gl.bindVertexArray(array)
  buffers.forEach((buffer, i) => {
    gl.bindBuffer(gl.ARRAY_BUFFER, buffer)
    gl.enableVertexAttribArray(i)
    gl.vertexAttribPointer(i, FLOATS, gl.FLOAT, false, 0, 0)
    gl.vertexAttribDivisor(i, divisor)
  })
  gl.bindVertexArray(null)
  return array
}

export type Program = {
  program: WebGLProgram
  /** Where each uniform is. */
  at: Record<string, WebGLUniformLocation | null>
}

/** `kept` is the output that is written back to a buffer. */
export function build(
  gl: WebGL2RenderingContext,
  vertex: string,
  fragment: string,
  kept?: string,
): Program {
  const program = gl.createProgram()
  for (const [kind, source] of [
    [gl.VERTEX_SHADER, vertex],
    [gl.FRAGMENT_SHADER, fragment],
  ] as const) {
    const shader = gl.createShader(kind)!
    gl.shaderSource(shader, source)
    gl.compileShader(shader)
    gl.attachShader(program, shader)
    gl.deleteShader(shader)
  }
  if (kept)
    gl.transformFeedbackVaryings(program, [kept], gl.INTERLEAVED_ATTRIBS)
  gl.linkProgram(program)
  if (!gl.getProgramParameter(program, gl.LINK_STATUS))
    throw new Error(`wind layer: ${gl.getProgramInfoLog(program) ?? ''}`)
  const at: Program['at'] = {}
  const uniforms = gl.getProgramParameter(program, gl.ACTIVE_UNIFORMS) as number
  for (let i = 0; i < uniforms; i++) {
    const name = gl.getActiveUniform(program, i)!.name
    at[name] = gl.getUniformLocation(program, name)
  }
  return { program, at }
}
