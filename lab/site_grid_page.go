package lab

const siteGridEditor = `<section class="preview"><h2>现场示意图（本机仿真）</h2>
<p>手动为模拟终端指定格子。位置不来自 GPS，不代表设备已在线，也不会在缺少配置时自动落点。</p>
<form id="site-grid-form" method="post" autocomplete="off">
<label>本机操作密钥 <input type="password" name="key" maxlength="64" autocomplete="off"></label>
<button type="button" name="load">读取示意图</button>
<label>终端 <select name="device" disabled></select></label>
<label>第几列（从左） <input name="column" type="number" min="1" max="12" step="1" disabled></label>
<label>第几行（从上） <input name="row" type="number" min="1" max="8" step="1" disabled></label>
<button type="button" name="place" disabled>暂设位置</button>
<button type="button" name="clearPoint" disabled>移除所选位置</button>
<button type="submit" name="save" disabled>保存示意图</button>
<button type="button" name="discard" disabled>放弃改动</button>
</form><p id="site-grid-status" role="status"></p>
<svg id="site-grid-diagram" class="site-plan-grid" viewBox="0 0 480 320" role="img" aria-label="本机模拟终端示意图"></svg>
<ul id="site-grid-list" aria-label="终端位置和未配置状态"></ul></section>`

const siteGridScript = `
(()=>{
 const form=document.querySelector('#site-grid-form');if(!form)return;
 const f=form.elements,status=document.querySelector('#site-grid-status'),diagram=document.querySelector('#site-grid-diagram'),
       list=document.querySelector('#site-grid-list'),url='/api/lab/site-grid';
 let devices=[],points=[],base=[],revision=0,ready=false,busy=false,dirty=false;
 const selected=()=>Number(f.device.value);
 const place=()=>points.find(p=>p.device===selected());
 const clone=a=>a.map(p=>({...p}));
 const order=a=>clone(a).sort((x,y)=>x.device-y.device);
 function syncFields(){const p=place();f.column.value=p?.column??'';f.row.value=p?.row??'';}
 function lock(){
   f.load.disabled=busy||dirty;f.save.disabled=busy||!dirty||!ready;f.discard.disabled=busy||!dirty||!ready;
   for(const control of [f.device,f.row,f.column,f.place])control.disabled=busy||!ready||!devices.length;
   f.clearPoint.disabled=busy||!ready||!place();
 }
 function draw(){
   const svg=(name,attrs)=>{const node=document.createElementNS('http://www.w3.org/2000/svg',name);
     for(const [k,v] of Object.entries(attrs))node.setAttribute(k,String(v));return node;};
   diagram.replaceChildren();list.replaceChildren();
   if(!ready)return;
   const rect=svg('rect',{x:0,y:0,width:480,height:320,fill:'#f0f6f7',rx:6});
   diagram.append(rect);
   for(let col=1;col<12;col++)diagram.append(svg('line',{x1:40*col,y1:0,x2:40*col,y2:320,class:'grid-line'}));
   for(let row=1;row<8;row++)diagram.append(svg('line',{x1:0,y1:40*row,x2:480,y2:40*row,class:'grid-line'}));
   for(const d of devices){
     const point=points.find(p=>p.device===d.device);
     const li=document.createElement('li');
     li.textContent=d.label+'：'+(point?'第 '+point.column+' 列，第 '+point.row+' 行':'位置未配置');list.append(li);
     if(!point)continue;
     const x=point.column*40-20,y=point.row*40-20,chosen=d.device===selected()?' is-selected':'';
     const marker=svg('rect',{x:x-19,y:y-15,width:38,height:30,rx:6,class:'grid-pin'+chosen});
     const text=svg('text',{x,y:y+4,'text-anchor':'middle',class:chosen.trim()});text.textContent=String(point.device);
     diagram.append(marker,text);
   }
 }
 function changed(){points=order(points);dirty=JSON.stringify(points)!==JSON.stringify(base);draw();lock();
   status.textContent=dirty?'示意图有未保存改动。':'示意图与已保存位置一致。';}
 function valid(points){
   if(!Array.isArray(points)||points.length>devices.length)return false;
   const a=new Set(),b=new Set();
   return points.every(p=>{
     if(!p||!devices.some(d=>d.device===p.device)||!Number.isInteger(p.column)||p.column<1||p.column>12||
       !Number.isInteger(p.row)||p.row<1||p.row>8||a.has(p.device)||b.has(p.column+'|'+p.row))return false;
     a.add(p.device);b.add(p.column+'|'+p.row);return true;
   });
 }
 async function run(save){
   if(busy||save!==dirty)return;
   const key=f.key.value.trim();f.key.value='';
   if(!/^[0-9a-f]{64}$/i.test(key)){status.textContent='请输入有效的本机操作密钥。';return;}
   busy=true;lock();let confirmed=false;
   try{
     const headers={Authorization:'Bearer '+key};
     if(save){
       const response=await fetch(url,{method:'POST',headers:{...headers,'Content-Type':'application/json'},
         body:JSON.stringify({revision,points}),cache:'no-store'});
       if(!response.ok)throw Error((await response.json()).error??'保存未确认');
       confirmed=true;
     }
     const r=await fetch(url,{headers,cache:'no-store'});
     if(!r.ok)throw Error('未能读取示意图');
     const v=await r.json(),old=f.device.value;
     if(!Array.isArray(v.devices)||v.devices.length<2||v.devices.length>10||
        v.devices.some(d=>!d||!Number.isInteger(d.device)||d.device<1||d.device>65535||typeof d.label!=='string')||
        new Set(v.devices.map(d=>d.device)).size!==v.devices.length||v.columns!==12||v.rows!==8||
        !Number.isSafeInteger(v.grid?.revision)||v.grid.revision<0)throw Error('示意图格式异常');
     devices=v.devices;
     if(!valid(v.grid.points))throw Error('示意图位置异常');
     points=order(v.grid.points);base=clone(points);revision=v.grid.revision;dirty=false;ready=true;
     f.device.replaceChildren(...devices.map(d=>new Option(d.label,String(d.device))));
     if(devices.some(d=>String(d.device)===old))f.device.value=old;
     syncFields();draw();status.textContent=confirmed?'示意图已保存。':(points.length?'已读取已配置位置。':'所有终端目前都未配置位置。');
   }catch(e){
     devices=[];points=[];base=[];ready=false;dirty=false;draw();f.device.replaceChildren();syncFields();
     status.textContent=(confirmed?'已保存，但未能刷新。':save?'未确认保存，请重新读取。':'示意图暂不可用。')+' '+(e?.message??'');
   }finally{busy=false;lock();}
 }
 f.device.addEventListener('change',()=>{syncFields();draw();lock();});
 f.place.addEventListener('click',()=>{
   if(!ready||busy)return;
   const next=[...points.filter(p=>p.device!==selected()),{device:selected(),column:Number(f.column.value),row:Number(f.row.value)}];
   if(!valid(next)){status.textContent='格子无效，或已被另一台终端占用。';return;}
   points=next;changed();
 });
 f.clearPoint.addEventListener('click',()=>{if(!ready||busy||!place())return;points=points.filter(p=>p.device!==selected());syncFields();changed();});
 f.discard.addEventListener('click',()=>{if(!ready||busy||!dirty)return;points=clone(base);syncFields();changed();});
 f.load.addEventListener('click',()=>void run(false));
 form.addEventListener('submit',e=>{e.preventDefault();if(!f.save.disabled)void run(true);});
 lock();
})();
`
