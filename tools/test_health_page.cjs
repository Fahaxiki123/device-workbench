const assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const source=fs.readFileSync(path.join(__dirname,'../lab/health.go'),'utf8');
assert.match(source, /id="lab-health-form" method="post"/);
const script=source.match(/<script>([\s\S]*?)<\/script>/)[1];
const events={}, output={}, key={value:'',addEventListener(name,fn){events[name]=fn;}};
const form={elements:{key},addEventListener(name,fn){events[name]=fn;}};
let pending, calls=0;
vm.runInNewContext(script,{
  document:{querySelector:s=>s==='#lab-health-form'?form:output},
  fetch:(url,opts)=>{
    assert.equal(url,'/api/lab/health');assert.equal(opts.cache,'no-store');
    assert.equal(opts.headers.Authorization,'Bearer '+'5a'.repeat(32));
    calls++;
    return new Promise(resolve=>pending=resolve);
  }
});
const submit=()=>events.submit({preventDefault(){}});
(async()=>{
  await submit();assert.equal(calls,0);
  key.value='5a'.repeat(32);
  const active=submit();
  pending({status:503,json:async()=>({database:'reachable',ingest:'stopped',readers:'unavailable',readerScopes:2,verifiedScopes:0,custom:[{transport:'tcp',address:303,persisted:1,rejected:0,failed:1,unserved:0,lastPersistedFrameAt:'2026-12-12T00:00:00.123456789Z'},{transport:'udp',address:404,persisted:0,rejected:0,failed:0,unserved:0,lastPersistedFrameAt:null}]})});
  await active;
  assert.match(output.textContent,/数据库可连接.*已停止.*0\/2/);
  assert.match(output.textContent,/TCP 303 存在入库失败.*UDP 404 监听中，尚无入库记录/);
  assert.match(output.textContent,/最近已入库上报时间（UTC） 2026-12-12T00:00:00.123456789Z/);
  const empty=submit();
  pending({status:200,json:async()=>({database:'reachable',ingest:'recent_demo_samples',readers:'disabled',readerScopes:0,verifiedScopes:0,custom:[]})});
  await empty;assert.match(output.textContent,/无自定义监听/);
  const stale=submit();key.value='';events.input();
  pending({status:200,json:async()=>({database:'reachable',ingest:'recent_demo_samples',readers:'ready',readerScopes:2,verifiedScopes:2,custom:[]})});
  await stale;assert.equal(output.textContent,'');
  console.log('health widget distinguishes failed ingestion from connection and ignores stale responses');
})().catch(error=>{console.error(error);process.exitCode=1;});
