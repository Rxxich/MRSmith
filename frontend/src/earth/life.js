// What the ground is covered with: three kinds of wood, savanna, bushes, three of sand, stone, steppe, tundra, snow, ice, fields; the waves and the films of the sea. The wind goes over them.
// Nothing takes the place of anything on the way down: the large forms are seen from space and stay where they are, smaller ones of the same kind come out on top of them. And nothing ends in a line: one kind grows through the other.
// Where they are is true (m_2, m_3.avif: woods and fields from the land cover of ESA WorldCover, the same that is seen close up, the rest read from NASA's picture and the heights); what they look like comes from real pictures of such places (grain.js). The colour of the place is there too, but the Earth is graphite unless it is asked for.
import { SIDE, KINDS, PATCHES, ROW, ROWS, TOWN, TOWNS } from './grain.js'
const GROUND = Array.from({ length: KINDS }, (_, i) => i).filter((i) => !TOWNS.includes(i))
export const LIFE = `
uniform sampler2DArray uGr; uniform sampler2D uCe; uniform vec4 uLife; uniform float uPal, uHome;   // how much of it there is, the time, 1 on a weak card, 1 when the patterns are there; how much colour the ground has
struct Mat{vec3 g;float b,a;};   // a pattern at a place: its slope, how much light it takes (a half on the average), its height
int gN; vec3 gU[3], gV[3], gX, gY, gE, gS; vec2 gP[3], gO[3], gT; float gW[3];   // the patches a place belongs to (the nearest is the first): which way the pattern grows there, the place in it, a step aside, how much; to the eye; a shift along the ground, a shift of the pattern
// A random surface: its slope and its height
vec4 nd(vec3 x){
  vec3 i=floor(x),w=x-i,u=w*w*w*(w*(w*6.-15.)+10.),du=30.*w*w*(w*(w-2.)+1.);
  vec2 X=fract(vec2(i.x,i.x+1.)*.1031),Y=fract(vec2(i.y,i.y+1.)*.1031),Z=fract(vec2(i.z,i.z+1.)*.1031); vec4 A=2.*X.xyxy*Z.xxyy+31.32*(X.xyxy+Z.xxyy), S1=X.xyxy+Y.xxyy; vec2 B=Y*(Y+31.32); vec4 D0=A.xyxy+B.xxyy, D1=A.zwzw+B.xxyy, H0=fract((S1+2.*D0)*(Z.x+D0)), H1=fract((S1+2.*D1)*(Z.y+D1)); float a=H0.x,b=H0.y,c=H0.z,d=H0.w,e=H1.x,f=H1.y,g=H1.z,h=H1.w;
  float k1=b-a,k2=c-a,k3=e-a,k4=a-b-c+d,k5=a-c-e+g,k6=a-b-e+f,k7=-a+b+c-d+e-f-g+h;
  return vec4(du*vec3(k1+k4*u.y+k6*u.z+k7*u.y*u.z,k2+k5*u.z+k4*u.x+k7*u.z*u.x,k3+k6*u.x+k5*u.y+k7*u.x*u.y),a+k1*u.x+k2*u.y+k3*u.z+k4*u.x*u.y+k5*u.y*u.z+k6*u.z*u.x+k7*u.x*u.y*u.z);
}
void lie(vec3 n, vec4 c, float i, out vec3 U, out vec3 V, out vec2 P, out vec2 O){
  vec3 C=c.xyz,e=normalize(vec3(-C.y,C.x,1e-5)),u=cos(c.w)*e+sin(c.w)*cross(C,e),v=cross(u,C); float q=dot(n,C); P=vec2(dot(n,u),dot(n,v))/q; U=(u-C*P.x)/q; V=(v-C*P.y)/q; O=fract(i*vec2(.7549,.5698));
}
// Which patches a place belongs to. Their borders bend, and along them two or three patches are laid over one another
void unfold(vec3 n){
  vec3 m=normalize(n+nd(n*8.7+3.).xyz*.018+nd(n*33.).xyz*.0045); ivec2 at=ivec2(fract(atan(m.y,m.x)/6.2831853+.5)*256.,min(acos(clamp(m.z,-1.,1.))*40.743665,127.)); vec4 id=texelFetch(uCe,at,0), a=texelFetch(uCe,ivec2(int(id.x+.5),128),0), b=texelFetch(uCe,ivec2(int(id.y+.5),128),0), c=texelFetch(uCe,ivec2(int(id.z+.5),128),0), e=texelFetch(uCe,ivec2(int(id.w+.5),128),0), d=vec4(distance(m,a.xyz),distance(m,b.xyz),distance(m,c.xyz),distance(m,e.xyz)), t;
  // The nearest comes first. No array is asked for by a number that is not known beforehand: a weak card takes ten times as long for that
  if(d.y<d.x){t=a;a=b;b=t;d.xy=d.yx;id.xy=id.yx;} if(d.w<d.z){t=c;c=e;e=t;d.zw=d.wz;id.zw=id.wz;} if(d.z<d.x){t=a;a=c;c=t;d.xz=d.zx;id.xz=id.zx;} if(d.w<d.y){t=b;b=e;e=t;d.yw=d.wy;id.yw=id.wy;} if(d.z<d.y){t=b;b=c;c=t;d.yz=d.zy;id.yz=id.zy;}
  gS=vec3(0.); gT=vec2(0.); gW[0]=1.; gW[1]=1.-(d.y-d.x)*30.;
#ifdef WEAK
  gW[1]=min(gW[1],(d.z-d.y)*60.); gN=gW[1]>0.?2:1; lie(n,a,id.x,gU[0],gV[0],gP[0],gO[0]); if(gN>1)lie(n,b,id.y,gU[1],gV[1],gP[1],gO[1]);   // where the third comes level with the second, neither is seen
#else
  gW[2]=1.-(d.z-d.x)*30.; gN=gW[2]>0.?3:gW[1]>0.?2:1;
  lie(n,a,id.x,gU[0],gV[0],gP[0],gO[0]); if(gN>1){lie(n,b,id.y,gU[1],gV[1],gP[1],gO[1]); if(gN>2)lie(n,c,id.z,gU[2],gV[2],gP[2],gO[2]);}
#endif
}
// Pattern k, laid z times round. The size of a point of the screen is given by hand, or it would be wrong along the joints
vec4 tx(int i, float k, float z){vec3 U=gU[i],V=gV[i];return textureGrad(uGr,vec3((gP[i]+vec2(dot(U,gS),dot(V,gS)))*z+gO[i]+gT,k),vec2(dot(U,gX),dot(V,gX))*z,vec2(dot(U,gY),dot(V,gY))*z);}
// Pattern k, T kilometres wide. Where patches meet, what stands higher is seen. A weak card (WEAK) lays two at the most.
// Every call of this is copied into the program as a whole, and the card's driver builds it for seconds: so few calls as can be, the kind is chosen before them, and no loops over arrays
Mat lay(float k, float T){
#ifdef WEAK
  float z=6371./T; vec4 a=tx(0,k,z),b=vec4(0.); vec2 r=vec2(gW[0]+a.w*.6,-9.); if(gN>1){b=tx(1,k,z); r.y=gW[1]+b.w*.6;}
  r=max(r-max(r.x,r.y)+.24,0.); r/=r.x+r.y; vec2 p=(a.xy*2.-1.)*r.x,q=(b.xy*2.-1.)*r.y;
  return Mat(gU[0]*p.x+gV[0]*p.y+gU[1]*q.x+gV[1]*q.y,dot(vec2(a.z,b.z),r),dot(vec2(a.w,b.w),r));
#else
  float z=6371./T; vec4 a=tx(0,k,z),b=vec4(0.),c=vec4(0.); vec3 r=vec3(gW[0]+a.w*.6,-9.,-9.);
  if(gN>1){b=tx(1,k,z); r.y=gW[1]+b.w*.6; if(gN>2){c=tx(2,k,z); r.z=gW[2]+c.w*.6;}}
  r=max(r-max(r.x,max(r.y,r.z))+.24,0.); r/=r.x+r.y+r.z; vec2 p=(a.xy*2.-1.)*r.x,q=(b.xy*2.-1.)*r.y,w=(c.xy*2.-1.)*r.z;
  return Mat(gU[0]*p.x+gV[0]*p.y+gU[1]*q.x+gV[1]*q.y+gU[2]*w.x+gV[2]*w.y,dot(vec3(a.z,b.z,c.z),r),dot(vec3(a.w,b.w,c.w),r));
#endif
}
#ifdef FULL
// Built-up ground. Every town has its own look, its own turn and its own shift: no city is the copy of another one
float whose(ivec2 i){i=ivec2((i.x+1440)%1440,clamp(i.y,0,719)); int k=i.y*1440+i.x; vec4 t=texelFetch(uCe,ivec2((k>>2)&255,${ROW[2]}+(k>>10)),0); k&=3; return k<2?(k<1?t.x:t.y):(k<3?t.z:t.w);}
Mat quarters(vec3 n, float id, out vec4 look){
  int i=int(id+.5); vec4 c=texelFetch(uCe,ivec2(i&255,${ROW[0]}+(i>>8)),0); float k=floor(abs(c.w)*.125), a=abs(c.w)-k*8.; look=texelFetch(uCe,ivec2(int(k),${ROW[1]}),0); look.a*=.93+.14*fract(id*.618);
  vec3 C=c.xyz,e=normalize(vec3(-C.y,C.x,1e-5)),u=cos(a)*e+sin(a)*cross(C,e),v=cross(u,C)*sign(c.w); float q=dot(n,C); const float z=${(6371 / TOWN).toFixed(4)}; vec2 P=vec2(dot(n,u),dot(n,v))/q; vec3 U=(u-C*P.x)/q,V=(v-C*P.y)/q;
  vec4 t=textureGrad(uGr,vec3(P*z,k<.5?${TOWNS[0]}.:${TOWNS[1] - 1}.+k),vec2(dot(U,gX),dot(V,gX))*z,vec2(dot(U,gY),dot(V,gY))*z); vec2 p=(t.xy*2.-1.)*uHome; return Mat(U*p.x+V*p.y,mix(.5,t.z,uHome),mix(.5,t.w,uHome));
}
#endif
Mat mixed(Mat a, Mat b, float w){return Mat(mix(a.g,b.g,w),mix(a.b,b.b,w),mix(a.a,b.a,w));}
// One kind gives way to another: w from 0 to 1, along a border where what stands out of the one grows through the other
Mat over(Mat a, Mat b, float w){return mixed(a,b,smoothstep(.28,.72,w*1.56-.28+(b.a-a.a)*.5));}
#ifdef FULL
// The town a place belongs to, and the next one where the two come close: the border between them bends and one grows through the other
Mat city(vec3 n, out vec4 look){
  vec3 m=normalize(n+(nd(n*330.).xyz+nd(n*1100.).xyz*.3)*.0009); vec2 q=vec2(fract(atan(m.y,m.x)/6.2831853+.5)*1440.,acos(clamp(m.z,-1.,1.))*229.1831)-.5; ivec2 i=ivec2(floor(q)); vec2 f=q-vec2(i), g=step(.5,f);
  float a=whose(i+ivec2(g)); Mat t=quarters(n,a,look);
#ifndef WEAK
  vec3 w=vec3((g.x>.5?1.-f.x:f.x)*(g.y>.5?f.y:1.-f.y),(g.x>.5?f.x:1.-f.x)*(g.y>.5?1.-f.y:f.y),0.); w.z=(g.x>.5?1.-f.x:f.x)*(g.y>.5?1.-f.y:f.y);
  float b=whose(i+ivec2(1.-g.x,g.y)), c=whose(i+ivec2(g.x,1.-g.y)), d=whose(i+ivec2(1.-g)); w*=step(.5,abs(vec3(b,c,d)-a)); float o=w.x+w.y+w.z;
  if(o>.02){float h=w.x>=max(w.y,w.z)?b:w.y>=w.z?c:d; vec4 l; t=over(t,quarters(n,h,l),o); look=mix(look,l,smoothstep(.2,.8,o));}
#endif
  return t;
}
#endif
Mat pass(float i, float I, float j, float J, float w){if(w>.99){i=j;I=J;w=0.;} Mat a=lay(i,I); if(w>=.01)a=over(a,lay(j,J),w); return a;}
// Of two other kinds, whichever is wanted here: both begin from kind i
Mat either(float i, float I, float j, float J, float w, float k, float K, float v){if(w<=.01){j=k;J=K;w=v;} return pass(i,I,j,J,w);}
// The colour of the ground, if it is wanted: the true one of the place (m_3.avif, from NASA's picture), muted to go with graphite. m: share of red, of blue, snow, light around
vec3 soil(vec4 m, float tone, float ice){
  vec3 p=vec3(m.r*2.,1.,m.g*1.25); p.g=(1.-.30*p.r-.11*p.b)/.59; p=mix(mix(vec3(1.),p,uPal)*mix(vec3(.90,.98,1.24),vec3(1.),smoothstep(.08,.34,tone)),vec3(.90,.98,1.13),ice);
  return mix(mix(vec3(1.),vec3(.95,1.,1.07),ice),p/max(dot(p,vec3(.30,.59,.11)),.2)*mix(vec3(1.),vec3(1.05,1.02,.86),smoothstep(.5,1.,uPal)),min(1.,uPal*2.));
}
// How much of a pattern can be seen: its smallest thing is s kilometres
float seen(float s, float pk){return smoothstep(.95,.45,pk/s);}
// cap: snow on the mountains; c: woods, fields, sand, grass; m: red, blue, snow, light; tone: how light the ground is from above, high: how high, pk: kilometres in a point of the screen. Gives the slope; skin: the colour, shade: how much light it takes.
// Both are 1 on the average, so that the ground does not change when the patterns come out
vec3 life(vec3 n, vec4 c, vec4 m, float tone, float ice, float high, float town, float pk, float cap, float rug, float hedge, vec3 L, out vec3 skin, out float shade, out float veg, out float wall){
  vec3 g=vec3(0.); float t=uLife.y, lat=abs(n.z); skin=vec3(1.); shade=1.; veg=0.; wall=0.;
  vec4 r1=nd(n*6.3), r2=nd(n*23.+5.), r3=nd(n*58.+9.); float rg=r1.w-.5, fr=r2.w-.5, hl=(r3.w-.5)*.8+fr*.3;   // countries, spots seen from space, hills
  float red=smoothstep(.580,.655,m.r+hl*.012)*(1.-ice), wood=c.r*(1.-.97*town), crop=c.g*(1.-wood)*(1.-.97*town)*smoothstep(.62,.50,m.a)*(1.-ice), sand=max(c.b,.9*red)*(1.-ice)*(1.-wood)*(1.-crop), snow=ice*(1.-wood), bare=max(0.,1.-crop-max(sand,snow));
  float dry=smoothstep(.22,.56,tone)*(1.-.35*c.a)+hl*.42; float afar=smoothstep(1.5,7.,pk); shade=(1.+(fr*.50+hl*.34)*(1.-.75*ice)*(1.-.72*afar))*(1.+afar*(.13+.06*c.b-.42*smoothstep(.05,.9,c.r))*(1.-ice));   // from space no made-up spots: there the woods are darker than the open land, as they are close up
  if(pk<9.)g=(nd(n*210.).xyz*smoothstep(9.,5.,pk)*.055+(pk<4.?nd(n*470.).xyz*smoothstep(4.,2.,pk)*.060:vec3(0.)))*(1.-.8*ice);
  wood*=1.-cap; snow=max(snow,cap*(1.-crop)); bare*=1.-cap;
  float gust=.25; if(pk<4.){float a=nd(n*47.+vec3(t*.10,-t*.05,t*.03)).w; if(uLife.z<.5)a=a*.6+.4*nd(n*128.+vec3(t*.42,-t*.25,t*.10)).w; gust=mix(.25,smoothstep(.44,.72,a),smoothstep(4.,1.8,pk));}
  // Bare ground: steppe, savanna or tundra; where it is drier bushes, and at last stone with dry river beds
  float k=smoothstep(.02,.5,bare); if(k>.01){
    float rock=smoothstep(.48,.74,dry), tu=smoothstep(.885,.935,lat+rg*.05)*step(0.,n.z), sv=smoothstep(.45,.35,lat+rg*.10), s1=seen(8.,pk), s2=seen(60.,pk);
    if(s2>.01){Mat q=pass(tu>.5?10.:9.,1300.,8.,2100.,rock); float e=s2*mix(.45,1.,max(rock,tu)); g+=q.g*.42*k*e; shade*=mix(1.,2.*q.b,.55*k*e);}
    if(s1>.01){bool all=rock>=.99; Mat q=either(all?8.:9.,all?330.:250.,10.,210.,all?0.:tu,3.,220.,all?0.:sv); if(!all){float w=smoothstep(.16,.40,dry)*(1.-.7*tu); if(w>.01)q=over(q,lay(4.,210.),w*.94); if(rock>.01)q=over(q,lay(8.,330.),rock);}
      g+=q.g*mix(.62,.80,rock)*k*s1; shade*=mix(1.,2.*q.b,.92*k*s1)*(1.+(gust-.25)*.45*k*(1.-rock)*(1.-.5*tu));}
  }
  if(crop>.01){   // fields: plots of quiet tones, of one kind everywhere
    float s=seen(6.,pk), e=smoothstep(.06,.55,crop)*s; if(e>.01){Mat f=lay(13.,98.); g+=f.g*.24*e; shade*=mix(1.,clamp(1.+(f.b-.5)*1.75,.5,1.6),e)*(1.+(gust-.25)*.28*e); skin=mix(skin,mix(vec3(.90,1.04,.90),vec3(1.07,.98,.91),smoothstep(.30,.70,f.b)),e);}
  }
  if(sand>.01){   // heaps and chains; long ridges in the red deserts and the Namib; rings round salt pans in Arabia and where there is little sand
    float e=smoothstep(.06,.55,sand), w=max(smoothstep(.620,.675,m.r+rg*.03),smoothstep(.994,.998,dot(n,vec3(.879,.235,-.415)))), few=max(smoothstep(.64,.40,sand+hl*.3),smoothstep(.980,.992,dot(n,vec3(.604,.720,.342))))*(1.-w), s1=seen(34.,pk), s2=seen(7.,pk);
    if(s1>.01){Mat d=pass(7.,1150.,6.,980.,w); float q=e*s1*(1.-.70*s2); g+=d.g*.70*q; shade*=mix(1.,2.*max(d.b,.37+.06*hl),.80*q);}
    if(s2>.01){Mat d=either(5.,400.,6.,420.,w,7.,470.,few); g*=1.-.6*e*s2; g+=d.g*1.9*e*s2; shade=mix(shade,1.+(shade-1.)*.45,e*s2)*mix(1.,clamp(1.+(d.b-.5)*3.0,.25,2.2),.90*e*s2)*(1.+(gust-.25)*.30*e); skin=mix(skin,mix(vec3(.90,.99,1.12),vec3(1.07,1.,.88),smoothstep(.35,.70,d.b)),e*s2);}
  }
  if(snow>.01){   // smooth from space, with soft wide drifts; close up low ridges packed by the wind, by the sea and lower down the ice flows and cracks
    float e=smoothstep(.05,.60,snow)*(1.-.85*max(rug,cap*(1.-ice)*.8)), s=seen(5.,pk), s1=seen(40.,pk), w=smoothstep(.47,.33,high+hl*.16)*smoothstep(.78,.88,lat)*(1.-cap*(1.-ice));
    if(s1>.01){Mat v=pass(11.,2100.,12.,1150.,w); shade*=mix(1.,2.*v.b,.34*e*s1); g+=v.g*.12*e*s1;}
    if(s>.01){Mat d=pass(11.,330.,12.,290.,w); g+=d.g*mix(.26,.55,w)*e*s; shade*=mix(1.,2.*d.b,mix(.42,.62,w)*e*s)*(1.+(gust-.25)*.16*e); skin=mix(skin,mix(vec3(.84,.96,1.20),vec3(1.03,1.,.97),smoothstep(.36,.64,d.b)),e*s);}
  }
  float cr=max(rug,cap*.55)*(1.-.85*wood)*(1.-crop)*(1.-sand); if(cr>.02){   // mountains: ribs of rock and gullies between them, finer than the heights are known
    float s=seen(4.5,pk), s1=seen(18.,pk); if(s1>.01){Mat q=lay(18.,560.); g+=q.g*.85*cr*s1; shade*=mix(1.,2.*q.b,.50*cr*s1); if(s>.01){Mat a=lay(18.,150.); g+=a.g*1.9*cr*s; shade*=mix(1.,2.*a.b,.70*cr*s); q.b=mix(q.b,a.b*.75+q.b*.25,s);} wall=smoothstep(.52,.33,q.b)*cr*s1;}
  }
  if(wood>.01){   // leaves; firs in the north and high up; jungle by the equator
    float s=seen(2.6,pk), fir=smoothstep(.68,.84,lat+rg*.16+hl*.10+.30*smoothstep(.30,.42,high)*smoothstep(.28,.42,lat)), wet=smoothstep(.37,.26,lat+rg*.10); veg=smoothstep(.12,.55,wood)*(1.-s); shade*=mix(1.,.84+.32*(r3.w*.6+.2),veg);
    if(s>.01){
      // The wood has depth: the look goes down between the crowns until it meets one, and from there towards the lamp, whether another stands in the way
      float I=fir>.5?1.:wet>.5?2.:0., T=I>1.5?132.:118., near=smoothstep(.9,.32,pk)*(1.-uLife.z), dark=0., low=0.;
#ifndef WEAK
      if(near>.01){
        float H=(I>1.5?.044:.040)*T/6371.*.56*near, z=6371./T, lod=max(0.,log2(pk*1024./T))+2.1, up=max(dot(gE,n),.38), d=0., was=1., h=1.; vec3 v=(gE-n*dot(gE,n))/up*H, l=(L-n*dot(L,n))/max(dot(L,n),.34)*H; vec3 U=gU[0],V=gV[0]; vec2 p0=gP[0]*z+gO[0], pv=vec2(dot(U,v),dot(V,v))*z, pl=vec2(dot(U,l),dot(V,l))*z;
        for(int j=0;j<max(11,int(uLife.z));j++){h=textureLod(uGr,vec3(p0-pv*d,I),lod).w; float e=h-(1.-d); if(e>=0.){d-=.1*e/max(e-was,1e-3);break;} was=e; d+=.1;}
        d=clamp(d,0.,1.); low=d*near; gS=-v*d; for(int j=1;j<max(5,int(uLife.z));j++){float q=float(j)*.11; dark=max(dark,textureLod(uGr,vec3(p0-pv*d+pl*q,I),lod+.5).w-(1.-d)-q);} dark=smoothstep(.02,.26,dark)*near;
      }
#endif
      Mat a=either(0.,118.,2.,132.,wet,1.,118.,fir); gS=vec3(0.);
      float d=clamp(wood*1.35-.10+hl*.25,0.,1.), e=mix(.05,.22,smoothstep(.35,1.7,pk)), v=smoothstep(-e,e,a.a-(1.-d)*.86+.04)*smoothstep(.0,.16,d)*s;
      g=mix(g,a.g*1.1+r3.xyz*.05,v); shade=mix(shade,2.*a.b*(1.-.58*dark)*(1.-.30*low)*(1.+hl*.5)*(.88+.48*gust*min(1.4,2.*a.b)),v); skin=mix(skin,mix(vec3(.90,1.03,.98),vec3(1.09,.98,.90),smoothstep(.3,.7,a.b+hl*.3)),v); veg=max(veg,v);}
  }
  if(hedge>.02){   // small trees and bushes: rows along the roads, the edge of a wood, the willows of a river
    float s=seen(.85,pk); if(s>.01){Mat a=lay(0.,36.); float e=mix(.07,.24,smoothstep(.15,.7,pk)), v=smoothstep(-e,e,a.a-(1.-hedge)*.80+.02)*s; g=mix(g,a.g*1.0,v); shade=mix(shade,2.*a.b*(.92+.34*gust),v); skin=mix(skin,vec3(.95,1.02,.95),v); veg=max(veg,v);}
  }
  skin=mix(vec3(1.),skin,min(1.,uPal*2.)); return g;
}
// The counts of the loops hang on a uniform on purpose: a loop of a known length is written out in full and builds longer.
// foam: white tops of the waves. The sea: where the wind blows it is rough, elsewhere smooth, both hundreds of kilometres wide and nowhere the same; close up two sizes of waves, here and there films where currents meet. Gives the slope; streak: how much lighter or darker the water is
vec3 swell(vec3 n, float pk, float much, out float streak, out float foam){
  float t=uLife.y; vec4 a=nd(n*7.+vec3(t*.0016,0.,-t*.0011)), b=nd(n*26.+a.xyz*.5+vec3(0.,t*.004,0.)), c=nd(n*vec3(61.,61.,110.)+b.xyz*.6); float wind=smoothstep(.30,.72,a.w*.50+b.w*.32+c.w*.18), calm=smoothstep(.52,.74,nd(n*15.+40.).w)*(1.-.75*wind); foam=0.; streak=(wind-.5)*.15; vec3 g=vec3(0.); if(much<.01)return g;
  if(calm>.01){gT=vec2(t*.00010,0.); Mat f=lay(17.,760.); gT=vec2(0.); streak+=(f.b-.5)*.42*calm;}
  for(int j=0;j<max(2,int(uLife.z));j++){float T=j==0?260.:96., s=seen(j==0?2.2:.85,pk)*(.25+.95*wind); if(s>.01){float v=t*(j==0?.0010:.0030); gT=vec2(v*.45,v); Mat q=lay(16.,T);
#ifndef WEAK
    if(uLife.z<.5){gT=vec2(-v*.35,v*.8)+.41; Mat w=lay(16.,T*.79); q=mixed(q,w,.5);}
#endif
    g+=q.g*s*(j==0?.7:1.); streak+=(q.b-.5)*s*.55; if(j==1)foam=pow(smoothstep(.69,1.05,q.a*.80+nd(n*900.).w*.30),1.5)*s*.5*wind*smoothstep(.75,.35,pk);}}
  gT=vec2(0.); return g*much;
}
`
export class Life {
  constructor(globe) {
    this.o = globe
    const g = (this.g = globe.g)
    this.k = this.t = this.h = 0
    this.none = this.sheets(1, new Uint8Array(4 * (KINDS)).fill(128))
    this.cover(new Float32Array(PATCHES[0] * ROWS * 4).fill(1))
  }
  sheets(n, a) {
    const g = this.g, t = g.createTexture()
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D_ARRAY, t)
    g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
    g.texStorage3D(g.TEXTURE_2D_ARRAY, Math.log2(n) + 1, g.RGBA8, n, n, KINDS)
    if (a)
      g.texSubImage3D(g.TEXTURE_2D_ARRAY, 0, 0, 0, 0, n, n, KINDS, g.RGBA, g.UNSIGNED_BYTE, a)
    for (const [k, v] of [[g.TEXTURE_MIN_FILTER, g.LINEAR_MIPMAP_LINEAR], [g.TEXTURE_MAG_FILTER, g.LINEAR], [g.TEXTURE_WRAP_S, g.REPEAT], [g.TEXTURE_WRAP_T, g.REPEAT]])
      g.texParameteri(g.TEXTURE_2D_ARRAY, k, v)
    if (this.o.an)
      g.texParameterf(g.TEXTURE_2D_ARRAY, this.o.an.TEXTURE_MAX_ANISOTROPY_EXT, Math.min(4, this.o.maxA))
    return t
  }
  /** Which patches a place belongs to. */
  cover(a) {
    const g = this.g, t = g.createTexture()
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D, t)
    g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
    g.texImage2D(g.TEXTURE_2D, 0, g.RGBA32F, PATCHES[0], ROWS, 0, g.RGBA, g.FLOAT, a)
    for (const k of [g.TEXTURE_MIN_FILTER, g.TEXTURE_MAG_FILTER])
      g.texParameteri(g.TEXTURE_2D, k, g.NEAREST)
    if (this.cells)
      g.deleteTexture(this.cells)
    this.cells = t
    this.covered = a[0] !== 1 || a[1] !== 1
  }
  /** One of the patterns is ready: one goes to the card at a time. They are seen once all are there; the cities come by themselves, later. */
  got(a, k) {
    const g = this.g, N = this.o.light ? SIDE / 2 : SIDE
    if (!this.have && !this.built)
      this.o.later(() => { this.next = this.sheets(N) })
    if (TOWNS.includes(k))
      this.built = (this.built || 0) + 1
    else
      this.have = (this.have || 0) + 1
    this.o.later(() => {
      g.activeTexture(g.TEXTURE0)
      g.bindTexture(g.TEXTURE_2D_ARRAY, this.next)
      g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
      g.texSubImage3D(g.TEXTURE_2D_ARRAY, 0, 0, 0, k, N, N, 1, g.RGBA, g.UNSIGNED_BYTE, a)
    })
    const all = this.have === GROUND.length, homes = this.built === TOWNS.length
    if (all && (homes || !this.built))
      this.o.later(() => {
        g.activeTexture(g.TEXTURE0)
        g.bindTexture(g.TEXTURE_2D_ARRAY, this.next)
        g.generateMipmap(g.TEXTURE_2D_ARRAY)
        this.map = this.next
        this.homes = homes
        this.o.dirty = true
      })
  }
  bind(u, dt) {
    const g = this.g, o = this.o
    this.t += dt
    if (!this.asked && (o.zoom > 1.5 || this.t > 1.5)) { // not at the very opening, when every hand is busy with the pictures
      this.asked = true
      for (const w of [1, 2]) { // each answers once for every pattern, the first also tells of the patches
        const list = GROUND.filter((_, i) => i % 2 === w - 1)
        o.workers[w].busy += list.length + (w === 1 ? 1 : 0)
        o.workers[w].postMessage({ key: 'grain', dir: o.dir, list, light: o.light })
      }
    }
    if (this.map && !this.towns && o.zoom > 2) { // from farther away no city is large enough
      this.towns = true
      for (const w of [1, 2]) {
        const list = TOWNS.filter((_, i) => i % 2 === w - 1)
        o.workers[w].busy += list.length
        o.workers[w].postMessage({ key: 'grain', dir: o.dir, list, light: o.light })
      }
    }
    if (this.homes && this.h < 1) {
      this.h = Math.min(1, this.h + dt * 1.6 + (o.still ? 1 : 0))
      o.dirty = true
    }
    if (this.map && this.covered && this.k < 1 && o.p === o.full) {
      this.k = Math.min(1, this.k + dt * 1.6 + (o.still ? 1 : 0))
      o.dirty = true
    }
    const near = Math.min(1, Math.max(0, Math.log(o.zoom / 2.6) / Math.log(3.2)))
    g.activeTexture(g.TEXTURE7)
    g.bindTexture(g.TEXTURE_2D_ARRAY, this.map || this.none)
    if (o.an && this.map && this.weak !== o.tier) { // a weak card looks at a leaning place once, not four times
      this.weak = o.tier
      g.texParameterf(g.TEXTURE_2D_ARRAY, o.an.TEXTURE_MAX_ANISOTROPY_EXT, o.tier ? 1 : Math.min(4, o.maxA))
    }
    g.uniform1i(u.uGr, 7)
    g.activeTexture(g.TEXTURE0 + 15)
    g.bindTexture(g.TEXTURE_2D, this.cells)
    g.uniform1i(u.uCe, 15)
    g.uniform4f(u.uLife, this.k * near * near * (3 - 2 * near) * o.now.life, this.t, o.tier ? 1 : 0, this.k * o.now.life) // close up, the time, a weak card, all
    g.uniform1f(u.uPal, o.now.ground)
    g.uniform1f(u.uHome, this.h * this.h * (3 - 2 * this.h))
  }
}
