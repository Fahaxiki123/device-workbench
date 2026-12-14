const assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
class El{
  constructor(value=''){this.value=value;this.events={};this.nodes=[];}
  addEventListener(k,cb){this.events[k]=cb;}
  replaceChildren(...children){this.nodes=children;this.value=children[0]?.value??'';}
  append(...els){this.nodes.push(...els);}
  click(){this.clicked=true;}
  remove(){this.removed=true;}
}
class Option{constructor(text,value){this.text=text;this.value=value;}}
const form=new El(),key=new El(),result=new El(),status=new El();
form.elements=Object.fromEntries(['load','left','right','device','from','to','run','export'].map(n=>[n,new El()]));
form.querySelector=()=>key;
const f=form.elements, requests=[];
let fail=false,malformed=false,blob,revoked;
const body=new El();
const tables=[{key:'left_tab',label:'=表甲,代号',columns:[{key:'temp',kind:'number',label:'温度'},{key:'aux',kind:'number',label:'辅助'}]},
  {key:'right_tab',label:'表乙',columns:[{key:'speed',kind:'number',label:'速度'}]}];
const reply=(data,ok=true)=>({ok,json:async()=>data});
const ctx={Option,Blob,
  URL:{createObjectURL:b=>(blob=b,'blob:fixture'),revokeObjectURL:u=>{revoked=u;}},
  setTimeout:fn=>fn(),
  document:{body,querySelector:s=>({'#event-pair-editor':form,'#event-pair-status':status,'#event-pair-result':result})[s],createElement:()=>new El()},
  fetch:async (url,o)=>{
    assert.equal(o.headers.Authorization,'Bearer '+'ab'.repeat(32));
    const req=o.body?JSON.parse(o.body):null;requests.push({url,req});
    if(url==='/api/lab/datasets')return reply(tables);
    if(url==='/api/lab/binding-sources')return reply([{device:303,label:'目标'}]);
    if(url==='/api/lab/datasets/event-pairs')return fail?reply({error:'筛选太宽'},false):
      reply({device:303,leftRows:3,rightRows:2,pairs:[{at:'2026-12-11T12:01:00.123456Z',left:malformed?'not-a-number':0,right:null},{at:'2026-12-11T12:01:00Z',left:-2.5,right:1.25}]});
    throw Error('unexpected endpoint');
  }};
vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../lab/event_join_page.go'),'utf8').split(String.fromCharCode(96))[3],ctx);
async function action(fn,event){key.value='ab'.repeat(32);fn(event);await new Promise(r=>setImmediate(r));}
const submit=()=>action(form.events.submit,{preventDefault(){}});
(async()=>{
  await action(f.load.events.click);
  f.left.value='0';f.right.value='1';f.device.value='303';
  f.from.value='2026-12-11T12:00';f.to.value='2026-12-11T13:00';f.to.events.input();
  assert.equal(f.run.disabled,true);
  f.right.value='2';f.right.events.input();
  await submit();
  assert.deepEqual(requests.at(-1).req,{device:303,from:'2026-12-11T12:00:00.000Z',to:'2026-12-11T13:00:00.000Z',
    left:{dataset:'left_tab',column:'temp'},right:{dataset:'right_tab',column:'speed'}});
  assert.equal(result.nodes[0].nodes[1].nodes[0].nodes[1].textContent,'0');
  assert.equal(result.nodes[0].nodes[1].nodes[0].nodes[2].textContent,'未记录');
  const nBeforeDownload=requests.length;assert.equal(f.export.disabled,false);f.export.events.click();
  assert.equal(requests.length,nBeforeDownload);
  assert.equal(blob.type,'text/csv;charset=utf-8');
  assert.equal(await blob.text(),'received_at_utc,device,A_left_tab.temp,B_right_tab.speed\r\n2026-12-11T12:01:00.123456Z,303,0,\r\n2026-12-11T12:01:00Z,303,-2.5,1.25\r\n');
  assert.equal(body.nodes[0].download,'deviceworkbench-event-pairs.csv');
  assert.equal(body.nodes[0].clicked,true);assert.equal(body.nodes[0].removed,true);assert.equal(revoked,'blob:fixture');
  f.from.events.input();assert.equal(result.nodes.length,0);
  assert.equal(f.export.disabled,true);f.export.events.click();assert.equal(body.nodes.length,1);
  malformed=true;await submit();assert.equal(f.export.disabled,true);assert.match(status.textContent,/格式不正确/);
  fail=true;await submit();assert.equal(result.nodes.length,0);assert.match(status.textContent,/筛选太宽/);assert.equal(f.export.disabled,true);
  f.to.value='2026-12-13T13:00';const n=requests.length;await submit();assert.equal(requests.length,n);
  console.log('event join uses two tables and one explicit device/window; distinguishes measured zero and unknown');
})().catch(e=>{console.error(e);process.exitCode=1;});
