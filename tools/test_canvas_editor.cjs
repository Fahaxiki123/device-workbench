// DOM contract for the real served script; not a browser or hardware test.
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
class Element{
  constructor(){this.value='';this.nodes=[];this.attr={};this.events={};this.properties={};this.style={setProperty:(k,v)=>this.properties[k]=v};}
  addEventListener(k,cb){this.events[k]=cb;}
  append(...n){this.nodes.push(...n);}
  replaceChildren(...n){this.nodes=n;if('value' in (n[0]??{}))this.value=n[0].value;}
  setAttribute(k,v){this.attr[k]=v;}
  removeAttribute(k){delete this.attr[k];}
  setPointerCapture(id){this.captured=id;}
  hasPointerCapture(id){return this.captured===id;}
  releasePointerCapture(id){assert.equal(this.captured,id);this.captured=null;this.events.lostpointercapture?.({pointerId:id});}
  focus(){this.focused=true;}
  get valueAsNumber(){return this.value===''?NaN:Number(this.value);}
}
class Option{constructor(text,value){this.text=text;this.value=value;}}
const elements=Object.fromEntries('key load editor source add fields binding rebind remove save discard board status asof'.split(' ').map(k=>[k,new Element()]));
const geometry=Object.fromEntries('x y width height'.split(' ').map(k=>[k,new Element()]));
elements.fields.querySelector=s=>geometry[s.split('"')[1]];
const canvas={querySelector:s=>elements[s.slice(13,-1)]};
const win=new Element(), requests=[], media={matches:false};
win.matchMedia=q=>{assert.equal(q,'(max-width: 620px)');return media;};
elements.board.clientWidth=400;elements.board.clientHeight=240;
const baseCard={key:'temp',label:'温度 <实测>',revision:1,dataset:'measurements',column:'temp_c',device:303};
let cards=[baseCard,{...baseCard,key:'pressure',label:'压力',column:'pressure',device:404}];
let layout={revision:0,tiles:[]},deny=false,getHold=null;
const key='41'.repeat(32);
const payload=()=>({width:100,height:60,asOf:'2026-12-11T17:37:00Z',layout,cards,
  readings:layout.tiles.map(t=>{
    const card=cards.find(c=>c.key===t.key);
    return card?.revision===t.cardRevision?{key:t.key,state:'ready',reading:{card,state:'ready',value:t.key==='temp'?25.5:17,samples:1}}:{key:t.key,state:'source_changed'};
  })});
const response=(value,status=200)=>({ok:status===200,status,json:async()=>structuredClone(value)});
const page=fs.readFileSync(path.join(__dirname,'../lab/canvas_page.go'),'utf8');
const script=page.split(String.fromCharCode(96)).at(-2);
vm.runInNewContext(script,{
  document:{querySelector:s=>s==='#canvas-tools'?canvas:null,createElement:()=>new Element()},
  window:win,Option,
  fetch:async(url,opt)=>{
    assert.equal(url,'/api/lab/dashboard/canvas');
    assert.equal(opt.headers.Authorization,'Bearer '+key);
    requests.push(opt);
    if(opt.method==='POST'){
      const proposed=JSON.parse(opt.body);
      if(proposed.revision!==layout.revision||proposed.tiles.some(t=>cards.find(c=>c.key===t.key)?.revision!==t.cardRevision))
        return response({},409);
      layout={revision:layout.revision+1,tiles:proposed.tiles};
      return response(layout);
    }
    if(deny)return response({},503);
    const snapshot=structuredClone(payload());
    if(getHold)await getHold;
    return response(snapshot);
  }
});
const e=elements;
const click=el=>el.events.click();
const settle=()=>new Promise(done=>setImmediate(done));
async function signed(el){e.key.value=key;click(el);await settle();assert.equal(e.key.value,'');}
function chooseCard(id){e.source.value=id;e.source.events.change();click(e.add);}
function edit(k,v){geometry[k].value=v;geometry[k].events.input();}
function draftsPreventUnload(){let blocked=false;win.events.beforeunload({preventDefault(){blocked=true;}});return blocked;}
function posts(){return requests.filter(r=>r.method==='POST');}
function pointer(t,kind,x,y,opt={}){
  t.events[kind]?.({pointerId:1,pointerType:'mouse',isPrimary:true,button:0,clientX:x,clientY:y,...opt});
}
(async()=>{
  assert.equal(e.board.hidden,true);
  assert.equal(e.save.disabled,true);
  await signed(e.load);
  assert.equal(e.editor.hidden,false);
  assert.equal(e.board.hidden,true);
  chooseCard('temp');chooseCard('pressure');
  assert.equal(e.board.nodes.length,2);
  assert.equal(e.board.nodes[0].nodes[0].textContent,'温度 <实测>');
  assert.match(e.board.nodes[1].nodes[1].textContent,/保存并刷新/);
  assert.equal(e.board.nodes[1].properties['--cx'],'25%');
  assert.equal(e.load.disabled,true);
  assert.equal(draftsPreventUnload(),true);
  edit('x','20');
  assert.equal(e.save.disabled,true);
  assert.match(e.status.textContent,/重叠/);
  assert.match(e.board.className,/canvas-invalid/);
  click(e.save);assert.equal(posts().length,0);
  edit('x','');assert.equal(e.save.disabled,true);
  edit('x','24.5');assert.equal(e.save.disabled,true);
  edit('x','75');assert.equal(e.save.disabled,false);
  edit('width','26');assert.equal(e.save.disabled,true);
  edit('width','25');assert.equal(e.save.disabled,false);
  await signed(e.save);
  assert.match(e.status.textContent,/已保存/);
  assert.equal(draftsPreventUnload(),false);
  assert.deepEqual(layout.tiles.map(t=>[t.key,t.cardRevision,t.x]),[['temp',1,0],['pressure',1,75]]);
  assert.equal(e.board.nodes[0].nodes[1].textContent,'25.5');
  assert.equal(e.board.nodes[1].nodes[1].textContent,'17');
  let first=e.board.nodes[0], second=e.board.nodes[1], count=posts().length;
  pointer(first,'pointerdown',0,0);pointer(first,'pointerup',4,0);
  assert.equal(e.save.disabled,true,'subthreshold movement is a click');
  pointer(first,'pointerdown',0,0);pointer(first,'pointermove',80,48);
  assert.equal(first.attr['data-drag-state'],'valid');
  assert.equal(first.properties['--cx'],'20%');
  assert.equal(e.save.disabled,true,'preview did not change draft');
  pointer(first,'pointerup',80,48,{pointerId:2});
  assert.equal(first.captured,1,'unrelated pointer cannot end gesture');
  pointer(first,'pointerup',80,48);
  assert.equal(e.save.disabled,false);
  assert.equal(geometry.x.value,'20');assert.equal(geometry.y.value,'12');
  assert.equal(posts().length,count,'drag is not a database write');
  click(e.discard);
  first=e.board.nodes[0];second=e.board.nodes[1];
  pointer(first,'pointerdown',0,0);pointer(first,'pointermove',320,0);
  assert.equal(first.attr['data-drag-state'],'blocked');
  assert.equal(first.properties['--cx'],'0%');
  pointer(first,'pointerup',320,0);
  assert.equal(e.save.disabled,true);assert.match(e.status.textContent,/重叠/);
  pointer(first,'pointerdown',0,0);pointer(first,'pointermove',0,40);
  let prevented=false;
  win.events.keydown({key:'Escape',preventDefault(){prevented=true;}});
  pointer(first,'pointerup',0,40);
  assert.equal(prevented,true);assert.equal(e.save.disabled,true);
  assert.equal(first.captured,null);assert.equal(first.properties['--cy'],'0%');
  pointer(second,'pointerdown',0,0);pointer(second,'pointermove',800,800);
  assert.equal(second.properties['--cx'],'75%');assert.equal(second.properties['--cy'],'75%');
  e.board.clientWidth=500;win.events.resize();
  pointer(second,'pointerup',800,800);
  assert.equal(second.captured,null);assert.equal(e.save.disabled,true);
  pointer(first,'pointerdown',0,0);pointer(first,'pointermove',80,48);
  pointer(first,'pointercancel',80,48);assert.equal(first.properties['--cx'],'0%');assert.equal(e.save.disabled,true);
  media.matches=true;pointer(first,'pointerdown',0,0);pointer(first,'pointerup',80,48);
  assert.equal(first.captured,null);assert.equal(e.save.disabled,true);
  media.matches=false;pointer(first,'pointerdown',0,0);pointer(first,'pointermove',80,48);
  win.events['dw-dashboard-card-update']();
  assert.equal(e.asof.hidden,true);
  assert.equal(first.captured,null,'card catalog update cancelled preview');
  assert.doesNotMatch(e.board.nodes[0].nodes[1].textContent,/25\.5/);
  cards=[{...baseCard,revision:2,device:404},cards[1]];
  await signed(e.load);
  click(e.board.nodes[0]);
  assert.equal(e.rebind.hidden,false);
  assert.match(e.binding.textContent,/终端 404/);
  assert.match(e.board.nodes[0].nodes[1].textContent,/来源已变化/);
  click(e.rebind);
  assert.match(e.board.nodes[0].nodes[1].textContent,/保存并刷新/);
  layout={...layout,revision:2}; // somebody else wrote the layout
  await signed(e.save);
  assert.match(e.status.textContent,/版本冲突/);
  assert.equal(e.save.disabled,true);
  assert.equal(draftsPreventUnload(),true);
  click(e.discard);assert.equal(draftsPreventUnload(),false);
  await signed(e.load);
  click(e.board.nodes[0]);click(e.rebind);
  await signed(e.save);
  assert.equal(layout.tiles[0].cardRevision,2);
  click(e.board.nodes[0]);click(e.remove);
  assert.equal(e.board.nodes.length,1);
  click(e.discard);assert.equal(e.board.nodes.length,2);
  let unblock;getHold=new Promise(done=>{unblock=done;});
  const loading=signed(e.load);
  win.events['dw-dashboard-card-update']();unblock();
  await loading;getHold=null;
  assert.match(e.status.textContent,/未显示旧读数/);
  assert.equal(e.asof.hidden,true);
  await signed(e.load);
  assert.equal(e.asof.hidden,false);
  deny=true;
  await signed(e.load);
  assert.equal(e.asof.hidden,true);
  assert.equal(posts().length,3);
  assert(requests.filter(r=>!r.method).every(r=>r.cache==='no-store'));
  console.log('canvas placement, explicit source revision, concurrency, and read failures passed');
})().catch(e=>{console.error(e);process.exitCode=1;});
