const assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
class El{
  constructor(value=''){this.value=value;this.options=[];this.events={};}
  addEventListener(k,cb){this.events[k]=cb;}
  append(...nodes){this.options.push(...nodes);}
  replaceChildren(...nodes){this.options=nodes;this.value=nodes[0]?.value??'';}
}
class Option{constructor(text,value){this.text=text;this.value=value;}}
const key=new El(),form=new El(),results=new El(),st=new El(),summary=new El(),summarySt=new El();
form.elements=Object.fromEntries(['table','device','from','to','more','download','numberField','numberOp','numberValue','sortField','sortDirection',
  'metric','summarize','trend','load','query','presetList','presetLabel','presetKey','presetMinutes','presetRead','presetApply','presetSave'].map(k=>[k,new El()]));
form.querySelector=()=>key;
const e=form.elements,requests=[],presetStatus=new El();
const preset={key:'warm',label:'高温',revision:1,minutes:15,query:{dataset:'weather',device:303,
  number:{column:'temp',operator:'ge',value:0},sort:{column:'temp',direction:'desc'}}};
const response=(data,ok=true)=>({ok,json:async()=>data});
const cols=[{label:'温度',key:'temp',kind:'number'},{label:'开关',key:'active',kind:'boolean'}];
const ctx={Option,document:{querySelector:s=>({'#dataset-lookup':form,'#dataset-lookup-status':st,
  '#dataset-results':results,'#dataset-summary-status':summarySt,'#dataset-summary-view':summary,'#query-preset-status':presetStatus})[s],
  createElement:()=>new El()},
 fetch:async(url,opt)=>{
   assert.equal(opt.headers.Authorization,'Bearer '+'aa'.repeat(32));const req=opt.body?JSON.parse(opt.body):null;requests.push({url,req});
   if(url==='/api/lab/datasets')return response([{key:'weather',label:'天气',columns:cols},{key:'other',label:'其他',columns:cols.slice(1)}]);
   if(url==='/api/lab/binding-sources')return response([{label:'终端',device:303}]);
   if(url==='/api/lab/query-presets')return req?response({...req,revision:req.revision+1}):response([preset]);
   if(url==='/api/lab/datasets/query')return response({snapshot:'signed',next:'next-signed',columns:cols,rows:[],total:3});
   throw Error('unexpected URL');
 }};
const code=fs.readFileSync(path.join(__dirname,'../lab/gateway.go'),'utf8');
vm.runInNewContext(code.slice(code.indexOf("const lookup=document.querySelector('#dataset-lookup');"),
  code.indexOf('` + wirePreviewScript +')),ctx);
const tick=()=>new Promise(r=>setImmediate(r));
async function action(cb,event){key.value='aa'.repeat(32);cb(event);await tick();}
const submit=()=>action(form.events.submit,{preventDefault(){}});
(async()=>{
  await action(e.load.events.click);
  assert.deepEqual(e.numberField.options.map(o=>o.value),['','temp']);
  e.device.value='303';e.numberField.value='temp';e.numberField.events.change();
  assert.equal(e.query.disabled,true);
  e.numberValue.value='0';e.numberValue.events.input();
  assert.equal(e.query.disabled,false);await submit();
  assert.deepEqual(requests.at(-1).req,{filter:{dataset:'weather',device:303,number:{column:'temp',operator:'ge',value:0}},limit:25});
  assert.equal(e.download.disabled,false);
  e.sortField.value='temp';e.sortField.events.change();
  assert.equal(e.download.disabled,true);
  e.sortDirection.value='desc';e.sortDirection.events.change();
  await submit();
  assert.deepEqual(requests.at(-1).req.filter.sort,{column:'temp',direction:'desc'});
  await action(e.more.events.click);
  assert.deepEqual(requests.at(-1).req,{cursor:'next-signed',limit:25});
  e.numberOp.value='missing';e.numberOp.events.change();
  assert.equal(e.numberValue.disabled,true);assert.equal(e.download.disabled,true);
  await submit();assert.deepEqual(requests.at(-1).req.filter.number,{column:'temp',operator:'missing'});
  e.table.value='other';e.table.events.change();
  assert.equal(e.numberField.disabled,true);assert.equal(e.download.disabled,true);
  await submit();assert(!('number' in requests.at(-1).req.filter));assert(!('sort' in requests.at(-1).req.filter));
  await action(e.presetRead.events.click);
  e.presetList.value='warm';e.presetList.events.change();
  const before=Date.now(),n=requests.length;
  e.presetApply.events.click();
  assert.equal(requests.length,n);assert.equal(e.download.disabled,true);
  assert.equal(e.table.value,'weather');assert.equal(e.device.value,'303');
  assert.equal(e.numberValue.value,'0');assert.equal(e.sortDirection.value,'desc');
  assert.equal(Date.parse(e.to.value+'Z')-Date.parse(e.from.value+'Z'),15*60000);
  assert(Date.parse(e.to.value+'Z')>=before);
  await submit();
  assert.deepEqual(requests.at(-1).req.filter.number,preset.query.number);
  await action(e.presetSave.events.click);
  assert.deepEqual(requests.at(-1).req,preset);
  assert(!('from' in requests.at(-1).req.query) && !('snapshot' in requests.at(-1).req));
  console.log('numeric query sends explicit zero, omits missing threshold and invalidates stale exports');
})().catch(e=>{console.error(e);process.exitCode=1;});
