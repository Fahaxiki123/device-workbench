// Run from the disposable PostgreSQL integration suite. Execute the assembled
// operator script with a small DOM test double and real loopback HTTP.
const assert = require('node:assert/strict');
const vm = require('node:vm');
const {readFileSync} = require('node:fs');
const {setTimeout: delay} = require('node:timers/promises');

const {origin,dataset,key} = JSON.parse(readFileSync(0,'utf8'));
const hostname=new URL(origin);
assert.equal(hostname.protocol,'http:');
assert.equal(hostname.hostname,'127.0.0.1');
assert.equal(hostname.origin,origin);
assert.match(key,/^[0-9a-f]{64}$/);
assert.match(dataset,/^[a-z][a-z0-9_]*$/);

class Node{
  constructor(){this.value='';this.nodes=[];this.attrs={};this.listeners={};this.style={setProperty(){}};}
  get children(){return this.nodes;}
  get valueAsNumber(){return this.value===''?NaN:Number(this.value);}
  setAttribute(k,v){this.attrs[k]=v;}
  removeAttribute(k){delete this.attrs[k];}
  setPointerCapture(id){this.captured=id;}
  hasPointerCapture(id){return this.captured===id;}
  releasePointerCapture(id){assert.equal(this.captured,id);this.captured=null;}
  append(...nodes){this.nodes.push(...nodes);}
  replaceChildren(...nodes){this.nodes=nodes;this.value=nodes[0]?.value??'';}
  addEventListener(type,callback){(this.listeners[type]??=[]).push(callback);}
  dispatchEvent(e){for(const callback of this.listeners[e.type]??[])callback(e);}
  querySelector(){return null;}
  focus(){}
}
class Option{
  constructor(text,value){this.text=text;this.value=value;}
}
function nodes(list){
  return Object.fromEntries(list.split(' ').map(k=>[k,new Node()]));
}
function dispatch(node,type){
  assert(node.listeners[type]?.length,'event listener missing: '+type);
  node.dispatchEvent({type,preventDefault(){}});
}
function click(node){
  assert(!node.disabled,'expected a usable control');
  dispatch(node,'click');
}
function set(node,value,ev='change'){node.value=value;dispatch(node,ev);}
const top=nodes('lab-health-form lab-health-output status cards legacy-history preview-form preview-result preview-demo history-device history-output history-refresh wire-preview-form wire-field-template dashboard-editor dashboard-display dashboard-status dashboard-layout-tools dashboard-layout-save dashboard-layout-discard canvas-tools');
top['lab-health-form'].elements=nodes('key');
const preview=top['wire-preview-form'], fields=new Node();
preview.elements=nodes('preview addField example');
preview.querySelector=s=>s==='[data-wire-fields]'?fields:null;
top['wire-field-template'].content={cloneNode:()=>{
  const row=new Node();
  const inputs=nodes('kind scale offset unit');
  row.querySelector=s=>s==='[data-wire-remove]'?new Node():inputs[s.split('"')[1]];
  return row;
}};
const dashboardKey=new Node();
const f=top['dashboard-editor'].elements=nodes('load existing cardKey label dataset column device minutes metric save');
top['dashboard-editor'].querySelector=s=>s==='[data-key]'?dashboardKey:null;
const c=nodes('key load editor source add fields binding rebind remove save discard board status asof');
const geom=nodes('x y width height');
c.board.clientWidth=400;c.board.clientHeight=240;
top['canvas-tools'].querySelector=s=>c[s.slice(13,-1)]??null;
c.fields.querySelector=s=>geom[s.split('"')[1]]??null;

const route='/api/lab/dashboard/canvas';
const calls=[];
function localFetch(url,opt={}){
  const path=new URL(url,origin);
  assert.equal(path.origin,origin);
  assert(!path.search.includes(key));
  const headers={...opt.headers};
  assert.equal(headers.Authorization,'Bearer '+key);
  if(opt.method==='POST')headers.Origin=origin; // browsers supply this on same-origin writes
  calls.push([path.pathname,opt.method??'GET']);
  return fetch(path,{...opt,headers,redirect:'error',signal:AbortSignal.timeout(4000)});
}
function flatten(node){return [node.textContent,...node.nodes.map(flatten)].filter(Boolean).join(' ');}
function tile(id){
  return c.board.nodes.find(n=>n.nodes[0]?.textContent===id);
}
async function until(condition,note){
  const deadline=Date.now()+6000;
  while(!condition()){
    if(Date.now()>deadline)throw Error(note+': '+top['dashboard-status'].textContent+' / '+c.status.textContent);
    await delay(20);
  }
}
async function main(){
  const result=await fetch(origin+'/',{redirect:'error',signal:AbortSignal.timeout(4000)});
  assert.equal(result.status,200);
  const html=await result.text();
  assert(html.includes('<body data-scoped-demo>'));
  for(const id of Object.keys(top))assert(html.includes('id="'+id+'"'),id);
  for(const id of Object.keys(c))assert(new RegExp('data-canvas-'+id+'(?:[ >])').test(html),id);
  const scripts=[...html.matchAll(/<script>([\s\S]*?)<\/script>/g)];
  assert.equal(scripts.length,2);
  assert(scripts[1][1].includes("const dashboard=document.querySelector('#dashboard-editor');"));
  assert(scripts[1][1].includes("const canvas=document.querySelector('#canvas-tools');"));
  const window=new Node();window.matchMedia=()=>({matches:false});
  const context=vm.createContext({window,Event,Option,fetch:localFetch,document:{
    body:{hasAttribute:name=>name==='data-scoped-demo'},
    querySelector:s=>top[s.slice(1)]??null,
    createElement:()=>new Node()
  }});
  for(const script of scripts)vm.runInContext(script[1],context);
  const auth={Authorization:'Bearer '+key};
  top['lab-health-form'].elements.key.value=key;
  dispatch(top['lab-health-form'],'submit');
  await until(()=>/TCP 303/.test(top['lab-health-output'].textContent),'fresh listener health');
  assert.match(top['lab-health-output'].textContent,/UDP 404/);
  dashboardKey.value=key;
  click(f.load);
  await until(()=>!f.load.disabled&&!!f.dataset.value,'load dashboard');
  async function card(id,label,device,editing=false){
    set(f.existing,editing?id:'');
    if(!editing)f.cardKey.value=id;
    f.label.value=label;
    set(f.dataset,dataset);
    f.column.value='reading';
    set(f.device,String(device));
    f.minutes.value='0';
    f.metric.value='mean';
    assert.equal(f.save.disabled,false);
    dashboardKey.value=key;
    dispatch(top['dashboard-editor'],'submit');
    await until(()=>!f.load.disabled&&f.existing.value===id,'save card '+id);
    assert.match(top['dashboard-status'].textContent,/卡片配置已保存/);
    assert.equal(dashboardKey.value,'');
  }
  await card('verified_tcp','TCP 模拟读数',303);
  await card('verified_udp','UDP 模拟读数',404);
  assert.match(flatten(top['dashboard-display']),/25\.5/);
  assert.match(flatten(top['dashboard-display']),/17/);
  async function signed(control){c.key.value=key;click(control);await until(()=>c.key.value==='','key should be consumed');}
  async function reload(){
    await signed(c.load);
    await until(()=>!c.load.disabled&&!c.editor.hidden,'load canvas');
  }
  async function save(){
    await signed(c.save);
    await until(()=>/已保存|版本冲突/.test(c.status.textContent)&&c.save.disabled,'save canvas');
  }
  await reload();
  assert(c.board.hidden);
  set(c.source,'verified_tcp');click(c.add);
  set(c.source,'verified_udp');click(c.add);
  const dragged=tile('UDP 模拟读数');
  for(const [type,dx,dy] of [['pointerdown',0,0],['pointermove',140,28],['pointerup',140,28]]) {
    dragged.dispatchEvent({type,pointerType:'mouse',pointerId:9,isPrimary:true,button:0,clientX:dx,clientY:dy});
  }
  assert.equal(geom.x.value,'60');assert.equal(geom.y.value,'7');
  await save();
  assert.match(c.status.textContent,/已保存/);
  assert.deepEqual(c.board.nodes.map(flatten),['TCP 模拟读数 25.5','UDP 模拟读数 17']);
  const read=async()=>{
    const r=await localFetch(route,{headers:auth});assert.equal(r.status,200);return r.json();
  };
  const p=await read();
  assert.deepEqual(p.layout.tiles.map(t=>[t.key,t.x,t.y]),[['verified_tcp',0,0],['verified_udp',60,7]]);
  assert.deepEqual(p.readings.map(r=>[r.reading.card.device,r.reading.value]),[[303,25.5],[404,17]]);
  await card('verified_tcp','已改为 UDP 来源',404,true);
  assert(c.asof.hidden);
  assert.doesNotMatch(flatten(c.board),/25\.5|17/);
  await reload();
  click(tile('verified_tcp'));
  assert.match(c.binding.textContent,/终端 404/);
  assert.match(flatten(tile('verified_tcp')),/未显示读数/);
  assert.match(flatten(tile('UDP 模拟读数')),/17/);
  click(c.rebind);
  assert.match(flatten(tile('已改为 UDP 来源')),/保存并刷新/);
  await save();
  assert.deepEqual(c.board.nodes.map(flatten),['已改为 UDP 来源 17','UDP 模拟读数 17']);
  const committed=await read();
  assert.deepEqual(committed.layout.tiles.map(t=>t.cardRevision),[2,1]);
  click(tile('UDP 模拟读数'));
  set(geom.y,'15','input');
  const update=await localFetch(route,{method:'POST',headers:{...auth,'Content-Type':'application/json'},body:JSON.stringify(committed.layout)});
  assert.equal(update.status,200);
  await save();
  assert.match(c.status.textContent,/版本冲突/);
  assert.equal(c.discard.disabled,false);
  assert.equal((await read()).layout.tiles[1].y,7);
  click(c.discard);
  await reload();
  assert.deepEqual(c.board.nodes.map(flatten),['已改为 UDP 来源 17','UDP 模拟读数 17']);
  assert.equal(calls.filter(([url,method])=>url===route&&method==='POST').length,4);
  console.log('assembled operator script with real loopback: two scoped telemetry cards, canvas persistence, rebind and stale-write rejection');
}
main().catch(error=>{console.error(error);process.exitCode=1;});
