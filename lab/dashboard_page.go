package lab

const dashboardEditor = `<section class="preview"><h2>我的设备看板（本机仿真）</h2>
<p>最多六张卡片。指定数据表、字段、终端和时间范围；保存的是配置，不是旧读数。手动刷新计算当前结果。</p>
<form id="dashboard-editor" method="post" autocomplete="off">
<label>操作密钥 <input type="password" maxlength="64" data-key autocomplete="off"></label>
<button name="load" type="button">读取 / 刷新看板</button>
<fieldset><legend>卡片配置</legend>
<label>卡片 <select name="existing" disabled><option value="">新建卡片</option></select></label>
<label>卡片标识 <input name="cardKey" pattern="[a-z][a-z0-9_]{0,23}" maxlength="24" required></label>
<label>显示名称 <input name="label" maxlength="80" required></label>
<label>数据表 <select name="dataset" required></select></label>
<label>数值字段 <select name="column" required></select></label>
<label>终端 <select name="device" required disabled></select></label>
<label>时段 <select name="minutes"><option value="15">最近 15 分钟</option><option value="60">最近 1 小时</option><option value="1440">最近 24 小时</option><option value="0">全部历史</option></select></label>
<label>统计 <select name="metric"><option value="mean">平均值</option><option value="minimum">最小值</option><option value="maximum">最大值</option><option value="samples">样本数量</option></select></label>
<button type="submit" name="save" disabled>保存卡片配置</button></fieldset></form>
<div id="dashboard-layout-tools" hidden>
<p>用前移、后移调整顺序。桌面为两列，可选整行；窄屏自动变单列。调整只影响排版，不改数据配置。</p>
<button id="dashboard-layout-save" type="button" disabled>保存排版</button>
<button id="dashboard-layout-discard" type="button" disabled>放弃排版改动</button></div>
<p id="dashboard-status" role="status"></p><div id="dashboard-display" class="metric-grid dashboard-grid"></div></section>`

const dashboardEditorScript = `
const dashboard=document.querySelector('#dashboard-editor');
if(dashboard){
  const f=dashboard.elements,keyBox=dashboard.querySelector('[data-key]'),
    display=document.querySelector('#dashboard-display'),status=document.querySelector('#dashboard-status');
  const endpoint='/api/lab/dashboard', tools=document.querySelector('#dashboard-layout-tools'),
    saveLayout=document.querySelector('#dashboard-layout-save'),discardLayout=document.querySelector('#dashboard-layout-discard');
  const metrics={mean:'平均值',minimum:'最小值',maximum:'最大值',samples:'样本数量'};
  let tables=[],cards=[],devices=[],busy=false,ready=false,values=[],layoutRevision=0,order=[],baseline=[],dirty=false;
  function redrawOrder(focusKey,action){
    if(!ready)return;
    const focus=[];
    display.replaceChildren(...order.map((placement,index)=>{
      const v=values.find(row=>row.card.key===placement.key);
      const article=document.createElement('article'),heading=document.createElement('h4'),
        metric=document.createElement('p'),detail=document.createElement('small'), controls=document.createElement('div');
      article.className=placement.width===2?'dashboard-wide':'';
      heading.textContent=v.card.label;
      const states={empty:'暂无样本',limit:'筛选范围过大，请缩短时段',unavailable:'当前无法计算'};
      const shown=v.state==='ready'&&v.value!==null?new Intl.NumberFormat('zh-CN',{maximumSignificantDigits:12}).format(v.value):(states[v.state]??'当前无法计算');
      metric.textContent=metrics[v.card.metric]+'：'+shown;
      detail.textContent=(v.card.device?'终端 '+v.card.device:'全部终端')+' · '+(v.card.minutes?v.card.minutes+' 分钟':'全部历史')+
        (v.samples===null?'':' · '+v.samples+' 个样本');
      const button=(label,name,disabled,edit)=>{
        const el=document.createElement('button');
        el.type='button';el.textContent=label;el.disabled=disabled;
        el.setAttribute('aria-label',v.card.label+'：'+label);
        el.addEventListener('click',()=>{if(busy||!ready)return;edit();dirty=JSON.stringify(order)!==JSON.stringify(baseline);redrawOrder(placement.key,name);lock();status.textContent=dirty?'排版尚未保存。':'排版与已保存设置一致。';});
        if(placement.key===focusKey)focus.push({el,name});
        return el;
      };
      controls.className='dashboard-order-buttons';
      controls.append(button('前移','up',index===0,()=>{[order[index-1],order[index]]=[order[index],order[index-1]];}),
        button('后移','down',index===order.length-1,()=>{[order[index+1],order[index]]=[order[index],order[index+1]];}),
        button(placement.width===1?'改为整行':'改为半宽','width',false,()=>{placement.width=placement.width===1?2:1;}));
      article.append(heading,metric,detail,controls);return article;
    }));
    (focus.find(x=>x.name===action&&!x.el.disabled)??focus.find(x=>!x.el.disabled))?.el.focus();
  }
  const knownDevice=v=>v==='0'||devices.some(x=>String(x.device)===v);
  const current=()=>cards.find(x=>x.key===f.existing.value);
  const table=()=>tables.find(x=>x.key===f.dataset.value);
  function lock(){
    f.load.disabled=busy||dirty;
    tools.hidden=!ready||!order.length;
    saveLayout.disabled=busy||!ready||!dirty;discardLayout.disabled=busy||!ready||!dirty;
    for(const el of [f.existing,f.label,f.dataset,f.column,f.device,f.minutes,f.metric])el.disabled=busy||!ready;
    f.cardKey.disabled=busy||!ready||!!current();
    f.save.disabled=busy||dirty||!ready||!f.column.value||!knownDevice(f.device.value)||(!current()&&cards.length>=6);
  }
  function populateFields(oldField){
    const fields=(table()?.columns??[]).filter(c=>c.kind==='number');
    f.column.replaceChildren(...fields.map(c=>new Option(c.label,c.key)));
    if(fields.some(c=>c.key===oldField))f.column.value=oldField;
    lock();
  }
  function populateDevices(device){
    const wanted=String(device);
    const opts=[new Option('全部模拟终端','0'),...devices.map(x=>new Option(x.label,String(x.device)))];
    if(!knownDevice(wanted)){
      const missing=new Option('终端 '+wanted+' 当前不可用',wanted);
      missing.disabled=true;opts.push(missing);
    }
    f.device.replaceChildren(...opts);f.device.value=wanted;
  }
  function populateForm(){
    const c=current();
    f.cardKey.value=c?.key??'';
    f.label.value=c?.label??'';
    if(c)f.dataset.value=c.dataset;
    populateDevices(c?.device??0);f.minutes.value=String(c?.minutes??15);f.metric.value=c?.metric??'mean';
    populateFields(c?.column);
  }
  function render(data){
    cards=data.values.map(v=>v.card);
    const chosen=f.existing.value;
    f.existing.replaceChildren(new Option('新建卡片',''),...cards.map(c=>new Option(c.label+' ['+c.key+']',c.key)));
    if(cards.some(c=>c.key===chosen))f.existing.value=chosen;
    const layout=data.layout;
    if(!layout||!Number.isSafeInteger(layout.revision)||layout.revision<0||!Array.isArray(layout.cards)||
      layout.cards.length!==cards.length||new Set(layout.cards.map(p=>p.key)).size!==cards.length||
      layout.cards.some(p=>!cards.some(c=>c.key===p.key)||(p.width!==1&&p.width!==2)))throw Error('服务器未返回可用排版');
    values=data.values;layoutRevision=layout.revision;
    baseline=layout.cards.map(p=>({key:p.key,width:p.width}));order=baseline.map(p=>({...p}));dirty=false;
    redrawOrder();
    status.textContent=(cards.length?'看板读数截至 '+new Date(data.asOf).toLocaleTimeString():'没有保存的卡片，先新建一张。');
    populateForm();
  }
  async function run(payload,placementOnly=false){
    if(busy||dirty&&!placementOnly)return;
    const key=keyBox.value.trim();keyBox.value='';
    if(!/^[0-9a-f]{64}$/i.test(key)){status.textContent='输入有效的本机操作密钥后再操作';return;}
    busy=true;ready=false;display.replaceChildren();lock();
    const auth={Authorization:'Bearer '+key};
    let saved=false;
    try{
      if(payload){
        const response=await fetch(placementOnly?endpoint+'/layout':endpoint,{method:'POST',headers:{...auth,'Content-Type':'application/json'},body:JSON.stringify(payload)});
        const record=await response.json();
        if(!response.ok)throw Error(record.error);
        saved=true;
      }
      const [r,d,s]=await Promise.all([fetch(endpoint,{headers:auth,cache:'no-store'}),
        fetch('/api/lab/datasets',{headers:auth,cache:'no-store'}),
        fetch('/api/lab/binding-sources',{headers:auth,cache:'no-store'})]);
      if(!r.ok||!d.ok||!s.ok)throw Error('当前无法刷新');
      const installed=await s.json();
      if(!Array.isArray(installed)||installed.length>10||installed.some(x=>!x||!Number.isInteger(x.device)||x.device<1||x.device>65535||typeof x.label!=='string')
          ||new Set(installed.map(x=>x.device)).size!==installed.length)throw Error('终端列表无效');
      devices=installed;
      const data=await r.json();
      tables=await d.json();
      f.dataset.replaceChildren(...tables.map(t=>new Option(t.label,t.key)));
      ready=true;
      render(data);
      if(placementOnly){
        status.textContent='排版已保存。'+status.textContent;
      }else if(payload){
        f.existing.value=payload.key;
        populateForm();
        status.textContent='卡片配置已保存。'+status.textContent;
      }
    }catch(err){
      ready=false;dirty=false;cards=[];tables=[];devices=[];values=[];order=[];baseline=[];f.device.replaceChildren();f.existing.replaceChildren(new Option('新建卡片',''));f.dataset.replaceChildren();f.column.replaceChildren();
      status.textContent=(saved?'已保存配置，但未能刷新读数。':payload?'保存未确认，请先刷新看板。':'看板未加载。')+' '+(err?.message??'');
    }finally{
      busy=false;lock();
      if(payload&&!placementOnly)window.dispatchEvent(new Event('dw-dashboard-card-update'));
    }
  }
  f.load.addEventListener('click',()=>void run(null));
  saveLayout.addEventListener('click',()=>{
    if(!saveLayout.disabled)void run({revision:layoutRevision,cards:order},true);
  });
  discardLayout.addEventListener('click',()=>{
    if(discardLayout.disabled)return;
    order=baseline.map(p=>({...p}));dirty=false;redrawOrder();lock();status.textContent='已放弃未保存的排版。';
    f.load.focus();
  });
  f.existing.addEventListener('change',populateForm);
  f.dataset.addEventListener('change',()=>populateFields(''));
  f.device.addEventListener('change',lock);
  dashboard.addEventListener('submit',event=>{
    event.preventDefault();
    if(f.save.disabled)return;
    const c=current();
    void run({key:c?.key??f.cardKey.value.trim(),label:f.label.value.trim(),revision:c?.revision??0,
      dataset:f.dataset.value,column:f.column.value,device:Number(f.device.value),minutes:Number(f.minutes.value),metric:f.metric.value});
  });
  lock();
}
`
