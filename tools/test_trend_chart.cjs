const assert=require('node:assert/strict'), fs=require('node:fs'), path=require('node:path'), vm=require('node:vm');
class El {
  constructor(tag){this.tag=tag;this.attrs={};this.children=[];this.style={};}
  setAttribute(k,v){this.attrs[k]=v;}
  append(...els){this.children.push(...els);}
  replaceChildren(...els){this.children=els;}
}
const source=fs.readFileSync(path.join(__dirname,'../lab/dataset_trend_page.go'),'utf8').split(String.fromCharCode(96))[1];
const scope={document:{createElement:tag=>new El(tag),createElementNS:(ns,tag)=>new El(tag)}};
vm.runInNewContext(source,scope);
const target=new El('fixture'), points=[20,null,null,0,30].map((mean,i)=>({
  from:'2025-02-01T00:0'+i+':00Z',to:'2025-02-01T00:0'+(i+1)+':00Z',
  samples:mean===null?0:1,rows:i===2?0:1,mean
}));
const data={column:{label:'温度'},stepMinutes:1,points};
scope.renderDeviceTrend(target,data);
const [heading,chart,range,detail]=target.children;
assert.equal(heading.textContent,'温度 · 每 1 分钟均值');
assert.match(range.textContent,/读数范围 0 至 30/);
assert.match(chart.children[0].attrs.d,/^M12\.00 \S+ M454\.50 \S+ L602\.00 \S+$/);
assert.equal(chart.children.filter(x=>x.tag==='circle').length,3);
assert.match(detail.children[1].children[1].textContent,/缺测/);
assert.match(detail.children[1].children[3].textContent,/：0（1 样本/);
scope.renderDeviceTrend(target,{...data,points:points.map(p=>({...p,mean:null,samples:0}))});
assert.equal(target.children[1].tag,'p');
assert.match(target.children[1].textContent,/没有可用/);
console.log('trend points, measured zero, accessible rows and gap-safe lines passed');
