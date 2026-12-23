/**
 * What moves on the map, on the video card: the arcs, the lights running
 * along them, the points and, zoomed in, the borders. An arc is one record
 * (its two ends and its look); the video card bends it, places it and works
 * out every pixel, so hundreds of arcs cost the processor next to nothing.
 */

const TAU = Math.PI * 2

/** The looks of a light, as the shader tells them apart. */
export const LOOK = { line: 0, comet: 1, pulse: 2, dash: 3, beam: 4, flow: 5, flowBack: 6, wave: 7 } as const

/** The shapes of the points: dot, square, diamond, ring, triangle. */
export const SHAPE = { dot: 0, square: 1, diamond: 2, ring: 3, triangle: 4 } as const

export const PROJ = `
uniform vec2 uSize;
uniform bool uGlobe;
uniform vec2 uT;
uniform float uK;
uniform vec4 uRotM;
uniform float uLam;
uniform float uDpr;
const float PI = 3.141592653589793;
const float TAU = 6.283185307179586;
float neA(float p) { float p2 = p * p; return 0.8707 + p2 * (-0.131979 + p2 * (-0.013791 + p2 * p2 * p2 * (0.003971 - 0.001529 * p2))); }
float neY(float p) { float p2 = p * p, p4 = p2 * p2; return p * (1.007226 + p2 * (0.015085 + p4 * (-0.044475 + 0.028874 * p2 - 0.005916 * p4))); }
// a point of the sphere at a height: CSS pixels, and its depth (> 0: near side)
vec3 place(vec3 p, float lift) {
  if (uGlobe) {
    float x1 = p.x * uRotM.x - p.y * uRotM.y;
    float y1 = p.x * uRotM.y + p.y * uRotM.x;
    float xr = x1 * uRotM.z - p.z * uRotM.w;
    float zr = p.z * uRotM.z + x1 * uRotM.w;
    float k = uK * (1.0 + lift);
    return vec3(uT.x + y1 * k, uT.y - zr * k, xr);
  }
  float lon = atan(p.y, p.x) + uLam;
  lon -= TAU * floor((lon + PI) / TAU);
  float lat = asin(clamp(p.z, -1.0, 1.0));
  return vec3(uT.x + lon * neA(lat) * uK, uT.y - neY(lat) * uK - lift * uK * 0.9, 1.0);
}
vec4 clip(vec2 p) { return vec4(p.x / uSize.x * 2.0 - 1.0, 1.0 - p.y / uSize.y * 2.0, 0.0, 1.0); }
const vec4 AWAY = vec4(2.0, 2.0, 2.0, 1.0);`

// A ribbon along a piece of an arc: every segment is a quad of its own (six
// vertices made from their number), so one that would jump across the flat
// map is simply left out.
const RIBBON_VS = `#version 300 es
precision highp float;
layout(location = 0) in vec4 a0; // from, angle between the ends
layout(location = 1) in vec4 a1; // to, height in the middle
layout(location = 2) in vec4 a2; // colour, strength
layout(location = 3) in vec4 a3; // from, to along the arc; half width; look
layout(location = 4) in vec4 a4; // head, size, flash, length in pixels
uniform float uSeg;
${PROJ}
out float vS;
out float vD;
out float vZ;
out vec2 vP;
flat out vec4 vCol;
flat out vec4 vLight;
flat out float vLook;
vec3 at(float t) {
  float so = sin(a0.w);
  vec3 p = so < 1e-4 ? mix(a0.xyz, a1.xyz, t) : (sin((1.0 - t) * a0.w) * a0.xyz + sin(t * a0.w) * a1.xyz) / so;
  return place(normalize(p), max(0.0, sin(PI * t)) * a1.w);
}
void main() {
  int c = gl_VertexID % 6;
  float e = (c == 1 || c == 4 || c == 5) ? 1.0 : 0.0;
  float side = (c == 2 || c == 3 || c == 5) ? 1.0 : -1.0;
  float ds = (a3.y - a3.x) / uSeg;
  float t = a3.x + ds * (float(gl_VertexID / 6) + e);
  vec3 P = at(t);
  vec2 A = at(t - ds).xy;
  vec2 B = at(t + ds).xy;
  float far = uGlobe ? 1e9 : uSize.x * 0.4;
  bool cut = abs((e > 0.5 ? A : B).x - P.x) > far;
  if (abs(A.x - P.x) > far) A = P.xy;
  if (abs(B.x - P.x) > far) B = P.xy;
  vec2 T = B - A;
  float l = length(T);
  vec2 N = l < 1e-3 ? vec2(0.0, 1.0) : vec2(-T.y, T.x) / l;
  // no wider than the bend here, or the ribbon folds over itself
  float bend = l * l * 0.25 / max(1e-3, length(A + B - 2.0 * P.xy));
  float wide = min(a3.z, max(1.5, bend));
  vP = P.xy + N * side * wide;
  vD = side * wide;
  vS = t;
  vZ = P.z;
  vCol = a2;
  vLight = a4;
  vLook = a3.w;
  gl_Position = cut ? AWAY : clip(vP);
}`

const RIBBON_FS = `#version 300 es
precision highp float;
in float vS;
in float vD;
in float vZ;
in vec2 vP;
flat in vec4 vCol;
flat in vec4 vLight;
flat in float vLook;
uniform bool uGlobe;
uniform vec2 uT;
uniform float uK;
uniform float uDpr;
uniform float uTime;
out vec4 o;
const float PI = 3.141592653589793;

vec4 acc = vec4(0.0);
// puts a layer on top; cover below 1 lets it add light instead of paint
void lay(vec3 c, float a, float cover) {
  a = clamp(a, 0.0, 1.0);
  acc = vec4(c * a, a * cover) + acc * (1.0 - a * cover);
}
// a line w wide at the distance d from its middle; thinner than a pixel it fades
float band(float w, float d) {
  float px = w * uDpr;
  return min(1.0, px) * clamp(max(px, 1.0) * 0.5 + 0.5 - abs(d) * uDpr, 0.0, 1.0);
}
float disc(float r, float d) { return clamp((r - d) * uDpr + 0.5, 0.0, 1.0); }

void main() {
  float hide = 1.0;
  if (uGlobe && vZ < 0.0) hide = clamp((distance(vP, uT) - uK) * uDpr + 0.5, 0.0, 1.0);
  if (hide <= 0.0) discard;
  vec3 col = vCol.rgb;
  float k = vCol.a;
  float size = vLight.y;
  if (vLook < 0.5) {
    float a = k * band(size, vD) * hide;
    o = vec4(col * a, a);
    return;
  }
  bool burst = vLight.z > 0.5;
  // CSS pixels for a step of 1 along the arc, here
  float L = 1.0 / max(1e-6, length(vec2(dFdx(vS), dFdy(vS))) * uDpr);
  float u = vLight.x;
  float in01 = step(0.0, vS) * step(vS, 1.0);
  if (vLook < 1.5) { // comet
    float tail = burst ? 0.25 : 0.16;
    float f = clamp((vS - u) / tail + 1.0, 0.0, 1.0) * step(vS, u) * in01;
    lay(col, f * (burst ? 1.0 : k) * band(burst ? 2.4 * size : 1.0 + size * 1.6, vD), 1.0);
  } else if (vLook < 3.5) { // a dashed stream
    float from = burst ? 0.0 : max(0.0, u - 0.45);
    float on = burst ? 6.0 : 3.0;
    float all = burst ? 11.0 : 9.0;
    float w = burst ? 2.2 * size : 1.0 + size;
    float ph = mod((vS - from) * vLight.w - uTime * (burst ? 60.0 : 26.0), all);
    float off = abs(mod(ph - on * 0.5 + all * 0.5, all) - all * 0.5); // from the middle of the nearest dash
    float dash = clamp(on * 0.5 + w * 0.5 + 0.5 - off, 0.0, 1.0);
    lay(col, (burst ? 0.95 : 0.75) * k * dash * step(from, vS) * step(vS, u) * band(w, vD), 1.0);
  } else if (vLook < 4.5) { // neon: a wide glow, a halo, a hot core
    float tail = burst ? 0.34 : 0.26;
    float f = clamp((vS - u) / tail + 1.0, 0.0, 1.0) * step(vS, u) * in01;
    f = f < 0.55 ? f / 0.55 * 0.3 : mix(0.3, 1.0, (f - 0.55) / 0.45);
    float w1 = burst ? 8.0 * size : 4.5 + size * 3.5;
    float soft = clamp(1.0 - abs(vD) / w1, 0.0, 1.0);
    lay(col, 0.3 * k * f * soft * soft, 0.45);
    lay(col, 0.4 * k * f * band(burst ? 3.6 * size : 2.0 + size * 1.6, vD), 0.7);
    lay(col, 0.95 * k * f * band(burst ? 1.6 * size : 0.9 + size * 0.9, vD), 1.0);
  } else if (vLook < 6.5) { // an exchange: short dashes both ways
    bool back = vLook > 5.5;
    int n = back ? 2 : 3;
    for (int j = 0; j < n; j++) {
      float run = u - (back ? 0.045 + float(j) * 0.075 : float(j) * 0.075);
      if (run <= 0.0 || run >= 1.0) continue;
      float a = k * min(1.0, sin(PI * run) * 2.2) * (back ? 0.8 : 1.0);
      float c = back ? 1.0 - run : run;
      float r = ((back ? 1.0 : 1.5) + size * 1.1) * 0.5;
      float d = length(vec2(max(0.0, (abs(vS - c) - 0.011) * L), vD));
      lay(col, 0.95 * a * disc(r, d), 1.0);
    }
  } else { // a wave of light in the line itself
    float mid = -0.17 + u * 1.34;
    float c = cos(PI * 0.5 * clamp((vS - mid) / 0.17, -1.0, 1.0));
    c *= c * in01;
    float w1 = 4.0 + size * 3.0;
    float soft = clamp(1.0 - abs(vD) / w1, 0.0, 1.0);
    lay(col, 0.3 * k * c * soft * soft, 0.6);
    lay(col, k * c * band(1.0 + size * 1.1, vD), 1.0);
  }
  o = acc * hide;
}`

// The round head of a light, at its place on the arc: a glow and a core.
const HEAD_VS = `#version 300 es
precision highp float;
layout(location = 0) in vec4 a0; // from, angle between the ends
layout(location = 1) in vec4 a1; // to, height in the middle
layout(location = 2) in vec4 a2; // colour of the glow, its strength
layout(location = 3) in vec4 a3; // place along the arc, radius of the glow, of the core
layout(location = 4) in vec4 a4; // colour of the core, its strength
${PROJ}
out vec2 vQ;
out vec2 vP;
flat out float vZ;
flat out vec4 vGlow;
flat out vec4 vCore;
flat out vec2 vR;
void main() {
  int c = gl_VertexID % 6;
  vec2 corner = vec2((c == 1 || c == 4 || c == 5) ? 1.0 : -1.0, (c == 2 || c == 3 || c == 5) ? 1.0 : -1.0);
  float so = sin(a0.w);
  float t = a3.x;
  vec3 p = so < 1e-4 ? mix(a0.xyz, a1.xyz, t) : (sin((1.0 - t) * a0.w) * a0.xyz + sin(t * a0.w) * a1.xyz) / so;
  vec3 P = place(normalize(p), max(0.0, sin(PI * t)) * a1.w);
  vQ = corner * (max(a3.y, a3.z) + 1.0);
  vP = P.xy + vQ;
  vZ = P.z;
  vGlow = a2;
  vCore = a4;
  vR = a3.yz;
  gl_Position = clip(vP);
}`

const HEAD_FS = `#version 300 es
precision highp float;
in vec2 vQ;
in vec2 vP;
flat in float vZ;
flat in vec4 vGlow;
flat in vec4 vCore;
flat in vec2 vR;
uniform bool uGlobe;
uniform vec2 uT;
uniform float uK;
uniform float uDpr;
out vec4 o;
void main() {
  float hide = uGlobe && vZ < 0.0 ? clamp((distance(vP, uT) - uK) * uDpr + 0.5, 0.0, 1.0) : 1.0;
  if (hide <= 0.0) discard;
  float d = length(vQ);
  float x = d / max(vR.x, 0.01);
  float g = x >= 1.0 ? 0.0 : x < 0.35 ? mix(1.0, 0.45, x / 0.35) : mix(0.45, 0.0, (x - 0.35) / 0.65);
  float ga = clamp(g * vGlow.a, 0.0, 1.0);
  float ca = clamp((vR.y - d) * uDpr + 0.5, 0.0, 1.0) * clamp(vCore.a, 0.0, 1.0);
  o = (vec4(vGlow.rgb * ga, ga * 0.45) * (1.0 - ca) + vec4(vCore.rgb * ca, ca)) * hide;
}`

const POINT_VS = `#version 300 es
precision highp float;
layout(location = 0) in vec4 a0; // place, shape
layout(location = 1) in vec4 a1; // colour of the glow, its strength
layout(location = 2) in vec4 a2; // colour of the core, its strength
layout(location = 3) in vec2 a3; // radius of the glow, of the core
${PROJ}
out vec2 vQ;
flat out vec4 vGlow;
flat out vec4 vCore;
flat out vec3 vR;
void main() {
  int c = gl_VertexID % 6;
  vec2 corner = vec2((c == 1 || c == 4 || c == 5) ? 1.0 : -1.0, (c == 2 || c == 3 || c == 5) ? 1.0 : -1.0);
  vec3 P = place(a0.xyz, 0.0);
  float half_ = max(a3.x, a3.y * 1.4 + 1.5);
  vQ = corner * half_;
  vGlow = a1;
  vCore = a2;
  vR = vec3(a3, a0.w);
  gl_Position = P.z > 0.02 ? clip(P.xy + vQ) : AWAY;
}`

const POINT_FS = `#version 300 es
precision highp float;
in vec2 vQ;
flat in vec4 vGlow;
flat in vec4 vCore;
flat in vec3 vR;
uniform float uDpr;
out vec4 o;
void main() {
  float d = length(vQ);
  float x = d / vR.x;
  float g = x >= 1.0 ? 0.0 : x < 0.35 ? mix(1.0, 0.45, x / 0.35) : mix(0.45, 0.0, (x - 0.35) / 0.65);
  float ga = 0.9 * g * vGlow.a;
  float r = vR.y;
  vec2 q = abs(vQ);
  float s;
  if (vR.z < 0.5) s = d - r;
  else if (vR.z < 1.5) s = max(q.x, q.y) - r * 0.85;
  else if (vR.z < 2.5) s = (q.x + q.y - r * 1.25) * 0.7071;
  else if (vR.z < 3.5) s = abs(d - r) - 0.55;
  else s = max(vQ.y - r * 0.8, dot(vec2(q.x, vQ.y + r * 1.15), vec2(0.8710, -0.4913)));
  float ca = clamp(0.5 - s * uDpr, 0.0, 1.0) * vCore.a;
  // the glow adds light, the core is painted over it
  o = vec4(vGlow.rgb * ga, ga * 0.3) * (1.0 - ca) + vec4(vCore.rgb * ca, ca);
}`

// Borders as they are, for a map zoomed in further than its texture is sharp.
const BORDER_VS = `#version 300 es
precision highp float;
layout(location = 0) in vec3 a0;
layout(location = 1) in vec3 a1;
uniform float uHalf;
${PROJ}
out float vD;
void main() {
  int c = gl_VertexID % 6;
  bool e = c == 1 || c == 4 || c == 5;
  float side = (c == 2 || c == 3 || c == 5) ? 1.0 : -1.0;
  vec3 A = place(a0, 0.0);
  vec3 B = place(a1, 0.0);
  vec2 T = B.xy - A.xy;
  float l = length(T);
  bool cut = l < 1e-4 || A.z < 0.0 || B.z < 0.0 || (!uGlobe && abs(T.x) > uSize.x * 0.4);
  vec2 N = vec2(-T.y, T.x) / max(l, 1e-4);
  vD = side * uHalf;
  gl_Position = cut ? AWAY : clip((e ? B.xy : A.xy) + N * vD);
}`

const BORDER_FS = `#version 300 es
precision highp float;
in float vD;
uniform vec3 uColor;
uniform float uWidth;
uniform float uDpr;
out vec4 o;
void main() {
  float px = uWidth * uDpr;
  float a = min(1.0, px) * clamp(max(px, 1.0) * 0.5 + 0.5 - abs(vD) * uDpr, 0.0, 1.0);
  o = vec4(uColor * a, a);
}`

type RGB = [number, number, number]

/** The view, as every program needs it. */
export interface Proj {
  w: number
  h: number
  dpr: number
  globe: boolean
  translate: [number, number]
  scale: number
  rot: [number, number] // degrees
}

/** An arc as the video card gets it: unit vectors of its ends, the angle between them, its height. */
export interface Bow {
  ax: number
  ay: number
  az: number
  bx: number
  by: number
  bz: number
  angle: number
  lift: number
}

const RIBBON = 20 // floats a ribbon
const POINT = 14 // floats a point
const LINE_SEG = 48
const LIGHT_SEG = 28

/** A growing list of records for the video card, reused between frames. */
class Batch {
  data: Float32Array
  n = 0
  constructor(
    readonly stride: number,
    room = 256,
  ) {
    this.data = new Float32Array(room * stride)
  }
  /** The place of the next record. */
  next() {
    const o = this.n++ * this.stride
    if (o + this.stride > this.data.length) {
      const d = new Float32Array(this.data.length * 2)
      d.set(this.data)
      this.data = d
    }
    return o
  }
}

interface Program {
  prog: WebGLProgram
  u: Record<string, WebGLUniformLocation | null>
}

export class ArcsGL {
  private ribbon: Program
  private head: Program
  private point: Program
  private border: Program
  private lines = new Batch(RIBBON)
  private lights = new Batch(RIBBON)
  private heads = new Batch(RIBBON)
  private flashes = new Batch(RIBBON, 64)
  private flashHeads = new Batch(RIBBON, 64)
  private chalk: RGB = [1, 1, 1]
  private points = new Batch(POINT)
  private ribbonBuf: WebGLBuffer
  private ribbonVAO: WebGLVertexArrayObject
  private pointBuf: WebGLBuffer
  private pointVAO: WebGLVertexArrayObject
  private borderBuf: WebGLBuffer
  private borderVAO: WebGLVertexArrayObject
  private borders = 0

  constructor(
    private gl: WebGL2RenderingContext,
    link: (vs: string, fs: string) => WebGLProgram,
  ) {
    const program = (vs: string, fs: string, names: string[]): Program => {
      const prog = link(vs, fs)
      const u: Program['u'] = {}
      for (const n of ['uSize', 'uGlobe', 'uT', 'uK', 'uRotM', 'uLam', 'uDpr', ...names]) u[n] = gl.getUniformLocation(prog, n)
      return { prog, u }
    }
    this.ribbon = program(RIBBON_VS, RIBBON_FS, ['uSeg', 'uTime'])
    this.head = program(HEAD_VS, HEAD_FS, [])
    this.point = program(POINT_VS, POINT_FS, [])
    this.border = program(BORDER_VS, BORDER_FS, ['uHalf', 'uWidth', 'uColor'])
    // the vertices of a quad come from their number: only records are stored
    const records = (sizes: number[], stride: number) => {
      const buf = gl.createBuffer()!
      const vao = gl.createVertexArray()!
      gl.bindVertexArray(vao)
      gl.bindBuffer(gl.ARRAY_BUFFER, buf)
      let off = 0
      sizes.forEach((size, loc) => {
        gl.enableVertexAttribArray(loc)
        gl.vertexAttribPointer(loc, size, gl.FLOAT, false, stride * 4, off * 4)
        gl.vertexAttribDivisor(loc, 1)
        off += size
      })
      gl.bindVertexArray(null)
      return [buf, vao] as const
    }
    ;[this.ribbonBuf, this.ribbonVAO] = records([4, 4, 4, 4, 4], RIBBON)
    ;[this.pointBuf, this.pointVAO] = records([4, 4, 4, 2], POINT)
    ;[this.borderBuf, this.borderVAO] = records([3, 3], 6)
  }

  /** The borders as lines of places (degrees), once. */
  setBorders(lines: [number, number][][]) {
    const out: number[] = []
    const xyz = ([lon, lat]: [number, number]) => {
      const p = (lat * TAU) / 360
      const l = (lon * TAU) / 360
      return [Math.cos(p) * Math.cos(l), Math.cos(p) * Math.sin(l), Math.sin(p)]
    }
    for (const line of lines) for (let i = 1; i < line.length; i++) out.push(...xyz(line[i - 1]), ...xyz(line[i]))
    const gl = this.gl
    gl.bindBuffer(gl.ARRAY_BUFFER, this.borderBuf)
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array(out), gl.STATIC_DRAW)
    this.borders = out.length / 6
  }

  /** Starts the arcs of a frame. chalk is the colour of the brightest spots. */
  begin(chalk: RGB) {
    this.chalk = chalk
    this.lines.n = this.lights.n = this.heads.n = this.flashes.n = this.flashHeads.n = 0
  }

  private bow(to: Batch, b: Bow, rgb: RGB, k: number) {
    const o = to.next()
    const d = to.data
    d[o] = b.ax
    d[o + 1] = b.ay
    d[o + 2] = b.az
    d[o + 3] = b.angle
    d[o + 4] = b.bx
    d[o + 5] = b.by
    d[o + 6] = b.bz
    d[o + 7] = b.lift
    d[o + 8] = rgb[0]
    d[o + 9] = rgb[1]
    d[o + 10] = rgb[2]
    d[o + 11] = k
    return o + 12
  }

  private put(to: Batch, b: Bow, rgb: RGB, k: number, s0: number, s1: number, width: number, look: number, u: number, size: number, flash: number, len: number) {
    const o = this.bow(to, b, rgb, k)
    const d = to.data
    d[o] = s0
    d[o + 1] = s1
    d[o + 2] = Math.max(1, width) / 2 + 1
    d[o + 3] = look
    d[o + 4] = u
    d[o + 5] = size
    d[o + 6] = flash
    d[o + 7] = len
  }

  private putHead(to: Batch, b: Bow, u: number, rgb: RGB, glow: number, glowR: number, core: RGB, coreA: number, coreR: number) {
    const o = this.bow(to, b, rgb, glow)
    const d = to.data
    d[o] = u
    d[o + 1] = glowR
    d[o + 2] = coreR
    d[o + 3] = 0
    d[o + 4] = core[0]
    d[o + 5] = core[1]
    d[o + 6] = core[2]
    d[o + 7] = coreA
  }

  line(b: Bow, rgb: RGB, alpha: number, width: number) {
    this.put(this.lines, b, rgb, alpha, 0, 1, width, LOOK.line, 0, width, 0, 0)
  }

  /**
   * A light with its head at u (0..1) of an arc len pixels long: k is how
   * strong it is, size how big, flash a one-off event. Only the piece of the
   * arc it covers is drawn, and its round head on top.
   */
  light(b: Bow, look: number, rgb: RGB, pale: RGB, u: number, k: number, size: number, flash: boolean, len: number) {
    const to = flash ? this.flashes : this.lights
    const heads = flash ? this.flashHeads : this.heads
    const tip = flash ? this.chalk : rgb
    const f = flash ? 1 : 0
    switch (look) {
      case LOOK.comet:
        this.put(to, b, rgb, k, Math.max(0, u - (flash ? 0.25 : 0.16)), u, flash ? 2.4 * size : 1 + size * 1.6, look, u, size, f, len)
        this.putHead(heads, b, u, rgb, 0, 0, tip, flash ? 1 : 0.95 * k, flash ? 3 * size : 1.4 + size * 1.4)
        break
      case LOOK.pulse:
        for (let j = 2; j >= 0; j--) {
          if (u - j * 0.07 < 0) continue
          const a = k * (1 - j * 0.3)
          const r = (flash ? 2.6 * size : 1.3 + size) * (1 - j * 0.15)
          this.putHead(heads, b, u - j * 0.07, rgb, 0.45 * a, r + 4, j ? rgb : tip, 0.95 * a, r)
        }
        break
      case LOOK.dash:
        this.put(to, b, rgb, k, flash ? 0 : Math.max(0, u - 0.45), u, flash ? 2.2 * size : 1 + size, look, u, size, f, len)
        this.putHead(heads, b, u, rgb, 0, 0, tip, k, flash ? 2.6 * size : 1.2 + size * 0.8)
        break
      case LOOK.beam: {
        const hot = flash ? 1 : 0.35
        const core = rgb.map((c, i) => c + (this.chalk[i] - c) * hot) as RGB
        this.put(to, b, rgb, k, Math.max(0, u - (flash ? 0.34 : 0.26)), u, flash ? 16 * size : 9 + size * 7, look, u, size, f, len)
        this.putHead(heads, b, u, rgb, 0.8 * k, flash ? 14 * size : 7 + size * 6, core, 0.95 * k, flash ? 2.4 * size : 1.1 + size)
        break
      }
      case LOOK.flow: {
        const p = 0.012 + 8 / Math.max(40, len)
        const w = 1.5 + size * 1.1
        this.put(to, b, rgb, k, Math.max(0, u - 0.15 - p), Math.min(1, u + p), w, LOOK.flow, u, size, f, len)
        if (u > 0.045) this.put(to, b, pale, k, Math.max(0, 1 - u + 0.045 - p), Math.min(1, 1 - u + 0.12 + p), w, LOOK.flowBack, u, size, f, len)
        break
      }
      default: {
        const mid = -0.17 + u * 1.34
        this.put(to, b, rgb, k, Math.max(0, mid - 0.17), Math.min(1, mid + 0.17), 8 + size * 6, LOOK.wave, u, size, f, len)
      }
    }
  }

  /** Starts a new set of points: it stays until the next one. */
  newPoints() {
    this.points.n = 0
  }

  addPoint(x: number, y: number, z: number, shape: number, glow: RGB, glowA: number, core: RGB, coreA: number, glowR: number, coreR: number) {
    const o = this.points.next()
    this.points.data.set([x, y, z, shape, glow[0], glow[1], glow[2], glowA, core[0], core[1], core[2], coreA, glowR, coreR], o)
  }

  donePoints() {
    const gl = this.gl
    gl.bindBuffer(gl.ARRAY_BUFFER, this.pointBuf)
    gl.bufferData(gl.ARRAY_BUFFER, this.points.data.subarray(0, this.points.n * POINT), gl.DYNAMIC_DRAW)
  }

  private use(p: Program, f: Proj) {
    const gl = this.gl
    const RAD = TAU / 360
    gl.useProgram(p.prog)
    gl.uniform2f(p.u.uSize, f.w, f.h)
    gl.uniform1i(p.u.uGlobe, f.globe ? 1 : 0)
    gl.uniform2f(p.u.uT, f.translate[0], f.translate[1])
    gl.uniform1f(p.u.uK, f.scale)
    gl.uniform4f(p.u.uRotM, Math.cos(f.rot[0] * RAD), Math.sin(f.rot[0] * RAD), Math.cos(f.rot[1] * RAD), Math.sin(f.rot[1] * RAD))
    gl.uniform1f(p.u.uLam, f.rot[0] * RAD)
    gl.uniform1f(p.u.uDpr, f.dpr)
    gl.enable(gl.BLEND)
    gl.blendEquation(gl.FUNC_ADD)
    gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_ALPHA)
  }

  drawBorders(f: Proj, color: RGB, width: number) {
    if (!this.borders) return
    const gl = this.gl
    this.use(this.border, f)
    gl.uniform3fv(this.border.u.uColor, color)
    gl.uniform1f(this.border.u.uWidth, width)
    gl.uniform1f(this.border.u.uHalf, Math.max(1, width) / 2 + 1)
    gl.bindVertexArray(this.borderVAO)
    gl.drawArraysInstanced(gl.TRIANGLES, 0, 6, this.borders)
    gl.bindVertexArray(null)
    gl.disable(gl.BLEND)
  }

  /** Draws what was put since begin(): lines, lights, points, flashes. */
  draw(f: Proj, time: number) {
    const gl = this.gl
    const ribbons = (list: Batch, seg: number) => {
      if (!list.n) return
      this.use(this.ribbon, f)
      const u = this.ribbon.u
      gl.uniform1f(u.uSeg, seg)
      gl.uniform1f(u.uTime, time % 990) // both dash patterns repeat evenly in it
      gl.bindVertexArray(this.ribbonVAO)
      gl.bindBuffer(gl.ARRAY_BUFFER, this.ribbonBuf)
      gl.bufferData(gl.ARRAY_BUFFER, list.data.subarray(0, list.n * RIBBON), gl.STREAM_DRAW)
      gl.drawArraysInstanced(gl.TRIANGLES, 0, seg * 6, list.n)
    }
    const rounds = (list: Batch) => {
      if (!list.n) return
      this.use(this.head, f)
      gl.bindVertexArray(this.ribbonVAO)
      gl.bindBuffer(gl.ARRAY_BUFFER, this.ribbonBuf)
      gl.bufferData(gl.ARRAY_BUFFER, list.data.subarray(0, list.n * RIBBON), gl.STREAM_DRAW)
      gl.drawArraysInstanced(gl.TRIANGLES, 0, 6, list.n)
    }
    ribbons(this.lines, LINE_SEG)
    ribbons(this.lights, LIGHT_SEG)
    rounds(this.heads)
    if (this.points.n) {
      this.use(this.point, f)
      gl.bindVertexArray(this.pointVAO)
      gl.drawArraysInstanced(gl.TRIANGLES, 0, 6, this.points.n)
    }
    ribbons(this.flashes, LIGHT_SEG)
    rounds(this.flashHeads)
    gl.bindVertexArray(null)
    gl.disable(gl.BLEND)
  }
}
