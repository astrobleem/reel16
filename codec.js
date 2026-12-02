/* Reel16 R161 encoder. SPDX-License-Identifier: GPL-3.0-or-later */
(function (host) {
  "use strict";
  const width = 160, height = 100, stride = width / 2;
  const palette = [
    [0,0,0],[0,0,170],[0,170,0],[0,170,170],[170,0,0],[170,0,170],
    [170,85,0],[170,170,170],[85,85,85],[85,85,255],[85,255,85],[85,255,255],
    [255,85,85],[255,85,255],[255,255,85],[255,255,255]
  ];
  const bayer = [0,8,2,10,12,4,14,6,3,11,1,9,15,7,13,5];
  const exact = new Map(palette.map(([r,g,b],i) => [r*65536+g*256+b,i]));
  const rgbKey = (r,g,b) => ((r>>3)*1024+(g>>3)*32+(b>>3));
  const aligned = n => Math.ceil(n/512)*512;
  let ordered;

  function sceneColor(r,g,b) {
    const linear = x => (x/=255) <= .04045 ? x/12.92 : ((x+.055)/1.055)**2.4;
    r=linear(r); g=linear(g); b=linear(b);
    const l=Math.cbrt(.41222147*r+.53633254*g+.05144599*b);
    const m=Math.cbrt(.21190350*r+.68069955*g+.10739696*b);
    const s=Math.cbrt(.08830246*r+.28171884*g+.62997870*b);
    return [1.35*(.21045426*l+.79361779*m-.00407205*s),
      1.9779985*l-2.4285922*m+.4505937*s, .02590404*l+.78277177*m-.80867577*s];
  }
  const dist = (a,b) => (a[0]-b[0])**2+(a[1]-b[1])**2+(a[2]-b[2])**2;
  function makeOrdered() {
    const pairs = [], converted = palette.map(p=>sceneColor(...p));
    palette.forEach((c,i)=>pairs.push([converted[i],0,i,i,0]));
    for (let i=0;i<16;i++) for (let j=i+1;j<16;j++) {
      const gap=dist(converted[i],converted[j]);
      for (let mix=2;mix<16;mix+=2) {
        const f=mix/16;
        pairs.push([sceneColor(...palette[i].map((x,k)=>x*(1-f)+palette[j][k]*f)),
          .054*gap*f*(1-f),i,j,mix]);
      }
    }
    const out = new Uint8Array(32768*3);
    for (let r=0;r<256;r+=8) for (let g=0;g<256;g+=8) for (let b=0;b<256;b+=8) {
      const q=sceneColor(r+4,g+4,b+4);
      let best=Infinity, found;
      for (let i=0;i<pairs.length;i++) {
        const p=pairs[i], d=dist(q,p[0])+p[1];
        if (d<best) {best=d; found=p;}
      }
      out.set(found.slice(2),rgbKey(r,g,b)*3);
    }
    return out;
  }
  function nearest(r,g,b) {
    let score=Infinity, hit=0;
    for(let i=0;i<16;i++) {
      const [a,c,d]=palette[i];
      const e=2*(r-a)**2+4*(g-c)**2+(b-d)**2;
      if(e<score){score=e;hit=i;if(!e) break;}
    }
    return hit;
  }
  function quantize(src,mode="ordered") {
    if (!src || src.length!==width*height*4) throw new TypeError("Expected a 160×100 RGBA frame");
    if (!["ordered","diffuse","nearest"].includes(mode)) throw new TypeError("Unknown dither mode");
    const idx=new Uint8Array(width*height);
    if(mode==="ordered" && !ordered) ordered=makeOrdered();
    if(mode!=="diffuse"){
      for(let y=0,c=0;y<height;y++) for(let x=0;x<width;x++,c++){
        const r=src[c*4],g=src[c*4+1],b=src[c*4+2];
        const hit=exact.get(r*65536+g*256+b);
        if(hit!==undefined){idx[c]=hit;continue;}
        if(mode==="nearest") idx[c]=nearest(r,g,b);
        else{
          const off=rgbKey(r,g,b)*3;
          idx[c]=ordered[off+(bayer[(y&3)*4+(x&3)]<ordered[off+2]?1:0)];
        }
      }
    } else {
      let row=new Float32Array((width+2)*3), below=new Float32Array((width+2)*3);
      const clamp=x=>Math.max(0,Math.min(255,x));
      for(let y=0;y<height;y++){
        const dir=(y&1)?-1:1;
        for(let j=0,x=dir>0?0:width-1;j<width;j++,x+=dir) {
          const c=y*width+x, at=(x+1)*3;
          const vals=[0,1,2].map(k=>clamp(src[c*4+k]+row[at+k]));
          const hit=nearest(...vals);
          idx[c]=hit;
          for(let k=0;k<3;k++){
            const err=(vals[k]-palette[hit][k])/16,i=at+k;
            row[i+3*dir]+=err*7;
            below[i-3*dir]+=err*3;
            below[i]+=err*5;
            below[i+3*dir]+=err;
          }
        }
        [row,below]=[below,row];below.fill(0);
      }
    }
    return idx;
  }

  function paintPreview(rgba,mode="ordered") {
    const idx=quantize(rgba,mode), out=new Uint8ClampedArray(rgba.length);
    for(let i=0,j=0;i<idx.length;i++,j+=4) {
      const p=palette[idx[i]];
      out[j]=p[0];out[j+1]=p[1];out[j+2]=p[2];out[j+3]=255;
    }
    return out;
  }

  function positionPacket(idx) {
    const raw = new Uint8Array(stride*height), cmd = new Uint8Array(raw.length+2);
    for(let i=0;i<raw.length;i++) raw[i]=(idx[i*2]<<4)|idx[i*2+1];
    let runAt=0, pos=0, lit=0;
    const word=n=>{cmd[pos++]=n&255;cmd[pos++]=n>>8;};
    const literal=(a,b)=>{word(b-a);cmd.set(raw.subarray(a,b),pos);pos+=b-a;};
    let fallback=false;
    while(runAt<raw.length) {
      let end=runAt+1; while(end<raw.length && raw[end]===raw[runAt]) end++;
      if(end-runAt>=4) {
        if (pos+(runAt>lit?runAt-lit+2:0)+3>cmd.length){fallback=true;break;}
        if(runAt>lit) literal(lit,runAt);
        word(32768|(end-runAt));cmd[pos++]=raw[runAt];lit=end;
      }
      runAt=end;
    }
    if(!fallback && lit<raw.length){
      if(pos+raw.length-lit+2>cmd.length) fallback=true;
      else literal(lit,raw.length);
    }
    if(fallback) {pos=0;literal(0,raw.length);}
    const sect=new Uint8Array(aligned(2+pos));
    const view=new DataView(sect.buffer);view.setUint16(0,pos,true);
    sect.set(cmd.subarray(0,pos),2);
    return sect;
  }
  function create({fps,durationMs,dither="ordered"}) {
    if(![2,4,8,16].includes(fps) || !Number.isInteger(durationMs) || durationMs<1 || durationMs>600000)
      throw new RangeError("Choose 2, 4, 8 or 16 fps and a duration up to 10 minutes");
    if(!["ordered","diffuse","nearest"].includes(dither)) throw new TypeError("Unknown dither mode");
    const frames=Math.ceil(fps*durationMs/1000), packets=[], head=aligned(24+4*(frames+1));
    let closed=false, length=head;
    return Object.freeze({
      frameCount:frames, addFrame(rgba) {
        if(closed || packets.length>=frames) throw new Error("Movie cannot accept another frame");
        const p=positionPacket(quantize(rgba,dither));packets.push(p);length+=p.length;
      },
      finish(pcm) {
        if(closed || packets.length!==frames) throw new Error("Movie has the wrong number of frames");
        if (pcm!=null && (!(pcm instanceof Uint8Array) || pcm.length!==durationMs*8))
          throw new TypeError("Audio must be exact-length 8 kHz unsigned 8-bit mono PCM");
        if(pcm==null) {pcm=new Uint8Array(durationMs*8);pcm.fill(128);}
        const h=new Uint8Array(head), d=new DataView(h.buffer);
        h.set([82,49,54,49]); // R161
        d.setUint16(4,width,true);d.setUint16(6,height,true);
        d.setUint16(8,fps,true);d.setUint16(10,head,true);
        d.setUint32(12,frames,true);d.setUint32(16,durationMs,true);d.setUint32(20,16384,true);
        let at=head;
        for(let i=0;i<frames;i++){d.setUint32(24+4*i,at,true);at+=packets[i].length;}
        d.setUint32(24+4*frames,at,true);
        if(at!==length) throw new Error("Movie index is inconsistent");
        closed=true;
        return new Blob([h,...packets,pcm],{type:"application/octet-stream"});
      }
    });
  }
  host.Reel16=Object.freeze({width,height,create,paintPreview});
})(globalThis);
