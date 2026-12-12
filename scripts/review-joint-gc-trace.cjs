'use strict';
const fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto'),zlib=require('node:zlib');
const {performance}=require('node:perf_hooks');
const LIMIT=32*1024*1024;
const need=(condition,message)=>{if(!condition)throw new Error(message);};
const sha=raw=>crypto.createHash('sha256').update(raw).digest('hex');

function privateFile(file,limit){
 let info,raw,after;
 try{info=fs.lstatSync(file);need(info.isFile()&&!info.isSymbolicLink()&&info.size<=limit,'invalid private input');
  need(process.platform==='win32'||(info.mode&0o077)===0,'input permissions are not private');
  raw=fs.readFileSync(file);after=fs.lstatSync(file);
 }catch{throw new Error('private input unavailable or invalid');}
 need(info.dev===after.dev&&info.ino===after.ino&&info.size===raw.length&&after.size===raw.length&&info.mtimeMs===after.mtimeMs,'input changed during review');
 return raw;
}

function review(file){
 const terminalRaw=privateFile(file+'.closeout.json',8192);
 let terminal;try{terminal=JSON.parse(terminalRaw);}catch{throw new Error('invalid closeout metadata');}
 if(terminal.format==='myprobe.joint-process-closeout.v2')return reviewCompressed(file,terminal,terminalRaw);
 const raw=privateFile(file,LIMIT);
 need(terminal.format==='myprobe.joint-process-closeout.v1'&&terminal.closed===true&&terminal.runtime_gc_trace===true,'missing completed GC trace mode');
 need(terminal.log_file===path.basename(file)&&terminal.log_limit_bytes===LIMIT&&terminal.captured_log_bytes===raw.length,'log bytes or identity do not match the terminal record');
 need(terminal.discarded_log_bytes===0&&terminal.log_write_errors===0,'GC evidence is truncated or has write errors');
 need(Number.isSafeInteger(terminal.server_pid)&&terminal.server_pid>0,'actual process identity is unavailable');
 need(raw.length>0&&raw[raw.length-1]===10,'log ends with an incomplete line');
 const rows=[];
 const pattern=/^gc ([0-9]+) @([0-9]+(?:\.[0-9]+)?)s .* ms clock, .* ms cpu, ([0-9]+)->([0-9]+)->([0-9]+) MB, ([0-9]+) MB goal, ([0-9]+) MB stacks, ([0-9]+) MB globals, ([0-9]+) P( \(forced\))?$/;
 for(const line of raw.toString('utf8').split(/\r?\n/)){
  if(!/^gc(?:\s|$)/.test(line))continue;
  const match=pattern.exec(line);need(match,'unsupported GC trace format');
  const values=match.slice(1,10).map(Number);
  need(values.every(Number.isFinite)&&values.filter((_,i)=>i!==1).every(Number.isSafeInteger),'invalid GC counters');
  const [cycle,seconds,beforeMiB,afterMiB,liveMiB,goalMiB,stacksMiB,globalsMiB,processors]=values;
  need(cycle===(rows.at(-1)?.cycle??0)+1&&seconds>=0&&seconds>=(rows.at(-1)?.seconds??0)&&processors>0,'GC sequence or time is incomplete');
  rows.push({cycle,seconds,beforeMiB,afterMiB,liveMiB,goalMiB,stacksMiB,globalsMiB,processors,forced:!!match[10]});
 }
 need(rows.length>0,'no GC events were captured');
 const lives=rows.map(row=>row.liveMiB);
 return {format:'myprobe.joint-gc-review.v1',input_verified:true,diagnostic_only:true,capacity_accepted:false,steady_memory_accepted:false,
  log_sha256:sha(raw),closeout_sha256:sha(terminalRaw),log_bytes:raw.length,server_pid:terminal.server_pid,
  cycles:rows.length,first_runtime_seconds:rows[0].seconds,last_runtime_seconds:rows.at(-1).seconds,
  observed_span_seconds:rows.at(-1).seconds-rows[0].seconds,forced_cycles:rows.filter(row=>row.forced).length,
  live_heap_MiB:{first:lives[0],last:lives.at(-1),min:lives.reduce((a,b)=>Math.min(a,b)),max:lives.reduce((a,b)=>Math.max(a,b))},
  limitations:['Go trace heap values have MiB granularity and are not RSS','Intervals without GC have no fresh live-heap observation','Match this process to external PID/start-clock/executable evidence; do not concatenate processes','This review does not establish full-window coverage or memory stability']};
}

// Same CLI and natural-GC grammar; an opt-in v2 log is streamed one member at
// a time. v1 remains synchronous and retains its original 32 MiB raw contract.
async function reviewCompressed(file,t,terminalRaw){
 const RAW=64*1024*1024,PART=4*1024*1024,BLOCK=65536,LINE=128*1024,a=t.archive;
 const uint=n=>Number.isSafeInteger(n)&&n>=0,digest=h=>typeof h==='string'&&/^[a-f0-9]{64}$/.test(h);
 need(t.closed===true&&t.runtime_gc_trace===true&&t.log_file===path.basename(file)&&t.log_limit_bytes===LIMIT,'missing completed GC trace mode');
 need(t.discarded_log_bytes===0&&t.log_write_errors===0,'GC evidence is truncated or has write errors');
 need(Number.isSafeInteger(t.server_pid)&&t.server_pid>0,'actual process identity is unavailable');
 need(a?.encoding==='gzip-members'&&a.complete===true&&a.raw_limit_bytes===RAW&&a.segment_raw_limit_bytes===PART,'incomplete compressed capture');
 need(uint(t.captured_log_bytes)&&t.captured_log_bytes>0&&t.captured_log_bytes<=LIMIT&&uint(a.read_bytes)&&a.read_bytes>0&&a.read_bytes===a.raw_bytes&&a.raw_bytes<=RAW&&digest(a.raw_sha256)&&digest(a.stored_sha256),'compressed totals or digests invalid');
 need(Array.isArray(a.segments)&&a.segments.length>0&&a.segments.length<=16,'compressed segment count invalid');
 let rawDeclared=0,storedDeclared=0;
 for(const s of a.segments){
  need(s.raw_offset===rawDeclared&&s.stored_offset===storedDeclared&&uint(s.raw_bytes)&&s.raw_bytes>0&&s.raw_bytes<=PART&&uint(s.stored_bytes)&&s.stored_bytes>0&&digest(s.raw_sha256)&&digest(s.stored_sha256),'compressed segment offsets or fields invalid');
  rawDeclared+=s.raw_bytes;storedDeclared+=s.stored_bytes;
  need(rawDeclared<=RAW&&storedDeclared<=LIMIT,'compressed segment budget exceeded');
 }
 need(rawDeclared===a.raw_bytes&&storedDeclared===t.captured_log_bytes,'compressed declared totals mismatch');
 const stable=(x,y)=>x.dev===y.dev&&x.ino===y.ino&&x.size===y.size&&x.mtimeNs===y.mtimeNs&&x.ctimeNs===y.ctimeNs;
 const before=fs.lstatSync(file,{bigint:true});
 need(before.isFile()&&!before.isSymbolicLink()&&before.size===BigInt(storedDeclared)&&(process.platform==='win32'||(before.mode&0o077n)===0n),'compressed input invalid');
 const rawHash=crypto.createHash('sha256'),storedHash=crypto.createHash('sha256');
 const gc={cycles:0,first:null,last:null,forced:0,firstLive:null,lastLive:null,min:Infinity,max:-Infinity};
 let carry=Buffer.alloc(0),rawBytes=0,storedBytes=0,lastByte=-1,maxCarry=0,streamsCreated=0,streamsClosed=0;
 const pattern=/^gc ([0-9]+) @([0-9]+(?:\.[0-9]+)?)s .* ms clock, .* ms cpu, ([0-9]+)->([0-9]+)->([0-9]+) MB, ([0-9]+) MB goal, ([0-9]+) MB stacks, ([0-9]+) MB globals, ([0-9]+) P( \(forced\))?$/;
 const consume=chunk=>{
  const b=carry.length?Buffer.concat([carry,chunk]):chunk;let at=0,end;
  while((end=b.indexOf(10,at))!==-1){
   need(end-at<=LINE,'GC line budget exceeded');let line=b.subarray(at,end);at=end+1;if(line.at(-1)===13)line=line.subarray(0,-1);
   const text=line.toString('utf8');if(!/^gc(?:\s|$)/.test(text))continue;
   const m=pattern.exec(text);need(m,'unsupported GC trace format');const v=m.slice(1,10).map(Number);
   need(v.every(Number.isFinite)&&v.filter((_,i)=>i!==1).every(Number.isSafeInteger),'invalid GC counters');
   const [cycle,seconds,,,live,,,,processors]=v;
   need(cycle===gc.cycles+1&&seconds>=0&&seconds>=(gc.last??0)&&processors>0,'GC sequence or time is incomplete');
   gc.cycles++;gc.first??=seconds;gc.last=seconds;gc.forced+=Number(!!m[10]);gc.firstLive??=live;gc.lastLive=live;gc.min=Math.min(gc.min,live);gc.max=Math.max(gc.max,live);
  }
  need(b.length-at<=LINE,'GC line budget exceeded');carry=Buffer.from(b.subarray(at));maxCarry=Math.max(maxCarry,carry.length);
 };
 const deadline=performance.now()+10000;
 for(const s of a.segments){
  need(performance.now()<deadline,'GC read deadline exceeded');
  const input=fs.createReadStream(file,{start:s.stored_offset,end:s.stored_offset+s.stored_bytes-1,highWaterMark:BLOCK}),gunzip=zlib.createGunzip({chunkSize:BLOCK,highWaterMark:BLOCK});
  const closed=stream=>{streamsCreated++;return new Promise(resolve=>stream.once('close',()=>{streamsClosed++;resolve()}));};
  const closes=[closed(input),closed(gunzip)],ph=crypto.createHash('sha256'),sh=crypto.createHash('sha256');let pr=0,ps=0;
  input.on('open',fd=>{try{need(stable(before,fs.fstatSync(fd,{bigint:true})),'compressed input replaced');}catch(e){input.destroy(e);}});
  input.on('data',chunk=>{ps+=chunk.length;storedBytes+=chunk.length;sh.update(chunk);storedHash.update(chunk)});
  input.on('error',e=>gunzip.destroy(e));gunzip.on('error',()=>{});
  const timer=setTimeout(()=>{input.destroy(new Error('GC read deadline exceeded'));gunzip.destroy(new Error('GC read deadline exceeded'));},Math.max(1,deadline-performance.now()));
  try{
   input.pipe(gunzip);
   for await(const chunk of gunzip){
    need(performance.now()<deadline,'GC read deadline exceeded');pr+=chunk.length;rawBytes+=chunk.length;
    need(chunk.length<=BLOCK&&pr<=s.raw_bytes&&rawBytes<=RAW,'decoded GC budget exceeded');
    ph.update(chunk);rawHash.update(chunk);lastByte=chunk.at(-1);consume(chunk);
   }
  }finally{clearTimeout(timer);input.destroy();gunzip.destroy();await Promise.all(closes);}
  need(pr===s.raw_bytes&&ps===s.stored_bytes&&ph.digest('hex')===s.raw_sha256&&sh.digest('hex')===s.stored_sha256,'compressed member bytes or digest mismatch');
  need(stable(before,fs.lstatSync(file,{bigint:true})),'compressed input changed');
 }
 const fullSHA=rawHash.digest('hex');
 need(rawBytes===rawDeclared&&storedBytes===storedDeclared&&fullSHA===a.raw_sha256&&storedHash.digest('hex')===a.stored_sha256,'compressed full stream mismatch');
 need(lastByte===10&&carry.length===0,'log ends with an incomplete line');need(gc.cycles>0,'no GC events were captured');
 need(sha(privateFile(file+'.closeout.json',8192))===sha(terminalRaw)&&streamsCreated===streamsClosed,'closeout changed or streams remain open');
 return {format:'myprobe.joint-gc-review.v2',input_verified:true,diagnostic_only:true,capacity_accepted:false,steady_memory_accepted:false,
  log_sha256:fullSHA,closeout_sha256:sha(terminalRaw),log_bytes:rawBytes,stored_log_bytes:storedBytes,server_pid:t.server_pid,
  cycles:gc.cycles,first_runtime_seconds:gc.first,last_runtime_seconds:gc.last,observed_span_seconds:gc.last-gc.first,forced_cycles:gc.forced,
  live_heap_MiB:{first:gc.firstLive,last:gc.lastLive,min:gc.min,max:gc.max},metrics:{streamsCreated,streamsClosed,maxLineCarryBytes:maxCarry,decodedChunkLimit:BLOCK},
  limitations:['Offline bounded log validation is not real lifecycle or memory acceptance','Match PID/start-clock/executable against independent real-run evidence','Compression ratio and capture overhead require actual same-candidate measurement; no guarantee that 24h fits']};
}

module.exports={review};
if(require.main===module){(async()=>{
 try{need(process.argv.length===3,'usage: node review-joint-gc-trace.cjs <private process log>');console.log(JSON.stringify(await review(process.argv[2])));}
 catch(error){console.error(error instanceof Error&&!error.code?error.message:'GC trace review rejected');process.exitCode=1;}
})();}
