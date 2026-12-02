/* Independent reader for testing R161 offset, packet, and audio boundaries. */
require("./codec.js");
const assert = require("node:assert/strict");
const fs = require("node:fs");
(async () => {
  const source=new Uint8ClampedArray(160*100*4);
  for(let i=0;i<16000;i++){
    source[4*i]=i%160*255/159;source[4*i+1]=Math.floor(i/160)*255/99;
    source[4*i+2]=128;source[4*i+3]=255;
  }
  const samples=Uint8Array.from({length:2024},(_,i)=>(i*17)&255);
  const flat=new Uint8ClampedArray(160*100*4);
  for(let i=0;i<flat.length;i+=4) flat[i+3]=255;
  const original=Reel16.create({fps:4,durationMs:253,dither:"ordered"});
  assert.equal(original.frameCount,2);
  original.addFrame(flat);original.addFrame(source);
  assert.throws(()=>original.finish(samples.subarray(1)));
  const b=Buffer.from(await original.finish(samples).arrayBuffer());
  assert.equal(b.subarray(0,4).toString(),"R161");assert.equal(b.readUInt16LE(4),160);
  assert.equal(b.readUInt16LE(6),100);assert.equal(b.readUInt16LE(8),4);
  assert.equal(b.readUInt16LE(10),512);assert.equal(b.readUInt32LE(12),2);
  assert.equal(b.readUInt32LE(16),253);assert.equal(b.readUInt32LE(20),16384);
  assert.throws(()=>original.finish(samples));assert.throws(()=>original.addFrame(flat));
  let current=b.readUInt32LE(24);
  for(let frame=0;frame<2;frame++){
    const next=b.readUInt32LE(28+4*frame);
    assert.equal(current%512,0);assert.ok(next>current && next-current<=16384);
    const end=current+2+b.readUInt16LE(current), out=[];
    let p=current+2;
    assert.ok(end<=next);
    while(p<end){
      const k=b.readUInt16LE(p);p+=2;
      if(k&32768){const value=b[p++];for(let i=0;i<(k&32767);i++)out.push(value);}
      else for(let i=0;i<k;i++)out.push(b[p++]);
    }
    assert.equal(p,end);assert.equal(out.length,8000);
    assert.equal(b.subarray(end,next).some(Boolean),false);
    if(frame===0) assert.equal(out.some(Boolean),false);
    else assert.ok(new Set(out).size>20);
    current=next;
  }
  assert.equal(current,b.length-samples.length);
  assert.deepEqual(b.subarray(current),Buffer.from(samples));
  const silent=Reel16.create({fps:4,durationMs:250,dither:"diffuse"});silent.addFrame(flat);
  const s=Buffer.from(await silent.finish(null).arrayBuffer());
  assert.ok(s.subarray(s.readUInt32LE(28)).every(x=>x===128));
  assert.notDeepEqual(Reel16.paintPreview(source,"ordered"),Reel16.paintPreview(source,"nearest"));
  assert.notDeepEqual(Reel16.paintPreview(source,"diffuse"),Reel16.paintPreview(source,"nearest"));
  assert.throws(()=>Reel16.create({fps:99,durationMs:100}));
  if(process.argv[2])fs.writeFileSync(process.argv[2],b,{flag:"wx"});
  console.log("R161 checks passed: independent video decode, exact audio boundary, silence, dither, rejection.");
})().catch(e=>{console.error(e);process.exitCode=1;});
