const assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
class El{
  constructor(value=''){this.value=value;this.nodes=[];this.events={};this.attrs={};}
  setAttribute(k,v){this.attrs[k]=v;}
  addEventListener(k,cb){this.events[k]=cb;}
  append(...els){this.nodes.push(...els);}
  replaceChildren(...els){this.nodes=els;}
}
class Option{constructor(text,value){this.text=text;this.value=value;}}
const form=new El(),plot=new El(),list=new El(),status=new El(),key=new El();
form.elements=Object.fromEntries(['load','device','lon','lat','assign','clear','save','discard'].map(k=>[k,new El()]));
form.querySelector=()=>key;
const f=form.elements,requests=[],bounds=[10000000,45000000,10120000,45080000];
const devices=[{device:101,label:'终端 A'},{device:202,label:'终端 B'}];
let state={revision:0,points:[]},conflict=false;
const ctx={Option,document:{querySelector:s=>({'#geo-map-editor':form,'#geo-map-status':status,'#geo-map-list':list,'#geo-map-plot':plot})[s],
  createElementNS:(_,tag)=>Object.assign(new El(),{tag}),createElement:()=>new El()},
  fetch:async(url,options)=>{
    assert.equal(url,'/api/lab/geo-map');
    assert.equal(options.headers.Authorization,'Bearer '+'cd'.repeat(32));requests.push(options.method??'GET');
    if(options.method!=='POST')return {ok:true,json:async()=>({map:state,bounds,devices})};
    const next=JSON.parse(options.body);assert.equal(next.revision,state.revision);
    if(conflict)return {ok:false,json:async()=>({error:'版本变化'})};
    state={...next,revision:next.revision+1};return {ok:true,json:async()=>state};
  }};
vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../lab/geo_map_page.go'),'utf8').split(String.fromCharCode(96))[3],ctx);
const tick=()=>new Promise(r=>setImmediate(r));
async function load(){key.value='cd'.repeat(32);f.load.events.click();await tick();}
async function save(){key.value='cd'.repeat(32);form.events.submit({preventDefault(){}});await tick();}
function set(device,lon,lat){
  f.device.value=String(device);f.device.events.change();
  f.lon.value=lon;f.lat.value=lat;f.assign.events.click();
}
const pins=()=>plot.nodes[0].nodes.filter(x=>x.tag==='circle');
(async()=>{
  await load();assert.equal(key.value,'');
  assert.equal(pins().length,0);assert(list.nodes.every(d=>d.textContent.includes('位置未知')));
  set(101,'10.000000','45.080000');set(202,'10.12','45');
  assert.deepEqual(pins().map(p=>[p.attrs.cx,p.attrs.cy]),[[26,18],[454,304]]);
  assert.equal(f.load.disabled,true);
  await save();
  assert.deepEqual(state,{revision:1,points:[{device:101,lonE6:10000000,latE6:45080000},{device:202,lonE6:10120000,latE6:45000000}]});
  set(101,'9.999999','45.08');assert.match(status.textContent,/范围内/);
  set(101,'1e1','45');assert.match(status.textContent,/范围内/);
  assert.equal(f.save.disabled,true);
  set(202,'10','45.08');assert.equal(pins().length,1);
  assert(pins()[0].nodes[0].textContent.includes('101')&&pins()[0].nodes[0].textContent.includes('202'));
  f.discard.events.click();assert.equal(pins().length,2);
  f.clear.events.click();assert.equal(pins().length,1);
  conflict=true;await save();assert.equal(f.save.disabled,true);assert.match(status.textContent,/未确认/);
  f.discard.events.click();assert.equal(list.nodes.length,0);
  await load();assert.equal(pins().length,2);
  assert.deepEqual(requests,['GET','POST','POST','GET']);
  console.log('offline geo directions, unknown and coincident points, explicit save and conflict fencing passed');
})().catch(e=>{console.error(e);process.exitCode=1;});
