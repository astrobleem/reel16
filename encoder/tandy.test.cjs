/* Local tests for the opt-in browser encoder. No import service needed. */
const assert=require("node:assert/strict");
const fs=require("node:fs");
const vm=require("node:vm");
const cp=require("node:child_process");
require("./codec.js");
const create=Reel16.create;
const options={fps:2,durationMs:923,target:"R16Z"};
const blank=new Uint8ClampedArray(64000), white=new Uint8ClampedArray(64000).fill(255);
const rgba=new Uint8ClampedArray(64000);
for(let at=0;at<rgba.length;at++) rgba[at]=(at*131+Math.floor(at/256))&255;
const read=async blob=>Buffer.from(await blob.arrayBuffer());
async function contract(){
  const pcm=Buffer.alloc(923*8,73);
  const job=create(options);
  assert.equal(job.frameCount,2);
  job.addFrame(blank);
  assert.throws(()=>job.addFrame(new Float32Array(64000)),/RGBA byte/);
  assert.throws(()=>job.addFrame(new Blob([blank])),/RGBA byte/);
  assert.throws(()=>job.addFrame(blank.subarray(4)),/RGBA frame/);
  assert.throws(()=>job.addFrame(white),/Frame 2.*delta limit/);
  assert.throws(()=>job.reference(),/Finish/);
  assert.throws(()=>job.finish(pcm),/wrong number/);
  job.addFrame(blank);
  assert.throws(()=>job.finish(pcm.subarray(8)),/exact-length/);
  assert.throws(()=>job.finish(new Float32Array(pcm.length)),/exact-length/);
  const completed=job.finish(pcm);
  const movie=await read(completed);
  assert.equal(movie.toString("ascii",0,4),"R16Z");
  assert.equal(movie.readUInt32LE(16),1000);
  assert.deepEqual(movie.subarray(-8000,-616),pcm);
  assert.ok(movie.subarray(-616).every(x=>x===128));
  assert.deepEqual(await read(job.reference()),Buffer.alloc(8000));
  assert.equal(movie.readUInt16LE(movie.readUInt32LE(28)),0);
  for(const target of ["R16F","R16X","",false,null,{}])
    assert.throws(()=>create({...options,target}),/Unsupported Reel16 output target/);
  for(const fps of [4,8,16])
    assert.throws(()=>create({...options,fps}),/requires 2 fps/);
  assert.throws(()=>job.finish(pcm));
  assert.throws(()=>job.addFrame(blank));
  assert.deepEqual(await read(completed),movie);
  const direct=create(options);
  direct.addFrame(blank); direct.addFrame(blank);
  assert.deepEqual(await read(direct.finish(pcm)),movie);
  // A 10-minute legal job crosses both the index-sector and frame boundaries.
  const longest=create({...options,durationMs:600000});
  for(let i=0;i<1200;i++) longest.addFrame(blank);
  const full=await read(longest.finish(null));
  assert.equal(full.readUInt32LE(12),1200);
  assert.equal(full.readUInt16LE(10),5120);
  assert.ok(full.subarray(-4800000).every(x=>x===128));
  console.log("R16Z checks passed: type, target, rate, dense change, retry, PCM, reference, 1200-frame limit.");
}
async function unchanged(original) {
  // Compare complete files, not just their headers, against the original checkout.
  const before={Blob,Uint8Array,Uint8ClampedArray};
  vm.runInNewContext(original,before);
  let count=0;
  for(const fps of [2,4,8,16]) for(const dither of ["ordered","diffuse","nearest"])
    for(const ms of [63,527]) for(const sound of [true,false]) {
      const pcm=sound ? Uint8Array.from({length:ms*8},(_,i)=>i&255) : null;
      const opts={fps,durationMs:ms,dither};
      const old=before.Reel16.create(opts);
      const jobs=[old,create(opts),create({...opts,target:"R161"})];
      for(let i=0;i<old.frameCount;i++)
        for(const j of jobs) j.addFrame((i%2) ? blank : rgba);
      const [expected,auto,explicit]=await Promise.all(jobs.map(j=>read(j.finish(pcm))));
      assert.deepEqual(auto,expected);
      assert.deepEqual(explicit,expected);
      count++;
    }
  console.log(count+" complete standard movies identical, both omitted and explicit R161.");
}
(async()=>{
  await contract();
  if(process.argv[2]) await unchanged(cp.execFileSync("git",["show",process.argv[2]+":encoder/codec.js"],
    {cwd:__dirname,encoding:"utf8"}));
})().catch(e=>{console.error(e);process.exitCode=1;});
