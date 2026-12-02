/* Reel16 Encoder local launcher. SPDX-License-Identifier: GPL-3.0-or-later */
"use strict";
const {createServer} = require("node:http");
const {spawn,execFile} = require("node:child_process");
const {randomBytes,timingSafeEqual} = require("node:crypto");
const {createReadStream,accessSync,constants} = require("node:fs");
const {mkdtemp,rm,stat,open} = require("node:fs/promises");
const path = require("node:path");
const os = require("node:os");
const {pipeline} = require("node:stream/promises");

const fileTypes = new Map([
  ["/","text/html; charset=utf-8"],["/index.html","text/html; charset=utf-8"],
  ["/style.css","text/css; charset=utf-8"],["/app.js","text/javascript; charset=utf-8"],
  ["/codec.js","text/javascript; charset=utf-8"],["/sample.mp4","video/mp4"]
]);
const maxBytes=100*1024*1024, win=process.platform==="win32";
let busy = false;
function findTool(name) {
  const file=name+(win?".exe":"");
  for (const parent of [__dirname,...(process.env.PATH||"").split(path.delimiter).filter(Boolean)]) {
    const candidate=path.resolve(parent,file);
    try { accessSync(candidate,win?constants.F_OK:constants.X_OK); return candidate; } catch {}
  }
  return null;
}
function canonical(raw) {
  let u; try{u=new URL(raw.trim());}catch{return null;}
  if(u.protocol!=="https:" || u.username || u.password || u.port) return null;
  let id;
  if(u.hostname==="youtu.be") id=u.pathname.slice(1);
  else if(["youtube.com","www.youtube.com","m.youtube.com"].includes(u.hostname)) {
    if(u.pathname==="/watch") id=u.searchParams.get("v");
    else if(u.pathname.startsWith("/shorts/")) id=u.pathname.slice(8);
  }
  return /^[A-Za-z0-9_-]{11}$/.test(id||"") ? "https://www.youtube.com/watch?v="+id : null;
}
async function fetchMp4(yt, link, file, signal) {
  const deno=findTool("deno"), engine=deno?"deno:"+deno:"node:"+process.execPath;
  const argv=["--ignore-config","--no-plugin-dirs","--no-playlist","--no-progress","--no-part","--no-mtime",
    "--socket-timeout","15","--retries","1","--max-filesize","100M",
    "--match-filter","duration <= 600 & !is_live",
    "--format","b[ext=mp4][vcodec^=avc1][acodec^=mp4a][height<=480]/18",
    "--js-runtimes",engine,"-o",file,"--",link];
  await new Promise((resolve,reject)=>{
    const child=spawn(yt,argv,{cwd:path.dirname(file),windowsHide:true,shell:false,stdio:"ignore",signal});
    child.once("error",reject);
    child.once("close",code=>code===0?resolve():reject(new Error("Download failed")));
  });
}
function send(res,status,text,type="text/plain; charset=utf-8"){
  if(!res.destroyed && !res.headersSent) res.writeHead(status,{"Content-Type":type,"Cache-Control":"no-store"}).end(text);
}
async function request(req,res,origin,token,yt) {
  if(req.headers.host!==new URL(origin).host) return send(res,403,"Open the Reel16 launcher’s local address.");
  res.setHeader("X-Content-Type-Options","nosniff");
  res.setHeader("Cross-Origin-Resource-Policy","same-origin");
  res.setHeader("Referrer-Policy","no-referrer");
  res.setHeader("Content-Security-Policy","default-src 'self'; media-src 'self' blob:; img-src 'self' blob: data:; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'");
  if(req.url==="/local/status" && req.method==="GET") {
    return send(res,200,JSON.stringify({youtube:!!yt,token}),"application/json");
  }
  if(req.url==="/local/youtube") {
    if(req.method!=="POST") return send(res,405,"Use POST.");
    const key=Buffer.from(req.headers["x-reel16-token"]||"");
    if(req.headers.origin!==origin||key.length!==token.length||!timingSafeEqual(key,Buffer.from(token))) {
      return send(res,403,"Import must come from this Reel16 window.");
    }
    if(!yt) return send(res,503,"Place the official yt-dlp executable beside this launcher, then restart.");
    let body="", url;
    try {
      for await(const chunk of req){body+=chunk.toString();if(body.length>4096){send(res,413,"Request too large.");return;}}
      url=canonical(JSON.parse(body).url);
    } catch {}
    if(!url) return send(res,400,"Enter one HTTPS YouTube video link, not a channel or playlist.");
    if(busy) return send(res,429,"Another YouTube import is already running.");
    busy=true;
    const ctrl=new AbortController();
    const timer=setTimeout(()=>ctrl.abort(),240000);
    res.once("close",()=>ctrl.abort());
    let temp;
    try {
      temp=await mkdtemp(path.join(os.tmpdir(),"reel16-import-"));
      const file=path.join(temp,"video.mp4");
      await fetchMp4(yt,url,file,ctrl.signal);
      const info=await stat(file);
      if(!info.isFile()||info.size<12||info.size>maxBytes) throw new Error("Bad media size");
      const fd=await open(file,"r");
      try {
        const b=Buffer.alloc(12);
        await fd.read(b,0,12,0);
        if(b.toString("ascii",4,8)!=="ftyp") throw new Error("Not an MP4");
      } finally { await fd.close(); }
      res.writeHead(200,{"Content-Type":"video/mp4","Content-Length":info.size,"Cache-Control":"no-store"});
      await pipeline(createReadStream(file),res,{signal:ctrl.signal});
    } catch {
      send(res,ctrl.signal.aborted?408:422,"Import failed. Check that the video is available, 10 minutes or shorter, and offered as a compatible MP4. Use a current yt-dlp release.");
    } finally {
      clearTimeout(timer);
      if(temp) await rm(temp,{recursive:true,force:true}).catch(()=>{});
      busy=false;
    }
    return;
  }
  const type=fileTypes.get(req.url);
  if(!type||!["GET","HEAD"].includes(req.method)) return send(res,404,"Not found.");
  const file=path.join(__dirname,req.url==="/"?"index.html":req.url.slice(1));
  const info=await stat(file);
  res.writeHead(200,{"Content-Type":type,"Content-Length":info.size});
  if(req.method==="HEAD") res.end();
  else await pipeline(createReadStream(file),res);
}
if(require.main===module) {
  const token=randomBytes(24).toString("hex"), yt=findTool("yt-dlp");
  let origin;
  const server=createServer({headersTimeout:5000,requestTimeout:20000,maxHeaderSize:16384},(req,res)=>{
    request(req,res,origin,token,yt).catch(()=>send(res,500,"Reel16 could not finish this request."));
  });
  server.listen(0,"127.0.0.1",()=>{
    origin="http://127.0.0.1:"+server.address().port;
    console.log("Reel16 Encoder: "+origin+"\nClose this window when finished.");
    if(!yt) console.log("Optional YouTube import: place yt-dlp beside this launcher.");
    if(process.argv.includes("--no-browser"))return;
    const [cmd,...argv]=win?["rundll32.exe","url.dll,FileProtocolHandler",origin]:
      process.platform==="darwin"?["open",origin]:["xdg-open",origin];
    execFile(cmd,argv,{windowsHide:true},()=>{});
  });
}
module.exports={canonical};
