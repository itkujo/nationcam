import type { CustomLayerInterface, CustomRenderMethodInput } from 'maplibre-gl'
import type { SiteRadarMap } from '@/lib/types'
import { areaMesh, quietValue, radarPalette } from '@/lib/radarMap'

const VERTEX = `#version 300 es
uniform mat4 u_matrix;
in vec4 a;
out vec2 v_at;
void main() {
  v_at = a.zw;
  gl_Position = u_matrix * vec4(a.xy, 0.0, 1.0);
}`

// Strengths are smoothed first and coloured afterwards: a colour on the map is
// always the legend's colour for some strength. Two curves run over the same
// sixteen values. The one that is drawn (a cubic B-spline) evens out the
// one-kilometre squares; the other (Catmull-Rom, held between the four values
// around it) passes through NOAA's own numbers. What is drawn is never more
// than 5 dBZ, one mark of the legend, from the second, so smoothing cannot
// flatten a small heavy core or paint rain far from where it was measured.
const FRAGMENT = `#version 300 es
precision highp float;
precision highp sampler2D;
uniform sampler2D u_from, u_to, u_palette;
uniform float u_mix, u_quiet, u_slack;
uniform vec2 u_size;
in vec2 v_at;
out vec4 color;

vec4 through(float t) {
  float t2 = t * t, t3 = t2 * t;
  return vec4(-t3 + 2.0*t2 - t, 3.0*t3 - 5.0*t2 + 2.0, -3.0*t3 + 4.0*t2 + t, t3 - t2) * 0.5;
}
vec4 smoothed(float t) {
  float t2 = t * t, t3 = t2 * t;
  return vec4(1.0 - 3.0*t + 3.0*t2 - t3, 3.0*t3 - 6.0*t2 + 4.0, -3.0*t3 + 3.0*t2 + 3.0*t + 1.0, t3) / 6.0;
}
float value(sampler2D tex, ivec2 p) {
  return max(texelFetch(tex, clamp(p, ivec2(0), ivec2(u_size) - 1), 0).r * 255.0, u_quiet);
}
vec4 radar(sampler2D tex) {
  vec2 p = v_at * u_size - 0.5;
  ivec2 i = ivec2(floor(p));
  vec2 f = fract(p);
  vec4 tx = through(f.x), ty = through(f.y), sx = smoothed(f.x), sy = smoothed(f.y);
  float exact = 0.0, soft = 0.0, low = 255.0, high = 0.0;
  for (int y = 0; y < 4; y++) for (int x = 0; x < 4; x++) {
    float v = value(tex, i + ivec2(x - 1, y - 1));
    exact += v * tx[x] * ty[y];
    soft += v * sx[x] * sy[y];
    if (x > 0 && x < 3 && y > 0 && y < 3) { low = min(low, v); high = max(high, v); }
  }
  exact = clamp(exact, low, high);
  float v = clamp(soft, exact - u_slack, exact + u_slack);
  return texture(u_palette, vec2((v + 0.5) / 256.0, 0.5));
}
void main() {
  color = u_mix <= 0.0 ? radar(u_from) : mix(radar(u_from), radar(u_to), u_mix);
}`

/** How far smoothing may move a strength, in dBZ. */
const SLACK_DBZ = 5

/** Radar frames as a layer of a MapLibre map (DAN-646). `show` says which
 *  frames are on it; the map is drawn again when it changes. */
export class RadarLayer implements CustomLayerInterface {
  readonly id = 'radar'
  readonly type = 'custom' as const
  readonly renderingMode = '2d' as const

  private repaint: () => void = () => {}
  private program: WebGLProgram | null = null
  private mesh: WebGLVertexArrayObject | null = null
  private vertices = 0
  private palette: WebGLTexture | null = null
  private frames = new Map<string, WebGLTexture>()
  private shown: { from: string; to: string; mix: number } | null = null

  constructor(
    private radar: Pick<SiteRadarMap, 'grid' | 'scale'>,
    /** The frames that have arrived, by address. */
    private pictures: ReadonlyMap<string, ImageBitmap>,
  ) {}

  /** Nothing is drawn for a frame that has not arrived. */
  show(from: string | null, to: string | null = from, mix = 0): void {
    const was = this.shown
    this.shown = from && to ? { from, to, mix } : null
    // The loop asks on every frame, also while it rests: the same picture is
    // not drawn again.
    if (
      was?.from !== this.shown?.from ||
      was?.to !== this.shown?.to ||
      was?.mix !== this.shown?.mix
    )
      this.repaint()
  }

  onAdd(map: { triggerRepaint: () => void }, gl: WebGL2RenderingContext): void {
    this.repaint = () => map.triggerRepaint()
    const program = gl.createProgram()
    for (const [kind, source] of [
      [gl.VERTEX_SHADER, VERTEX],
      [gl.FRAGMENT_SHADER, FRAGMENT],
    ] as const) {
      const shader = gl.createShader(kind)!
      gl.shaderSource(shader, source)
      gl.compileShader(shader)
      gl.attachShader(program, shader)
      gl.deleteShader(shader)
    }
    gl.linkProgram(program)
    if (!gl.getProgramParameter(program, gl.LINK_STATUS))
      throw new Error(`radar layer: ${gl.getProgramInfoLog(program) ?? ''}`)
    this.program = program

    const corners = areaMesh(this.radar.grid.bounds)
    this.vertices = corners.length / 4
    this.mesh = gl.createVertexArray()
    gl.bindVertexArray(this.mesh)
    gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer())
    gl.bufferData(gl.ARRAY_BUFFER, corners, gl.STATIC_DRAW)
    const at = gl.getAttribLocation(program, 'a')
    gl.enableVertexAttribArray(at)
    gl.vertexAttribPointer(at, 4, gl.FLOAT, false, 0, 0)
    gl.bindVertexArray(null)

    this.palette = this.texture(gl, gl.LINEAR)
    this.plainPixels(gl, () =>
      gl.texImage2D(
        gl.TEXTURE_2D,
        0,
        gl.RGBA,
        256,
        1,
        0,
        gl.RGBA,
        gl.UNSIGNED_BYTE,
        radarPalette(this.radar.scale, this.radar.grid),
      ),
    )
  }

  onRemove(_map: unknown, gl: WebGL2RenderingContext): void {
    for (const t of this.frames.values()) gl.deleteTexture(t)
    this.frames.clear()
    gl.deleteTexture(this.palette)
    gl.deleteVertexArray(this.mesh)
    gl.deleteProgram(this.program)
  }

  render(gl: WebGL2RenderingContext, input: CustomRenderMethodInput): void {
    for (const [url, texture] of this.frames)
      if (!this.pictures.has(url)) {
        gl.deleteTexture(texture)
        this.frames.delete(url)
      }
    if (!this.shown || !this.program) return
    const from = this.frame(gl, this.shown.from)
    const to = this.frame(gl, this.shown.to)
    if (!from || !to) return

    const { grid, scale } = this.radar
    const uniform = (name: string) => gl.getUniformLocation(this.program!, name)
    gl.useProgram(this.program)
    gl.uniformMatrix4fv(
      uniform('u_matrix'),
      false,
      input.defaultProjectionData.mainMatrix as Float32Array,
    )
    gl.uniform2f(uniform('u_size'), grid.width_px, grid.height_px)
    gl.uniform1f(uniform('u_quiet'), quietValue(scale, grid))
    gl.uniform1f(uniform('u_slack'), SLACK_DBZ / grid.step_dbz)
    gl.uniform1f(uniform('u_mix'), this.shown.mix)
    for (const [i, name, texture] of [
      [0, 'u_from', from],
      [1, 'u_to', to],
      [2, 'u_palette', this.palette],
    ] as const) {
      gl.activeTexture(gl.TEXTURE0 + i)
      gl.bindTexture(gl.TEXTURE_2D, texture)
      gl.uniform1i(uniform(name), i)
    }
    gl.disable(gl.CULL_FACE)
    gl.bindVertexArray(this.mesh)
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, this.vertices)
    gl.bindVertexArray(null)
  }

  private frame(gl: WebGL2RenderingContext, url: string): WebGLTexture | null {
    const have = this.frames.get(url)
    if (have) return have
    const picture = this.pictures.get(url)
    if (!picture) return null
    const texture = this.texture(gl, gl.NEAREST)
    this.plainPixels(gl, () =>
      gl.texImage2D(gl.TEXTURE_2D, 0, gl.R8, gl.RED, gl.UNSIGNED_BYTE, picture),
    )
    this.frames.set(url, texture)
    return texture
  }

  private texture(gl: WebGL2RenderingContext, filter: number): WebGLTexture {
    const texture = gl.createTexture()
    gl.activeTexture(gl.TEXTURE0)
    gl.bindTexture(gl.TEXTURE_2D, texture)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, filter)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, filter)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE)
    return texture
  }

  /** The pixels are numbers: nothing may convert, flip or multiply them. */
  private plainPixels(gl: WebGL2RenderingContext, upload: () => void): void {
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
}
