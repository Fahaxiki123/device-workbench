const assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
class El{
  constructor(){this.value='';this.events={};this.nodes=[];}
  addEventListener(k,cb){this.events[k]=cb;}
  replaceChildren(...nodes){this.nodes=nodes;this.value=nodes[0]?.value??'';}
}
const f=new El(),keyBox=new El(),list=new El(),status=new El();
f.querySelector=()=>keyBox;
for(const k of ['target','refresh','start','halt','sampleHex','sample'])(f.elements??={})[k]=new El();
const fields=f.elements,root='/api/lab/wire-ingress',secret='a1'.repeat(32),requests=[];
const instance='12345678-1234-4123-8123-123456789012';
let active=false,fail=false;
const reply=(data,ok=true)=>({ok,json:async()=>data});
const source=fs.readFileSync(path.join(__dirname,'../lab/wire_ingress_page.go'),'utf8').split(String.fromCharCode(96))[3];
vm.runInNewContext(source,{
  document:{querySelector:s=>s==='#wire-ingress-controls'?f:s==='#wire-ingress-active'?list:status,createElement:()=>new El()},
  Option:class{constructor(text,value){this.text=text;this.value=value;}},
  fetch:async(url,opt)=>{
    const body=opt.body?JSON.parse(opt.body):null;
    requests.push({url,body,key:opt.headers.Authorization});
    if(url==='/api/lab/wire-templates')return fail?reply({error:'目录不可用'},false):
      reply([{address:303,layout:'v2'},{address:404,layout:'legacy'},{address:505,layout:'v2'}]);
    if(url===root+'/start'){assert.equal(Object.keys(body).join(),'address');active=true;return reply({address:303});}
    if(url===root+'/sample'){assert.equal(body.instance,instance);return reply({state:'sent',persistence:'unconfirmed'});}
    if(url===root+'/stop'){assert.equal(body.instance,instance);active=false;return reply({active:false});}
    if(url===root+'?transport=tcp'&&active)return reply({active,address:303,transport:'tcp',endpoint:'127.0.0.1:42001',instance,persisted:1,rejected:0,failed:0});
    return reply({active:false});
  }
});
const settle=()=>new Promise(resolve=>setImmediate(resolve));
const select=value=>{fields.target.value=value;fields.target.events.change();};
(async()=>{
  assert(fields.start.disabled&&fields.halt.disabled);
  keyBox.value=secret;fields.refresh.events.click();await settle();
  assert.equal(keyBox.value,'');
  assert.deepEqual(Array.from(fields.target.nodes,x=>x.value),['','303','404','505']);
  select('303');
  assert.equal(fields.start.disabled,false);
  assert.equal(fields.halt.disabled,true);
  keyBox.value=secret;f.events.submit({preventDefault(){}});await settle();
  assert.equal(fields.target.value,'303');
  assert.equal(fields.start.disabled,true);
  assert.equal(fields.halt.disabled,false);
  assert.match(list.nodes[0].textContent,/303.*127\.0\.0\.1:42001/);
  fields.sampleHex.value='81F1';fields.sampleHex.events.input();
  assert.equal(fields.sample.disabled,false);
  keyBox.value=secret;fields.sample.events.click();await settle();
  assert.equal(fields.sampleHex.value,'');
  assert.match(status.textContent,/入库尚未确认/);
  select('505');assert(fields.start.disabled&&fields.halt.disabled&&fields.sample.disabled);
  select('404');assert.equal(fields.start.disabled,false);
  select('303');
  keyBox.value=secret;fields.halt.events.click();await settle();
  assert.equal(fields.halt.disabled,true);
  assert.equal(list.nodes.length,0);
  assert.deepEqual(requests.filter(x=>x.body).map(x=>x.body),[{address:303},{address:303,instance,hex:'81F1'},{address:303,instance}]);
  assert(requests.every(x=>x.key==='Bearer '+secret));
  fail=true;keyBox.value=secret;fields.refresh.events.click();await settle();
  assert(fields.start.disabled&&fields.halt.disabled);
  console.log('guarded local ingress selectors, start/stop and stale UI reset passed');
})().catch(e=>{console.error(e);process.exitCode=1;});
