import { geoEquirectangular, geoGraticule10, geoPath, type GeoPermissibleObjects } from 'd3-geo'
import { ArcsGL, type Link, type Uniforms } from './arcsgl'

/**
 * The still layer of the map on the video card: sea, land, borders, the
 * graticule, night, city lights and the heat. Land and lines are drawn once
 * into a world texture (plate carrée, 4096×2048: R land, G borders, B
 * graticule); each frame a shader turns every pixel of the globe or the flat
 * map back into longitude and latitude and reads it. City lights and heat
 * dots are glowing stamps, round on screen as before, added on top by the
 * video card too. Turning the globe then costs the processor nothing.
 *
 * Zoomed in past the texture the coast stays sharp: the shader finds the
 * half-way line of the stretched land edge, the borders are drawn as lines
 * and the graticule is worked out.
 */

const TW = 4096
const TH = 2048
const TEX_PER_DEG = TW / 360
// Lines are baked this wide (texels); the shader scales their strength to
// the width the vector map draws (0.6 px) at the current scale.
const LINE_TEX = 1.25
const LINE_PX = 0.6
const RAD = Math.PI / 180
// Above this many device pixels per degree the baked lines get soft and fat.
const SHARP_DEVPX_PER_DEG = 13

const VS = `#version 300 es
in vec2 p;
void main() { gl_Position = vec4(p, 0.0, 1.0); }`

const FS = `#version 300 es
precision highp float;
uniform vec2 uView;
uniform float uDpr;
uniform bool uGlobe;
uniform vec2 uT;
uniform float uK;
uniform vec2 uRot;
uniform vec3 uAnti;
uniform vec3 uSea;
uniform vec3 uLand;
uniform vec3 uBorder;
uniform vec3 uChalk;
uniform float uLineK;
uniform bool uNight;
uniform bool uNear; // zoomed in past the texture
uniform float uAtmo;
uniform vec2 uSun;
uniform float uBreath;
uniform sampler2D uLines;
out vec4 o;
const vec3 AIR = vec3(118.0, 176.0, 255.0) / 255.0;
// how far along a gradient from circle (c0, r0) to (c1, r1) a point lies
float between(vec2 p, vec2 c0, float r0, vec2 c1, float r1) {
  vec2 pd = p - c0;
  vec2 cd = c1 - c0;
  float rd = r1 - r0;
  float a = dot(cd, cd) - rd * rd;
  float b = dot(pd, cd) + r0 * rd;
  float c = dot(pd, pd) - r0 * r0;
  return clamp((b - sqrt(max(0.0, b * b - a * c))) / a, 0.0, 1.0);
}
const float PI = 3.141592653589793;

float neA(float p) { float p2 = p * p; return 0.8707 + p2 * (-0.131979 + p2 * (-0.013791 + p2 * p2 * p2 * (0.003971 - 0.001529 * p2))); }
float neY(float p) { float p2 = p * p, p4 = p2 * p2; return p * (1.007226 + p2 * (0.015085 + p4 * (-0.044475 + 0.028874 * p2 - 0.005916 * p4))); }
float neDY(float p) { float p2 = p * p, p4 = p2 * p2; return 1.007226 + p2 * (0.015085 * 3.0 + p4 * (-0.044475 * 7.0 + 0.028874 * 9.0 * p2 - 0.005916 * 11.0 * p4)); }

void main() {
  vec2 px = vec2(gl_FragCoord.x, uView.y - gl_FragCoord.y) / uDpr;
  float lon;
  float lat;
  float cover;
  if (uGlobe) {
    // d3's orthographic: screen (x, y) is (y', z') of the turned point
    vec2 q = (px - uT) / uK;
    q.y = -q.y;
    float r = length(q);
    cover = clamp((1.0 - r) * uK * uDpr + 0.5, 0.0, 1.0);
    float x1 = sqrt(max(0.0, 1.0 - min(r * r, 1.0)));
    float cp = cos(uRot.y);
    float sp = sin(uRot.y);
    vec3 v = vec3(x1 * cp + q.y * sp, q.x, q.y * cp - x1 * sp);
    lon = atan(v.y, v.x) - uRot.x;
    lat = asin(clamp(v.z, -1.0, 1.0));
  } else {
    float x = (px.x - uT.x) / uK;
    float y = (uT.y - px.y) / uK;
    float ymax = neY(PI / 2.0);
    float phi = clamp(y, -ymax, ymax);
    for (int i = 0; i < 6; i++) phi -= (neY(phi) - clamp(y, -ymax, ymax)) / neDY(phi);
    phi = clamp(phi, -PI / 2.0, PI / 2.0);
    float a = neA(phi);
    float lam = x / a;
    float dx = (PI - abs(lam)) * a * uK * uDpr;
    float dy = (ymax - abs(y)) * uK * uDpr;
    cover = clamp(min(dx, dy) + 0.5, 0.0, 1.0);
    lon = lam - uRot.x;
    lat = phi;
  }
  float u0 = lon / (2.0 * PI);
  vec2 uv = vec2(fract(u0 + 0.5), 0.5 - lat / PI);
  // derivatives of a longitude that does not jump at the seam
  vec2 gx = vec2(dFdx(u0), dFdx(uv.y));
  vec2 gy = vec2(dFdy(u0), dFdy(uv.y));
  gx.x -= floor(gx.x + 0.5);
  gy.x -= floor(gy.x + 0.5);
  vec3 L = textureGrad(uLines, uv, gx, gy).rgb;
  if (uNear) {
    L.r = clamp((L.r - 0.5) / max(fwidth(L.r), 1e-3) + 0.5, 0.0, 1.0);
    L.g = 0.0;
    // the graticule: every 10 degrees, up to 80 (every 90 up to the pole)
    vec2 deg = vec2(lon, lat) * (18.0 / PI);
    vec2 w = vec2(length(vec2(gx.x, gy.x)) * 36.0, length(vec2(gx.y, gy.y)) * 18.0);
    vec2 g = clamp(0.8 - abs(fract(deg + 0.5) - 0.5) / max(w, vec2(1e-6)), 0.0, 1.0);
    L.b = abs(lat) > 1.3963 ? 0.0 : max(g.x, g.y);
  }
  vec3 col = uSea;
  col = mix(col, uChalk, min(1.0, L.b * (uNear ? 1.0 : uLineK)) * 0.045);
  col = mix(col, uLand, L.r);
  col = mix(col, uBorder, min(1.0, L.g * uLineK));
  if (uNight) {
    vec3 w = vec3(cos(lat) * cos(lon), cos(lat) * sin(lon), sin(lat));
    float dn = dot(w, uAnti);
    vec3 nc = vec3(3.0, 6.0, 14.0) / 255.0;
    col = mix(col, nc, 0.16 * smoothstep(-0.012, 0.012, dn));
    col = mix(col, nc, 0.10 * smoothstep(0.040, 0.066, dn));
    col = mix(col, nc, 0.08 * smoothstep(0.125, 0.153, dn));
  }
  vec4 rim = vec4(0.0);
  if (uGlobe && uAtmo > 0.0) {
    // a thin lit rim, thicker towards the Sun, and a haze at the limb
    float haze = between(px, uT + uSun * uK * 0.12, uK * 0.6, uT, uK);
    haze = haze < 0.7 ? haze / 0.7 * 0.03 : mix(0.03, 0.2 * uBreath, (haze - 0.7) / 0.3);
    col = mix(col, AIR, haze * uAtmo);
    float r = distance(px, uT);
    if (r < uK * 1.085) {
      float t = between(px, uT + uSun * uK * 0.05, uK * 0.99, uT, uK * 1.085);
      float a = (t < 0.3 ? mix(0.34, 0.12, t / 0.3) : mix(0.12, 0.0, (t - 0.3) / 0.7)) * uAtmo * uBreath;
      rim = vec4(AIR * a, a);
    }
  }
  o = vec4(col * cover, cover) + rim * (1.0 - cover);
}`

// The glowing stamps: one quad each, placed like the vector map places
// them (same projection), added to what is there.
const SPRITE_VS = `#version 300 es
layout(location = 0) in vec2 corner;
layout(location = 1) in vec3 xyz;
layout(location = 2) in vec2 ll;
layout(location = 3) in vec3 rat;
uniform vec2 uSize;
uniform bool uGlobe;
uniform vec2 uT;
uniform float uK;
uniform vec4 uRotM;
uniform float uLam;
uniform vec3 uAnti;
uniform float uGlow;
uniform float uZs;
uniform float uDpr;
uniform float uLimb;
out vec2 vUV;
flat out float vType;
out float vA;
flat out vec2 vPx;
const float PI = 3.141592653589793;
float neA(float p) { float p2 = p * p; return 0.8707 + p2 * (-0.131979 + p2 * (-0.013791 + p2 * p2 * p2 * (0.003971 - 0.001529 * p2))); }
float neY(float p) { float p2 = p * p, p4 = p2 * p2; return p * (1.007226 + p2 * (0.015085 + p4 * (-0.044475 + 0.028874 * p2 - 0.005916 * p4))); }
void main() {
  float type = rat.z;
  vec2 p;
  bool show = true;
  float edge = 0.0;
  if (uGlobe) {
    float x1 = xyz.x * uRotM.x - xyz.y * uRotM.y;
    float y1 = xyz.x * uRotM.y + xyz.y * uRotM.x;
    float xr = x1 * uRotM.z - xyz.z * uRotM.w;
    float zr = xyz.z * uRotM.z + x1 * uRotM.w;
    show = xr > (type < 0.5 ? 0.03 : 0.02);
    edge = 1.0 - xr;
    p = vec2(uT.x + y1 * uK, uT.y - zr * uK);
  } else {
    float l = ll.x + uLam;
    l -= 2.0 * PI * floor((l + PI) / (2.0 * PI));
    p = vec2(uT.x + l * neA(ll.y) * uK, uT.y - neY(ll.y) * uK);
  }
  float a;
  if (type < 0.5) {
    // a city: lit on the night side, fading in over the twilight
    float dn = dot(xyz, uAnti);
    if (dn < -0.049) show = false;
    float dark = dn > 0.17 ? 1.0 : (dn + 0.049) / 0.219;
    // seen at a slant near the edge, lights crowd and shine brighter
    a = min(1.6, rat.y * dark * uGlow * (1.0 + uLimb * edge * edge));
  } else {
    a = min(1.0, rat.y * uGlow);
  }
  // radius in device pixels; the quad is never smaller than two, so the
  // sharp core of a city always lands on a pixel
  float r = rat.x * uZs * uDpr;
  float quad = max(r, 2.0);
  vec2 q = p + corner * (quad / uDpr);
  vPx = vec2(quad, r);
  gl_Position = show ? vec4(q.x / uSize.x * 2.0 - 1.0, 1.0 - q.y / uSize.y * 2.0, 0.0, 1.0) : vec4(2.0, 2.0, 2.0, 1.0);
  vUV = corner;
  vType = type;
  vA = a;
}`

const SPRITE_FS = `#version 300 es
precision highp float;
in vec2 vUV;
flat in float vType;
in float vA;
flat in vec2 vPx;
out vec4 o;
void main() {
  float px = length(vUV) * vPx.x;
  float d = px / vPx.y;
  if (vType < 0.5) {
    // a city: a sharp warm-white point and a soft sodium glow around it
    float glow = d >= 1.0 ? 0.0 : d < 0.35 ? mix(1.0, 0.45, d / 0.35) : mix(0.45, 0.0, (d - 0.35) / 0.65);
    float core = exp(-(px * px) / 0.55);
    vec3 c = vec3(1.0, 0.839, 0.549) * (0.95 * glow * min(vA, 1.0)) + vec3(1.0, 0.94, 0.80) * (0.85 * core * vA);
    if (glow + core < 0.004) discard;
    o = vec4(c, 0.0);
    return;
  }
  if (d >= 1.0) discard;
  vec3 col;
  float f;
  if (vType < 1.5) {
    // cities and heat halos: the soft sprite (1, 0.45 at 0.35, 0)
    f = d < 0.35 ? mix(1.0, 0.45, d / 0.35) : mix(0.45, 0.0, (d - 0.35) / 0.65);
    col = vType < 0.5 ? vec3(1.0, 0.839, 0.549) * 0.95 : vec3(1.0, 0.329, 0.235) * 0.55;
  } else {
    // heat dots: a hard core (1, 0.85 at 0.22, 0.22 at 0.5, 0)
    f = d < 0.22 ? mix(1.0, 0.85, d / 0.22) : d < 0.5 ? mix(0.85, 0.22, (d - 0.22) / 0.28) : mix(0.22, 0.0, (d - 0.5) / 0.5);
    col = vec3(1.0, 0.463, 0.282);
  }
  o = vec4(col * (f * vA), 0.0);
}`

type RGB = [number, number, number]

/** Any CSS colour as 0..1 RGB. */
export function cssRGB(color: string): RGB {
  const c = document.createElement('canvas')
  c.width = c.height = 1
  const g = c.getContext('2d')!
  g.fillStyle = color
  g.fillRect(0, 0, 1, 1)
  const d = g.getImageData(0, 0, 1, 1).data
  return [d[0] / 255, d[1] / 255, d[2] / 255]
}

// Stamp kinds, as the sprite shader tells them apart.
const CITY = 0
const HALO = 1
const DOT = 2
// how much brighter city lights get towards the edge of the globe
export const CITY_LIMB = 1.1
const STRIDE = 8 // floats an instance: x, y, z, lon, lat (radians), radius, alpha, kind

export interface Frame {
  w: number
  h: number
  dpr: number
  globe: boolean
  translate: [number, number]
  scale: number
  rot: [number, number] // degrees
  anti: [number, number, number]
  sea: RGB
  land: RGB
  border: RGB
  chalk: RGB
  glow: number
  night: boolean
  heat: boolean
  /** The size factor of the stamps (they grow slower than the zoom). */
  zs: number
  /** The atmosphere: strength (0: none), the way to the Sun on screen, a slow breath. */
  air: { k: number; sun: [number, number]; breath: number }
}

export class GlobeGL {
  private gl: WebGL2RenderingContext
  private prog: WebGLProgram
  private sprite: WebGLProgram
  private u: Uniforms
  private su: Uniforms
  private lines: WebGLTexture
  private quadVAO: WebGLVertexArrayObject
  private cityVAO: WebGLVertexArrayObject
  private heatVAO: WebGLVertexArrayObject
  private cityBuf: WebGLBuffer
  private heatBuf: WebGLBuffer
  private cities = 0
  private heat = 0
  lost = false
  linesReady = false
  private step: 'build' | 'fill' | 'wait' | 'on' = 'build'
  private built: () => boolean
  private fill1: (() => void) | null = null
  private fence: WebGLSync | null = null
  private since = 0
  /** What moves over the globe. */
  readonly arcs: ArcsGL

  static create(canvas: HTMLCanvasElement): GlobeGL | null {
    try {
      // A browser that draws WebGL on the processor would take seconds a
      // frame: it says so, and the map is drawn on a plain canvas instead.
      const gl = canvas.getContext('webgl2', {
        alpha: true,
        premultipliedAlpha: true,
        antialias: false,
        depth: false,
        stencil: false,
        failIfMajorPerformanceCaveat: true,
      })
      if (!gl || gl.getParameter(gl.MAX_TEXTURE_SIZE) < TW) return null
      return new GlobeGL(canvas, gl)
    } catch {
      return null
    }
  }

  private constructor(canvas: HTMLCanvasElement, gl: WebGL2RenderingContext) {
    this.gl = gl
    canvas.addEventListener('webglcontextlost', (e) => {
      e.preventDefault()
      this.lost = true
    })
    // The driver builds programs side by side, but any question about one
    // waits until it is done: so all are started first and asked about later.
    const aside = gl.getExtension('KHR_parallel_shader_compile')
    const made: { prog: WebGLProgram; shaders: WebGLShader[]; names: string[]; u: Uniforms }[] = []
    const link: Link = (vs, fs, names) => {
      const prog = gl.createProgram()!
      const shaders = [
        [gl.VERTEX_SHADER, vs] as const,
        [gl.FRAGMENT_SHADER, fs] as const,
      ].map(([type, src]) => {
        const s = gl.createShader(type)!
        gl.shaderSource(s, src)
        gl.compileShader(s)
        gl.attachShader(prog, s)
        return s
      })
      gl.bindAttribLocation(prog, 0, 'p')
      gl.linkProgram(prog)
      const u: Uniforms = {}
      made.push({ prog, shaders, names, u })
      return { prog, u }
    }
    ;({ prog: this.prog, u: this.u } = link(VS, FS, [
      'uView', 'uDpr', 'uGlobe', 'uT', 'uK', 'uRot', 'uAnti', 'uSea', 'uLand', 'uBorder', 'uChalk', 'uLineK', 'uNight', 'uNear', 'uAtmo', 'uSun', 'uBreath', 'uLines',
    ]))
    ;({ prog: this.sprite, u: this.su } = link(SPRITE_VS, SPRITE_FS, ['uSize', 'uGlobe', 'uT', 'uK', 'uRotM', 'uLam', 'uAnti', 'uGlow', 'uZs', 'uDpr', 'uLimb']))
    this.arcs = new ArcsGL(gl, link)
    // one triangle over the whole canvas
    this.quadVAO = gl.createVertexArray()!
    gl.bindVertexArray(this.quadVAO)
    const buf = gl.createBuffer()
    gl.bindBuffer(gl.ARRAY_BUFFER, buf)
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 3, -1, -1, 3]), gl.STATIC_DRAW)
    gl.enableVertexAttribArray(0)
    gl.vertexAttribPointer(0, 2, gl.FLOAT, false, 0, 0)
    // a stamp is two triangles; the instances say where and how big
    const corners = gl.createBuffer()!
    gl.bindBuffer(gl.ARRAY_BUFFER, corners)
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, -1, 1, 1, -1, 1, 1]), gl.STATIC_DRAW)
    const instanced = (data: WebGLBuffer) => {
      const vao = gl.createVertexArray()!
      gl.bindVertexArray(vao)
      gl.bindBuffer(gl.ARRAY_BUFFER, corners)
      gl.enableVertexAttribArray(0)
      gl.vertexAttribPointer(0, 2, gl.FLOAT, false, 0, 0)
      gl.bindBuffer(gl.ARRAY_BUFFER, data)
      const B = STRIDE * 4
      for (const [loc, size, off] of [
        [1, 3, 0],
        [2, 2, 3],
        [3, 3, 5],
      ]) {
        gl.enableVertexAttribArray(loc)
        gl.vertexAttribPointer(loc, size, gl.FLOAT, false, B, off * 4)
        gl.vertexAttribDivisor(loc, 1)
      }
      gl.bindVertexArray(null)
      return vao
    }
    this.cityBuf = gl.createBuffer()!
    this.cityVAO = instanced(this.cityBuf)
    this.heatBuf = gl.createBuffer()!
    this.heatVAO = instanced(this.heatBuf)
    const ext = gl.getExtension('EXT_texture_filter_anisotropic')
    this.lines = this.texture()
    if (ext) gl.texParameterf(gl.TEXTURE_2D, ext.TEXTURE_MAX_ANISOTROPY_EXT, Math.min(8, gl.getParameter(ext.MAX_TEXTURE_MAX_ANISOTROPY_EXT)))
    this.built = () => {
      if (aside && made.some((m) => !gl.getProgramParameter(m.prog, aside.COMPLETION_STATUS_KHR))) return false
      for (const { prog, shaders, names, u } of made) {
        if (!gl.getProgramParameter(prog, gl.LINK_STATUS)) throw new Error(shaders.map((s) => gl.getShaderInfoLog(s)).find(Boolean) || gl.getProgramInfoLog(prog) || 'program')
        for (const n of names) u[n] = gl.getUniformLocation(prog, n)
      }
      return true
    }
  }

  /** What to put on the card once, when it has built the programs. */
  first(fill: () => void) {
    this.fill1 = fill
  }

  /**
   * Asked each frame until true: the card builds the programs and takes the
   * land in on its own, and the page moves on meanwhile. Drawing earlier would
   * hold the page up for a fifth of a second. Throws when a program is wrong.
   */
  ready(ms: number): boolean {
    if (this.step === 'on' || this.lost) return true
    const gl = this.gl
    this.since ||= ms
    const late = ms - this.since > 3000
    if (this.step === 'build') {
      if (this.built()) this.step = 'fill'
    } else if (this.step === 'fill') {
      this.fill1?.()
      this.fence = gl.fenceSync(gl.SYNC_GPU_COMMANDS_COMPLETE, 0)
      gl.flush()
      this.step = 'wait'
    } else if (!this.fence || late || gl.getSyncParameter(this.fence, gl.SYNC_STATUS) === gl.SIGNALED) {
      gl.deleteSync(this.fence)
      this.step = 'on'
    }
    return this.step === 'on'
  }

  /** The city lights: lon, lat, size (0..) each, once. */
  setCities(cities: [number, number, number][]) {
    const d = new Float32Array(cities.length * STRIDE)
    cities.forEach(([lon, lat, m], i) => put(d, i, lon, lat, 1.1 + m * 0.55, 0.16 + m * 0.06, CITY))
    this.fill(this.cityBuf, d)
    this.cities = cities.length
  }

  /** The heat: a halo for each place (k: its share of the busiest) and its dots. */
  setHeat(cells: { lon: number; lat: number; k: number }[], dots: Float32Array) {
    const n = cells.length + dots.length / 7
    const d = new Float32Array(n * STRIDE)
    cells.forEach((c, i) => put(d, i, c.lon, c.lat, 8 + 26 * c.k, 0.12 + 0.3 * c.k, HALO))
    for (let i = 0, j = cells.length; i < dots.length; i += 7, j++) put(d, j, dots[i], dots[i + 1], dots[i + 2] * 2, dots[i + 3], DOT)
    this.fill(this.heatBuf, d)
    this.heat = n
  }

  private fill(buf: WebGLBuffer, d: Float32Array) {
    const gl = this.gl
    gl.bindBuffer(gl.ARRAY_BUFFER, buf)
    gl.bufferData(gl.ARRAY_BUFFER, d, gl.STATIC_DRAW)
  }

  private texture() {
    const gl = this.gl
    const t = gl.createTexture()!
    gl.bindTexture(gl.TEXTURE_2D, t)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.REPEAT)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR_MIPMAP_LINEAR)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR)
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, 1, 1, 0, gl.RGBA, gl.UNSIGNED_BYTE, new Uint8Array(4))
    return t
  }

  private upload(t: WebGLTexture, src: HTMLCanvasElement) {
    const gl = this.gl
    gl.bindTexture(gl.TEXTURE_2D, t)
    gl.pixelStorei(gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL, false)
    gl.pixelStorei(gl.UNPACK_COLORSPACE_CONVERSION_WEBGL, gl.NONE)
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, gl.RGBA, gl.UNSIGNED_BYTE, src)
    gl.generateMipmap(gl.TEXTURE_2D)
  }

  private canvas() {
    const c = document.createElement('canvas')
    c.width = TW
    c.height = TH
    const g = c.getContext('2d')!
    g.fillStyle = '#000'
    g.fillRect(0, 0, TW, TH)
    g.globalCompositeOperation = 'lighter'
    return { c, g }
  }

  /** Land, borders and the graticule, once. */
  bakeLines(land: GeoPermissibleObjects, borders: GeoPermissibleObjects) {
    if ('coordinates' in borders && borders.type === 'MultiLineString') this.arcs.setBorders(borders.coordinates as [number, number][][])
    const { c, g } = this.canvas()
    const path = geoPath(geoEquirectangular().scale(TW / (2 * Math.PI)).translate([TW / 2, TH / 2]), g)
    g.beginPath()
    path(land)
    g.fillStyle = '#f00'
    g.fill()
    g.lineWidth = LINE_TEX
    g.beginPath()
    path(borders)
    g.strokeStyle = '#0f0'
    g.stroke()
    g.beginPath()
    path(geoGraticule10())
    g.strokeStyle = '#00f'
    g.stroke()
    this.upload(this.lines, c)
    c.width = c.height = 0
    this.linesReady = true
  }

  render(f: Frame) {
    const gl = this.gl
    const cv = gl.canvas as HTMLCanvasElement
    const W = Math.round(f.w * f.dpr)
    const H = Math.round(f.h * f.dpr)
    if (cv.width !== W || cv.height !== H) {
      cv.width = W
      cv.height = H
      cv.style.width = `${f.w}px`
      cv.style.height = `${f.h}px`
    }
    gl.viewport(0, 0, W, H)
    gl.useProgram(this.prog)
    const u = this.u
    gl.uniform2f(u.uView, W, H)
    gl.uniform1f(u.uDpr, f.dpr)
    gl.uniform1i(u.uGlobe, f.globe ? 1 : 0)
    gl.uniform2f(u.uT, f.translate[0], f.translate[1])
    gl.uniform1f(u.uK, f.scale)
    gl.uniform2f(u.uRot, f.rot[0] * RAD, f.rot[1] * RAD)
    gl.uniform3fv(u.uAnti, f.anti)
    gl.uniform3fv(u.uSea, f.sea)
    gl.uniform3fv(u.uLand, f.land)
    gl.uniform3fv(u.uBorder, f.border)
    gl.uniform3fv(u.uChalk, f.chalk)
    // a line baked LINE_TEX texels wide is this many CSS pixels now
    const lineCss = LINE_TEX / (TEX_PER_DEG / (f.scale * RAD))
    gl.uniform1f(u.uLineK, Math.max(0.2, Math.min(2.5, LINE_PX / lineCss)))
    gl.uniform1i(u.uNight, f.night ? 1 : 0)
    const near = f.scale * f.dpr * RAD > SHARP_DEVPX_PER_DEG
    gl.uniform1i(u.uNear, near ? 1 : 0)
    gl.uniform1f(u.uAtmo, f.air.k)
    gl.uniform2fv(u.uSun, f.air.sun)
    gl.uniform1f(u.uBreath, f.air.breath)
    gl.activeTexture(gl.TEXTURE0)
    gl.bindTexture(gl.TEXTURE_2D, this.lines)
    gl.uniform1i(u.uLines, 0)
    gl.disable(gl.BLEND)
    gl.clearColor(0, 0, 0, 0)
    gl.clear(gl.COLOR_BUFFER_BIT)
    gl.bindVertexArray(this.quadVAO)
    gl.drawArrays(gl.TRIANGLES, 0, 3)
    if (near) this.arcs.drawBorders(f, f.border, LINE_PX)

    // the stamps, added: colour adds up, the coverage stays
    if ((f.night && this.cities) || (f.heat && this.heat)) {
      gl.useProgram(this.sprite)
      const v = this.su
      gl.uniform2f(v.uSize, f.w, f.h)
      gl.uniform1i(v.uGlobe, f.globe ? 1 : 0)
      gl.uniform2f(v.uT, f.translate[0], f.translate[1])
      gl.uniform1f(v.uK, f.scale)
      gl.uniform4f(v.uRotM, Math.cos(f.rot[0] * RAD), Math.sin(f.rot[0] * RAD), Math.cos(f.rot[1] * RAD), Math.sin(f.rot[1] * RAD))
      gl.uniform1f(v.uLam, f.rot[0] * RAD)
      gl.uniform3fv(v.uAnti, f.anti)
      gl.uniform1f(v.uGlow, f.glow)
      gl.uniform1f(v.uZs, f.zs)
      gl.uniform1f(v.uDpr, f.dpr)
      gl.uniform1f(v.uLimb, CITY_LIMB)
      gl.enable(gl.BLEND)
      gl.blendEquation(gl.FUNC_ADD)
      gl.blendFuncSeparate(gl.ONE, gl.ONE, gl.ZERO, gl.ONE)
      if (f.night && this.cities) {
        gl.bindVertexArray(this.cityVAO)
        gl.drawArraysInstanced(gl.TRIANGLES, 0, 6, this.cities)
      }
      if (f.heat && this.heat) {
        gl.bindVertexArray(this.heatVAO)
        gl.drawArraysInstanced(gl.TRIANGLES, 0, 6, this.heat)
      }
      gl.disable(gl.BLEND)
    }
    gl.bindVertexArray(null)
  }

  clear() {
    const gl = this.gl
    gl.clearColor(0, 0, 0, 0)
    gl.clear(gl.COLOR_BUFFER_BIT)
  }
}

function put(d: Float32Array, i: number, lon: number, lat: number, r: number, a: number, kind: number) {
  const o = i * STRIDE
  const l = lon * RAD
  const p = lat * RAD
  const c = Math.cos(p)
  d[o] = c * Math.cos(l)
  d[o + 1] = c * Math.sin(l)
  d[o + 2] = Math.sin(p)
  d[o + 3] = l
  d[o + 4] = p
  d[o + 5] = r
  d[o + 6] = a
  d[o + 7] = kind
}
