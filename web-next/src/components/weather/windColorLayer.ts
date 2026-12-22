import type {
  CustomLayerInterface,
  CustomRenderMethodInput,
  Map as MapLibre,
} from 'maplibre-gl'
import type { Program, Wind } from '@/components/weather/windLayer'
import type { WindGrid } from '@/lib/wind'
import {
  build,
  numbersToCard,
  uploadWind,
} from '@/components/weather/windLayer'
import { areaMesh } from '@/lib/radarMap'
import { NO_WIND, WIND_ZERO } from '@/lib/wind'
import { PALETTE_MS, windPalette } from '@/lib/windScale'

// Wind speed as colour (DAN-652), under the flowing particles. As the radar
// does it: a picture is smoothed once, into a finer picture of speeds over the
// part of the world the map can show, and only what is drawn is coloured. So a
// colour on the map is always the legend's colour for some speed.

const SMOOTH_VERTEX = `#version 300 es
out vec2 v_at;
void main() { // one triangle over the whole picture
  v_at = vec2((gl_VertexID << 1) & 2, gl_VertexID & 2);
  gl_Position = vec4(v_at * 2.0 - 1.0, 0.0, 1.0);
}`

// A cubic B-spline over the sixteen speeds around a place evens out the
// model's squares; it is held close to the plain blend of the nearest four,
// so that a small windy spot is not lost. Points without a value are left out,
// and where they weigh more than half there is no wind, as in lib/wind.ts.
const SMOOTH_FRAGMENT = `#version 300 es
precision highp float;
precision highp int;
precision highp sampler2D;
uniform sampler2D u_wind;
uniform vec4 u_area, u_bounds; // west, south, east, north
uniform ivec2 u_size;          // of one plane
uniform float u_step_ms;
in vec2 v_at;
out vec4 speed;

vec4 smoothed(float t) {
  float t2 = t * t, t3 = t2 * t;
  return vec4(1.0 - 3.0*t + 3.0*t2 - t3, 3.0*t3 - 6.0*t2 + 4.0, -3.0*t3 + 3.0*t2 + 3.0*t + 1.0, t3) / 6.0;
}
void main() {
  speed = vec4(0.0);
  float lng = mix(u_area.x, u_area.z, v_at.x), lat = mix(u_area.w, u_area.y, v_at.y);
  vec2 at = vec2(mod(lng - u_bounds.x, 360.0) / (u_bounds.z - u_bounds.x),
                 (u_bounds.w - lat) / (u_bounds.w - u_bounds.y));
  if (at != clamp(at, 0.0, 1.0)) return;
  vec2 p = at * vec2(u_size) - 0.5;
  ivec2 i = ivec2(floor(p));
  vec2 f = fract(p);
  vec4 sx = smoothed(f.x), sy = smoothed(f.y);
  vec2 soft = vec2(0.0), plain = vec2(0.0);
  for (int y = 0; y < 4; y++) for (int x = 0; x < 4; x++) {
    ivec2 q = clamp(i + ivec2(x - 1, y - 1), ivec2(0), u_size - 1);
    vec2 uv = round(255.0 * vec2(
      texelFetch(u_wind, q, 0).r, texelFetch(u_wind, q + ivec2(0, u_size.y), 0).r));
    if (uv.x == ${NO_WIND}.0 || uv.y == ${NO_WIND}.0) continue;
    vec2 one = vec2(length((uv - ${WIND_ZERO}.0) * u_step_ms), 1.0);
    soft += one * sx[x] * sy[y];
    if (x > 0 && x < 3 && y > 0 && y < 3)
      plain += one * (x == 1 ? 1.0 - f.x : f.x) * (y == 1 ? 1.0 - f.y : f.y);
  }
  if (plain.y <= 0.0) return;
  float near = plain.x / plain.y;
  float ms = clamp(soft.x / soft.y, near - SLACK, near + SLACK);
  speed = vec4(ms / PALETTE_MS, 0.0, 0.0, plain.y < 0.5 ? 0.0 : 1.0);
}`

const DRAW_VERTEX = `#version 300 es
uniform mat4 u_matrix;
layout(location = 0) in vec4 a;
out vec2 v_at;
void main() {
  v_at = a.zw;
  gl_Position = u_matrix * vec4(a.xy, 0.0, 1.0);
}`

const DRAW_FRAGMENT = `#version 300 es
precision highp float;
uniform sampler2D u_speed, u_palette;
in vec2 v_at;
out vec4 color;
void main() {
  vec4 speed = texture(u_speed, v_at);
  // The palette's first colour is nothing: calm is drawn with its second.
  float at = max(speed.r * 255.0, 1.0);
  // A little see-through, so the land and water under it show (DAN-660).
  color = texture(u_palette, vec2((at + 0.5) / 256.0, 0.5)) * smoothstep(0.4, 0.6, speed.a) * 0.82;
}`

/** How far smoothing may move a speed, in m/s (about 5 mph). */
const SLACK_MS = 2.2
/** Smoothed pixels to a degree: four to one of HRRR's points. */
const PER_DEGREE = 64

/** Wind speed as a layer of a MapLibre map. Like the particles' layer it draws
 *  nothing, without an error, where the browser cannot. */
export class WindColorLayer implements CustomLayerInterface {
  readonly id = 'wind-color'
  readonly type = 'custom' as const
  readonly renderingMode = '2d' as const

  private map: MapLibre | null = null
  private smooth: Program | null = null
  private draw: Program | null = null
  private mesh: WebGLVertexArrayObject | null = null
  private corners: WebGLBuffer | null = null
  private vertices = 0
  private palette: WebGLTexture | null = null
  private speed: WebGLTexture | null = null
  private arrived: Wind | null = null
  private none = true

  /** `area` is all the map can show, in degrees. */
  constructor(private area: WindGrid['bounds']) {}

  /** The wind to show from now on; null for none. The layer closes its
   *  picture. */
  setWind(wind: Wind | null): void {
    this.arrived?.picture.close()
    this.arrived = wind
    this.none = !wind
    this.map?.triggerRepaint()
  }

  onAdd(map: MapLibre, gl: WebGL2RenderingContext): void {
    try {
      this.smooth = build(
        gl,
        SMOOTH_VERTEX,
        SMOOTH_FRAGMENT.replaceAll('SLACK', SLACK_MS.toFixed(1)).replaceAll(
          'PALETTE_MS',
          PALETTE_MS.toFixed(1),
        ),
      )
      this.draw = build(gl, DRAW_VERTEX, DRAW_FRAGMENT)
    } catch {
      return // `map` stays null, and nothing is ever drawn
    }
    this.map = map
    const corners = areaMesh(this.area)
    this.vertices = corners.length / 4
    this.mesh = gl.createVertexArray()
    this.corners = gl.createBuffer()
    gl.bindVertexArray(this.mesh)
    gl.bindBuffer(gl.ARRAY_BUFFER, this.corners)
    gl.bufferData(gl.ARRAY_BUFFER, corners, gl.STATIC_DRAW)
    gl.enableVertexAttribArray(0)
    gl.vertexAttribPointer(0, 4, gl.FLOAT, false, 0, 0)
    gl.bindVertexArray(null)
    gl.bindBuffer(gl.ARRAY_BUFFER, null)

    this.palette = texture(gl, gl.LINEAR)
    numbersToCard(gl, () =>
      gl.texImage2D(
        gl.TEXTURE_2D,
        0,
        gl.RGBA,
        256,
        1,
        0,
        gl.RGBA,
        gl.UNSIGNED_BYTE,
        windPalette(),
      ),
    )
  }

  onRemove(_map: MapLibre, gl: WebGL2RenderingContext): void {
    this.map = null
    this.arrived?.picture.close()
    this.arrived = null
    gl.deleteTexture(this.speed)
    gl.deleteTexture(this.palette)
    gl.deleteBuffer(this.corners)
    gl.deleteVertexArray(this.mesh)
    gl.deleteProgram(this.smooth?.program ?? null)
    gl.deleteProgram(this.draw?.program ?? null)
    this.speed = null
  }

  /** Before the map draws: smooth a wind that has arrived. */
  prerender(gl: WebGL2RenderingContext): void {
    if (!this.map || !this.arrived || !this.smooth) return
    const { grid, picture } = this.arrived
    this.arrived = null
    const raw = texture(gl, gl.NEAREST)
    uploadWind(gl, picture)

    const { west, south, east, north } = this.area
    const most = gl.getParameter(gl.MAX_TEXTURE_SIZE) as number
    const width = Math.min(Math.ceil((east - west) * PER_DEGREE), most)
    const height = Math.min(Math.ceil((north - south) * PER_DEGREE), most)
    gl.deleteTexture(this.speed)
    this.speed = texture(gl, gl.LINEAR)
    // Ten bits, a sixteenth of a m/s: eight would show as steps in the colour.
    gl.texStorage2D(gl.TEXTURE_2D, 1, gl.RGB10_A2, width, height)
    const target = gl.createFramebuffer()
    gl.bindFramebuffer(gl.FRAMEBUFFER, target)
    gl.framebufferTexture2D(
      gl.FRAMEBUFFER,
      gl.COLOR_ATTACHMENT0,
      gl.TEXTURE_2D,
      this.speed,
      0,
    )
    gl.viewport(0, 0, width, height)
    for (const what of [
      gl.BLEND,
      gl.DEPTH_TEST,
      gl.STENCIL_TEST,
      gl.SCISSOR_TEST,
      gl.CULL_FACE,
    ])
      gl.disable(what)
    gl.colorMask(true, true, true, true)
    const { program, at } = this.smooth
    const b = grid.bounds
    gl.useProgram(program)
    gl.bindTexture(gl.TEXTURE_2D, raw)
    gl.uniform1i(at.u_wind, 0)
    gl.uniform4f(at.u_area, west, south, east, north)
    gl.uniform4f(at.u_bounds, b.west, b.south, b.east, b.north)
    gl.uniform2i(at.u_size, grid.width_px, grid.height_px)
    gl.uniform1f(at.u_step_ms, grid.step_ms)
    gl.bindVertexArray(null)
    gl.drawArrays(gl.TRIANGLES, 0, 3)
    gl.bindFramebuffer(gl.FRAMEBUFFER, null)
    gl.deleteFramebuffer(target)
    gl.deleteTexture(raw)
  }

  render(gl: WebGL2RenderingContext, input: CustomRenderMethodInput): void {
    if (!this.map || this.none || !this.speed || !this.draw) return
    const { program, at } = this.draw
    gl.useProgram(program)
    gl.uniformMatrix4fv(
      at.u_matrix,
      false,
      input.defaultProjectionData.mainMatrix as Float32Array,
    )
    gl.activeTexture(gl.TEXTURE1)
    gl.bindTexture(gl.TEXTURE_2D, this.palette)
    gl.uniform1i(at.u_palette, 1)
    gl.activeTexture(gl.TEXTURE0)
    gl.bindTexture(gl.TEXTURE_2D, this.speed)
    gl.uniform1i(at.u_speed, 0)
    gl.disable(gl.CULL_FACE)
    gl.bindVertexArray(this.mesh)
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, this.vertices)
    gl.bindVertexArray(null)
  }
}

/** A new texture, bound as the first. */
function texture(gl: WebGL2RenderingContext, filter: number): WebGLTexture {
  const made = gl.createTexture()
  gl.activeTexture(gl.TEXTURE0)
  gl.bindTexture(gl.TEXTURE_2D, made)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, filter)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, filter)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE)
  return made
}
