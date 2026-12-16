/* Exercise the real app's input/target/submit handlers with a small offline
 * DOM double. No browser, server, import companion or actual downloads. */
const fs=require("node:fs"), path=require("node:path"), assert=require("node:assert/strict");
require("./codec.js");
const html=fs.readFileSync(path.join(__dirname,"index.html"),"utf8");
const canvas={
  fillRect(){}, drawImage(){}, putImageData(){},
  createImageData(){return {data:new Uint8ClampedArray(64000)};},
  getImageData(){return this.createImageData();}
};
class Element extends EventTarget {
  constructor() {
    super();
    this.value=""; this.parentElement={}; this.files=[];
    this.classList={toggle(){},add(){},remove(){}};
  }
  removeAttribute(k){delete this[k];}
  getContext(){return canvas;}
  fire(action){this.dispatchEvent(new Event(action));}
  load(){this.fire("loadeddata");}
  set currentTime(t){this.time=t;this.fire("seeked");}
  get currentTime(){return this.time || 0;}
}
const dom=new Map(Array.from(html.matchAll(/ id="([^"]+)"/g),m=>[m[1],new Element()]));
function el(id){assert.ok(dom.has(id),"Missing #"+id);return dom.get(id);}
for(const [,id,options] of html.matchAll(/<select id="([^"]+)"[^>]*>([\s\S]*?)<\/select>/g)) {
  const option=options.match(/<option value="([^"]+)"[^>]* selected/) || options.match(/<option value="([^"]+)"/);
  if(option) el(id).value=option[1];
}
assert.match(html,/<option value="R16Z">/);
assert.match(html,/<a href="WZPLAY\.SH" download>/);
assert.equal(fs.readFileSync(path.join(__dirname,"WZPLAY.SH"),"utf8").includes("\r"), false);
global.window=new EventTarget();
window.Reel16=Reel16;
global.document={createElement:()=>new Element(),getElementById:el};
global.location={protocol:"file:",hostname:""};
global.fetch=()=>assert.fail("Unexpected request");
const objects=new Map();
let roll=0;
URL.createObjectURL=b=>{const k="offline-"+(++roll);objects.set(k,b);return k;};
URL.revokeObjectURL=k=>objects.delete(k);
Object.assign(el("video"),{duration:1.8,videoWidth:160,videoHeight:100,readyState:4});
require("./app.js");
function change(id,value){el(id).value=value;el(id).fire("change");}
const tick=()=>new Promise(resolve=>setImmediate(resolve));
async function submit(){
  el("encoder-form").fire("submit");
  assert.equal(el("target").disabled,true);
  await tick();
  assert.equal(el("target").disabled,false);
}
(async()=>{
  assert.equal(el("target").value,"R161");assert.equal(el("fps").value,"4");
  change("audio-mode","silent");
  el("file").files=[new File([""],"example.mp4")];
  el("file").fire("change"); await tick();
  await submit();
  const old=objects.get(el("save").href);
  assert.equal(await old.slice(0,4).text(),"R161");
  assert.equal(el("save").download,"example.R16");
  assert.equal(el("save-reference").hidden,true);
  change("fps","8");change("target","R16Z");
  assert.equal(el("save").hidden,true);
  assert.equal(el("fps").value,"2");assert.equal(el("fps").disabled,true);
  await submit();
  const movie=objects.get(el("save").href), pic=objects.get(el("save-reference").href);
  assert.equal(await movie.slice(0,4).text(),"R16Z");assert.equal(pic.size,8000);
  assert.equal(el("save").download,"TANDY.R16");
  assert.equal(el("save-reference").download,"TANDY.PIX");
  assert.equal(el("save-reference").hidden,false);
  assert.match(el("status").textContent,/sh WZPLAY\.SH TANDY\.R16 TANDY\.PIX/);
  change("target","R161");
  assert.equal(el("fps").value,"8");assert.equal(el("fps").disabled,false);
  assert.equal(objects.size,1);assert.equal(el("save-reference").hidden,true);
  change("target","unknown"); el("encoder-form").fire("submit"); await tick();
  assert.match(el("status").textContent,/Unsupported/);
  assert.equal(el("save").hidden,true);assert.equal(el("save-reference").hidden,true);
  assert.equal(objects.size,1);
  assert.equal(await old.slice(0,4).text(),"R161");
  assert.equal(await movie.slice(0,4).text(),"R16Z");
  window.dispatchEvent(new Event("beforeunload"));
  assert.equal(objects.size,0);
  console.log("Offline UI handlers passed: default, paired downloads, fps lock/restore, refusal and URL cleanup.");
})().catch(e=>{console.error(e); process.exitCode=1;});
