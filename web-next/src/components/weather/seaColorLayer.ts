import type {
  CustomLayerInterface,
  CustomRenderMethodInput,
  Map as MapLibre,
} from 'maplibre-gl'
import type { Program } from '@/components/weather/windLayer'
import type { SeaGrid } from '@/lib/swellFeed'
import {
  build,
  numbersToCard,
  uploadWind,
} from '@/components/weather/windLayer'
import { areaMesh } from '@/lib/radarMap'
import { FEET_PER_M, NO_SEA, SEA_PLANES } from '@/lib/swellFeed'
import { PALETTE_FT, swellPalette } from '@/lib/swellScale'

// Wave height as colour (DAN-658), under the moving crests. As the wind's
// colour does it: the picture's heights are smoothed once, into a finer
// picture over the part of the world the map can show, and only what is
// drawn is coloured, so a colour on the map is always the legend's colour for
// some height. Land, and waters the model does not cover, stay clear.

const SMOOTH_VERTEX = `#version 300 es
out vec2 v_at;
void main() { // one triangle over the whole picture
  v_at = vec2((gl_VertexID << 1) & 2, gl_VertexID & 2);
  gl_Position = vec4(v_at * 2.0 - 1.0, 0.0, 1.0);
}`

// A cubic B-spline over the sixteen heights around a place, held close to the
// plain blend of the nearest four. Points without a value are left out, and
// where they weigh more than about two thirds there is no sea.
const SMOOTH_FRAGMENT = `#version 300 es
precision highp float;
precision highp int;
precision highp sampler2D;
uniform sampler2D u_sea;
uniform vec4 u_area, u_bounds; // west, south, east, north
uniform ivec2 u_size;          // of one plane
in vec2 v_at;
out vec4 height;

vec4 smoothed(float t) {
  float t2 = t * t, t3 = t2 * t;
  return vec4(1.0 - 3.0*t + 3.0*t2 - t3, 3.0*t3 - 6.0*t2 + 4.0, -3.0*t3 + 3.0*t2 + 3.0*t + 1.0, t3) / 6.0;
}
void main() {
  height = vec4(0.0);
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
    float b = round(255.0 * texelFetch(u_sea, q, 0).r);
    if (b == ${NO_SEA}.0) continue;
    vec2 one = vec2((b - ${SEA_PLANES[0].zero}.0) * FEET_PER_STEP, 1.0);
    soft += one * sx[x] * sy[y];
    if (x > 0 && x < 3 && y > 0 && y < 3)
      plain += one * (x == 1 ? 1.0 - f.x : f.x) * (y == 1 ? 1.0 - f.y : f.y);
  }
  if (plain.y <= 0.0 && soft.y <= 0.0) return;
  if (plain.y <= 0.0) plain = soft;
  float near = plain.x / plain.y;
  float ft = clamp(soft.x / soft.y, near - SLACK, near + SLACK);
  // How much of the smooth blend had a value, kept with ten bits: the coast
  // is where it passes a third, a rounded line rather than the model's
  // squares, and a little nearer the shore than their middles.
  height = vec4(ft / PALETTE_FT, soft.y, 0.0, 1.0);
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
uniform sampler2D u_height, u_palette;
in vec2 v_at;
out vec4 color;
void main() {
  vec4 height = texture(u_height, v_at);
  // The palette's first colour is nothing: calm water is drawn with its second.
  float at = max(height.r * 255.0, 1.0);
  // A little see-through, so the land and water under it show (DAN-660).
  color = texture(u_palette, vec2((at + 0.5) / 256.0, 0.5)) * smoothstep(0.27, 0.4, height.g) * 0.82;
}`

/** How far smoothing may move a height, in feet. */
const SLACK_FT = 1
/** Smoothed pixels to a degree: sixteen to one of the model's points, so the
 *  coast is a smooth line. */
const PER_DEGREE = 64

export type Sea = {
  grid: SeaGrid
  /** The picture's pixels as they are (`colorSpaceConversion: 'none'`,
   *  `premultiplyAlpha: 'none'`). The layer closes it. */
  picture: ImageBitmap
}

/** Wave height as a layer of a MapLibre map. It draws nothing, without an
 *  error, where the browser cannot. */
export class SeaColorLayer implements CustomLayerInterface {
  readonly id = 'sea-color'
  readonly type = 'custom' as const
  readonly renderingMode = '2d' as const

  private map: MapLibre | null = null
  private smooth: Program | null = null
  private draw: Program | null = null
  private mesh: WebGLVertexArrayObject | null = null
  private corners: WebGLBuffer | null = null
  private vertices = 0
  private palette: WebGLTexture | null = null
  private height: WebGLTexture | null = null
  private arrived: Sea | null = null
  private none = true

  /** `area` is all the map can show, in degrees. */
  constructor(private area: SeaGrid['bounds']) {}

  /** The sea to show from now on; null for none. */
  setSea(sea: Sea | null): void {
    this.arrived?.picture.close()
    this.arrived = sea
    this.none = !sea
    this.map?.triggerRepaint()
  }

  onAdd(map: MapLibre, gl: WebGL2RenderingContext): void {
    try {
      this.smooth = build(
        gl,
        SMOOTH_VERTEX,
        SMOOTH_FRAGMENT.replaceAll('SLACK', SLACK_FT.toFixed(1))
          .replaceAll('PALETTE_FT', PALETTE_FT.toFixed(1))
          .replaceAll(
            'FEET_PER_STEP',
            (SEA_PLANES[0].step * FEET_PER_M).toFixed(6),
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
        swellPalette(),
      ),
    )
  }

  onRemove(_map: MapLibre, gl: WebGL2RenderingContext): void {
    this.map = null
    this.arrived?.picture.close()
    this.arrived = null
    gl.deleteTexture(this.height)
    gl.deleteTexture(this.palette)
    gl.deleteBuffer(this.corners)
    gl.deleteVertexArray(this.mesh)
    gl.deleteProgram(this.smooth?.program ?? null)
    gl.deleteProgram(this.draw?.program ?? null)
    this.height = null
  }

  /** Before the map draws: smooth a sea that has arrived. */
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
    gl.deleteTexture(this.height)
    this.height = texture(gl, gl.LINEAR)
    // Ten bits, a thirtieth of a foot: eight would show as steps.
    gl.texStorage2D(gl.TEXTURE_2D, 1, gl.RGB10_A2, width, height)
    const target = gl.createFramebuffer()
    gl.bindFramebuffer(gl.FRAMEBUFFER, target)
    gl.framebufferTexture2D(
      gl.FRAMEBUFFER,
      gl.COLOR_ATTACHMENT0,
      gl.TEXTURE_2D,
      this.height,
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
    gl.uniform1i(at.u_sea, 0)
    gl.uniform4f(at.u_area, west, south, east, north)
    gl.uniform4f(at.u_bounds, b.west, b.south, b.east, b.north)
    gl.uniform2i(at.u_size, grid.width_px, grid.height_px)
    gl.bindVertexArray(null)
    gl.drawArrays(gl.TRIANGLES, 0, 3)
    gl.bindFramebuffer(gl.FRAMEBUFFER, null)
    gl.deleteFramebuffer(target)
    gl.deleteTexture(raw)
  }

  render(gl: WebGL2RenderingContext, input: CustomRenderMethodInput): void {
    if (!this.map || this.none || !this.height || !this.draw) return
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
    gl.bindTexture(gl.TEXTURE_2D, this.height)
    gl.uniform1i(at.u_height, 0)
    gl.disable(gl.CULL_FACE)
    gl.bindVertexArray(this.mesh)
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, this.vertices)
    gl.bindVertexArray(null)
  }
}

/** A new texture, bound as the first. */
export function texture(
  gl: WebGL2RenderingContext,
  filter: number,
): WebGLTexture {
  const made = gl.createTexture()
  gl.activeTexture(gl.TEXTURE0)
  gl.bindTexture(gl.TEXTURE_2D, made)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, filter)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, filter)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE)
  return made
}
