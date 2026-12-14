// Drives the shipped terminal selector with a synthetic, authenticated catalog.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
class Elem {
  constructor(value='') { this.value=value; this.events={}; this.nodes=[]; }
  addEventListener(k,cb){this.events[k]=cb;}
  replaceChildren(...nodes){this.nodes=nodes;this.value=nodes[0]?.value??'';}
  querySelectorAll(){return [];}
}
const form=new Elem(), fieldnames=['table','device','loadTargets','inspect','bind'];
for(const name of fieldnames) form[name] = new Elem();
form.elements=form;
const key=new Elem('21'.repeat(32)), links=new Elem(), status=new Elem();
form.querySelector=(s)=>s==='[data-key]'?key:links;
const requests=[];
let failSources=false,remove404=false;
const src=fs.readFileSync(path.join(__dirname,'../lab/dataset_binding_page.go'),'utf8').split(String.fromCharCode(96))[1];
const ctx={URLSearchParams,document:{querySelector:s=>s==='#dataset-binder'?form:status},Option:class{constructor(label,value){this.label=label;this.value=value;}},
  fetch:async (url,opt)=>{
    requests.push({url,auth:opt.headers.Authorization});
    if(url==='/api/lab/datasets')return {ok:true,json:async()=>[{key:'wire_logs',label:'终端记录',columns:[]}]};
    if(url==='/api/lab/dataset-bindings?dataset=wire_logs&device=404')
      return {ok:true,json:async()=>({dataset:'wire_logs',device:404,revision:1,fields:[]})};
    if(url!=='/api/lab/binding-sources')throw Error('unexpected fetch');
    return {ok:!failSources,json:async()=>[
      {device:101,label:'内置 TCP',fields:[]},
      ...(remove404?[]:[{device:404,label:'自定义 404',fields:[{id:'count',kind:'u32',label:'计数'}]}])
    ]};
  }};
vm.runInNewContext(src,ctx);
async function settle(){await new Promise(r=>setImmediate(r));}
(async ()=>{
  form.loadTargets.events.click();
  await settle();
  assert.deepEqual(requests.map(x=>x.url),['/api/lab/datasets','/api/lab/binding-sources']);
  assert.equal(requests[1].auth,'Bearer '+'21'.repeat(32));
  assert.equal(key.value,'');
  assert.equal(form.device.nodes[2].value,'404');
  assert.equal(form.device.nodes[2].label,'自定义 404');
  assert.equal(form.device.value,'');assert.equal(form.table.value,'');
  assert.equal(form.inspect.disabled,true);
  form.inspect.events.click();await settle();assert.equal(requests.length,2);
  form.device.value='404';form.device.events.change();
  assert.equal(form.inspect.disabled,true);
  form.table.value='wire_logs';form.table.events.change();
  assert.equal(form.inspect.disabled,false);
  key.value='21'.repeat(32);form.inspect.events.click();await settle();
  assert.equal(requests.at(-1).url,'/api/lab/dataset-bindings?dataset=wire_logs&device=404');
  assert.match(status.textContent,/已有映射已锁定/);
  key.value='21'.repeat(32);form.loadTargets.events.click();await settle();
  assert.equal(form.device.value,'404');assert.equal(form.table.value,'wire_logs');
  remove404=true;key.value='21'.repeat(32);form.loadTargets.events.click();await settle();
  assert.equal(form.device.value,'');assert.equal(form.inspect.disabled,true);
  assert.equal(form.device.nodes[1].value,'101');
  key.value='21'.repeat(32);failSources=true;form.loadTargets.events.click();
  await settle();
  assert.equal(form.device.nodes.length,1);
  assert(form.device.disabled&&form.table.disabled);
  assert.equal(form.inspect.disabled,true);
  console.log('mapping requires explicit table and device; removed devices never fall back to built-ins');
})().catch(e=>{console.error(e);process.exitCode=1;});
