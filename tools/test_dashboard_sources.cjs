// Exercises the browser-side form against the same synthetic HTTP contract.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

class Elem {
  constructor(value=''){this.events={};this.nodes=[];this.value=value;}
  addEventListener(k,cb){this.events[k]=cb;}
  replaceChildren(...nodes){this.nodes=nodes;this.value=nodes[0]?.value??'';}
  setAttribute(){}
  focus(){this.focused=true;}
  append(...nodes){this.nodes.push(...nodes);}
}
class Option {
  constructor(text,value){this.text=text;this.value=value;}
}
const form=new Elem(), key=new Elem('31'.repeat(32)), view=new Elem(), status=new Elem();
form.elements=Object.fromEntries([
  'load','existing','cardKey','label','dataset','column','device','minutes','metric','save'
].map(n=>[n,new Elem()]));
const tools=new Elem(), layoutSave=new Elem(), layoutDiscard=new Elem();
const f=form.elements;
form.querySelector=()=>key;
const requests=[];
let devices=[{device:101,label:'内置 TCP'},{device:303,label:'自定义 303'},{device:404,label:'自定义 404'}];
let failCatalog=false;
const card={key:'test_mean',label:'温度',dataset:'wire_logs',column:'temperature',device:303,minutes:15,metric:'mean',revision:1};
const other={...card,key:'test_other',label:'计数',device:404};
let layout={revision:0,cards:[{key:card.key,width:1},{key:other.key,width:1}]};
const source=fs.readFileSync(path.join(__dirname,'../lab/dashboard_page.go'),'utf8').split(String.fromCharCode(96))[3];
const reply=(data,ok=true)=>({ok,json:async()=>data});
const ctx={document:{querySelector:s=>s==='#dashboard-editor'?form:s==='#dashboard-display'?view:s==='#dashboard-layout-save'?layoutSave:s==='#dashboard-layout-discard'?layoutDiscard:s==='#dashboard-layout-tools'?tools:status,
  createElement:()=>new Elem()},Option,window:{dispatchEvent(){}},Event:class {},
  fetch:async (url,opt)=>{
    requests.push({url,auth:opt.headers.Authorization,body:opt.body});
    if(url==='/api/lab/datasets')return reply([{key:'wire_logs',label:'终端数据',columns:[{key:'temperature',kind:'number',label:'温度'}]}]);
    if(url==='/api/lab/binding-sources')return reply(devices,!failCatalog);
    if(url==='/api/lab/dashboard/layout'){
      const sent=JSON.parse(opt.body);assert.equal(sent.revision,layout.revision);
      layout={...sent,revision:1};return reply(layout);
    }
    if(url==='/api/lab/dashboard')return opt.method==='POST'?reply(card):
      reply({asOf:'2026-12-11T10:00:00Z',layout,values:[{card,value:25.5,state:'ready',samples:1},{card:other,value:17,state:'ready',samples:1}]});
    throw Error('unexpected fetch');
  }};
vm.runInNewContext(source,ctx);
async function settle(){await new Promise(r=>setImmediate(r));}
async function load(){key.value='31'.repeat(32);f.load.events.click();await settle();}
(async ()=>{
  await load();
  assert.equal(key.value,'');
  assert.deepEqual(Array.from(f.device.nodes,x=>x.value),['0','101','303','404']);
  assert(requests.every(r=>r.auth==='Bearer '+'31'.repeat(32)));
  f.existing.value='test_mean';f.existing.events.change();
  assert.equal(f.device.value,'303');
  assert.equal(f.save.disabled,false);
  devices=devices.filter(d=>d.device!==303);
  await load();
  assert.equal(f.device.value,'303');
  assert.equal(f.save.disabled,true);
  assert.equal(f.device.nodes.at(-1).disabled,true);
  form.events.submit({preventDefault(){}});
  assert.equal(requests.filter(r=>r.body).length,0);
  f.device.value='404';f.device.events.change();
  assert.equal(f.save.disabled,false);
  key.value='31'.repeat(32);
  form.events.submit({preventDefault(){}});
  await settle();
  assert.equal(JSON.parse(requests.find(r=>r.body).body).device,404);
  const controls=(index)=>view.nodes[index].nodes[3].nodes;
  assert.equal(layoutSave.disabled,true);
  controls(1)[0].events.click(); controls(0)[2].events.click();
  assert.equal(view.nodes[0].nodes[0].textContent,'计数');
  assert.equal(view.nodes[0].className,'dashboard-wide');
  assert.equal(f.load.disabled,true);
  layoutDiscard.events.click();
  assert.equal(view.nodes[0].nodes[0].textContent,'温度');
  assert.equal(layoutSave.disabled,true);
  controls(1)[0].events.click(); controls(0)[2].events.click();
  key.value='31'.repeat(32);layoutSave.events.click();await settle();
  assert.equal(layout.revision,1);
  assert.equal(layout.cards[0].key,other.key);
  assert.equal(layout.cards[0].width,2);
  assert.match(status.textContent,/排版已保存/);
  assert.equal(layoutSave.disabled,true);
  failCatalog=true;
  await load();
  assert.equal(f.device.nodes.length,0);
  assert.equal(f.save.disabled,true);
  assert.equal(view.nodes.length,0);
  console.log('dashboard selectors, explicit save, and unavailable-source fencing passed');
})().catch(e=>{console.error(e);process.exitCode=1;});
