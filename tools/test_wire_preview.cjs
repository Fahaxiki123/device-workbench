// Exercise the shipped form handler against a lightweight test DOM.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict'),path=require('node:path');
class EventTarget {
  constructor(){this.ev={};this.value='';}
  set value(v){this.raw=String(v);}
  get value(){return this.raw;}
  addEventListener(k, fn){this.ev[k]=fn;}
  fire(k, more={}){return this.ev[k]({preventDefault(){},...more});}
}
const keys=['layout','order','head','tail','address','command','words','hex','preview','addField','example','saveWire','loadWire','wireKey'];
const panel=new EventTarget(), output={}, listing={}, slots={children:[],append(row){this.children.push(row);},replaceChildren(){this.children=[];}};
panel.elements=Object.fromEntries(keys.map(k=>[k,new EventTarget()]));
panel.querySelector=(s)=>({'[data-wire-fields]':slots,'[data-wire-list]':listing})[s];
const fieldNames=['id','label','word','kind','scale','offset','unit'];
const template={content:{cloneNode(){
  const row={};
  const fields=Object.fromEntries(fieldNames.map(k=>[`[data-field="${k}"]`,new EventTarget()]));
  fields['[data-wire-remove]']=new EventTarget();
  row.querySelector=k=>fields[k];
  return row;
}}};
const injected={document:{querySelector(k){return {'#wire-preview-form':panel,'#wire-field-template':template,'[data-wire-result]':output}[k];}}};
let request, resolveFetch;
injected.fetch=(path,args)=>{request={path,data:args.body?JSON.parse(args.body):null,headers:args.headers};return new Promise(r=>resolveFetch=r);};
const source=fs.readFileSync(path.join(__dirname,'../lab/wire_preview_page.go'),'utf8');
const script=source.split('const wirePreviewScript = '+String.fromCharCode(96))[1].split(String.fromCharCode(96))[0];
vm.runInNewContext(script,injected);
assert.equal(slots.children.length,1);
panel.elements.example.fire('click');
assert.equal(slots.children.length,3);
const stale=panel.fire('submit');
assert.equal(request.path,'/api/mapping/wire-preview');
assert.deepEqual(request.data.fields.map(f=>f.word),[0,1,2]);
assert.equal(request.data.address,303);
assert.equal(request.data.order,'big');
assert.equal(request.data.fields[0].scale,.5);
assert.equal(request.data.fields[2].scale,undefined);
const view={mode:'preview-only',address:303,values:[{label:'温差',number:-5.5,unit:'°C'},{label:'运行',boolean:false}]};
panel.fire('input');
resolveFetch({ok:true,json:async()=>view});
(async()=>{
await stale;
assert.match(output.textContent,/配置已变更/);
const fresh=panel.fire('submit');
resolveFetch({ok:true,json:async()=>view});
await fresh;
assert.match(output.textContent,/温差：-5.5 °C/);
assert.match(output.textContent,/运行：关/);
const permittedKey='12'.repeat(32);
panel.elements.wireKey.value=permittedKey;
const saved=panel.fire('submit',{submitter:{name:'saveWire'}});
assert.equal(panel.elements.wireKey.value,'');
assert.equal(request.path,'/api/lab/wire-templates');
assert.equal(request.headers.Authorization,'Bearer '+permittedKey);
assert.equal(request.data.address,303);
assert.equal(request.data.key,undefined);
resolveFetch({ok:true,json:async()=>({address:303,revision:1})});
await saved;
assert.match(listing.textContent,/未接入设备/);
panel.elements.wireKey.value=permittedKey;
const loaded=panel.elements.loadWire.fire('click');
assert.equal(request.data,null);
resolveFetch({ok:true,json:async()=>[{address:303,revision:1,fields:[{label:'温差'}]}]});
await loaded;
assert.match(listing.textContent,/地址 303 · 版本 1 · 温差/);
console.log('wire preview/form controls, save and catalog read passed');
})().catch(e=>{console.error(e);process.exitCode=1;});
