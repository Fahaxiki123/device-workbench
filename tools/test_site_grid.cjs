const assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm'),path=require('node:path');
class Node{
  constructor(){this.events={};this.nodes=[];this.value='';this.attrs={};}
  replaceChildren(...xs){this.nodes=xs;this.value=xs[0]?.value??'';}
  append(...xs){this.nodes.push(...xs);}
  addEventListener(n,f){this.events[n]=f;}
  setAttribute(k,v){this.attrs[k]=v;}
}
const form=new Node(), out=new Node(), diagram=new Node(), list=new Node();
const fields=form.elements=Object.fromEntries(['key','load','device','column','row','place','clearPoint','save','discard'].map(x=>[x,new Node()]));
const source=fs.readFileSync(path.join(__dirname,'../lab/site_grid_page.go'),'utf8').split(String.fromCharCode(96))[3];
const devices=[{device:101,label:'内置 101'},{device:202,label:'内置 202'},{device:303,label:'自定义 303'}];
let grid={revision:0,points:[]},writes=0;
vm.runInNewContext(source,{
  Option:class{constructor(text,value){this.text=text;this.value=value;}},
  document:{
    querySelector:s=>({'#site-grid-form':form,'#site-grid-status':out,'#site-grid-diagram':diagram,'#site-grid-list':list})[s],
    createElementNS:()=>new Node(),createElement:()=>new Node()
  },
  fetch:async (url,opts)=>{
    assert.equal(url,'/api/lab/site-grid');
    assert.equal(opts.headers.Authorization,'Bearer '+'6b'.repeat(32));
    if(opts.method==='POST'){
      const next=JSON.parse(opts.body);
      assert.equal(next.revision,grid.revision);writes++;grid={...next,revision:writes};
      return {ok:true,json:async()=>grid};
    }
    return {ok:true,json:async()=>({columns:12,rows:8,devices,grid})};
  }
});
const pause=()=>new Promise(r=>setImmediate(r));
const key=()=>{fields.key.value='6b'.repeat(32);};
function click(f){fields[f].events.click();}
function choose(device){fields.device.value=String(device);fields.device.events.change();}
function locate(x,y){fields.column.value=String(x);fields.row.value=String(y);click('place');}
(async()=>{
  assert.equal(fields.save.disabled,true);
  key();click('load');await pause();
  assert.equal(list.nodes.length,3);
  assert(list.nodes.every(x=>x.textContent.endsWith('位置未配置')));
  assert(!diagram.nodes.some(x=>String(x.attrs.class).includes('grid-pin')));
  choose(303);locate(12,8);
  assert.match(list.nodes[2].textContent,/第 12 列，第 8 行/);
  assert.equal(fields.load.disabled,true);
  choose(101);locate(12,8);
  assert.match(out.textContent,/占用/);assert.match(list.nodes[0].textContent,/未配置/);
  click('discard');assert.equal(fields.save.disabled,true);
  choose(303);locate(1,8);key();form.events.submit({preventDefault(){}});await pause();
  assert.deepEqual(grid,{revision:1,points:[{device:303,column:1,row:8}]});
  click('clearPoint');assert.match(list.nodes[2].textContent,/未配置/);
  assert.equal(writes,1);
  console.log('site diagram checks unknown locations, duplicate cells, non-destructive draft and saved coordinates');
})().catch(e=>{console.error(e);process.exitCode=1;});
