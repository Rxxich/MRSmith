// A dark Earth on WebGL2: pieces of a sphere raised by real heights, lit by one lamp with real shadows of the mountains, cities as lights.
// Day and night follow the real Sun. Clouds and storms are in weather.js, the northern lights in aurora.js, roads in roads.js, volcanoes in volcano.js, the Moon and the station in space.js, depth, plankton and ice in sea.js, sprites and meteors in rare.js, woods, fields and dunes in life.js.
// The camera hangs over a place and leans as it comes nearer, so mountains are seen from the side.
import { Weather, SKY } from './weather.js'
import { Aurora } from './aurora.js'
import { Borders } from './borders.js'
import { Roads } from './roads.js'
import { Volcanoes, CALM } from './volcano.js'
import { Space, MOON } from './space.js'
import { Sea, SEA } from './sea.js'
import { Life, LIFE } from './life.js'
import { Sheet, VERGE, BANK } from './sheet.js'
import { Rare } from './rare.js'
import { Heat, HEAT } from './heat.js'
const STEPS = [[0, 1], [1, 1], [1, 0.84], [1, 0.71], [1, 0.6], [1, 0.5]] // light or full, and how sharp
const T = 1354, CORE = 1350, PAD = 2, TOP = 3, DEEP = 7, GRID = 128, RAD = Math.PI / 180, MAXT = 16, FAR = 1, NEAR = 90, LENS = 2
const LIB = `#version 300 es
precision highp float; precision highp sampler2D;
const float PI=3.141592653589793;
vec3 dir(vec2 l){return vec3(cos(l.y)*cos(l.x),cos(l.y)*sin(l.x),sin(l.y));}
uniform vec4 uHue; vec3 hue(vec3 c, float k){return mix(vec3(dot(c,vec3(.2126,.7152,.0722))),c,k);}   // how much colour: x air, y sea and ice, z plankton, w the rest; 0 plain graphite, 1 full, the light stays the same
`
const VS = LIB + CALM + `
layout(location=0) in vec3 a;
uniform vec4 uBox, uA, uB; uniform float uMix, uUp, uGrid; uniform vec3 uEye, uR, uV, uD; uniform vec4 uK; uniform sampler2D hA, hB;
out vec2 vS; out vec3 vP, vW;
float up(sampler2D t, vec4 b){float v=textureLod(t,b.xy+a.xy*b.zw,max(0.,log2(1354.*b.z/uGrid))).r;return v*v;}
void main(){
  vec2 l=uBox.xy+a.xy*uBox.zw; vec3 d=dir(l); vS=a.xy; vP=d;
  float h=calm(d,mix(up(hB,uB),up(hA,uA),uMix)*9000./6371000.*uUp);
  vec3 p=d*(1.+h-a.z*uBox.z*.02); vW=p; p-=uEye; float w=dot(p,uD);   // a.z: a skirt that hides the cracks between coarse and fine pieces
  gl_Position=vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w);
}`
const FS = LIB + `
in vec2 vS; in vec3 vP, vW; out vec4 o;
uniform vec4 uA, uB; uniform float uMix, uEx, uExM, uCity, uZoom, uDist, uAO, uGlow, uShade, uFm; uniform vec3 uEye, uL, uSun, uBack; uniform vec4 uF, uG; uniform float uGm;
precision highp sampler2DArray; uniform sampler2D rA, rB, hA, hB, fA, fB, lA, lB; uniform sampler2DArray mA;
${SKY}${SEA}
vec2 slope(vec2 v){v=(v*255.-127.5)/127.5;v=clamp(v,-.98,.98);return .12*v/(1.-abs(v));}
vec3 rise(vec3 v){v=min(v,.985);return .10*v/(1.-v);}
// When a point of the data is wider than a point of the screen: a smooth curve through the data instead of squares
vec4 soft(sampler2D t, vec2 u, vec2 n){
  vec2 p=u*n-.5,f=fract(p);p-=f;vec2 f2=f*f,f3=f2*f,w0=(1.-3.*f+3.*f2-f3)/6.,w1=(4.-6.*f2+3.*f3)/6.,w3=f3/6.,w2=1.-w0-w1-w3,g0=w0+w1,g1=w2+w3;
  vec2 a=(p-.5+w1/g0)/n,b=(p+1.5+w3/g1)/n;
  return (textureLod(t,a,0.)*g0.x+textureLod(t,vec2(b.x,a.y),0.)*g1.x)*g0.y+(textureLod(t,vec2(a.x,b.y),0.)*g0.x+textureLod(t,b,0.)*g1.x)*g1.y;
}
vec4 take(sampler2D t, vec2 u, float n, float k){vec4 c=texture(t,u);return k>0.?mix(c,soft(t,u,vec2(n)),k):c;}
#ifdef WEAK
#define rest(t,u,n,k) texture(t,u)
#else
#define rest take
#endif
float h1(vec3 p){p=fract(p*.1031);p+=dot(p,p.zyx+31.32);return fract((p.x+p.y)*p.z);}
float h2(vec2 p){vec3 q=fract(vec3(p.xyx)*.1031);q+=dot(q,q.yzx+33.33);return fract((q.x+q.y)*q.z);}
vec3 rough(vec3 x){   // the slope of a random surface
  vec3 i=floor(x),w=x-i,u=w*w*w*(w*(w*6.-15.)+10.),du=30.*w*w*(w*(w-2.)+1.);
  vec2 X=fract(vec2(i.x,i.x+1.)*.1031),Y=fract(vec2(i.y,i.y+1.)*.1031),Z=fract(vec2(i.z,i.z+1.)*.1031); vec4 A=2.*X.xyxy*Z.xxyy+31.32*(X.xyxy+Z.xxyy), S1=X.xyxy+Y.xxyy; vec2 B=Y*(Y+31.32); vec4 D0=A.xyxy+B.xxyy, D1=A.zwzw+B.xxyy, H0=fract((S1+2.*D0)*(Z.x+D0)), H1=fract((S1+2.*D1)*(Z.y+D1)); float a=H0.x,b=H0.y,c=H0.z,d=H0.w,e=H1.x,f=H1.y,g=H1.z,h=H1.w;
  float k1=b-a,k2=c-a,k3=e-a,k4=a-b-c+d,k5=a-c-e+g,k6=a-b-e+f,k7=-a+b+c-d+e-f-g+h;
  return du*vec3(k1+k4*u.y+k6*u.z+k7*u.y*u.z,k2+k5*u.z+k4*u.x+k7*u.z*u.x,k3+k6*u.x+k5*u.y+k7*u.x*u.y);
}
${LIFE}uniform vec4 uTown; uniform sampler2DArray uPaper;   // the sheet of sheet.js: how much of it is believed, and of its look close up
vec3 gully(vec3 x, vec3 d){vec3 i=floor(x),f=x-i,g=vec3(0);float t=0.;for(int k=0;k<8;k++){vec3 c=vec3(k&1,(k>>1)&1,k>>2),q=f-c;float w=exp(-dot(q,q)*2.6),h=h1(i+c);g+=w*sin(6.2832*(dot(q,d)*(.8+.5*h)+h*7.))*d;t+=w;}return g/t;}
// One lamp: how much of it a slope gets, and whether a mountain stands in the way
float lamp(vec3 L, vec3 n, vec3 n0, vec3 E, vec3 N, vec3 hz){
  float se=dot(n0,L); vec2 t=vec2(-dot(E,L),dot(N,L)); float tl=max(length(t),1e-3), a=atan(t.y,t.x)/(PI*.5), u=clamp(a,0.,1.), off=min(abs(a-u),1.);
  float z=u<.5?mix(hz.x,hz.y,u*2.):mix(hz.y,hz.z,u*2.-1.);
  float sh=1.-smoothstep(-.10,.16,z-se/tl)*(1.-smoothstep(.15,.6,off));
  return max(dot(n,L),0.)*mix(sh,1.,.10)*smoothstep(-.10,.10,se);
}
${HEAT}
void main(){
  vec2 ua=uA.xy+vS*uA.zw, ub=uB.xy+vS*uB.zw; float mag=1./max(max(length(dFdx(ua)),length(dFdy(ua)))*1354.,1e-6), k=smoothstep(1.1,1.9,mag);
  vec4 r=take(rA,ua,1354.,k), f=rest(fA,ua,677.,k), h=rest(hA,ua,1354.,k);   // rest: what shows less, a weak card takes it as it is
  if(uMix<1.){float q=smoothstep(1.1,1.9,mag*uA.z/uB.z);r=mix(take(rB,ub,1354.,q),r,uMix);f=mix(rest(fB,ub,677.,q),f,uMix);h=mix(rest(hB,ub,1354.,q),h,uMix);}
  vec3 n0=normalize(vP), E=normalize(vec3(-n0.y,n0.x,1e-6)), N=cross(n0,E);
  vec2 ll=vec2(atan(n0.y,n0.x),asin(clamp(n0.z,-1.,1.))), um=vec2(ll.x/(2.*PI)+.5,.5-ll.y/PI);
  float px=length(fwidth(n0));   // radians in a point of the screen; taken here, since inside a branch it is not defined
  float lm=max(0.,log2(px*3600./(2.*PI))); vec4 ma=textureLod(mA,vec3(um,0.),lm), mb=textureLod(mA,vec3(um,1.),lm), mc=vec4(0.), mk=vec4(.5,.8,0.,.3); gX=dFdx(n0); gY=dFdy(n0);

  float fresh=max(smoothstep(.012,.035,h.r),max(smoothstep(.9942,.9949,dot(n0,vec3(.0733,-.6971,.7133))),max(smoothstep(.9974,.9978,dot(n0,vec3(-.1789,.5673,.8039))),smoothstep(.99977,.99982,dot(n0,vec3(.4142,.2548,.8738))))));   // water that is not the ocean: above its level, or one of the lakes whose bed lies below it (the Great Lakes, Baikal, Ladoga)
  vec4 pa=vec4(0.), pb=vec4(0.); float bed=0., dr=${VERGE.toFixed(2)}, db=${BANK.toFixed(2)}, hedge=0., hid=0., woods=0., fw=0., fl=1., fs=0., pk0=px*6371.; vec3 fg=vec3(0.); vec2 glim=vec2(0.); vec3 dip=vec3(0.);   // dr, db: kilometres to the next road and to the next river
#ifdef FULL
  // What lies on the ground: streets, water, how deep it is pressed in; then its slope from the points around
  if(uTown.x>.001){ivec2 at=ivec2(gl_FragCoord.xy), e=ivec2(2,0); pa=texelFetch(uPaper,ivec3(at,0),0)*uTown.x; pb=texelFetch(uPaper,ivec3(at,1),0); fw=max(0.,pa.g*2.-uTown.x)*uTown.y; pa.g=min(uTown.x,pa.g*2.)*uTown.y; h.g*=1.-pa.g*fresh; pa.b*=1.-h.g;   // a lake of the relief gives way to the same lake with its true shore
     vec4 pc=texelFetch(uPaper,ivec3(at,2),0); glim=pc.ba*pc.ba*smoothstep(0.,.6,uTown.x); pc*=uTown.x; dr*=1.-pc.x; db*=1.-pc.y;
    if(pa.a>.004)dip=(texelFetch(uPaper,ivec3(at+e,0),0).a-texelFetch(uPaper,ivec3(at-e,0),0).a)*gX/dot(gX,gX)+(texelFetch(uPaper,ivec3(at+e.yx,0),0).a-texelFetch(uPaper,ivec3(at-e.yx,0),0).a)*gY/dot(gY,gY); bed=pa.a*(1.-pa.b);
    if(fw>.003){fl=pow(max(pb.r*2.,.02),1.667); fs=smoothstep(.30,.66,fl); pa.r*=1.-.22*fw;
      float a=texelFetch(uPaper,ivec3(at+e.xy/2,1),0).r-texelFetch(uPaper,ivec3(at-e.xy/2,1),0).r, b=texelFetch(uPaper,ivec3(at+e.yx/2,1),0).r-texelFetch(uPaper,ivec3(at-e.yx/2,1),0).r; fg=(a*gX/dot(gX,gX)+b*gY/dot(gY,gY))*pk0*.7/6371.;}}   // a city as it really looks: fl its light against an ordinary quarter of it, fs where there are houses and not a park
#endif
  float riv=pa.b, lake=h.g, water=max(lake,riv), hh=h.r*h.r, tone=f.a, land=1.-water, berg=0.; plume=vec3(0.); shelf=abyss=near=0.; if(lake>.01&&uSe.z>.001){berg=ocean(n0,um,px,px*6371.)*lake; float k=smoothstep(.03,.45,lake); shelf*=k; abyss*=k; near*=k; plume*=k;}   // a trace of the sea that comes from the packing must not make a shallow of a river
  float inl=max(riv,lake*fresh), sea=water*(1.-smoothstep(.06,.34,berg));   // inl: a lake or a river, which is calmer and darker than the sea
  gE=normalize(uEye-vW); if(uLife.w>.001)unfold(n0);
  float lq=r.a; vec2 uf=uF.xy+vS*uF.zw, ug=uG.xy+vS*uG.zw; float mf=1./max(max(length(dFdx(uf)),length(dFdy(uf)))*1354.,1e-6), mg=1./max(max(length(dFdx(ug)),length(dFdy(ug)))*1354.,1e-6);
  if(uGm>0.)lq=take(lB,ug,1354.,smoothstep(1.1,1.9,mg)).r; if(uFm>0.){lq=mix(lq,take(lA,uf,1354.,smoothstep(1.1,1.9,mf)).r,uFm);}
  float li=lq*lq*4., pk=px*6371.;   // light of the cities, and how many kilometres a point of the screen is wide
  float w1=smoothstep(1.15,.34,pk)*uLife.w, st=0., hot1=0.; li*=mix(1.,smoothstep(.01,.16,li),smoothstep(4.,14.,uZoom));   // the thin haze of light over villages is not blown up close by
  li*=1.-.78*(1.-uLife.w)*smoothstep(2.2,.5,pk);   // no streets yet: the light from above is only a blur so close, and it waits for them nearly out
  float built=0., grow=0., house=.5, core=1.; vec4 look=vec4(1.);
#ifdef FULL
  // Built-up ground: by the streets where they are known (the sheet of roads.js), elsewhere by the light
  if(uLife.w>.001&&pk<9.&&land>.3){built=smoothstep(.30,1.05,li)*smoothstep(9.,3.,pk); if(uTown.x>.001)built=mix(built,smoothstep(.04,.66,pb.a),pa.g); built=clamp(built+(nd(n0*1900.).w-.5)*.55*smoothstep(0.,.25,built)*smoothstep(1.,.75,built),0.,1.)*uLife.w*land; built=mix(built,fs*.9,fw*land);}
  // Lamps of yards and of small towns: the more light there is from above, the more of them are lit. The streets themselves are lines (roads.js)
  if(li>.004&&w1>.01){Mat q=lay(14.,150.); st=max(q.b-.10,0.)*1.1*smoothstep(-.14,.14,q.a-1.+(1.-exp(-li*1.5))*1.35)*w1*.62*smoothstep(.45,.95,land)*(1.-smoothstep(.05,.4,pa.b)); hot1=q.b;}
#endif
  vec2 s0=slope(r.rg)*smoothstep(.99996,.9996,abs(n0.z)), s=s0*uEx;   /* at the very poles the lines of the map run together */ s+=slope(ma.rg)*.5*uExM; float flat_=water*(1.-.15*min(berg,1.)); s*=1.-flat_; vec2 ds=vec2(dot(dip,E),dot(dip,N))*-.25*max(pk*2.4,.35)/6371.; s+=ds*min(.55,.20/max(length(ds),1e-4))*(1.-riv);   // water is level: the floor of the sea catches no light and casts no shadow
  float am=smoothstep(1.4,3.5,mag)*min(length(s),2.2)*land; am*=smoothstep(.03,.09,am);
  if(am>.001){   // finer than the data: made up, only where the ground is rough already; on a plain it would cost much and show nothing
    vec3 up=s0.x*E+s0.y*N, d=normalize(cross(n0,up)+1e-7), g;
#ifdef WEAK
    g=gully(n0*1500.,d)*.80;
#else
    g=rough(n0*3100.)*.22;
    g+=gully(n0*1500.,d)*.62+gully(n0*3300.+4.,d)*.50*smoothstep(1.8,4.,mag)+gully(n0*7100.+8.,d)*.40*smoothstep(3.5,8.,mag)+rough(n0*15000.+5.)*.16*smoothstep(4.,9.,mag);
#endif
    s+=vec2(dot(g,E),dot(g,N))*am*.62;
  }
  float bank=length(vec2(dFdx(lake),dFdy(lake)));   // how steep the shore is on the screen: a line of foam is a point or two wide
  vec2 sr=s; vec3 wave=vec3(0.); float streak=0., foam=0.;
#ifdef FULL
  if(inl>.5&&uLife.w>.001)streak=(nd(n0*330.).w*.6+nd(n0*1100.).w*.4-.5)*.30*uLife.w; else if(sea>.01&&uLife.w>.001){float k=uLife.w*(1.-inl); wave=swell(n0,pk,k*sea*(1.-.85*near),streak,foam); streak*=k*(1.-.7*near); foam*=k*sea*(1.-near);
    // Surf: two lines of foam come to the shore one after another, broken here and there
    if(pk<1.1&&lake<.985&&bank>.004){float t=uLife.y*.22+nd(n0*150.).w*2.2, q=nd(n0*1300.).w, a=fract(t), b=fract(t+.5); foam=max(foam,(smoothstep(1.7,.5,abs(lake-.96+.62*a)/bank)*sin(a*3.14)+smoothstep(1.7,.5,abs(lake-.96+.62*b)/bank)*sin(b*3.14))*smoothstep(.30,.62,q)*smoothstep(1.1,.45,pk)*smoothstep(.004,.014,bank)*(1.-near)*.75);}
    plume*=clamp(1.+3.4*streak,.12,2.6); s+=vec2(dot(wave,E),dot(wave,N))*1.05;}
#endif

  float crust=1.; if(berg>.03&&uLife.w>.001&&pk<5.){vec2 q=n0.xy*6371.; float k=uLife.w*smoothstep(5.,2.2,pk); crust=1.+k*(.30*ridge+.34*(vn(q/23.)-.5)+.30*(vn(q/8.3+7.)-.5)*smoothstep(2.4,1.,pk)+.24*(vn(q/2.7+3.)-.5)*smoothstep(.8,.3,pk));}   // old and young ice, and the seams between the floes
  vec3 skin=vec3(1.); float shade=1., veg=0., ice=0., self=1., cap=0., wall=0.;
  if(land>.02){
    mc=textureLod(mA,vec3(um,2.),lm); mk=textureLod(mA,vec3(um,3.),lm); ice=smoothstep(.10,.60,mk.b)*smoothstep(.36,.74,tone)*max(smoothstep(.45,.58,abs(n0.z)),smoothstep(.62,.72,h.r)); mc.r=clamp(mix(mc.r,smoothstep(.235,.150,tone),.30*smoothstep(.02,.30,mc.r)),0.,1.)*(1.-ice); mc.r=mix(mc.r,pb.g,pa.g); mc.g=mix(mc.g,pb.b,pa.g); mc.r=mix(mc.r,max(mc.r*.4,(1.-fs)*smoothstep(.95,.60,mk.a)),fw); mc.g*=1.-fw;   // the parks of a city are where they are
    if(uTown.x>.001){   // the wood opens for a road and for a river, a field ends at the roadside; along both grow bushes and single rows of trees, not everywhere
      float nb=nd(n0*1500.).w, rd=smoothstep(.07,.30,dr), bk=smoothstep(.01,.20,db), w=mc.r, in_=smoothstep(.06,.15,dr)*smoothstep(.0,.05,db);
      woods=w; hedge=max(smoothstep(.66,.34,dr)*max(smoothstep(.50,.60,nb)*.80,smoothstep(.15,.45,w)*.86),smoothstep(.62,.18,db)*max(smoothstep(.40,.54,nb)*.92,smoothstep(.15,.45,w)*.9))*in_*(1.-ice)*smoothstep(.02,.25,mc.r+mc.g+mc.a*.5)*(1.-smoothstep(.25,.7,built));
      hid=smoothstep(.10,.5,w)*(.42+.50*smoothstep(.40,.62,nd(n0*4200.).w))+hedge*.35;   // in a wood a road lies in the shade, and here and there the crowns close over it
      mc.r*=min(rd,bk); mc.g*=smoothstep(.05,.20,dr)*smoothstep(.0,.16,db);}
    {float tl=sqrt(clamp(3900.-5500.*(abs(n0.z)-.35),150.,3900.)/9000.); mc.r*=1.-smoothstep(tl-.030,tl+.030,h.r+(nd(n0*310.).w-.5)*.05);}   // above the tree line there is no wood: 3900 m by the equator, 2500 in Japan, 1800 in the Alps
    self=mix(1.,clamp((tone+.05)/(mk.a+.05),.45,1.9),1.-.6*ice); veg=mc.r*.45;   // what stands out from its surroundings: dune seas, old river beds, lava, clearings
    float z=abs(n0.z), line=sqrt(clamp(5000.-8600.*(z-.42)+2300.*uSun.z*sign(n0.z)*smoothstep(.35,.62,z)+2300.*smoothstep(.20,.46,tone)*smoothstep(.72,.55,z),250.,8000.)/9000.); cap=h.r>line-.12?smoothstep(-.035,.050,h.r-line+(nd(n0*96.).w-.5)*.085+(nd(n0*310.).w-.5)*.05*smoothstep(6.,2.,pk))*smoothstep(.20,.34,h.r):0.;
    float rug=smoothstep(.22,.80,length(s0)*uEx)*smoothstep(.10,.34,h.r), al=smoothstep(.20,.32,h.r)*max(smoothstep(.87,.83,z),rug); cap=max(cap*mix(1.-ice,1.,al),ice*al); ice*=1.-al;

#ifdef FULL
    if(uLife.w>.001){float v; vec3 g=life(n0,mc,mk,tone,ice,h.r,built,pk,cap,rug,hedge*(1.-cap),uL,skin,shade,v,wall); float k=uLife.w*land; s+=vec2(dot(g,E),dot(g,N))*k; shade=mix(1.,shade,k); skin=mix(vec3(1.),hue(skin,.70),k); veg=mix(veg,v*.75,k);}
    // Quarters, yards and sheds: at the edge of the city the houses stand alone, its middle is full of them
    built*=1.-smoothstep(.30,.95,bed*step(.36,bed)); if(fw>.01)s+=vec2(dot(fg,E),dot(fg,N))*fw; if(built>.01){Mat q=city(n0,look); if(uTown.x>.001&&pk<1.){ivec2 at=ivec2(gl_FragCoord.xy), e=ivec2(1,0); float near=smoothstep(1.,.4,pk), a=texelFetch(uPaper,ivec3(at+e,2),0).r-texelFetch(uPaper,ivec3(at-e,2),0).r, b=texelFetch(uPaper,ivec3(at+e.yx,2),0).r-texelFetch(uPaper,ivec3(at-e.yx,2),0).r; vec3 w=-(a*gX/dot(gX,gX)+b*gY/dot(gY,gY))*${(VERGE / 6371).toFixed(8)}; float side=smoothstep(.05,.12,dr)*smoothstep(.34,.16,dr)*near; q.g=q.g*(1.-.4*side)+w*side*.9; q.b*=mix(1.,mix(.74,1.04,smoothstep(.03,.12,dr)),near);} float fa=smoothstep(.55,1.5,pk); grow=smoothstep(.20-.20*fa,.74+.45*fa,built*1.12-.04+(q.a-.5)*.62*(1.-.6*built)*(1.-fa))*mix(.72,1.,built); house=q.b; core=smoothstep(.35,2.7,li); grow*=mix(mix(.62,1.,core),1.,fw); grow=mix(grow,fs*mix(.72,1.,grow),fw); q.g*=1.-.35*fw; s+=vec2(dot(q.g,E),dot(q.g,N))*.30*grow; shade=mix(shade,mix(1.,shade,.6),grow); skin=mix(skin,vec3(1.),grow); veg*=1.-grow;}
#endif
    skin*=mix(vec3(1.),mix(soil(mk,tone,max(ice,cap)),mix(vec3(1.),mix(vec3(1.05,1.03,.90),vec3(1.01,1.02,.95),house)*look.rgb,min(1.,uPal*2.)),grow*(1.-max(ice,cap))),land);
  }
  skin=mix(skin,vec3(1.,1.,1.02),pa.r*.85*(1.-riv)*(1.-.7*veg));   // a road has no colour of its own
  float steep=length(s); s/=1.+.17*steep; vec3 n=normalize(n0-s.x*E-s.y*N), V=gE;
  vec3 hz=max(rise(f.rgb)*uEx*.85,rise(mb.rgb)*uExM*.9)*(1.-flat_);
  float sky=mix(1.,pow(r.b,1.5)*pow(ma.b,mix(1.5,.6,smoothstep(1.,6.,uZoom))),uAO*(1.-flat_));
  float sl=dot(n0,uSun), day=smoothstep(-.10,.18,sl);
  // The studio lamp keeps the mountains deep on both sides; the Sun decides how much of it there is, and draws the long shadows of dawn
  float key=pow(lamp(uL,n,n0,E,N,hz),1.55)*1.3*mix(.20,.72,day)+(sl>-.12?pow(lamp(uSun,n,n0,E,N,hz),1.4)*.42*day*(1.-.8*water):0.); key*=1.-.30*water*day;
  // The shadows of the clouds: from the Sun and only by day, longer as it goes down
  if(uShade>.01&&sl>.0){vec3 q=normalize(n0+(uSun-n0*sl)*.0095/max(sl,.18)); vec2 lq2=vec2(atan(q.y,q.x),asin(clamp(q.z,-1.,1.))); float lc=max(0.,log2(px*4096./(2.*PI))); key*=1.-.40*max(smoothstep(.12,1.,cloud(q,lq2,lc))*uShade,cell(q,lq2,lc)*.9)*smoothstep(.0,.16,sl);}
  // Graphite: plains nearly black, everything that rises like brushed metal; the sea darker still
  float high=smoothstep(.16,.74,h.r), rock=smoothstep(.10,1.1,length(sr)/(1.+.17*length(sr)))*(1.-veg);
  float real=smoothstep(.5,1.,uPal), pal=min(1.,uPal*2.), plain=mix(mix(.0034,.0098,smoothstep(.08,.70,tone)),mix(.0054,.0190,smoothstep(.07,.66,tone)),pal)*mix(1.,pow(self,mix(1.7,1.25,pal)),land);
  float alb=plain+high*high*(.032+.095*rock)*mix(.72,1.,pal)+.058*rock+mix(.0075,.034,pal)*ice;
  // Snow stays where it is not too steep, the walls are bare rock
  wall=max(wall*uLife.w,smoothstep(.95,1.9,steep)); float white=max(ice*.75,cap); alb=mix(alb,mix(mix(.050,.115,pal)*(1.+.25*real)*(.80+.20*high),.0125+.018*pal,wall*.86),white*land*smoothstep(.0,.25,max(cap,high*.8)));
  alb*=1.+real*mix(1.25,.9,white); alb=mix(alb,.0026+.0040*rock,water); alb=mix(alb,mix(.058,.150,real)*crust,berg);
  {vec3 lh=uL-n0*dot(uL,n0); float lean=-dot(s0.x*E+s0.y*N,lh)/max(length(lh),.2)*uEx, k=veg*(1.-white)*smoothstep(.05,.40,length(s0)*uEx); alb*=1.+k*clamp(lean*1.5,-.58,1.25);}   // a wood lies on the mountain and does not hide it: the slopes towards the lamp are lighter
  alb*=pow(max(shade,0.),mix(1.3,1.1,white)); float roof=pow(max(house*2.,.02),1.75)*look.a; roof=mix(roof*mix(.66,1.12,built*built)*mix(.60,1.14,core),pow(mix(fl,max(fl,.80),smoothstep(.45,.85,pb.a)),1.95)*.80*mix(1.,clamp(roof,.30,1.75),.45),fw);   /* the heart of a city gives the most light by night: it is the densest and the lightest by day too, and the suburbs lie among trees */ roof/=1.+.42*max(roof-.8,0.); /* sheds as light as snow would hurt the eye beside a dark panel */ alb=mix(alb,(mix(.0165,.026,real)+plain*mix(1.0,1.1,real))*roof,grow*(1.-.8*white)); alb*=1.-.38*bed;
  // A road: hardly lighter than the country round it, darker than the roofs of a town; the crowns beside it hang over it
  alb=mix(alb,mix(max(alb*1.12,mix(.0178,.052,real)),mix(.0125,.034,real),smoothstep(.15,.6,grow)),pa.r*.92*(1.-.9*veg)*(1.-min(hid,.9)));
  float fill=.5+.5*dot(n,normalize(uL*-.55+n0*.9)), form=smoothstep(-.35,.9,dot(n0,uL));
  float hw=mix(uHue.w*pal,uHue.y,water); vec3 cool=hue(vec3(.74,.88,1.14),hw), warm=mix(hue(vec3(1.04,1.,.955),hw),cool,water*.8);
  vec3 col=alb*(warm*key*3.3+cool*(.30*fill+.14*form)*sky*mix(.46,1.,day)); col*=mix(1.,sky,.55)*mix(vec3(1.),hue(vec3(.80,.94,1.16),uHue.y),water);
  if(water>.01){col*=1.+clamp(streak*2.1,-.66,1.5)*sea; float open=sea*(1.-inl), li2=mix(.34,1.,day)*mix(.75,1.15,form); col*=1.-.42*abyss*open; col+=(hue(mix(vec3(.0042,.0080,.0118),mix(vec3(.006,.022,.036),vec3(.006,.062,.066),smoothstep(.80,.42,abs(n0.z))),real),uHue.y)*shelf*(1.+streak*.9)+vec3(.0015,.0105,.036)*real*(1.-.45*abyss)+hue(plume,uHue.z)*mix(.011,.027,uHue.z))*open*li2; col+=mix(vec3(.055,.060,.066),vec3(.17,.19,.20),real)*foam*sea*li2;}
  col*=skin*mix(vec3(1.),vec3(.80,1.,1.42),ice*land*(1.-.75*day)*pal);   // snow under the Moon is blue
  // A soft shine: the edges of ridges, and a wide one on the water
  vec3 Hv=normalize(uL+V); float nh=max(dot(n,Hv),0.), n0h=max(dot(normalize(n0-wave*.22),Hv),0.);
  col+=mix(warm,cool,.35)*(pow(nh,26.)*.060*(.12+high*(1.-.6*white)+rock*.6+ice*.6)*(1.-veg)*(1.-.7*wall*white)*land*sky+(pow(n0h,8.)*.0046*clamp(1.+streak*3.2,.15,3.)+pow(n0h,70.)*.012)*sea)*mix(min(key,1.3)*1.1,1.,.10)*mix(.35,1.,day);
  // Coast: a thin bright edge, the land stands above the sea. Lakes have none: a small one would be nothing but edge and flicker
  float co=(1.-abs(lake*2.-1.))*(1.-fresh)*smoothstep(.62,.26,bank); col+=hue(vec3(.62,.74,.90),uHue.w)*co*co*.026*(.30+form)*(1.-smoothstep(5.,14.,uZoom)*.6);
  // Day against night: the lit side brighter towards the Sun, the dark one nearly black; a soft glint of the Sun on the water, a thin warm line where it sets
  float noon=max(sl,0.), dusk=exp(-pow((sl-.012)/.042,2.)), wet=sea*(1.-near), gn=max(dot(normalize(n0-wave*.16),normalize(uSun+V)),0.);
  col*=mix(mix(.30,.62,water),mix(mix(1.42,1.75,noon),1.04,max(max(wet*.55,near*water),max(.92*smoothstep(.10,.60,high),ice)*land)),smoothstep(-.07,.13,sl));
  col+=hue(vec3(.30,.50,.90),uHue.y)*wet*.0075*smoothstep(-.02,.45,sl)+hue(vec3(.72,.86,1.),uHue.y)*(pow(gn,26.)*.016+pow(gn,150.)*.030)*wet*smoothstep(-.02,.20,sl);
  col+=hue(vec3(.38,.60,1.),uHue.y)*inl*mix(.0062,.0135,real)*mix(vec3(1.),vec3(.95,1.02,.66),real)*smoothstep(-.06,.30,sl);   // a river and a lake hold the sky
  col+=vec3(1.,.58,.32)*dusk*(.0010*land*(1.-.7*ice)+.15*min(dot(col,vec3(.33)),.06));
  // Cities by day until the patterns are there: only a little lighter than the land
  if(uZoom>4.&&land>.5&&day>.01){float ur=smoothstep(.10,.85,li)*smoothstep(4.,12.,uZoom)*day*uCity*(1.-uLife.w); col*=1.-ur*.12; col+=vec3(.70,.76,.86)*ur*.0045;}
  // Cities: only where it is night now
  if(uCity>.001&&sl<.03){
    float gl=mb.a*mb.a, far=1.-smoothstep(2.,10.,uZoom), near=smoothstep(12.,50.,uZoom), dim=uCity*(1.-smoothstep(-.17,.03,sl))*1.25*(1.-.86*riv);
    li*=mix(1.,1.9,far); float full=mix(1.-exp(-li*1.25),.46*pow(li/(li+1.7),1.55),near); vec3 hot=mix(mix(vec3(1.,.48,.16),vec3(1.,.40,.095),near),mix(vec3(1.,.74,.42),vec3(1.,.60,.25),near),smoothstep(.15,mix(1.6,3.2,near),li));
    float mid=smoothstep(4.5,11.,uZoom)*(1.-near); full/=1.+mix(1.5,2.2,smoothstep(1.2,3.,li))*mid*full; hot=mix(hot,vec3(1.,.53,.17),.9*mid*smoothstep(.2,1.2,li));   // a huge city is not one pale slab: its streets have to stand out of it
    full*=1.-smoothstep(2.1,.62,pk)*uLife.w*mix(.45,.965,smoothstep(.10,.9,li)); full*=1.-.8*near*water;   // close up the light is in the lamps and the streets, only a glow is left between them
    vec3 led=mix(mix(vec3(1.,.47,.15),vec3(1.,.72,.40),smoothstep(.10,.85,hot1)),vec3(.95,.93,.90),.75*smoothstep(.56,.70,nd(n0*520.).w)*smoothstep(.2,.9,hot1));
    col+=(hot*full*.95+led*st*mix(.55,1.5,smoothstep(.05,1.4,li))*(1.-.55*grow)+mix(vec3(1.,.50,.19),vec3(1.,.66,.36),house)*roof*grow*.0125*smoothstep(.1,.9,li)+vec3(1.,.50,.19)*gl*mix(.022,.060,far)*mix(1.,.12,near))*dim;
    // The light of a street falls on what stands beside it: the verge, the next crowns, the walls. In a wood the crowns hang over the road, and the light comes through between them
    if(glim.x+glim.y>.0005){
      float town=smoothstep(.04,.34,built), gap=mix(smoothstep(.40,.57,nd(n0*8200.).w),.5,smoothstep(.10,.30,pk)), over=smoothstep(.08,.45,woods)*uTown.y*(1.-town);
      glim.x*=1.-over*(1.-gap*.9); glim.x*=1.-.5*hedge*(1.-gap)*(1.-town)*uTown.y;
      col+=vec3(1.,.60,.28)*glim.y*max(mix(shade,house*2.,grow)-.12,0.)*(.35+.65*max(dot(n,normalize(uL*.8+n0*.5)),0.))*mix(.19,.034,town)*uLife.w*uTown.y*land; glim.y*=.13*mix(1.,mix(.42,1.,town),uTown.y);
    }
    // the crowns and fields round a town catch its light
    if(uLife.x>.001){float by=min(gl*.9+.9*smoothstep(.02,1.2,li),1.); col+=vec3(1.,.60,.28)*by*uLife.x*land*max(mix(shade,house*2.,grow)-.18,0.)*(.35+.65*max(dot(n,normalize(uL*.8+n0*.5)),0.))*.021*.38*dim;}
  }
  if(uHeat.x>.001){vec2 two=soft(uHeatT,um,vec2(1024.,512.)).rg; float q=mix(two.x,two.y,uHeat.z); col=heat(col,q,min(fwidth(q),.2),.55+.75*smoothstep(-.2,1.1,dot(n,uL)),land);}
  // Air: distance and the edge of the globe
  float z=max(dot(n0,V),0.), rim=pow(1.-z,4.8), side=smoothstep(-.45,.75,sl);
  float fog=1.-exp(-max(length(uEye-vW)/uDist-1.25,0.)*.55*smoothstep(3.,9.,uZoom)); vec3 back=pow(uBack,vec3(2.2));
  col=mix(col,back+hue(vec3(.0030,.0045,.0068),uHue.x)*side,fog*.88); col+=(hue(vec3(.34,.58,1.),uHue.x)*rim*(.030+.30*side*side)+hue(vec3(.30,.50,.90),uHue.x)*pow(1.-z,2.1)*(.0045+.026*side)*(1.-.75*smoothstep(3.,9.,uZoom)))*uGlow*(1.-fog*.6);
  col=vec3(1.)-exp(-col*2.3); col=pow(col,vec3(1./2.2)); col=max(col,pow(vec3(1.)-exp(-vec3(1.,.60,.25)*(glim.x+glim.y)*2.3),vec3(1./2.2)));
  o=vec4(col+(h2(gl_FragCoord.xy)-.5)/255.,1.);
}`
const BG_VS = `#version 300 es
in vec2 a;void main(){gl_Position=vec4(a,.999,1.);}`
const BG_FS = LIB + `
uniform vec2 uC; uniform float uF, uThin, uGlow; uniform vec3 uEye, uR, uV, uD, uSun, uBack; out vec4 o;
float h(vec2 p){return fract(sin(dot(p,vec2(127.1,311.7)))*43758.5453);}
${MOON}void main(){   // the air around the globe: bright and wide by day, a thin cool line by night
  vec2 p=(gl_FragCoord.xy-uC)/uF; vec3 d=normalize(uD+p.x*uR+p.y*uV), c=uEye-d*dot(uEye,d); float b=length(c), e=max(b-1.,0.)*uThin, s=smoothstep(.12,.88,dot(c/b,uSun)*.5+.5);
  vec3 g=hue(vec3(.34,.58,1.),uHue.x)*(exp(-e*52.)*mix(.24,.95,s)+exp(-e*13.)*mix(.075,.30,s)+exp(-e*4.2)*mix(.022,.085,s))+hue(vec3(.78,.90,1.),uHue.x)*exp(-e*230.)*mix(.16,.95,s);
  vec3 base=moon(uEye,d,uMs,uBack,1./uF), col=base+(1.-base)*(1.-exp(-g*uGlow)); o=vec4(col+(h(gl_FragCoord.xy)-.5)/255.,1.);
}`
const ease = (t) => t * t * (3 - 2 * t)
const clamp = (v, a, b) => Math.min(b, Math.max(a, v))
const wrap = (d) => ((d + 540) % 360) - 180
const step = (a, b, v) => ease(clamp((v - a) / (b - a), 0, 1))
const dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
const add = (a, k, b, m) => [a[0] * k + b[0] * m, a[1] * k + b[1] * m, a[2] * k + b[2] * m]
const len = (a) => Math.hypot(a[0], a[1], a[2])
const ball = (lon, lat) => {
  const a = lon * RAD, b = lat * RAD, c = Math.cos(b)
  return [c * Math.cos(a), c * Math.sin(a), Math.sin(b)]
}
export class Globe {
  /** dir: the full address of the folder with the pictures. onLost: the video card has given up, or the pictures everything starts from did not open; it has to be built anew. */
  constructor(canvas, { dir, pad = canvas, onFrame, onLost, still = false, back = [0.0627, 0.0627, 0.0667], light = false } = {}) {
    const g = (this.g = canvas.getContext('webgl2', { antialias: false, alpha: false, powerPreference: 'high-performance' }))
    if (!g)
      throw new Error('no webgl2')
    const look = {
      relief: 0.4, city: 1, road: 1, fire: 1, weather: 1, aurora: 1, moon: 1, iss: 1, ice: 1, glow: 100 / 70, hueAir: 1, hueSea: 0.7, huePlankton: 0.3, hueRest: 0.35, lean: 1, life: 1, ground: 0, borders: 0
    }
    Object.assign(this, {
      cv: canvas, pad, dir, onFrame, onLost, still, back, lon: 28, lat: 34, zoom: 1, rise: 0, lift: 0, paces: [], tier: +light, level: +light, rest: 20000, most: light ? 60 : 120, light, side: light ? 677 : T, small: light ? 339 : T / 2, tops: light ? 1.5 : 2, due: 0, to: { zoom: 1 }, v: [0, 0], look, now: { ...look }, tiles: new Map(), fines: new Map(), shown: new Map(), over: new Set(), need: [], touched: -1e9, flight: null, spin: true, dirty: true, frames: [], scale: 1, slow: 0
    })
    this.clockX = g.getExtension('EXT_disjoint_timer_query_webgl2')
    try {
      const n = +localStorage.getItem('mrsmith.globe.step')
      if (n > 0 && n < STEPS.length) {
        this.level = n
        ;[this.tier, this.scale] = STEPS[n]
      }
    }
    catch { }
    this.an = g.getExtension('EXT_texture_filter_anisotropic')
    this.maxA = this.an ? Math.min(8, g.getParameter(this.an.MAX_TEXTURE_MAX_ANISOTROPY_EXT)) : 1
    this.par = g.getExtension('KHR_parallel_shader_compile')
    this.p = this.prog(VS, FS) // the Earth as it is from afar: ready in a second or two
    this.other = null // the same for the other kind of card, when the quality goes over from one to the other
    this.full = null // with the living ground, the sea and the cities: takes longer and is built behind the first one's back
    this.bg = this.prog(BG_VS, BG_FS)
    if (this.par)
      this.full = this.land() // side by side with the first one
    this.grids = [GRID, GRID / 2].map((G) => {
      const pts = [], ix = [], n = G + 3
      for (let j = -1; j < n - 1; j++)
        for (let i = -1; i < n - 1; i++)
          pts.push(clamp(i, 0, G) / G, clamp(j, 0, G) / G, +(i < 0 || j < 0 || i > G || j > G))
      for (let j = 0; j < n - 1; j++)
        for (let i = 0; i < n - 1; i++) {
          const q = j * n + i
          ix.push(q, q + n, q + 1, q + 1, q + n, q + n + 1)
        }
      const v = this.vao(new Float32Array(pts), 3)
      g.bindBuffer(g.ELEMENT_ARRAY_BUFFER, g.createBuffer())
      g.bufferData(g.ELEMENT_ARRAY_BUFFER, new Uint16Array(ix), g.STATIC_DRAW)
      g.bindVertexArray(null)
      return { v, n: ix.length, k: G }
    })
    this.quad = this.vao(new Float32Array([-1, -1, 3, -1, -1, 3]), 2)
    this.workers = [0, 1, 2].map(() => {
      const w = new Worker(new URL('./worker.js', import.meta.url), { type: 'module' })
      w.busy = 0
      w.onmessage = (e) => {
        w.busy--
        this.got(e.data)
      }
      return w
    })
    this.workers[0].busy++
    this.workers[0].postMessage({ key: 'whole', dir, light })
    this.weather = new Weather(this, LIB, dir)
    this.sea = new Sea(this, dir)
    this.life = new Life(this)
    this.rare = new Rare(this, LIB)
    this.heat = new Heat(this)
    this.aurora = new Aurora(this, LIB)
    this.roads = new Roads(this, LIB)
    this.sheet = new Sheet(this, LIB, VS)
    this.borders = new Borders(this, LIB)
    this.fire = new Volcanoes(this, LIB)
    this.space = new Space(this, LIB, dir)
    fetch(dir + 'l.json').then((r) => r.json()).then((j) => {
      this.lit = { 4: new Set(j[4]), 5: new Set(j[5]) }
      this.sheet.towns = new Set(j.towns)
      this.sheet.faces = (j.faces || []).map(([w, s, dx, dy]) => ({ w, s, dx, dy, mid: ball(w + dx / 2, s + dy / 2), r: dy * 0.0175, layer: -1, k: 0, used: 0 }))
      this.dirty = true
    }).catch((e) => console.error('lights', e))
    this.input()
    this.size()
    this.sized = new ResizeObserver(() => this.size())
    this.sized.observe(canvas)
    canvas.addEventListener('webglcontextlost', () => { if (!this.gone) onLost?.() })
    this.last = performance.now()
    this.next = requestAnimationFrame((t) => this.frame(t))
  }
  /** Leaves nothing behind: the page is closed, and the pictures take up to a gigabyte of the video card. */
  destroy() {
    this.gone = true
    cancelAnimationFrame(this.next)
    this.sized.disconnect()
    for (const w of this.workers) w.terminate()
    this.g.getExtension('WEBGL_lose_context')?.loseContext()
  }
  /** Starts building a program and does not wait for it: ok() says when it can be used. The page does not stand still meanwhile. */
  prog(vs, fs) {
    const g = this.g, p = g.createProgram()
    if (this.light) // its pictures are half as large, and the programs reckon with their points
      [vs, fs] = [vs, fs].map((s) => s.replace(/\b677\./g, '339.').replace(/\b1354\./g, '677.').replace(/\b3600\.\/\(2/g, '1800./(2').replace(/\*1024\.\/T\b/g, '*512./T'))
    p.sh = [[g.VERTEX_SHADER, vs], [g.FRAGMENT_SHADER, fs]].map(([t, s]) => {
      const x = g.createShader(t)
      g.shaderSource(x, s)
      g.compileShader(x)
      g.attachShader(p, x)
      return x
    })
    g.bindAttribLocation(p, 0, 'a')
    g.linkProgram(p)
    return p
  }
  /** The ground with everything on it, as full as the card can carry. */
  land() {
    const p = this.prog(VS, FS.replace('#version 300 es', '#version 300 es\n#define FULL' + (this.tier ? '\n#define WEAK' : '')))
    p.weak = this.tier
    return p
  }
  ok(p) {
    if (p.u)
      return true
    const g = this.g
    if (p.bad || (this.par && !g.getProgramParameter(p, this.par.COMPLETION_STATUS_KHR)))
      return false
    if (!g.getProgramParameter(p, g.LINK_STATUS)) {
      p.bad = true
      console.error('shader', ...p.sh.map((x) => g.getShaderInfoLog(x) || ''), g.getProgramInfoLog(p))
      return false
    }
    p.u = {}
    for (let i = 0; i < g.getProgramParameter(p, g.ACTIVE_UNIFORMS); i++) {
      const n = g.getActiveUniform(p, i).name
      p.u[n] = g.getUniformLocation(p, n)
    }
    return true
  }
  vao(data, n) {
    const g = this.g, v = g.createVertexArray()
    g.bindVertexArray(v)
    g.bindBuffer(g.ARRAY_BUFFER, g.createBuffer())
    g.bufferData(g.ARRAY_BUFFER, data, g.STATIC_DRAW)
    g.enableVertexAttribArray(0)
    g.vertexAttribPointer(0, n, g.FLOAT, false, 0, 0)
    return v
  }
  size() {
    const b = this.cv.getBoundingClientRect(), d = Math.min(this.tops, devicePixelRatio || 1) * this.scale
    this.w = b.width
    this.ch = b.height
    this.dpr = d
    this.cv.width = Math.round(b.width * d)
    this.cv.height = Math.round(b.height * d)
    this.raise(this.rise)
  }
  /** How far the Earth is raised for what lies over its lower part: the picture is reckoned taller by as much, and what sticks out above the canvas is not drawn. */
  raise(v) {
    this.rise = v
    this.h = this.ch + v
    this.H = Math.round(this.h * this.dpr)
    this.my = (this.ch - v) / 2
    this.dirty = true
  }
  // ---- the camera: over a place, leaning back to the south as it comes nearer
  /** How many pixels a radian of the ground takes in the middle of the screen. */
  get R() { return this.near * this.zoom }
  get near() {
    const m = Math.min(this.w, this.ch)
    return (m * LENS) / (Math.hypot(1, LENS / 0.43) - 1)
  }
  /** How much the mountains are raised: more from afar, where they would not be seen at all. */
  get up() { return this.now.relief * 36 * this.zoom ** -0.5 }
  cam(lon, lat, zoom) {
    const a = lon * RAD
    const b = lat * RAD
    const P = ball(lon, lat)
    const E = [-Math.sin(a), Math.cos(a), 0]
    const N = [-Math.sin(b) * Math.cos(a), -Math.sin(b) * Math.sin(a), Math.cos(b)]
    const q = this.now.lean * 56 * RAD * step(Math.log(1.5), Math.log(11), Math.log(zoom))
    const F = Math.min(this.w, this.ch) * LENS
    const D = F / (this.near * zoom)
    const B = add(P, Math.cos(q), N, -Math.sin(q))
    return { P, E, N, V: add(N, Math.cos(q), P, Math.sin(q)), Z: [-B[0], -B[1], -B[2]], eye: add(P, 1, B, D), D, F, lean: q }
  }
  put(c, p) {
    const q = add(p, 1, c.eye, -1), w = dot(q, c.Z)
    return w < 1e-4 ? null : [(c.F * dot(q, c.E)) / w, (c.F * dot(q, c.V)) / w]
  }
  /** The place under a point of the canvas (from its middle, y up); null beside the globe. */
  under(x, y) {
    const c = this.cam(this.lon, this.lat, this.zoom)
    const r = add(add(c.Z, c.F, c.E, x), 1, c.V, y)
    const l = len(r)
    const d = [r[0] / l, r[1] / l, r[2] / l]
    const b = dot(c.eye, d)
    const k = b * b - dot(c.eye, c.eye) + 1
    return k < 0.0004 ? null : add(c.eye, 1, d, -b - Math.sqrt(k))
  }
  /** Turns the globe so that a place lies under a point again. */
  hold(p, x, y) {
    let lon = this.lon, lat = this.lat
    const e = 0.02 / this.zoom, at = (a, b) => this.put(this.cam(a, b, this.zoom), p), most = 30 / this.zoom
    for (let i = 0; i < 8; i++) {
      const s = at(lon, lat)
      if (!s)
        return false
      const u = x - s[0], v = y - s[1]
      if (Math.hypot(u, v) < 0.02)
        break
      const a = at(lon + e, lat), b = at(lon, lat + e)
      if (!a || !b)
        return false
      const xx = (a[0] - s[0]) / e, yx = (a[1] - s[1]) / e, xy = (b[0] - s[0]) / e, yy = (b[1] - s[1]) / e, q = xx * yy - xy * yx
      if (Math.abs(q) < 1e-9)
        return false
      lon += clamp((u * yy - v * xy) / q, -most, most)
      lat += clamp((v * xx - u * yx) / q, -most, most)
      if (Math.abs(lat) > 84)
        return false
      if (i === 7) {
        const z = at(lon, lat)
        if (!z || Math.hypot(x - z[0], y - z[1]) > 1.5)
          return false
      }
    }
    const c = this.cam(lon, lat, this.zoom)
    if (dot(p, c.eye) < 1.0005)
      return false // it would have to be behind the edge
    this.lon += wrap(lon - this.lon)
    this.lat = lat
    return true
  }
  /**
  * How well a place can be held: 1 close up; 0 from afar, by a pole and by the edge. Holding a place on a whole globe tips it
  * towards the pole when the hand goes sideways, so there sideways changes only the longitude, up and down only the latitude. A zoom still heads for the place under the pointer.
  */
  grip(p, zoom) {
    if (!p)
      return 0
    const c = this.cam(this.lon, this.lat, this.zoom)
    const l = len(c.eye)
    const out = Math.hypot(p[0], p[1]) || 1e-6
    const a = this.lon * RAD
    const ahead = (p[0] * Math.cos(a) + p[1] * Math.sin(a)) / out
    return (zoom ? 1 : step(3, 7, this.zoom)) * step(0.24, 0.52, out * this.zoom) * step(0.03, 0.2, (dot(p, c.eye) - 1) / (l - 1)) * step(0, 0.3, ahead)
  }
  /** Turns the globe after the hand: a held place stays under it; by the poles the turn is steady instead, the same all the way. Returns the place to hold next. */
  pull(p, x, y, dx, dy, w) {
    const k = 57.3 / this.R
    const side = Math.max(0.6, Math.cos(this.lat * RAD))
    const lon = this.lon
    const lat = this.lat
    const sx = (-dx * k) / side
    const sy = dy * k
    const most = (2.4 * k * Math.hypot(dx, dy)) / side
    let hx = sx, hy = sy
    if (w > 0) {
      if (this.hold(p, x, y)) {
        hx = clamp(this.lon - lon, -most, most)
        hy = clamp(this.lat - lat, -most, most)
      }
      else
        this.free = w = 0
    }
    this.lon = lon + sx + (hx - sx) * w
    this.lat = clamp(lat + sy + (hy - sy) * w, -84, 84)
    return w === 1 && Math.abs(hx) < most ? p : this.under(x, y)
  }
  // ---- pieces
  want(z, x, y) {
    const key = `${z}/${x}/${y}`
    let t = this.tiles.get(key)
    if (!t) {
      const w = this.workers.reduce((a, b) => (b.busy < a.busy ? b : a))
      if (w.busy > 1)
        return null
      w.busy++
      t = { key, z, x, y, state: 0 }
      this.tiles.set(key, t)
      w.postMessage({ key, z, x, y, dir: this.dir, light: this.light })
    }
    t.used = this.last
    return t.state === 1 ? t : null
  }
  tex(fmt, inner, w, h, data, round, levels = round ? 11 : 6, kind = this.g.UNSIGNED_BYTE, rows = h) {
    const g = this.g, t = g.createTexture()
    g.bindTexture(g.TEXTURE_2D, t)
    g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
    g.texStorage2D(g.TEXTURE_2D, levels, inner, w, h)
    g.texSubImage2D(g.TEXTURE_2D, 0, 0, 0, w, rows, fmt, kind, data)
    g.texParameteri(g.TEXTURE_2D, g.TEXTURE_WRAP_S, round ? g.REPEAT : g.CLAMP_TO_EDGE)
    g.texParameteri(g.TEXTURE_2D, g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE)
    g.texParameteri(g.TEXTURE_2D, g.TEXTURE_MIN_FILTER, g.LINEAR_MIPMAP_LINEAR)
    if (this.an && !round)
      g.texParameterf(g.TEXTURE_2D, this.an.TEXTURE_MAX_ANISOTROPY_EXT, this.maxA)
    if (rows === h)
      g.generateMipmap(g.TEXTURE_2D)
    return t
  }
  later(f) { (this.inbox ||= []).push(f) }
  got(m) {
    if (m.heat)
      return this.heat.got(m)
    const g = this.g, t = this.tiles.get(m.key) || this.fines.get(m.key), T = this.side, H = this.small
    if (m.error) {
      console.error(m.error)
      if (m.key === 'whole' || m.key[0] === '0') return this.onLost?.()
      if (!t) return
      t.state = -1
      const from = m.key[0] === 'l' ? this.fines : this.tiles
      setTimeout(() => { from.delete(m.key); this.dirty = true }, 10000) // a coarser one stands in for it; then it is asked for again
      return
    }
    if (m.one) {
      if (t)
        (this.inbox ||= []).push(() => {
          t.l = this.tex(g.RED, g.R8, T, T, m.one)
          t.state = 1
          this.dirty = true
        })
      return
    }
    if (m.key === 'land' || m.key === 'face' || m.id?.startsWith?.('rv/'))
      return this.sheet.got(m)
    if (m.key === 'ways')
      return this.roads.got(m)
    if (m.key === 'grain')
      return m.patches ? this.life.cover(m.patches) : this.life.got(m.grain, m.from)
    if (m.key === 'whole') {
      this.high = m.high
      ;(this.inbox ||= []).unshift(() => {
        const t = (this.whole = g.createTexture())
        g.bindTexture(g.TEXTURE_2D_ARRAY, t)
        g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
        g.texStorage3D(g.TEXTURE_2D_ARRAY, 11, g.RGBA8, m.w, m.h, m.all.length)
        m.all.forEach((a, i) => g.texSubImage3D(g.TEXTURE_2D_ARRAY, 0, 0, 0, i, m.w, m.h, 1, g.RGBA, g.UNSIGNED_BYTE, a))
        for (const [k, v] of [[g.TEXTURE_WRAP_S, g.REPEAT], [g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE], [g.TEXTURE_MIN_FILTER, g.LINEAR_MIPMAP_LINEAR]])
          g.texParameteri(g.TEXTURE_2D_ARRAY, k, v)
        g.generateMipmap(g.TEXTURE_2D_ARRAY)
        this.dirty = true
      })
      return
    }
    if (t)
      for (const f of [
        () => { t.r = this.tex(g.RGBA, g.RGBA8, T, T, m.rel, false, 6, g.UNSIGNED_BYTE, H) }, () => {
          g.bindTexture(g.TEXTURE_2D, t.r)
          g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
          g.texSubImage2D(g.TEXTURE_2D, 0, 0, H, T, T - H, g.RGBA, g.UNSIGNED_BYTE, m.rel, T * H * 4)
          g.generateMipmap(g.TEXTURE_2D)
        }, () => { t.f = this.tex(g.RGBA, g.RGBA8, H, H, m.far) }, () => {
          t.h = this.tex(g.RG, g.RG8, T, T, m.hgt)
          t.state = 1
          this.dirty = true
        }
      ])
        this.later(f) // in four portions, one in a picture, or a weak card would stumble
  }
  /** The finer picture of the lights for a piece, where there is one; it is asked for on the way. */
  fine(z, x, y, t) {
    if (z < 4 || !this.lit || this.now.city < 0.01)
      return null
    let out = null
    for (const f of z > 4 ? [5, 4] : [4]) { // the coarser one too: it is needed on the way back
      const k = z - f, fx = x >> k, fy = y >> k
      if (!this.lit[f].has(fy * 2 ** (f + 1) + fx))
        continue
      const key = `l/${f}/${fx}/${fy}`
      let q = this.fines.get(key)
      if (!q) {
        const w = this.workers.reduce((a, b) => (b.busy < a.busy ? b : a))
        if (w.busy > 1)
          this.dirty = true
        else {
          w.busy++
          q = { key, z: f, x: fx, y: fy, state: 0 }
          this.fines.set(key, q)
          w.postMessage({ key, z: f, x: fx, y: fy, dir: this.dir, light: this.light })
        }
      }
      if (q) {
        q.used = this.last
        if (q.state === 1)
          out ||= q
        else if (!q.state && !out)
          this.late++
      }
    }
    return out
  }
  best(z, x, y) {
    for (let k = z; k >= 0; k--) {
      const t = this.tiles.get(`${k}/${x >> (z - k)}/${y >> (z - k)}`)
      if (t?.state === 1) {
        t.used = this.last
        return t
      }
    }
    return null
  }
  uv(t, z, x, y) {
    const k = 2 ** (z - t.z), c = CORE / T / k
    return [PAD / T + (x % k) * c, PAD / T + (y % k) * c, c, c]
  }
  /** Going back: until the coarser piece is here, the finer ones that are on the screen stay, or the map would blur for a moment. */
  stay(z, x, y) {
    if (z < 2 || z >= TOP)
      return false
    const key = `${z}/${x}/${y}`
    if (!this.over.has(key) || this.tiles.get(key)?.state === 1 || this.tiles.get(key)?.state === -1)
      return false
    this.need.push([z, x, y])
    return true
  }
  /** The pieces to draw: finer where the camera is near, none behind the edge or beside the screen. */
  pieces(c) {
    const out = []
    const hx = this.w / 2 / c.F
    const hy = this.h / 2 / c.F
    const nx = Math.hypot(1, hx)
    const ny = Math.hypot(1, hy)
    const eyeL = len(c.eye)
    const edge = Math.acos(1 / eyeL) + Math.acos(1 / (1 + 0.0015 * this.up))
    const most = (CORE * (this.light ? 0.8 : 1.25)) / Math.min(1.5, this.dpr)
    const go = (z, x, y) => {
      const d = 180 / 2 ** z
      const lat = 90 - (y + 0.5) * d
      const m = ball(-180 + (x + 0.5) * d, lat)
      const wide = Math.cos(Math.max(0, Math.abs(lat) - d / 2) * RAD)
      const a = Math.min(Math.PI / 2, 0.5 * d * RAD * Math.hypot(1, wide))
      const r = Math.sin(a) + 0.0015 * this.up
      if (z) {
        if (Math.acos(clamp(dot(m, c.eye) / eyeL, -1, 1)) > edge + a)
          return
        const q = add(m, Math.cos(a), c.eye, -1), w = dot(q, c.Z), u = Math.abs(dot(q, c.E)), v = Math.abs(dot(q, c.V))
        if (w < -r || (u - w * hx) / nx > r || (v - w * hy) / ny > r)
          return
      }
      const far = Math.max(c.D * 0.5, len(add(m, 1, c.eye, -1)) - a)
      const e = add(c.eye, 1, m, -1), flat = Math.sqrt(clamp(dot(e, m) / len(e) + Math.sin(a), 0.12, 1))
      if (z < 1 || (z < DEEP && (d * RAD * c.F * flat) / far > most) || this.stay(z, x, y)) // seen aslant, a piece needs less detail
      {
        for (let j = 0; j < 2; j++)
          for (let i = 0; i < 2; i++)
            go(z + 1, x * 2 + i, y * 2 + j)
      }
      else
        out.push({ z, x, y, near: len(add(m, 1, c.P, -1)) })
    }
    go(0, 0, 0)
    go(0, 1, 0)
    return out.sort((a, b) => a.near - b.near)
  }
  sweep() {
    const old = [...this.fines.values()].filter((t) => t.state === 1).sort((a, b) => a.used - b.used)
    for (const t of old.slice(0, Math.max(0, old.length - (this.light ? 12 : 28))))
      if (t.used < this.last - 500) {
        this.g.deleteTexture(t.l)
        this.fines.delete(t.key)
      }
    const all = [...this.tiles.values()].filter((t) => t.state === 1 && t.z > 1)
    const keep = this.light ? 12 : MAXT
    if (all.length <= keep)
      return
    const inUse = new Set()
    for (const s of this.shown.values()) {
      inUse.add(s.cur)
      inUse.add(s.prev)
    }
    all.sort((a, b) => a.used - b.used)
    for (const t of all.slice(0, all.length - keep)) {
      if (inUse.has(t) || t.used === this.last)
        continue
      for (const x of [t.r, t.f, t.h])
        this.g.deleteTexture(x)
      this.tiles.delete(t.key)
    }
  }
  // ---- hands
  input() {
    const c = this.pad, on = new Map()
    let pinch = 0, lastT = 0, far = 0
    const mid = (e) => {
      const b = this.cv.getBoundingClientRect()
      return [e.clientX - b.left - this.w / 2, this.my - (e.clientY - b.top)]
    }
    const both = () => {
      const [a, b] = [...on.values()]
      return mid({ clientX: (a[0] + b[0]) / 2, clientY: (a[1] + b[1]) / 2 })
    } // the place between two fingers stays between them
    c.addEventListener('pointerdown', (e) => {
      if (e.target === this.cv)
        c.setPointerCapture(e.pointerId)
      far = 0
      on.set(e.pointerId, [e.clientX, e.clientY])
      this.v = [0, 0]
      this.flight = null
      this.touched = performance.now()
      lastT = this.touched
      this.grab = this.under(...mid(e))
      this.two = on.size === 2
      this.pin = this.two ? this.under(...(this.at = both())) : null
      this.free = 1
      this.cv.classList.add('drag')
    })
    c.addEventListener('pointermove', (e) => {
      const p = on.get(e.pointerId)
      if (!p)
        return
      const n = performance.now(), dx = e.clientX - p[0], dy = e.clientY - p[1]
      if (!c.hasPointerCapture(e.pointerId)) {
        far += Math.hypot(dx, dy)
        if (far < 4)
          return
        c.setPointerCapture(e.pointerId)
      }
      on.set(e.pointerId, [e.clientX, e.clientY])
      this.touched = n
      if (on.size === 2) {
        const [a, b] = [...on.values()], d = Math.hypot(a[0] - b[0], a[1] - b[1])
        if (pinch)
          this.zoomTo(this.to.zoom * (d / pinch))
        pinch = d
      }
      const was = [this.lon, this.lat], m = on.size, q = m > 1 ? (this.at = both()) : mid(e), it = m > 1 ? 'pin' : 'grab'
      this.free = Math.min(this.free, this.grip(this[it]))
      this[it] = this.pull(this[it], ...q, dx / m, dy / m, this.free)
      const sx = this.lon - was[0], sy = this.lat - was[1]
      const dt = Math.max(4, n - lastT)
      lastT = n
      this.v = [this.v[0] * 0.5 + (sx / dt) * 0.5, this.v[1] * 0.5 + (sy / dt) * 0.5]
      this.dirty = true
    })
    const end = (e) => {
      on.delete(e.pointerId)
      pinch = 0
      this.two = false
      this.grab = null
      if (!on.size) {
        this.cv.classList.remove('drag')
        if (performance.now() - lastT > 70)
          this.v = [0, 0]
      }
      this.held = on.size > 0
    }
    c.addEventListener('pointerup', end)
    c.addEventListener('pointercancel', end)
    c.addEventListener('pointerdown', () => (this.held = true))
    c.addEventListener('wheel', (e) => {
      e.preventDefault()
      this.flight = null
      this.v = [0, 0]
      this.touched = performance.now()
      this.at = mid(e)
      this.pin = this.under(...this.at)
      this.zoomTo(this.to.zoom * Math.exp(-clamp(e.deltaY * (e.deltaMode ? 24 : 1), -240, 240) * 0.0016))
    }, { passive: false })
    this.cv.addEventListener('keydown', (e) => {
      const k = 14 / this.zoom, m = { ArrowLeft: [-k, 0], ArrowRight: [k, 0], ArrowUp: [0, k], ArrowDown: [0, -k] }[e.key]
      if (m)
        this.fly(this.lon + m[0], clamp(this.lat + m[1], -84, 84), this.to.zoom, 350)
      else if (e.key === '+' || e.key === '=')
        this.zoomTo(this.to.zoom * 1.4)
      else if (e.key === '-')
        this.zoomTo(this.to.zoom / 1.4)
      else
        return
      this.touched = performance.now()
      e.preventDefault()
    })
  }
  zoomTo(z) {
    this.to.zoom = clamp(z, FAR * 0.8, this.roads.limit(NEAR))
    this.dirty = true
  }
  fly(lon, lat, zoom, ms) {
    const d = Math.hypot(wrap(lon - this.lon) * Math.cos(lat * RAD), lat - this.lat), f = [this.lon, this.lat, this.zoom]
    this.v = [0, 0]
    this.pin = null
    this.touched = performance.now()
    this.flight = {
      t0: performance.now(), ms: ms ?? clamp(1100 + d * 11 + Math.abs(Math.log(zoom / this.zoom)) * 260, 1200, 3200), from: f, to: [this.lon + wrap(lon - this.lon), lat, zoom], hop: ms ? 0 : Math.min(1, d / 60)
    }
  }
  step(t, dt) {
    if (this.flight) {
      const f = this.flight, k = clamp((t - f.t0) / f.ms, 0, 1), e = k < 0.5 ? 8 * k ** 4 : 1 - (-2 * k + 2) ** 4 / 2
      const a = Math.log(f.from[2]), b = Math.log(f.to[2]), low = Math.min(a, b, Math.log(1.4)) // the way leads over a height that lets one see where it goes, and no higher
      this.lon = f.from[0] + (f.to[0] - f.from[0]) * e
      this.lat = f.from[1] + (f.to[1] - f.from[1]) * e
      this.zoom = Math.exp(Math.max(low, a + (b - a) * e - ((a + b) / 2 - low) * f.hop * Math.sin(Math.PI * e) * 0.75))
      this.to.zoom = f.to[2]
      if (k >= 1)
        this.flight = null
      this.dirty = true
    }
    else {
      if (Math.abs(this.to.zoom - this.zoom) > 1e-4 * this.zoom) {
        this.zoom *= Math.exp(Math.log(this.to.zoom / this.zoom) * (1 - Math.exp(-dt / 90)))
        if (this.pin && this.zoom > 0.95 && (this.two || !this.held)) {
          const w = this.grip(this.pin, true), a = this.lon, b = this.lat
          if (w > 0 && this.hold(this.pin, ...this.at)) {
            this.lon = a + (this.lon - a) * w
            this.lat = b + (this.lat - b) * w
          }
          if (w < 1)
            this.pin = this.under(...this.at)
        }
        this.dirty = true
      }
      if (!this.held && Math.abs(this.v[0]) + Math.abs(this.v[1]) > 1e-5) {
        this.lon += this.v[0] * dt
        this.lat = clamp(this.lat + this.v[1] * dt, -84, 84)
        const q = Math.exp(-dt / 320)
        this.v = [this.v[0] * q, this.v[1] * q]
        this.dirty = true
      }
      if (this.spin && !this.held && this.zoom < 1.6 && t - this.touched > 9000) {
        this.lon += dt * 0.0022 * (this.pace ?? 1) * clamp((t - this.touched - 9000) / 2500, 0, 1)
        this.dirty = true
      }
    }
    if (this.lift !== this.rise) {
      const d = this.lift - this.rise
      this.raise(Math.abs(d) < 0.4 || this.still ? this.lift : this.rise + d * (1 - Math.exp(-dt / 120)))
    }
    for (const k in this.look) {
      const d = this.look[k] - this.now[k]
      if (Math.abs(d) > 1e-3) {
        this.now[k] += d * (1 - Math.exp(-dt / 130))
        this.dirty = true
      }
      else
        this.now[k] = this.look[k]
    }
  }
  date() { return new Date(this.clock ?? Date.now()) }
  /** Where the Sun is overhead now, good to a fraction of a degree. */
  sun() {
    const n = this.date().getTime() / 864e5 - 10957.5
    const L = 280.46 + 0.9856474 * n
    const a = (357.528 + 0.9856003 * n) * RAD
    const q = (L + 1.915 * Math.sin(a) + 0.02 * Math.sin(2 * a)) * RAD
    const e = (23.439 - 4e-7 * n) * RAD
    const dec = Math.asin(Math.sin(e) * Math.sin(q)) / RAD, ra = Math.atan2(Math.cos(e) * Math.sin(q), Math.cos(q)) / RAD
    return ball(this.sunLon ?? wrap(ra - (280.46061837 + 360.98564736629 * n)), dec)
  }
  frame(t) {
    this.next = requestAnimationFrame((x) => this.frame(x))
    if (t < this.due - 1)
      return
    this.due = Math.max(this.due + 1000 / this.most, t) // never more than so many pictures a second, however fast the screen is
    const gap = t - this.last, dt = Math.min(60, gap), worked = this.drew === this.last
    this.frames.push(gap)
    if (this.frames.length > 240)
      this.frames.shift()
    this.last = t
    this.step(t, dt)
    let job
    for (let i = !this.stat?.drawn ? 6 : this.tier || gap > 12 ? 1 : 2; i > 0 && (job = this.inbox?.shift()); i--)
      job()
    if (worked && !job && gap < 400) {
      this.paced = (this.paced || 0) + gap
      if (this.paces.push(gap) >= 60 || (this.paces.length >= 8 && this.paced > 900))
        this.fit(t)
    } // only the gaps after a picture of the Earth count
    // When only the weather moves, sixty pictures a second are enough, thirty when load is to be saved
    if (!this.dirty && !this.still && this.now.weather + this.now.aurora + this.now.road + this.now.fire + this.now.iss > 0.01 && t - this.drew > (this.lazy ? 31 : 14.5))
      this.dirty = true
    if (this.dirty) {
      this.dirty = false
      this.watch(() => this.paint(t))
      this.drew = t
    }
    this.onFrame?.(t, this)
  }
  /**
  * Steps of quality for weak video cards: first what the eye hardly misses (a coarser net of triangles, a lighter aurora, no shadows of the clouds), then a little less sharp, step by step.
  * One step down when most pictures come late and it is the card that is slow, not the screen or a battery saver; one step up when the card has a third of its time to spare. The step is remembered for the next visit.
  */
  fit(t) {
    const n = this.paces.length
    const late = this.paces.filter((x) => x > 18.5).length > n / 2
    const mid = this.paces.sort((a, b) => a - b)[n >> 1]
    const ms = this.ms
    this.paces.length = this.paced = 0
    if (this.fixed)
      return
    if (late && this.level < STEPS.length - 1 && (ms === undefined || ms > 9)) {
      if (ms === undefined) {
        this.was ??= mid
        if (this.level > 1 && mid > this.was * 0.9) {
          this.fixed = true
          return this.rank(+this.light)
        }
      }
      this.calm = t
      if (t - (this.rose ?? -1e9) < 180000)
        this.rest *= 3
      const est = (i) => (ms ?? mid) / (this.level ? 1 : 1.5) * (STEPS[i][1] / this.scale) ** 2
      let to = this.level + 1
      while (to < STEPS.length - 1 && est(to) > 14)
        to++ // a very slow card goes down at once, not step by step
      this.rank(to)
    } // no clock on the card: two steps without any gain mean it is not the card
    else if (late)
      this.calm = t
    else if (this.level > +this.light && ms !== undefined && ms * (STEPS[this.level - 1][1] / this.scale) ** 2 * (this.level === 1 ? 1.7 : 1.1) < 8.5 && t - (this.calm || 0) > (ms * (STEPS[this.level - 1][1] / this.scale) ** 2 < 4.5 ? this.rest / 4 : this.rest)) {
      let to = this.level - 1 // with plenty of time to spare several steps at once
      while (to > 1 && ms * (STEPS[to - 1][1] / this.scale) ** 2 * 1.1 < 6)
        to--
      this.calm = this.rose = t
      this.rank(to)
    }
  }
  rank(n) {
    this.level = n
    ;[this.tier, this.scale] = STEPS[n]
    this.ms = undefined
    try {
      localStorage.setItem('mrsmith.globe.step', n)
    }
    catch { }
    this.size()
  }
  /** How long the card itself works on a picture, asked now and then. */
  watch(draw) {
    const g = this.g, x = this.clockX
    if (!x)
      return draw()
    if (this.asked) {
      if (g.getQueryParameter(this.asked, g.QUERY_RESULT_AVAILABLE)) {
        const v = g.getQueryParameter(this.asked, g.QUERY_RESULT) / 1e6
        if (!g.getParameter(x.GPU_DISJOINT_EXT) && v > 0)
          this.ms = this.ms === undefined ? v : this.ms * 0.7 + v * 0.3
        g.deleteQuery(this.asked)
        this.asked = null
      }
      return draw()
    }
    this.asked = g.createQuery()
    g.beginQuery(x.TIME_ELAPSED_EXT, this.asked)
    draw()
    g.endQuery(x.TIME_ELAPSED_EXT)
  }
  /** The picture, with smooth edges where the card can afford them: drawn on a sheet with four samples to a point and then laid on the canvas. */
  paint(t) {
    const g = this.g, w = this.cv.width, h = this.cv.height
    if ((this.tier && !(this.light && this.level === 1)) || this.plain || !w || !h) { // a phone smooths edges almost for nothing
      this.fb = null
      g.bindFramebuffer(g.FRAMEBUFFER, null)
      return this.draw(t)
    }
    const s = (this.fine4 ||= { w: 0 }), fresh = !s.fb
    if (s.w !== w || s.h !== h) {
      if (s.fb) {
        g.deleteFramebuffer(s.fb)
        s.b.forEach((b) => g.deleteRenderbuffer(b))
      }
      s.w = w
      s.h = h
      s.fb = g.createFramebuffer()
      g.bindFramebuffer(g.FRAMEBUFFER, s.fb)
      s.b = [[g.RGBA8, g.COLOR_ATTACHMENT0], [g.DEPTH_COMPONENT24, g.DEPTH_ATTACHMENT]].map(([f, a]) => {
        const b = g.createRenderbuffer()
        g.bindRenderbuffer(g.RENDERBUFFER, b)
        g.renderbufferStorageMultisample(g.RENDERBUFFER, 4, f, w, h)
        g.framebufferRenderbuffer(g.FRAMEBUFFER, a, g.RENDERBUFFER, b)
        return b
      })
      if (s.one)
        g.deleteFramebuffer(s.one)
      s.one = g.createFramebuffer()
      const b = g.createRenderbuffer()
      s.b.push(b)
      g.bindFramebuffer(g.FRAMEBUFFER, s.one)
      g.bindRenderbuffer(g.RENDERBUFFER, b)
      g.renderbufferStorage(g.RENDERBUFFER, g.RGBA8, w, h)
      g.framebufferRenderbuffer(g.FRAMEBUFFER, g.COLOR_ATTACHMENT0, g.RENDERBUFFER, b)
    }
    this.fb = s.fb
    g.bindFramebuffer(g.FRAMEBUFFER, s.fb)
    this.draw(t)
    if (fresh)
      while (g.getError())
        ;
    const copy = (a, b) => {
      g.bindFramebuffer(g.READ_FRAMEBUFFER, a)
      g.bindFramebuffer(g.DRAW_FRAMEBUFFER, b)
      g.blitFramebuffer(0, 0, w, h, 0, 0, w, h, g.COLOR_BUFFER_BIT, g.NEAREST)
    }
    copy(s.fb, s.one)
    copy(s.one, null) /* four samples can only be joined on a sheet of the very same kind, and the canvas has no transparency */
    if (fresh && g.getError()) {
      this.plain = true
      this.dirty = true
    } // a card that cannot: without smooth edges
    g.bindFramebuffer(g.READ_FRAMEBUFFER, s.fb)
    g.invalidateFramebuffer(g.READ_FRAMEBUFFER, [g.COLOR_ATTACHMENT0, g.DEPTH_ATTACHMENT])
    g.bindFramebuffer(g.FRAMEBUFFER, null)
  }
  draw(t) {
    if (!this.ok(this.bg) || !this.ok(this.p)) {
      this.dirty = true
      return
    }
    if (!this.full)
      this.full = this.land()
    else if (this.p !== this.full && this.ok(this.full)) {
      this.g.deleteProgram(this.p)
      this.p = this.full
    }
    else if (this.p !== this.full && !this.full.bad)
      this.dirty = true // or a map that stands still would not ask again
    else if (this.p === this.full && this.full.weak !== this.tier) { // the quality has changed: the other program comes when it is ready
      if (this.other?.weak !== this.tier) {
        this.g.deleteProgram(this.other)
        this.other = this.land()
      }
      if (this.ok(this.other)) {
        this.g.deleteProgram(this.p)
        this.p = this.full = this.other
        this.other = null
      }
      else if (this.other.bad)
        this.full.weak = this.tier
      this.dirty = true
    }
    const g = this.g
    const c = (this.eye = this.cam(this.lon, this.lat, this.zoom))
    const sun = this.sun()
    const l = add(add(c.E, -0.62, c.N, 0.56), 1, c.P, 0.50)
    const L = l.map((x) => x / len(l))
    const near = clamp(Math.log(this.zoom) / Math.log(26), -0.07, 1) // never less than from the farthest place: the air would fill the whole sky
    const w = this.weather
    const dt = this.still ? 0 : Math.min(0.1, (t - (this.drew ?? t)) / 1000)
    w.live(dt, sun)
    this.fire.live(c, dt)
    this.rare.live(dt, sun)
    this.late = 0
    g.viewport(0, 0, this.cv.width, this.H)
    g.disable(g.DEPTH_TEST)
    g.disable(g.BLEND)
    g.clear(g.DEPTH_BUFFER_BIT)
    const lookOut2 = (u) => {
      lookOut(u)
      g.uniform4f(u.uK, c.F / (this.w / 2), c.F / (this.h / 2), c.D * 0.25, c.D + 2.6)
    }
    const lookOut = (u) => {
      g.uniform3fv(u.uEye, c.eye)
      g.uniform3fv(u.uR, c.E)
      g.uniform3fv(u.uV, c.V)
      g.uniform3fv(u.uD, c.Z)
      g.uniform3fv(u.uBack, this.back)
      const n = this.now
      const full = Math.max(0, n.ground * 2 - 1), to = (a, b) => a + (b - a) * full // the whole Earth in colour, not the land alone
      g.uniform4f(u.uHue, n.hueAir, to(n.hueSea, 1), to(n.huePlankton, 0.85), to(n.hueRest, 1))
    }
    const air = () => {
      g.useProgram(this.bg)
      g.bindVertexArray(this.quad)
      const u = this.bg.u
      lookOut(u)
      g.uniform2f(u.uC, this.cv.width / 2, this.H / 2)
      g.uniform1f(u.uF, c.F * this.dpr)
      g.uniform1f(u.uThin, 1 + near * 3)
      g.uniform3fv(u.uSun, sun)
      g.uniform1f(u.uGlow, this.now.glow)
      this.space.moon(u, c, sun)
      g.drawArrays(g.TRIANGLES, 0, 3)
    }
    this.roads.step(dt, NEAR)
    this.want(0, 0, 0)
    this.want(0, 1, 0)
    this.need = []
    const list = this.pieces(c)
    for (const q of list)
      this.want(1, q.x >> (q.z - 1), q.y >> (q.z - 1))
    for (const q of list)
      if (q.z > 1) {
        const k = Math.max(0, q.z - TOP)
        this.want(q.z - k, q.x >> k, q.y >> k)
      }
    for (const q of this.need)
      this.want(...q)
    for (const q of list)
      if (q.z >= TOP) {
        const k = q.z - TOP + 1, a = [TOP - 1, q.x >> k, q.y >> k]
        if (!this.want(...a) && !this.tiles.has(a.join('/')))
          this.dirty = true
      } // the coarser pieces round the view, for the way back
    this.stat = {
      z: list.reduce((a, q) => Math.max(a, q.z), 0), drawn: 0, waiting: 1, tiles: this.tiles.size, mb: Math.round([...this.tiles.values()].filter((q) => q.state === 1).length * 17.1 + [...this.fines.values()].filter((q) => q.state === 1).length * 2.4 + 156), pieces: list.length
    }
    if (!this.whole) {
      air()
      this.dirty = true
      return
    }
    const net = this.grids[this.tier ? 1 : 0]
    const keep = new Set(), jobs = [] // the pieces of ground in sight
    let drawn = 0, waiting = this.need.length
    for (const { z, x, y } of list) {
      const key = `${z}/${x}/${y}`, b = this.best(z, x, y)
      if (!b) {
        waiting++
        continue
      }
      if (b.z < Math.min(z, TOP))
        waiting++
      keep.add(key)
      const f = this.fine(z, x, y)
      let s = this.shown.get(key)
      if (!s) { // new on the screen. In place of a coarser piece it grows out of what was there; in place of finer ones, or from beside the screen, it is sharp at once
        let was = null
        if (!this.over.has(key))
          for (let i = 1; i < z && !was; i++)
            was = this.shown.get(`${z - i}/${x >> i}/${y >> i}`)
        const grow = was && was.cur.z < b.z, glow = was && was.f !== f
        this.shown.set(key, (s = { cur: b, prev: grow ? was.cur : b, t0: grow ? t : -1e9, f, fp: glow ? was.f : null, ft: glow ? t : -1e9 }))
      }
      else {
        if (s.cur !== b) {
          if (b.z > s.cur.z) {
            s.prev = s.cur
            s.t0 = t
          }
          else {
            s.prev = b
            s.t0 = -1e9
          }
          s.cur = b
        }
        if (s.f !== f) {
          s.fp = s.f
          s.f = f
          s.ft = t
        }
      }
      const k = clamp((t - s.t0) / 320, 0, 1), d = 180 / 2 ** z
      if (k < 1)
        this.dirty = true
      else
        s.prev = s.cur
      jobs.push({ key, s, t, f, z, x, y, box: [(-180 + x * d) * RAD, (90 - y * d) * RAD, d * RAD, -d * RAD], a: this.uv(s.cur, z, x, y), b: this.uv(s.prev, z, x, y), mix: ease(k), hA: s.cur.h, hB: s.prev.h })
    }
    this.sheet.draw(lookOut2, sun, c, dt, jobs, net)
    g.enable(g.DEPTH_TEST)
    g.useProgram(this.p)
    g.bindVertexArray(net.v)
    let u = this.p.u
    g.uniform1f(u.uGrid, net.k)
    lookOut(u)
    const n = this.now, up = this.up
    g.uniform4f(u.uK, c.F / (this.w / 2), c.F / (this.h / 2), c.D * 0.25, c.D + 2.6)
    g.uniform3fv(u.uL, L)
    g.uniform3fv(u.uSun, sun)
    g.uniform1f(u.uUp, up)
    this.fire.calm(u)
    g.uniform1f(u.uEx, n.relief * (16 - 7 * near))
    g.uniform1f(u.uExM, n.relief * 62 * (1 - near) ** 1.7)
    g.uniform1f(u.uGlow, n.glow)
    w.ground(u, sun, this.tier ? 0 : w.show)
    this.sea.bind(u, dt)
    this.heat.bind(u, dt, t)
    this.life.bind(u, dt)
    this.sheet.bind(u)
    g.uniform1f(u.uCity, n.city)
    g.uniform1f(u.uAO, Math.min(1, n.relief * 1.9))
    g.uniform1f(u.uZoom, this.zoom)
    g.uniform1f(u.uDist, c.D)
    ;['rA', 'fA', 'hA', 'rB', 'fB', 'hB', 'mA'].forEach((k, i) => g.uniform1i(u[k], i))
    const bind = (i, x) => {
      g.activeTexture(g.TEXTURE0 + i)
      g.bindTexture(g.TEXTURE_2D, x)
    }
    g.activeTexture(g.TEXTURE6)
    g.bindTexture(g.TEXTURE_2D_ARRAY, this.whole)
    g.uniform1i(u.lA, 9)
    bind(9, w.blank)
    g.uniform1i(u.lB, 13)
    bind(13, w.blank)
    for (const { s, f, z, x, y, box: at, a, b, mix } of jobs) {
      g.uniform4fv(u.uBox, at)
      g.uniform4fv(u.uA, a)
      g.uniform4fv(u.uB, b)
      g.uniform1f(u.uMix, mix)
      const fk = clamp((t - s.ft) / 350, 0, 1)
      const fp = fk < 1 && s.fp?.state === 1 && this.fines.has(s.fp.key) ? s.fp : null
      const box = (q) => {
        const c = CORE / T / 2 ** (z - q.z), k = 2 ** (z - q.z)
        return [PAD / T + (x % k) * c, PAD / T + (y % k) * c, c, c]
      }
      if (fk < 1)
        this.dirty = true
      g.uniform1f(u.uFm, f ? ease(fk) : 0)
      if (f) {
        g.uniform4fv(u.uF, box(f))
        bind(9, f.l)
      }
      g.uniform1f(u.uGm, fp ? 1 : 0)
      if (fp) {
        fp.used = this.last
        g.uniform4fv(u.uG, box(fp))
        bind(13, fp.l)
      }
      bind(0, s.cur.r)
      bind(1, s.cur.f)
      bind(2, s.cur.h)
      bind(3, s.prev.r)
      bind(4, s.prev.f)
      bind(5, s.prev.h)
      g.drawElements(g.TRIANGLES, net.n, g.UNSIGNED_SHORT, 0)
      drawn++
    }
    g.activeTexture(g.TEXTURE0)
    this.over.clear()
    for (const k of this.shown.keys())
      if (!keep.has(k))
        this.shown.delete(k)
      else {
        let [z, x, y] = k.split('/').map(Number)
        while (z > 1)
          this.over.add(`${--z}/${(x >>= 1)}/${(y >>= 1)}`)
      }
    this.sweep()
    waiting += this.late
    if (waiting)
      this.dirty = true
    g.depthMask(false)
    air()
    g.depthMask(true) // the air behind the globe, only where the ground has left room for it
    if (!this.hot)
      this.heatUp()
    if (drawn) {
      this.borders.draw(lookOut2, c, dt)
      this.fire.ground(lookOut2, L, sun, c)
      this.roads.draw(lookOut2, sun, c, dt)
      w.draw(lookOut2, L, sun)
      this.fire.air(lookOut2, L, sun, c)
      this.rare.draw(lookOut2)
      this.space.draw(lookOut2, sun, c, dt)
      this.aurora.draw(lookOut, sun, c, dt)
    }
    Object.assign(this.stat, { drawn, waiting })
  }
  /** The first use of a program costs a card two or three pictures. So each one is used once behind the curtain, one in a picture: roads, lightning, volcanoes and meteors then appear without a stumble. */
  heatUp() {
    const g = this.g
    const w = this.weather
    const r = this.rare
    const f = this.fire
    const strip = (n, many) => () => (many ? g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, n, many) : g.drawArrays(g.TRIANGLE_STRIP, 0, n))
    const net = (n) => () => g.drawElements(g.TRIANGLES, n, g.UNSIGNED_SHORT, 0)
    this.cold ||= [
      [this.roads.p, this.roads.dummy(), strip(4, 1), g.ONE, g.MAX], [w.pb, w.quad, strip(4), g.ONE], [r.ps, r.quad, strip(4), g.ONE], [r.pf, r.way, strip(98), g.ONE], [f.pc, f.cone, net(f.n), g.ONE_MINUS_SRC_ALPHA], [f.ps, f.quad, strip(4, 64), g.ONE_MINUS_SRC_ALPHA], [f.pe, f.quad, strip(4), g.ONE], [f.pf, f.drops, () => g.drawArrays(g.POINTS, 0, 420), g.ONE],
      ...this.sheet.cold(),
    ]
    this.dirty = true
    const i = this.cold.findIndex((q) => q[0].bad || this.ok(q[0]))
    if (!this.cold.length) {
      this.hot = true
      return
    }
    if (i < 0)
      return
    const [p, v, draw, to, how = g.FUNC_ADD] = this.cold.splice(i, 1)[0]
    if (p.bad)
      return
    g.useProgram(p)
    g.bindVertexArray(v)
    g.enable(g.DEPTH_TEST)
    g.depthMask(false)
    g.enable(g.BLEND)
    g.blendEquation(how)
    g.blendFunc(g.ONE, to)
    draw()
    g.blendEquation(g.FUNC_ADD)
    g.disable(g.BLEND)
    g.depthMask(true)
    g.bindVertexArray(null)
  }
  /** Height of the ground as it is drawn, in radii. */
  ground(lon, lat) {
    if (!this.high)
      return 0
    const x = Math.floor((((lon + 180) % 360) + 360) % 360 * 10)
    const y = clamp(Math.floor((90 - lat) * 10), 0, 1799)
    const v = this.high[y * 3600 + x] / 255
    return (v * v * 9000 * this.up) / 6371000
  }
  /** Where a place is on the screen, and how far it is from the edge of what is seen (0 to 1); null behind the globe. */
  spot(lon, lat, up = 0) {
    const c = this.eye
    const d = ball(lon, lat)
    const k = 1 + up + (up ? 0 : this.ground(lon, lat))
    const p = [d[0] * k, d[1] * k, d[2] * k]
    const q = add(p, 1, c.eye, -1)
    const w = dot(q, c.Z)
    if (w < 1e-4)
      return null
    const m = clamp(-dot(c.eye, q) / dot(q, q), 0, 1), a = add(c.eye, 1, q, m)
    if (m < 1 && dot(a, a) < 0.9995)
      return null
    const l = len(c.eye)
    return [this.w / 2 + (c.F * dot(q, c.E)) / w, this.my - (c.F * dot(q, c.V)) / w, clamp((dot(d, c.eye) / l - 1 / l) / (1 - 1 / l), 0, 1)]
  }
}
