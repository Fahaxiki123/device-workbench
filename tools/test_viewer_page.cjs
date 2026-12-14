const assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
class Node{
  constructor(){this.value='';this.events={};this.children=[];this.options=[];}
  addEventListener(k,fn){this.events[k]=fn;}
  replaceChildren(...nodes){this.children=nodes;this.options=nodes;this.value=nodes[0]?.value??'';}
  append(...nodes){this.children.push(...nodes);}
  createTHead(){return this.make();}
  createTBody(){return this.make();}
  insertRow(){return this.make();}
  insertCell(){return this.make();}
  click(){downloaded=this.download;}
  remove(){}
  make(){const n=new Node();this.append(n);return n;}
}
const elements=Object.fromEntries(['reader-unlock','reader-query','reader-status','reader-panel','reader-lock','reader-scope','reader-rows','reader-trend'].map(id=>[id,new Node()]));
const un=elements['reader-unlock'].elements={key:new Node(),open:new Node()};
const q=elements['reader-query'].elements=Object.fromEntries(['from','to','filterColumn','filterOp','filterValue','sortColumn','sortDir','query','more','save','column','trend'].map(n=>[n,new Node()]));
q.filterOp.value='eq';q.sortDir.value='asc';
const raw=fs.readFileSync(path.join(__dirname,'../lab/viewer_page.go'),'utf8').split(String.fromCharCode(96))[3].split("</script>")[0];
const endpoint=[];
const token='23'.repeat(32);
let deferQuery=false, finish, downloaded;
const reply=data=>({ok:true,json:async()=>data});
const view={columns:[{key:'temperature',label:'温度',kind:'number'}],rows:[{device:303,at:'2026-12-01T00:00:00Z',values:[25.5]}],
  total:1,snapshot:'test-snapshot'};
vm.runInNewContext(raw,{
  URL:{createObjectURL:()=> 'blob:demo',revokeObjectURL(){}},setTimeout:(fn)=>fn(),
  document:{body:new Node(),getElementById:id=>elements[id],createElement:()=>new Node()},
  Option:class{constructor(label,value){this.label=label;this.value=value;}},
  fetch:async(url,opt)=>{
    assert.equal(opt.headers.Authorization,'Bearer '+token);
    const body=opt.body?JSON.parse(opt.body):null;
    endpoint.push([url,body]);
    if(url.endsWith('/scope'))return reply({dataset:'quality_check',device:303});
    if(url.endsWith('/query'))return deferQuery?new Promise(r=>finish=r):reply(view);
    if(url.endsWith('/export'))return {ok:true,blob:async()=>({})};
    throw Error('unexpected route');
  }
});
const frame=()=>new Promise(r=>setImmediate(r));
const click=(form)=>form.events.submit({preventDefault(){}});
(async()=>{
  assert(elements['reader-panel'].hidden);
  un.key.value=token;
  click(elements['reader-unlock']);await frame();
  assert.equal(un.key.value,'');
  assert.equal(elements['reader-panel'].hidden,false);
  assert.match(elements['reader-scope'].textContent,/303.*quality_check/);
  click(elements['reader-query']);await frame();
  assert.deepEqual(endpoint[1][1],{filter:{dataset:'quality_check',device:303},limit:25});
  assert.equal(q.save.disabled,false);
  assert.equal(elements['reader-rows'].children.length,1);
  q.filterColumn.value='temperature';q.filterColumn.events.input();
  assert(q.query.disabled&&q.save.disabled&&q.more.disabled);
  q.filterValue.value='0';q.filterValue.events.input();
  q.sortColumn.value='temperature';q.sortColumn.events.input();
  q.sortDir.value='desc';q.sortDir.events.input();
  click(elements['reader-query']);await frame();
  assert.deepEqual(endpoint.at(-1)[1],{filter:{dataset:'quality_check',device:303,
    number:{column:'temperature',operator:'eq',value:0},sort:{column:'temperature',direction:'desc'}},limit:25});
  q.save.events.click();await frame();
  assert.deepEqual(endpoint.at(-1),['/api/viewer/export',{snapshot:'test-snapshot'}]);
  assert.equal(downloaded,'deviceworkbench-view.csv');
  q.filterOp.value='missing';q.filterOp.events.input();
  assert(q.filterValue.disabled&&q.save.disabled);
  click(elements['reader-query']);await frame();
  assert.deepEqual(endpoint.at(-1)[1].filter.number,{column:'temperature',operator:'missing'});
  deferQuery=true;
  click(elements['reader-query']);await frame();
  elements['reader-lock'].events.click();
  finish(reply(view));await frame();
  assert(elements['reader-panel'].hidden&&q.save.disabled);
  assert.equal(elements['reader-rows'].children.length,0);
  assert.equal(q.filterColumn.value,'');assert.equal(q.filterValue.value,'');
  assert.match(elements['reader-status'].textContent,/已退出/);
  console.log('read-only page uses fixed scope and ignores a delayed response after logout');
})().catch(e=>{console.error(e);process.exitCode=1;});
