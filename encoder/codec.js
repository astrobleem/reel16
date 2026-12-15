/* Reel16 R161 and opt-in Tandy R16Z encoder. SPDX-License-Identifier: GPL-3.0-or-later */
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

  // The Tandy player decodes one independent raw LZ4 block at a time.
  // No frame header or dictionary. Limit chain visits to bound encoder work.
  function makeCompressor() {
    const heads=new Int16Array(8192), links=new Int16Array(8000);
    const result=new Uint8Array(8192);
    return function compress(src) {
      heads.fill(-1);
      const limit=src.length-5, last=src.length-12;
      let pos=0, lit=0, out=0;
      function extend(n) {
        while(n>=255) { result[out++]=255; n-=255; }
        result[out++]=n;
      }
      function emit(end,offset,match) {
        const n=end-lit;
        result[out++]=(Math.min(n,15)<<4)|Math.min(match,15);
        if(n>=15) extend(n-15);
        result.set(src.subarray(lit,end),out); out+=n;
        if(!offset) return;
        result[out++]=offset&255; result[out++]=offset>>8;
        if(match>=15) extend(match-15);
      }
      function insert(i) {
        const key=src[i]|(src[i+1]<<8)|(src[i+2]<<16)|(src[i+3]<<24);
        const hash=Math.imul(key,0x9e3779b1)>>>19;
        links[i]=heads[hash]; heads[hash]=i;
      }
      function find(i) {
        let best=3, distance=0, budget=32;
        for(let ref=links[i];ref>=0 && budget--;ref=links[ref]){
          if(src[ref+best]!==src[i+best]) continue;
          let n=0;
          while(i+n<limit && src[i+n]===src[ref+n]) n++;
          if(n>best) {
            best=n; distance=i-ref;
            if(i+n===limit) break;
          }
        }
        return [best,distance];
      }
      for(let i=0;i<=last;i++) insert(i);
      while(pos<=last) {
        const [length,offset]=find(pos);
        if(!offset || (pos<last && length<32 && find(pos+1)[0]>length+1)) {
          pos++; continue;
        }
        emit(pos,offset,length-4);
        lit=pos+=length;
      }
      emit(src.length,0,0);
      return result.subarray(0,out);
    };
  }

  // Store complete byte spans, optionally bridging unchanged pixels.
  // A larger delta can cost fewer sectors after compression. Keep raw
  // packets if LZ4 would not save a sector with one spare byte.
  function tandyPacket(raw,prev,compress,frame) {
    let best=null, bestRaw=Infinity, bestBody=Infinity;
    function consider(data) {
      const packed=compress(data);
      const usePacked=aligned(packed.length+5)<aligned(data.length+2);
      const body=usePacked ? packed : data;
      const n=aligned(body.length+(usePacked?5:2));
      if(best && (n>best.length || (n===best.length && (data.length>bestRaw ||
         (data.length===bestRaw && body.length>=bestBody))))) return;
      best=new Uint8Array(n);
      const view=new DataView(best.buffer);
      view.setUint16(0,data.length|(usePacked?32768:0),true);
      if(usePacked) view.setUint16(2,body.length,true);
      best.set(body,usePacked?4:2);
      bestRaw=data.length; bestBody=body.length;
    }
    if(frame%8===0) consider(raw);
    else {
      const spans=[];
      for(let i=0;i<raw.length;i++){
        if(raw[i]===prev[i]) continue;
        const end=spans.length-1;
        if(end>=0 && i-spans[end]<=4) spans[end]=i+1;
        else spans.push(i,i+1);
      }
      const delta=new Uint8Array(raw.length), view=new DataView(delta.buffer);
      let nextGap=0;
      for(const gap of [4,5,6,7,8,9,10,12,14,16,20,24,32,48,64,96,128,256,512,8000]){
        if(gap<nextGap) continue;
        nextGap=Infinity;
        let at=0;
        for(let i=0;i<spans.length;){
          const start=spans[i++];
          let stop=spans[i++];
          while(i<spans.length && spans[i]-stop<=gap) {
            stop=spans[i+1]; i+=2;
          }
          if(i<spans.length) nextGap=Math.min(nextGap,spans[i]-stop);
          if(at+4+stop-start>delta.length) {at=Infinity;break;}
          view.setUint16(at,start,true);
          view.setUint16(at+2,stop-start,true);
          delta.set(raw.subarray(start,stop),at+4);
          at+=4+stop-start;
        }
        if(at>delta.length) break; // merging gaps >4 never shortens a raw delta
        consider(delta.subarray(0,at));
        if(best.length===512) break;
      }
    }
    if(!best) throw new RangeError("Frame "+(frame+1)+" exceeds the Tandy delta limit. Choose Standard (R161); no pixels were dropped.");
    return best;
  }

  function packPixels(idx) {
    const raw=new Uint8Array(stride*height);
    for(let i=0;i<raw.length;i++) raw[i]=(idx[i*2]<<4)|idx[i*2+1];
    return raw;
  }
  function positionPacket(raw) {
    const cmd=new Uint8Array(raw.length+2);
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
  function create({fps,durationMs,dither="ordered",target="R161"}) {
    if(target!=="R161" && target!=="R16Z") throw new RangeError("Unsupported Reel16 output target");
    const tandy=target==="R16Z";
    if(tandy && fps!==2) throw new RangeError("Tandy R16Z requires 2 fps");
    if(![2,4,8,16].includes(fps) || !Number.isInteger(durationMs) || durationMs<1 || durationMs>600000)
      throw new RangeError("Choose 2, 4, 8 or 16 fps and a duration up to 10 minutes");
    if(!["ordered","diffuse","nearest"].includes(dither)) throw new TypeError("Unknown dither mode");
    const frames=Math.ceil(fps*durationMs/1000), packets=[], head=aligned(24+4*(frames+1));
    const compress=tandy ? makeCompressor() : null;
    const movieMs=tandy ? frames*500 : durationMs;
    let closed=false, length=head, previous=null;
    return Object.freeze({
      ...(tandy ? {reference() {
        if(!closed) throw new Error("Finish the movie before saving the reference");
        return new Blob([previous],{type:"application/octet-stream"});
      }} : {}),
      frameCount:frames, addFrame(rgba) {
        if(closed || packets.length>=frames) throw new Error("Movie cannot accept another frame");
        if(tandy && !(rgba instanceof Uint8Array || rgba instanceof Uint8ClampedArray))
          throw new TypeError("Expected an RGBA byte array");
        const raw=packPixels(quantize(rgba,dither));
        const p=tandy ? tandyPacket(raw,previous,compress,packets.length) : positionPacket(raw);
        if(tandy) previous=raw;
        packets.push(p); length+=p.length;
      },
      finish(pcm) {
        if(closed || packets.length!==frames) throw new Error("Movie has the wrong number of frames");
        if (pcm!=null && (!(pcm instanceof Uint8Array) || pcm.length!==durationMs*8))
          throw new TypeError("Audio must be exact-length 8 kHz unsigned 8-bit mono PCM");
        if(pcm==null || movieMs!==durationMs) {
          const tail=new Uint8Array(movieMs*8); tail.fill(128);
          if(pcm!=null) tail.set(pcm);
          pcm=tail;
        }
        const h=new Uint8Array(head), d=new DataView(h.buffer);
        h.set([82,49,54,tandy?90:49]); // R16Z or R161
        d.setUint16(4,width,true);d.setUint16(6,height,true);
        d.setUint16(8,fps,true);d.setUint16(10,head,true);
        d.setUint32(12,frames,true);d.setUint32(16,movieMs,true);d.setUint32(20,16384,true);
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
