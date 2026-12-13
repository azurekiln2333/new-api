/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
// Domain-warped glaze and crackle adapted from the supplied kiln reference.
// Jun-inspired sky blue, moon white and copper rose use diagonal flowing bands;
// pointer heat stays in screen space while only the glaze pattern is rotated.
const vertexSource = 'attribute vec2 a;void main(){gl_Position=vec4(a,0.,1.);}'
const fragmentSource = `precision highp float;
uniform vec2 u_res;uniform float u_time;uniform vec2 u_mouse;uniform float u_heat;uniform vec3 u_burst;
vec2 hash2(vec2 p){p=vec2(dot(p,vec2(127.1,311.7)),dot(p,vec2(269.5,183.3)));return fract(sin(p)*43758.5453);}
float hash(vec2 p){return fract(sin(dot(p,vec2(41.3,289.1)))*45758.5453);}
float noise(vec2 p){vec2 i=floor(p),f=fract(p);vec2 u=f*f*(3.-2.*f);
  return mix(mix(hash(i),hash(i+vec2(1,0)),u.x),mix(hash(i+vec2(0,1)),hash(i+vec2(1,1)),u.x),u.y);}
float fbm(vec2 p){float v=0.,a=.5;mat2 m=mat2(1.6,1.2,-1.2,1.6);for(int i=0;i<5;i++){v+=a*noise(p);p=m*p;a*=.5;}return v;}
float crack(vec2 p){vec2 n=floor(p),f=fract(p),mg=vec2(0),mr=vec2(0);float md=8.;
  for(int j=-1;j<=1;j++)for(int i=-1;i<=1;i++){vec2 g=vec2(float(i),float(j));vec2 r=g+hash2(n+g)-f;float d=dot(r,r);if(d<md){md=d;mr=r;mg=g;}}
  md=8.;
  for(int j=-2;j<=2;j++)for(int i=-2;i<=2;i++){vec2 g=mg+vec2(float(i),float(j));vec2 r=g+hash2(n+g)-f;
    if(dot(mr-r,mr-r)>1e-5)md=min(md,dot(.5*(mr+r),normalize(r-mr)));}
  return md;}
void main(){
  vec2 uv=gl_FragCoord.xy/u_res;vec2 p=(gl_FragCoord.xy-.5*u_res)/u_res.y;
  float t=u_time*.045;
  float dm=length(p-u_mouse);
  float bd=length(p-u_burst.xy),ba=u_burst.z;
  float heat=u_heat*exp(-dm*dm*4.5)
    +exp(-pow((bd-ba*.9)*7.,2.))*exp(-ba*1.6)*.9
    +exp(-bd*bd*12.)*exp(-ba*2.);
  heat=clamp(heat,0.,1.6);
  vec2 flow=vec2(.82*p.x+.57*p.y,-.57*p.x+.82*p.y)*vec2(.85,1.65);
  vec2 q=vec2(fbm(flow+vec2(t*.32,-t*.22)),fbm(flow+vec2(4.1,7.6)+vec2(-t*.18,t*.35)));
  vec2 r=vec2(fbm(flow*1.3+1.9*q+vec2(2.4,5.7)+vec2(t*.25,0.)),fbm(flow*.9+2.2*q+vec2(7.1,1.9)-vec2(0.,t*.3)));
  float f=fbm(flow*1.15+2.1*r+vec2(heat*.65,-heat*.35));
  vec3 col=mix(vec3(.2,.29,.4),vec3(.4,.61,.72),smoothstep(.22,.44,f));
  col=mix(col,vec3(.68,.8,.87),smoothstep(.4,.62,f));
  col=mix(col,vec3(.89,.93,.94),smoothstep(.58,.78,f)*.9);
  float bands=.5+.5*sin(flow.y*7.5+flow.x*1.2+r.x*4.-t*.4);
  float streak=fbm(vec2(flow.x*.65,flow.y*2.4)+r*.85+vec2(t*.1,0.));
  float pools=smoothstep(.43,.66,streak)*smoothstep(.25,.8,bands);
  vec3 rose=mix(vec3(.54,.31,.5),vec3(.73,.32,.4),clamp(streak+heat*.3,0.,1.));
  col=mix(col,rose,pools*.72);
  vec2 cp=vec2(flow.x*3.8,flow.y*2.2)+vec2(r.y*.65,r.x*.4);float px=5./u_res.y;
  float c1=crack(cp),c2=crack(cp*vec2(2.1,3.)+vec2(4.6,9.2));
  float big=1.-smoothstep(0.,px*1.7,c1),fine=1.-smoothstep(0.,px*2.7*1.2,c2);
  col=mix(col,col*.56,big*.62);
  col=mix(col,vec3(.86,.66,.76),fine*.3);
  vec3 ember=vec3(.88,.26,.4);
  float seam=1.-smoothstep(0.,.1,c1);
  col+=ember*seam*heat*.75;
  col=mix(col,ember*.8+col*.25,smoothstep(.15,1.,heat)*.55);
  col+=vec3(1.,.83,.88)*big*smoothstep(.45,1.2,heat)*.65;
  float sh=smoothstep(.46,.8,fbm(flow*1.4+r*1.2+vec2(t*.4,-t*.2)));
  col+=vec3(.88,.95,1.)*sh*sh*sh*.22;
  col*=1.-.55*pow(length(uv-.5)*1.25,2.2);
  col+=(hash(gl_FragCoord.xy+fract(u_time))-.5)*.03;
  gl_FragColor=vec4(col,1.);
}`

function compileGlazeShader(
  gl: WebGLRenderingContext,
  type: number,
  source: string
) {
  const shader = gl.createShader(type)
  if (!shader) return null
  gl.shaderSource(shader, source)
  gl.compileShader(shader)
  if (gl.getShaderParameter(shader, gl.COMPILE_STATUS)) return shader
  gl.deleteShader(shader)
  return null
}

export function createGlazeRenderer(canvas: HTMLCanvasElement) {
  const gl = canvas.getContext('webgl', {
    antialias: false,
    alpha: false,
    powerPreference: 'low-power',
    preserveDrawingBuffer: true,
  })
  if (!gl) return null
  const vertex = compileGlazeShader(gl, gl.VERTEX_SHADER, vertexSource)
  const fragment = compileGlazeShader(gl, gl.FRAGMENT_SHADER, fragmentSource)
  const program = gl.createProgram()
  const buffer = gl.createBuffer()
  if (!vertex || !fragment || !program || !buffer) {
    if (vertex) gl.deleteShader(vertex)
    if (fragment) gl.deleteShader(fragment)
    if (program) gl.deleteProgram(program)
    if (buffer) gl.deleteBuffer(buffer)
    return null
  }
  gl.attachShader(program, vertex)
  gl.attachShader(program, fragment)
  gl.linkProgram(program)
  gl.deleteShader(vertex)
  gl.deleteShader(fragment)
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
    gl.deleteProgram(program)
    gl.deleteBuffer(buffer)
    return null
  }
  gl.useProgram(program)
  gl.bindBuffer(gl.ARRAY_BUFFER, buffer)
  gl.bufferData(
    gl.ARRAY_BUFFER,
    new Float32Array([-1, -1, 3, -1, -1, 3]),
    gl.STATIC_DRAW
  )
  const position = gl.getAttribLocation(program, 'a')
  gl.enableVertexAttribArray(position)
  gl.vertexAttribPointer(position, 2, gl.FLOAT, false, 0, 0)
  const resolution = gl.getUniformLocation(program, 'u_res')
  const time = gl.getUniformLocation(program, 'u_time')
  const mouse = gl.getUniformLocation(program, 'u_mouse')
  const heat = gl.getUniformLocation(program, 'u_heat')
  const burst = gl.getUniformLocation(program, 'u_burst')

  return {
    resize() {
      const width = Math.max(1, canvas.clientWidth)
      const height = Math.max(1, canvas.clientHeight)
      // The reference is fragment-heavy: bound both density and total pixels.
      const density = Math.min(window.devicePixelRatio || 1, 1.5) * 0.6
      const maxPixels = window.innerWidth < 760 ? 160_000 : 260_000
      const scale = Math.min(density, Math.sqrt(maxPixels / (width * height)))
      const pixelWidth = Math.max(1, Math.round(width * scale))
      const pixelHeight = Math.max(1, Math.round(height * scale))
      if (canvas.width === pixelWidth && canvas.height === pixelHeight) {
        return false
      }
      // Even assigning the existing size clears the WebGL drawing buffer.
      if (canvas.width !== pixelWidth) canvas.width = pixelWidth
      if (canvas.height !== pixelHeight) canvas.height = pixelHeight
      gl.viewport(0, 0, pixelWidth, pixelHeight)
      return true
    },
    draw(
      seconds: number,
      x: number,
      y: number,
      warmth: number,
      burstX: number,
      burstY: number,
      burstAge: number
    ) {
      if (gl.isContextLost()) return
      gl.uniform2f(resolution, canvas.width, canvas.height)
      gl.uniform1f(time, seconds)
      gl.uniform2f(mouse, x, y)
      gl.uniform1f(heat, warmth)
      gl.uniform3f(burst, burstX, burstY, burstAge)
      gl.drawArrays(gl.TRIANGLES, 0, 3)
    },
    dispose() {
      gl.deleteBuffer(buffer)
      gl.deleteProgram(program)
    },
  }
}
