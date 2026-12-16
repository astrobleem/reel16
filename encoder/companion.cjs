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
const {Readable, Transform} = require("node:stream");

const fileTypes = new Map([
  ["/","text/html; charset=utf-8"],["/index.html","text/html; charset=utf-8"],
  ["/style.css","text/css; charset=utf-8"],["/app.js","text/javascript; charset=utf-8"],
  ["/codec.js","text/javascript; charset=utf-8"],["/sample.mp4","video/mp4"],
  ["/WZPLAY.SH","text/plain; charset=utf-8"]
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
function archiveURL(raw) {
  let u;try {u=new URL(raw.trim());} catch {return null;}
  if(u.protocol!=="https:"||u.hostname!=="archive.org"||u.port||u.username||u.password)return null;
  const bits=u.pathname.slice(1).split("/");
  let plain;try {plain=bits.map(decodeURIComponent);}catch{return null;}
  if(plain.length<3 || plain.length>9 || plain[0]!=="download" ||
     !/^[A-Za-z0-9_.-]{1,100}$/.test(plain[1]) ||
     plain.some(x=>!x||x==="."||x===".."||/[\\/\u0000-\u001f]/.test(x)) ||
     !/\.(mp4|webm)$/i.test(plain.at(-1))) return null;
  return "https://archive.org/"+plain.map(encodeURIComponent).join("/");
}
async function fetchArchive(url,file,signal) {
  const {createWriteStream}=require("node:fs");
  let response;
  for(let i=0;i<5;i++){
    response=await fetch(url,{redirect:"manual",credentials:"omit",signal});
    if(![301,302,303,307,308].includes(response.status))break;
    const loc=response.headers.get("location");
    if(response.body)await response.body.cancel();
    if(!loc)throw new Error("Archive file moved without an address");
    const next=new URL(loc,url);
    if(next.protocol!=="https:"||next.port||next.username||next.password||
       !(next.hostname==="archive.org"||next.hostname.endsWith(".archive.org")))
      throw new Error("Refused an unexpected Archive redirect");
    url=next.href;
  }
  if(!response?.ok||!response.body||Number(response.headers.get("content-length")||0)>maxBytes)
    throw new Error("Archive file is unavailable or exceeds 100 MB");
  let total=0; const cap=new Transform({transform(chunk,_,done){
    total+=chunk.length;
    if(total>maxBytes)done(new Error("Archive file exceeds 100 MB"));
    else done(null,chunk);
  }});
  await pipeline(Readable.fromWeb(response.body),cap,createWriteStream(file,{flags:"wx"}),{signal});
}

const ytMessages = Object.freeze({
  format: "YouTube did not offer a compatible MP4 with both picture and sound. Open a local MP4 or WebM instead.",
  blocked: "YouTube refused this import. Open a local MP4 or WebM you have permission to use.",
  network: "Could not make a secure connection to YouTube. You can still open a local video.",
  deadline: "The import timed out. Try again or open a local MP4 or WebM instead.",
  executable: "Could not start yt-dlp. Check the official executable beside the launcher, or open a local video.",
  empty: "No video was downloaded. This import accepts public videos up to 10 minutes and 100 MB. You can still open a local video.",
  media: "The downloaded file was not a usable MP4 under 100 MB. Open a local MP4 or WebM instead.",
  generic: "Could not import this YouTube video. Check that it is public and use a current yt-dlp, or open a local MP4 or WebM."
});
class YouTubeImportError extends Error {
  constructor(kind) {
    super(ytMessages[kind]);
  }
}
function youtubeFailure(stderr) {
  // Consider yt-dlp's final error, not earlier warnings or a video title.
  // Never expose raw stderr, which can contain URLs or local paths.
  const last = stderr.split(/\r?\n/).findLast(line => /^ERROR:/i.test(line)) || "";
  if (/requested format is not available|no (?:video )?formats? (?:found|available)/i.test(last)) return "format";
  if (/certificate_verify_failed|certificate verify failed/i.test(last)) return "network";
  if (/http (?:error |status )?403\b|sign in to confirm|video is private/i.test(last)) return "blocked";
  if (/timed?\s*out|socket timeout/i.test(last)) return "deadline";
  return "generic";
}

async function fetchMp4(yt, link, file, signal) {
  const deno=findTool("deno"), engine=deno?"deno:"+deno:"node:"+process.execPath;
  const argv=["--ignore-config","--no-plugin-dirs","--no-playlist","--no-progress","--no-part","--no-mtime",
    "--socket-timeout","15","--retries","1","--max-filesize","100M",
    "--match-filter","duration <= 600 & !is_live",
    "--format","b[ext=mp4][vcodec^=avc1][acodec^=mp4a][height<=480]/18",
    "--js-runtimes",engine,"-o",file,"--",link];
  await new Promise((resolve,reject)=>{
    let tail=Buffer.alloc(0);
    const limit=8192;
    const child=spawn(yt,argv,{cwd:path.dirname(file),windowsHide:true,shell:false,stdio:["ignore","ignore","pipe"],signal});
    child.stderr.on("data",chunk=>{
      tail=Buffer.concat([tail,chunk.subarray(-limit)]).subarray(-limit);
    });
    child.once("error",error=>reject(error.name==="AbortError"?error:new YouTubeImportError("executable")));
    child.once("close",code=>code===0?resolve():reject(new YouTubeImportError(youtubeFailure(tail.toString("utf8")))));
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
  res.setHeader("Content-Security-Policy","default-src 'self'; media-src 'self' blob:; img-src 'self' blob: data:; connect-src 'self' https://archive.org https://*.archive.org; object-src 'none'; frame-ancestors 'none'; base-uri 'none'");
  if(req.url==="/local/status" && req.method==="GET") {
    return send(res,200,JSON.stringify({youtube:!!yt,archive:true,token}),"application/json");
  }
  if(req.url==="/local/youtube"||req.url==="/local/archive") {
    const archive=req.url==="/local/archive";
    if(req.method!=="POST") return send(res,405,"Use POST.");
    const key=Buffer.from(req.headers["x-reel16-token"]||"");
    if(req.headers.origin!==origin||key.length!==token.length||!timingSafeEqual(key,Buffer.from(token))) {
      return send(res,403,"Import must come from this Reel16 window.");
    }
    if(!archive&&!yt) return send(res,503,"Place the official yt-dlp executable beside this launcher, then restart.");
    let body="", url;
    try {
      for await(const chunk of req){body+=chunk.toString();if(body.length>4096){send(res,413,"Request too large.");return;}}
      url=(archive?archiveURL:canonical)(JSON.parse(body).url);
    } catch {}
    if(!url) return send(res,400,archive?"Choose a public Archive.org MP4 or WebM file.":"Enter one HTTPS YouTube video link, not a channel or playlist.");
    if(busy) return send(res,429,"Another import is already running.");
    busy=true;
    const ctrl=new AbortController();
    const timer=setTimeout(()=>ctrl.abort(),240000);
    res.once("close",()=>ctrl.abort());
    let temp;
    try {
      temp=await mkdtemp(path.join(os.tmpdir(),"reel16-import-"));
      const webm=archive&&/\.webm$/i.test(url);
      const file=path.join(temp,webm?"video.webm":"video.mp4");
      if(archive)await fetchArchive(url,file,ctrl.signal);
      else await fetchMp4(yt,url,file,ctrl.signal);
      const info=await stat(file).catch(error=>{
        if(!archive && error.code==="ENOENT")throw new YouTubeImportError("empty");
        throw error;
      });
      if(!info.isFile()||info.size<12||info.size>maxBytes) {
        throw archive?new Error("Bad media size"):new YouTubeImportError("media");
      }
      const fd=await open(file,"r");
      try {
        const b=Buffer.alloc(12);
        await fd.read(b,0,12,0);
        if(webm?b.readUInt32BE(0)!==0x1a45dfa3:b.toString("ascii",4,8)!=="ftyp") {
          throw archive?new Error("Not a supported video"):new YouTubeImportError("media");
        }
      } finally { await fd.close(); }
      res.writeHead(200,{"Content-Type":webm?"video/webm":"video/mp4","Content-Length":info.size,"Cache-Control":"no-store"});
      await pipeline(createReadStream(file),res,{signal:ctrl.signal});
    } catch (error) {
      const message=archive?"Could not fetch this public Archive video. Check that it is downloadable and under 100 MB.":
        ctrl.signal.aborted?ytMessages.deadline:error instanceof YouTubeImportError?error.message:ytMessages.generic;
      send(res,ctrl.signal.aborted?408:422,message);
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
module.exports={canonical,archiveURL,youtubeFailure};
