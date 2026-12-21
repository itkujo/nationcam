import type { CustomLayerInterface, CustomRenderMethodInput } from 'maplibre-gl'
import type { SiteRadarMap } from '@/lib/types'
import { areaMesh, quietValue, radarPalette } from '@/lib/radarMap'

// Every picture is smoothed once, into a finer picture of strengths. What is
// drawn on every frame of the loop is then cheap: two strengths are read,
// blended, and only then coloured. So a colour on the map is always the
// legend's colour for some strength, also halfway between two pictures.

const SMOOTH_VERTEX = `#version 300 es
out vec2 v_at;
void main() { // one triangle over the whole picture
  v_at = vec2((gl_VertexID << 1) & 2, gl_VertexID & 2);
  gl_Position = vec4(v_at * 2.0 - 1.0, 0.0, 1.0);
}`

// Two curves run over the same sixteen values. The one that is kept (a cubic
// B-spline) evens out the one-kilometre squares; the other (Catmull-Rom, held
// between the four values around it) passes through NOAA's own numbers. What
// is kept is never more than 5 dBZ, one mark of the legend, from the second,
// so smoothing cannot flatten a small heavy core or paint rain far from where
// it was measured.
const SMOOTH_FRAGMENT = `#version 300 es
precision highp float;
precision highp sampler2D;
uniform sampler2D u_picture;
uniform float u_quiet, u_slack;
in vec2 v_at;
out vec4 strength;

vec4 through(float t) {
  float t2 = t * t, t3 = t2 * t;
  return vec4(-t3 + 2.0*t2 - t, 3.0*t3 - 5.0*t2 + 2.0, -3.0*t3 + 4.0*t2 + t, t3 - t2) * 0.5;
}
vec4 smoothed(float t) {
  float t2 = t * t, t3 = t2 * t;
  return vec4(1.0 - 3.0*t + 3.0*t2 - t3, 3.0*t3 - 6.0*t2 + 4.0, -3.0*t3 + 3.0*t2 + 3.0*t + 1.0, t3) / 6.0;
}
void main() {
  ivec2 size = textureSize(u_picture, 0);
  vec2 p = v_at * vec2(size) - 0.5;
  ivec2 i = ivec2(floor(p));
  vec2 f = fract(p);
  vec4 tx = through(f.x), ty = through(f.y), sx = smoothed(f.x), sy = smoothed(f.y);
  float exact = 0.0, soft = 0.0, low = 255.0, high = 0.0;
  for (int y = 0; y < 4; y++) for (int x = 0; x < 4; x++) {
    ivec2 at = clamp(i + ivec2(x - 1, y - 1), ivec2(0), size - 1);
    float v = max(texelFetch(u_picture, at, 0).r * 255.0, u_quiet);
    exact += v * tx[x] * ty[y];
    soft += v * sx[x] * sy[y];
    if (x > 0 && x < 3 && y > 0 && y < 3) { low = min(low, v); high = max(high, v); }
  }
  exact = clamp(exact, low, high);
  strength = vec4(clamp(soft, exact - u_slack, exact + u_slack) / 255.0);
}`

const DRAW_VERTEX = `#version 300 es
uniform mat4 u_matrix;
in vec4 a;
out vec2 v_at;
void main() {
  v_at = a.zw;
  gl_Position = u_matrix * vec4(a.xy, 0.0, 1.0);
}`

const DRAW_FRAGMENT = `#version 300 es
precision highp float;
uniform sampler2D u_from, u_to, u_palette;
uniform float u_mix;
in vec2 v_at;
out vec4 color;
void main() {
  float v = mix(texture(u_from, v_at).r, texture(u_to, v_at).r, u_mix) * 255.0;
  color = texture(u_palette, vec2((v + 0.5) / 256.0, 0.5));
}`

/** How far smoothing may move a strength, in dBZ. */
const SLACK_DBZ = 5
/** How much finer than NOAA's grid the smoothed pictures are. */
const FINER = 3

/** Radar frames as a layer of a MapLibre map (DAN-646). `show` says which
 *  frames are on it; the map is drawn again when it changes. */
export class RadarLayer implements CustomLayerInterface {
  readonly id = 'radar'
  readonly type = 'custom' as const
  readonly renderingMode = '2d' as const

  private repaint: () => void = () => {}
  private smooth: WebGLProgram | null = null
  private draw: WebGLProgram | null = null
  private mesh: WebGLVertexArrayObject | null = null
  private vertices = 0
  private palette: WebGLTexture | null = null
  /** NOAA's numbers, for every frame that has arrived. */
  private raw = new Map<string, WebGLTexture>()
  /** Smoothed, only the frame or two on show: they are large. */
  private fine = new Map<string, WebGLTexture>()
  private target: WebGLFramebuffer | null = null
  private shown: { from: string; to: string; mix: number } | null = null

  constructor(
    private radar: Pick<SiteRadarMap, 'grid' | 'scale'>,
    /** The frames that have arrived, by address. One is closed, which frees
     *  its memory, as soon as the graphics card has it. */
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

  /** A frame has arrived or was let go of. */
  changed(): void {
    this.repaint()
  }

  onAdd(map: { triggerRepaint: () => void }, gl: WebGL2RenderingContext): void {
    this.repaint = () => map.triggerRepaint()
    this.smooth = build(gl, SMOOTH_VERTEX, SMOOTH_FRAGMENT)
    this.draw = build(gl, DRAW_VERTEX, DRAW_FRAGMENT)
    this.target = gl.createFramebuffer()

    const corners = areaMesh(this.radar.grid.bounds)
    this.vertices = corners.length / 4
    this.mesh = gl.createVertexArray()
    gl.bindVertexArray(this.mesh)
    gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer())
    gl.bufferData(gl.ARRAY_BUFFER, corners, gl.STATIC_DRAW)
    const at = gl.getAttribLocation(this.draw, 'a')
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
    for (const t of [...this.raw.values(), ...this.fine.values()])
      gl.deleteTexture(t)
    this.raw.clear()
    this.fine.clear()
    gl.deleteTexture(this.palette)
    gl.deleteFramebuffer(this.target)
    gl.deleteVertexArray(this.mesh)
    gl.deleteProgram(this.smooth)
    gl.deleteProgram(this.draw)
  }

  /** Before the map draws: take what has arrived, and smooth what is shown. */
  prerender(gl: WebGL2RenderingContext): void {
    for (const [url, picture] of this.pictures) {
      if (this.raw.has(url)) continue
      this.raw.set(url, this.texture(gl, gl.NEAREST))
      this.plainPixels(gl, () =>
        gl.texImage2D(
          gl.TEXTURE_2D,
          0,
          gl.R8,
          gl.RED,
          gl.UNSIGNED_BYTE,
          picture,
        ),
      )
      picture.close()
    }
    const { from, to } = this.shown ?? {}
    drop(gl, this.raw, (url) => this.pictures.has(url))
    drop(gl, this.fine, (url) => url === from || url === to)
    for (const url of [from, to]) {
      const raw = url && this.raw.get(url)
      if (raw && !this.fine.has(url)) this.fine.set(url, this.smoothed(gl, raw))
    }
  }

  private smoothed(gl: WebGL2RenderingContext, raw: WebGLTexture) {
    const { grid, scale } = this.radar
    const most = gl.getParameter(gl.MAX_TEXTURE_SIZE) as number
    const width = Math.min(grid.width_px * FINER, most)
    const height = Math.min(grid.height_px * FINER, most)
    const out = this.texture(gl, gl.LINEAR)
    gl.texStorage2D(gl.TEXTURE_2D, 1, gl.R8, width, height)
    gl.bindFramebuffer(gl.FRAMEBUFFER, this.target)
    gl.framebufferTexture2D(
      gl.FRAMEBUFFER,
      gl.COLOR_ATTACHMENT0,
      gl.TEXTURE_2D,
      out,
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
    const program = this.smooth!
    gl.useProgram(program)
    bind(gl, program, 0, 'u_picture', raw)
    gl.uniform1f(
      gl.getUniformLocation(program, 'u_quiet'),
      quietValue(scale, grid),
    )
    gl.uniform1f(
      gl.getUniformLocation(program, 'u_slack'),
      SLACK_DBZ / grid.step_dbz,
    )
    gl.bindVertexArray(null)
    gl.drawArrays(gl.TRIANGLES, 0, 3)
    gl.bindFramebuffer(gl.FRAMEBUFFER, null)
    return out
  }

  render(gl: WebGL2RenderingContext, input: CustomRenderMethodInput): void {
    const from = this.shown && this.fine.get(this.shown.from)
    const to = this.shown && this.fine.get(this.shown.to)
    if (!this.shown || !from || !to) return

    const program = this.draw!
    gl.useProgram(program)
    gl.uniformMatrix4fv(
      gl.getUniformLocation(program, 'u_matrix'),
      false,
      input.defaultProjectionData.mainMatrix as Float32Array,
    )
    gl.uniform1f(gl.getUniformLocation(program, 'u_mix'), this.shown.mix)
    bind(gl, program, 0, 'u_from', from)
    bind(gl, program, 1, 'u_to', to)
    bind(gl, program, 2, 'u_palette', this.palette!)
    gl.disable(gl.CULL_FACE)
    gl.bindVertexArray(this.mesh)
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, this.vertices)
    gl.bindVertexArray(null)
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

function build(gl: WebGL2RenderingContext, vertex: string, fragment: string) {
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
  gl.linkProgram(program)
  if (!gl.getProgramParameter(program, gl.LINK_STATUS))
    throw new Error(`radar layer: ${gl.getProgramInfoLog(program) ?? ''}`)
  return program
}

function bind(
  gl: WebGL2RenderingContext,
  program: WebGLProgram,
  unit: number,
  name: string,
  texture: WebGLTexture,
) {
  gl.activeTexture(gl.TEXTURE0 + unit)
  gl.bindTexture(gl.TEXTURE_2D, texture)
  gl.uniform1i(gl.getUniformLocation(program, name), unit)
}

function drop(
  gl: WebGL2RenderingContext,
  textures: Map<string, WebGLTexture>,
  keep: (url: string) => boolean,
) {
  for (const [url, texture] of textures)
    if (!keep(url)) {
      gl.deleteTexture(texture)
      textures.delete(url)
    }
}
