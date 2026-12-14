package lab

const geoMapEditor = `<section class="preview"><h2>离线经纬度示意（合成坐标）</h2>
<p>与现场网格互不影响。固定 WGS84 合成范围，不加载外部地图或读取 GPS；仅用于验收坐标方向与点位，不作导航。</p>
<form id="geo-map-editor" method="post" autocomplete="off">
<label>操作密钥 <input type="password" data-key autocomplete="off" maxlength="64"></label>
<button type="button" name="load">读取经纬度配置</button>
<div class="metric-grid">
<label>终端 <select name="device" disabled></select></label>
<label>经度（十进制度）<input name="lon" inputmode="decimal" maxlength="12" disabled></label>
<label>纬度（十进制度）<input name="lat" inputmode="decimal" maxlength="12" disabled></label>
</div>
<button type="button" name="assign" disabled>放置或更新点位</button>
<button type="button" name="clear" disabled>标为位置未知</button>
<button type="submit" name="save" disabled>保存经纬度配置</button>
<button type="button" name="discard" disabled>放弃未保存改动</button>
</form>
<p id="geo-map-status" role="status"></p>
<div id="geo-map-plot"></div><ul id="geo-map-list"></ul></section>`

const geoMapScript = `
{
  function geoToGrid(lon,lat,[west,south,east,north]){
    if(!Number.isInteger(lon)||!Number.isInteger(lat)||lon<west||lon>east||lat<south||lat>north)return null;
    return [26+428*(lon-west)/(east-west),18+286*(north-lat)/(north-south)];
  }
  function geoInput(text){
    const parts=/^(\d{1,3})(?:\.(\d{1,6}))?$/.exec(text.trim());
    return parts?Number(parts[1])*1000000+Number((parts[2]??'').padEnd(6,'0')):NaN;
  }
  const form=document.querySelector('#geo-map-editor');
  if(form){
    const f=form.elements,key=form.querySelector('[data-key]'),
      status=document.querySelector('#geo-map-status'),plot=document.querySelector('#geo-map-plot'),
      list=document.querySelector('#geo-map-list');
    const route='/api/lab/geo-map', svgNS='http://www.w3.org/2000/svg';
    const svg=(tag,props={})=>{
      const el=document.createElementNS(svgNS,tag);
      for(const [k,v] of Object.entries(props))el.setAttribute(k,v);
      return el;
    };
    const format=v=>(v/1000000).toFixed(6);
    let bounds=[],devices=[],saved=null,draft=[],dirty=false,busy=false,stale=false;
    function controls(){
      const selected=!!f.device.value&&devices.some(d=>String(d.device)===f.device.value);
      f.load.disabled=busy||dirty;
      f.device.disabled=f.lon.disabled=f.lat.disabled=busy||!saved||stale;
      f.assign.disabled=busy||!saved||!selected||stale;
      f.clear.disabled=f.assign.disabled||!draft.some(p=>String(p.device)===f.device.value);
      f.save.disabled=busy||!dirty||stale;
      f.discard.disabled=busy||!dirty;
    }
    function select(){
      const item=draft.find(p=>String(p.device)===f.device.value);
      f.lon.value=item?format(item.lonE6):'';
      f.lat.value=item?format(item.latE6):'';
      controls();
    }
    function draw(){
      if(!saved){plot.replaceChildren();list.replaceChildren();return;}
      const graphic=svg('svg',{viewBox:'0 0 480 330',role:'img','aria-label':'北在上，东在右，合成地理坐标网格',
        style:'display:block;width:100%;max-width:520px;height:auto'});
      graphic.append(svg('rect',{x:26,y:18,width:428,height:286,fill:'#ecf4ee',stroke:'#7e9c88'}));
      for(let i=1;i<4;i++){
        const x=26+428*i/4, y=18+286*i/4;
        graphic.append(svg('line',{x1:x,x2:x,y1:18,y2:304,stroke:'#ceded2'}),svg('line',{x1:26,x2:454,y1:y,y2:y,stroke:'#ceded2'}));
      }
      const north=svg('text',{x:26,y:13,fill:'#385c48','font-size':11});north.textContent='北 ↑';
      const east=svg('text',{x:414,y:322,fill:'#385c48','font-size':11});east.textContent='东 →';graphic.append(north,east);
      const positions=new Map();
      for(const p of draft){
        const k=p.lonE6+':'+p.latE6;
        const same=positions.get(k)??[];same.push(p);positions.set(k,same);
      }
      for(const same of positions.values()){
        const [x,y]=geoToGrid(same[0].lonE6,same[0].latE6,bounds);
        const pin=svg('circle',{cx:x,cy:y,r:5,fill:'#174a6e',stroke:'white','stroke-width':2});
        const title=svg('title');title.textContent=same.map(x=>'终端 '+x.device).join(' / ');pin.append(title);
        const label=svg('text',{x:x+8,y:y+4,fill:'#123d56','font-size':11});
        if(x>405){label.setAttribute('x',x-8);label.setAttribute('text-anchor','end');}
        label.textContent=same.length===1?String(same[0].device):same.length+' 台';graphic.append(pin,label);
      }
      plot.replaceChildren(graphic);
      list.replaceChildren(...devices.map(d=>{
        const el=document.createElement('li'),p=draft.find(p=>p.device===d.device);
        el.textContent=d.label+'：'+(p?format(p.lonE6)+'°E，'+format(p.latE6)+'°N（手工配置）':'位置未知');
        return el;
      }));
    }
    function changed(){
      draft.sort((a,b)=>a.device-b.device);
      dirty=JSON.stringify(draft)!==JSON.stringify(saved.points);
      draw();controls();status.textContent=dirty?'点位尚未保存。':'与已保存配置一致。';
    }
    function normalize(map,known,extent){
      if(!map||!Number.isInteger(map.revision)||map.revision<0||!Array.isArray(map.points))throw Error('无法读取坐标配置');
      const ids=new Set();
      for(const p of map.points){
        if(ids.has(p.device)||!known.some(x=>x.device===p.device)||!geoToGrid(p.lonE6,p.latE6,extent))throw Error('坐标配置不匹配');
        ids.add(p.device);
      }
      return {...map,points:map.points.slice().sort((a,b)=>a.device-b.device)};
    }
    async function run(write){
      if(busy||(write&&(!dirty||stale))||(!write&&dirty))return;
      const secret=key.value.trim();key.value='';
      if(!/^[0-9a-f]{64}$/i.test(secret)){status.textContent='请输入 64 个十六进制字符的操作密钥。';return;}
      busy=true;controls();
      const init={headers:{Authorization:'Bearer '+secret},cache:'no-store'};
      if(write){
        init.method='POST';init.headers['Content-Type']='application/json';
        init.body=JSON.stringify({revision:saved.revision,points:draft});
      }else{saved=null;draft=[];devices=[];stale=false;draw();}
      try{
        const res=await fetch(route,init),data=await res.json();
        if(!res.ok)throw Error(data.error||'本次请求未确认');
        if(write){
          saved=normalize(data,devices,bounds);
        }else{
          if(!Array.isArray(data.bounds)||data.bounds.length!==4||!data.bounds.every(Number.isInteger)||
            data.bounds[0]>=data.bounds[2]||data.bounds[1]>=data.bounds[3]||!Array.isArray(data.devices))throw Error('底图范围不可用');
          const validated=normalize(data.map,data.devices,data.bounds);
          saved=validated;bounds=data.bounds;devices=data.devices;
          f.device.replaceChildren(new Option('请选择终端',''),...devices.map(d=>new Option(d.label,String(d.device))));
        }
        draft=saved.points.slice();dirty=false;select();draw();
        status.textContent=write?'已保存手工点位。':'合成范围：经度 '+format(bounds[0])+'–'+format(bounds[2])+'，纬度 '+format(bounds[1])+'–'+format(bounds[3])+'。';
      }catch(err){
        if(write){stale=true;status.textContent='保存结果未确认。请放弃草稿并重新读取：'+err.message;}
        else{f.device.replaceChildren();select();status.textContent=err.message;}
      }finally{busy=false;controls();}
    }
    f.device.addEventListener('change',select);
    f.assign.addEventListener('click',()=>{
      if(f.assign.disabled)return;
      const lonE6=geoInput(f.lon.value),latE6=geoInput(f.lat.value),device=Number(f.device.value);
      if(!geoToGrid(lonE6,latE6,bounds)){
        status.textContent='请输入合成范围内的经纬度，最多六位小数。';return;
      }
      draft=[...draft.filter(p=>p.device!==device),{device,lonE6,latE6}];changed();
    });
    f.clear.addEventListener('click',()=>{
      if(f.clear.disabled)return;
      draft=draft.filter(p=>String(p.device)!==f.device.value);changed();select();
    });
    f.discard.addEventListener('click',()=>{
      if(f.discard.disabled)return;
      draft=saved.points.slice();dirty=false;
      if(stale){saved=null;draft=[];devices=[];f.device.replaceChildren();}
      select();draw();status.textContent=stale?'已放弃草稿，请重新读取。':'已恢复到上次读取的配置。';
    });
    f.load.addEventListener('click',()=>run(false));
    form.addEventListener('submit',event=>{event.preventDefault();run(true);});
    controls();
  }
}
`
