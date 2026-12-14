const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');

class Elem{
  constructor(value=''){this.value=value;this.events={};this.nodes=[];}
  addEventListener(type,handler){this.events[type]=handler;}
  replaceChildren(...nodes){this.nodes=nodes;}
  append(...nodes){this.nodes.push(...nodes);}
}
class Option{constructor(text,value){this.text=text;this.value=value;}}
const output=new Elem(),status=new Elem(),key=new Elem(),form=new Elem();
form.elements=Object.fromEntries(['load','a','b','device','start','end','compare'].map(n=>[n,new Elem()]));
form.querySelector=()=>key;
const e=form.elements, calls=[], rendered=[];
let fail=false;
const body=(data,ok=true)=>({ok,json:async()=>data});
const ctx={Option,
  document:{querySelector:s=>({'#compare-editor':form,'#compare-status':status,'#compare-output':output})[s],
    createElement:()=>new Elem()},
  renderDeviceTrend:(el,data)=>{rendered.push(data);el.append(data);},
  fetch:async(url,config)=>{
    assert.equal(config.headers.Authorization,'Bearer '+'ca'.repeat(32));
    assert.equal(config.cache,'no-store');
    const req=config.body?JSON.parse(config.body):null;
    calls.push({url,req});
    if(url==='/api/lab/datasets')return body([
      {key:'first',label:'表一',columns:[{key:'temp',kind:'number',label:'温度'},{key:'alarm',kind:'boolean'},{key:'humid',kind:'number',label:'湿度'}]},
      {key:'second',label:'表二',columns:[{key:'count',kind:'number',label:'次数'}]}
    ]);
    if(url==='/api/lab/binding-sources')return body([{device:303,label:'终端303'}]);
    if(url==='/api/lab/datasets/query')return body({snapshot:'token-'+req.filter.dataset});
    if(url==='/api/lab/datasets/compare'){
      if(fail)return body({error:'对照未完成'},false);
      return body({device:303,sources:[{trend:{points:[{mean:25.5}]}},{trend:{points:[{mean:null}]}}]});
    }
    throw Error('unexpected route');
  }};
vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../lab/dataset_compare_page.go'),'utf8').split(String.fromCharCode(96))[3],ctx);
const tick=()=>new Promise(r=>setImmediate(r));
async function submit(){key.value='ca'.repeat(32);form.events.submit({preventDefault(){}});await tick();}
(async()=>{
  assert.equal(e.compare.disabled,true);
  key.value='ca'.repeat(32);e.load.events.click();await tick();
  assert.equal(key.value,'');
  assert.deepEqual(e.a.nodes.map(n=>n.value),['','0','1','2']);
  assert.deepEqual(e.device.nodes.map(n=>n.value),['','303']);
  e.a.value='0';e.b.value='2';e.device.value='303';
  e.start.value='2026-12-11T12:00';e.end.value='2026-12-11T13:00';e.end.events.input();
  assert.equal(e.compare.disabled,false);
  await submit();
  assert.equal(output.nodes.length,2);
  assert.equal(rendered[1].points[0].mean,null);
  assert.deepEqual(calls.slice(-3).map(x=>x.req),[
    {filter:{dataset:'first',device:303,from:'2026-12-11T12:00:00.000Z',to:'2026-12-11T13:00:00.000Z'},limit:1},
    {filter:{dataset:'second',device:303,from:'2026-12-11T12:00:00.000Z',to:'2026-12-11T13:00:00.000Z'},limit:1},
    {a:{snapshot:'token-first',column:'temp'},b:{snapshot:'token-second',column:'count'}}
  ]);
  e.b.value='1';e.b.events.input();
  assert.equal(output.nodes.length,0);
  await submit();
  assert.deepEqual(calls.slice(-2).map(x=>x.url),['/api/lab/datasets/query','/api/lab/datasets/compare']);
  assert.equal(calls.at(-1).req.a.snapshot,calls.at(-1).req.b.snapshot);
  e.b.value='0';e.b.events.input();assert.equal(e.compare.disabled,true);
  e.b.value='2';fail=true;await submit();
  assert.equal(output.nodes.length,0);assert.match(status.textContent,/未完成/);
  const n=calls.length;
  e.end.value='2026-12-21T13:00';await submit();
  assert.equal(calls.length,n);
  console.log('comparison uses aligned UTC filters and explicit numeric sources, and does not show failed or stale results');
})().catch(error=>{console.error(error);process.exitCode=1;});
