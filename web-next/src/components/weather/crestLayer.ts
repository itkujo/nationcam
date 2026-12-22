import type {
  CustomLayerInterface,
  CustomRenderMethodInput,
  Map as MapLibre,
} from 'maplibre-gl'
import type { Program } from '@/components/weather/windLayer'
import type { Sea } from '@/components/weather/seaColorLayer'
import type { SeaGrid } from '@/lib/swellFeed'
import { texture } from '@/components/weather/seaColorLayer'
import { build, uploadWind } from '@/components/weather/windLayer'
import { mercator } from '@/lib/radarMap'
import { NO_SEA, SEA_PLANES } from '@/lib/swellFeed'
import { CREST } from '@/lib/swellScale'

// Moving crests (DAN-658): short arcs drawn across the way the waves travel,
// in groups of three, that move along it and fade in and out. Where they
// stand is fixed on the sea, a few to each patch of the screen, so they do
// not slide when the map is moved. The period sets their speed and spacing
// (`crestMotion` in lib/swellScale.ts does the same sums); the height, how
// long and bright they are. Nothing is drawn over land.

/** Segments of one arc. */
const SEGMENTS = 12
/** Crests in a group. */
const GROUP = 3
/** Pixels of the page each group has around it. */
const CELL = 84
/** How much an arc bows back at its ends, as a share of its half length. */
const BEND = 0.32
/** Half the line's width, in pixels of the page. */
const HALF_WIDTH = 0.9
/** At most this long a pause between two frames counts. */
const MOST_STEP = 0.1

const s = SEA_PLANES

const VERTEX = `#version 300 es
precision highp float;
precision highp int;
precision highp sampler2D;
uniform mat4 u_matrix;
uniform vec2 u_anchor, u_origin; // Mercator; pixels from the anchor
uniform ivec2 u_first, u_size;
uniform int u_cols;
uniform float u_world, u_seconds;
uniform vec4 u_bounds; // west, south, east, north
uniform sampler2D u_sea;
out float v_alpha, v_side;

const float PI = 3.14159265;

// The sea at a place in Mercator: height (m), period (s) and the arrow of
// travel. The four values around it are blended without the empty ones;
// where those weigh more than half there is no sea.
bool sea(vec2 m, out vec4 found) {
  float lng = m.x * 360.0 - 180.0;
  float lat = degrees(atan(sinh(PI * (1.0 - 2.0 * m.y))));
  vec2 at = vec2(mod(lng - u_bounds.x, 360.0) / (u_bounds.z - u_bounds.x),
                 (u_bounds.w - lat) / (u_bounds.w - u_bounds.y));
  if (at != clamp(at, 0.0, 1.0)) return false;
  vec2 p = at * vec2(u_size) - 0.5;
  ivec2 i = ivec2(floor(p));
  vec2 f = fract(p);
  vec4 sum = vec4(0.0);
  float weight = 0.0;
  for (int y = 0; y < 2; y++) for (int x = 0; x < 2; x++) {
    ivec2 q = clamp(i + ivec2(x, y), ivec2(0), u_size - 1);
    float h = round(255.0 * texelFetch(u_sea, q, 0).r);
    if (h == ${NO_SEA}.0) continue;
    vec3 rest = round(255.0 * vec3(
      texelFetch(u_sea, q + ivec2(0, u_size.y), 0).r,
      texelFetch(u_sea, q + ivec2(0, 2 * u_size.y), 0).r,
      texelFetch(u_sea, q + ivec2(0, 3 * u_size.y), 0).r));
    float part = (x == 0 ? 1.0 - f.x : f.x) * (y == 0 ? 1.0 - f.y : f.y);
    sum += part * vec4(
      (h - ${s[0].zero}.0) * ${s[0].step.toFixed(6)},
      (rest.x - ${s[1].zero}.0) * ${s[1].step.toFixed(6)},
      (rest.yz - ${s[2].zero}.0) * ${s[2].step.toFixed(9)});
    weight += part;
  }
  if (weight < 0.5) return false;
  found = sum / weight;
  return true;
}

vec2 hash(ivec2 c) {
  uint n = uint(c.x) * 1597334673u ^ uint(c.y) * 3812015801u;
  n = (n ^ (n >> 16)) * 2246822519u;
  n ^= n >> 13;
  return vec2(float(n & 65535u), float(n >> 16)) / 65536.0;
}

void main() {
  gl_Position = vec4(2.0, 2.0, 2.0, 1.0); // nothing, unless there is sea
  v_alpha = 0.0;
  v_side = 0.0;
  int group = gl_InstanceID / ${GROUP};
  int k = gl_InstanceID - group * ${GROUP} - ${(GROUP / 2) | 0};
  ivec2 local = ivec2(group % u_cols, group / u_cols);
  vec2 jitter = hash(u_first + local);
  vec2 centre = u_origin + (vec2(local) + 0.15 + 0.7 * jitter) * ${CELL}.0;
  vec4 here;
  if (!sea(u_anchor + centre / u_world, here)) return;

  vec2 dir = normalize(vec2(here.z, -here.w) + 1e-6); // Mercator's y runs south
  vec2 across = vec2(-dir.y, dir.x);
  float period = clamp(here.y, ${CREST.shortest.toFixed(1)}, ${CREST.longest.toFixed(1)});
  float speed = 9.81 * period / (2.0 * PI) * ${CREST.pxPerMs.toFixed(2)};
  float spacing = period * ${CREST.spacingPerS.toFixed(2)};
  float run = ${CELL}.0 * 1.4; // how far a group goes before it starts again
  float age = fract(u_seconds * speed / run + jitter.x + jitter.y);
  float rise = clamp(here.x / 3.0, 0.0, 1.0);
  float half_length = mix(7.0, 16.0, rise) * (k == 0 ? 1.0 : 0.78);

  float t = float(gl_VertexID / 2) / ${SEGMENTS}.0 * 2.0 - 1.0; // along the arc
  float side = float(gl_VertexID % 2) * 2.0 - 1.0;
  vec2 tangent = normalize(across - dir * 2.0 * ${BEND} * t);
  vec2 normal = vec2(-tangent.y, tangent.x);
  vec2 at = centre + dir * ((age - 0.5) * run + float(k) * spacing)
          + (across * t - dir * ${BEND} * t * t) * half_length
          + normal * side * ${(HALF_WIDTH + 1).toFixed(2)};
  vec4 there;
  bool wet = sea(u_anchor + at / u_world, there);
  v_alpha = wet ? mix(0.4, 0.92, rise) * sin(PI * age) * (1.0 - pow(abs(t), 4.0))
                  * (k == 0 ? 1.0 : 0.6) : 0.0;
  v_side = side * ${(HALF_WIDTH + 1).toFixed(2)};
  gl_Position = u_matrix * vec4(at / u_world, 0.0, 1.0);
}`

const FRAGMENT = `#version 300 es
precision highp float;
in float v_alpha, v_side;
out vec4 color;
void main() {
  float alpha = v_alpha * clamp(${HALF_WIDTH.toFixed(2)} + 0.5 - abs(v_side), 0.0, 1.0);
  color = vec4(0.96, 0.97, 0.98, 1.0) * alpha;
}`

/**
 * Moving crests as a layer of a MapLibre map. It draws nothing until it has a
 * sea, and nothing, without an error, where the browser cannot. It moves only
 * while the map is on screen and the tab is shown; for someone who asked for
 * less motion the crests stand still.
 */
export class CrestLayer implements CustomLayerInterface {
  readonly id = 'sea-crests'
  readonly type = 'custom' as const
  readonly renderingMode = '2d' as const

  private map: MapLibre | null = null
  private program: Program | null = null
  private texture: WebGLTexture | null = null
  private grid: SeaGrid | null = null
  private arrived: Sea | null = null
  private seconds = 0
  private last: number | null = null
  private onScreen = true
  private lessMotion: MediaQueryList | null = null
  private stopListening: () => void = () => {}

  /** The sea to show from now on; null for none. The layer closes its
   *  picture. */
  setSea(sea: Sea | null): void {
    this.arrived?.picture.close()
    this.arrived = sea
    if (!sea) this.grid = null
    this.map?.triggerRepaint()
  }

  onAdd(map: MapLibre, gl: WebGL2RenderingContext): void {
    try {
      this.program = build(gl, VERTEX, FRAGMENT)
    } catch {
      return // `map` stays null, and nothing is ever drawn
    }
    this.map = map
    this.lessMotion = matchMedia('(prefers-reduced-motion: reduce)')
    const repaint = () => map.triggerRepaint()
    const seen = new IntersectionObserver((entries) => {
      this.onScreen = entries[entries.length - 1].isIntersecting
      map.triggerRepaint()
    })
    seen.observe(map.getContainer())
    this.lessMotion.addEventListener('change', repaint)
    this.stopListening = () => {
      seen.disconnect()
      this.lessMotion?.removeEventListener('change', repaint)
    }
  }

  onRemove(_map: MapLibre, gl: WebGL2RenderingContext): void {
    this.map = null
    this.stopListening()
    this.setSea(null)
    gl.deleteTexture(this.texture)
    gl.deleteProgram(this.program?.program ?? null)
    this.texture = null
  }

  prerender(gl: WebGL2RenderingContext): void {
    if (!this.map || !this.arrived) return
    this.grid = this.arrived.grid
    this.texture ??= texture(gl, gl.NEAREST)
    gl.activeTexture(gl.TEXTURE0)
    gl.bindTexture(gl.TEXTURE_2D, this.texture)
    uploadWind(gl, this.arrived.picture)
    this.arrived = null
  }

  render(gl: WebGL2RenderingContext, input: CustomRenderMethodInput): void {
    if (!this.map || !this.grid || !this.program) return
    const still = this.lessMotion?.matches ?? false
    // A hidden tab gets no frames; after a pause it goes on where it was.
    const now = performance.now()
    if (!still && this.onScreen && this.last !== null)
      this.seconds += Math.min((now - this.last) / 1000, MOST_STEP)
    this.last = this.onScreen && !still ? now : null

    const world = 512 * 2 ** this.map.getZoom()
    const { lng, lat } = this.map.getCenter()
    const anchor = mercator(lng, lat)
    const view = this.map.getBounds()
    const [left, top] = mercator(view.getWest(), view.getNorth())
    const { clientWidth, clientHeight } = this.map.getContainer()
    const first = [
      Math.floor((left * world) / CELL) - 1,
      Math.floor((top * world) / CELL) - 1,
    ]
    const cols = Math.ceil(clientWidth / CELL) + 3
    const rows = Math.ceil(clientHeight / CELL) + 3

    const { program, at } = this.program
    const { bounds: b, width_px, height_px } = this.grid
    gl.useProgram(program)
    gl.uniformMatrix4fv(
      at.u_matrix,
      false,
      movedTo(input.defaultProjectionData.mainMatrix, anchor),
    )
    gl.uniform2f(at.u_anchor, anchor[0], anchor[1])
    gl.uniform2f(
      at.u_origin,
      first[0] * CELL - anchor[0] * world,
      first[1] * CELL - anchor[1] * world,
    )
    gl.uniform2i(at.u_first, first[0], first[1])
    gl.uniform2i(at.u_size, width_px, height_px)
    gl.uniform1i(at.u_cols, cols)
    gl.uniform1f(at.u_world, world)
    gl.uniform1f(at.u_seconds, this.seconds)
    gl.uniform4f(at.u_bounds, b.west, b.south, b.east, b.north)
    gl.activeTexture(gl.TEXTURE0)
    gl.bindTexture(gl.TEXTURE_2D, this.texture)
    gl.uniform1i(at.u_sea, 0)
    gl.enable(gl.BLEND)
    gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_ALPHA)
    gl.disable(gl.CULL_FACE)
    gl.bindVertexArray(null)
    gl.drawArraysInstanced(
      gl.TRIANGLE_STRIP,
      0,
      (SEGMENTS + 1) * 2,
      cols * rows * GROUP,
    )

    if (this.onScreen && !still) this.map.triggerRepaint()
  }
}

/** The map's matrix for places counted from `anchor`: a number that only
 *  holds seven digits is too coarse for the whole world at street level. */
function movedTo(m: ArrayLike<number>, [x, y]: [number, number]) {
  const out = Float32Array.from(m)
  for (let i = 0; i < 4; i++) out[12 + i] = m[i] * x + m[4 + i] * y + m[12 + i]
  return out
}
