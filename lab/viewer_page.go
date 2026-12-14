package lab

const viewerPage = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>DeviceWorkbench · 只读终端</title>
<style>body{background:#f3f7f8;color:#152b36;font:16px system-ui;margin:0 auto;padding:24px;max-width:900px}section{background:#fff;padding:20px;border:1px solid #cad9dd;border-radius:12px;margin:16px 0}h1,h2{margin:0 0 12px}label{display:block;margin:10px 0}input,button,select{box-sizing:border-box;font:inherit;padding:8px;margin:4px;max-width:100%}.result{overflow:auto}td,th{white-space:nowrap;padding:6px 12px;text-align:left;border-bottom:1px solid #dde5e7}table{border-collapse:collapse;width:100%}small{color:#415863}[hidden]{display:none}</style></head><body>
<h1>终端只读查询</h1><small>本机实验。只可查询授权终端，不可修改配置或控制设备。</small>
<section><form id="reader-unlock" autocomplete="off">
<label>本机只读密钥 <input type="password" name="key" maxlength="64" autocomplete="off" spellcheck="false" required></label>
<button type="submit" name="open">读取授权范围</button></form>
<button id="reader-lock" disabled>退出只读</button><p id="reader-status" role="status"></p></section>
<section id="reader-panel" hidden><h2 id="reader-scope"></h2>
<form id="reader-query">
<label>起始（UTC，含） <input type="datetime-local" name="from"></label>
<label>截止（UTC，不含） <input type="datetime-local" name="to"></label>
<fieldset><legend>可选数值条件</legend>
<label>筛选字段 <select name="filterColumn" disabled></select></label>
<label>条件 <select name="filterOp" disabled><option value="eq">等于</option><option value="ge">大于或等于</option>
<option value="le">小于或等于</option><option value="missing">未记录</option></select></label>
<label>数值 <input type="number" name="filterValue" step="any" inputmode="decimal" disabled></label>
<label>排序字段 <select name="sortColumn" disabled></select></label>
<label>方向 <select name="sortDir" disabled><option value="asc">升序</option><option value="desc">降序</option></select></label>
<small>首次查询后可选字段。不筛选则留空；排序留空时按时间倒序。</small></fieldset>
<button name="query">查询</button><button type="button" name="more" disabled>下一页</button>
<button type="button" name="save" disabled>导出本次筛选</button>
<label>数值字段 <select name="column" disabled></select></label>
<button type="button" name="trend" disabled>查看趋势</button><small>趋势需要起止时间，最长七天。</small>
</form><div class="result" id="reader-rows"></div><div id="reader-trend"></div></section>
<script>` + trendChartScript + `
{
  const by=id=>document.getElementById(id), unlock=by('reader-unlock').elements, form=by('reader-query'), f=form.elements;
  const notice=by('reader-status'), panel=by('reader-panel'), lockButton=by('reader-lock'), rows=by('reader-rows'), trend=by('reader-trend');
  let key='', scope=null, snapshot='', next='', busy=false, generation=0, numeric=[];
  const utc=s=>s.length===16?s+':00Z':s+'Z';
  const bounded=()=>f.from.value&&f.to.value&&Date.parse(utc(f.to.value))>Date.parse(utc(f.from.value))&&
    Date.parse(utc(f.to.value))-Date.parse(utc(f.from.value))<=7*86400000;
  const filterFields=[f.filterColumn,f.filterOp,f.filterValue,f.sortColumn,f.sortDir];
  const filters=()=>{
    const selected=v=>numeric.some(c=>c.key===v);
    const result={};
    if(f.filterColumn.value){
      const column=f.filterColumn.value,operator=f.filterOp.value;
      if(!selected(column)||!['eq','ge','le','missing'].includes(operator))return null;
      result.number={column,operator};
      if(operator!=='missing'){
        const text=f.filterValue.value.trim(), value=Number(text);
        if(!text||!Number.isFinite(value))return null;
        result.number.value=value;
      }
    }
    if(f.sortColumn.value){
      const column=f.sortColumn.value,direction=f.sortDir.value;
      if(!selected(column)||!['asc','desc'].includes(direction))return null;
      result.sort={column,direction};
    }
    return result;
  };
  function loadNumeric(columns){
    numeric=columns.filter(c=>c.kind==='number');
    for(const [el,label] of [[f.filterColumn,'不筛选'],[f.sortColumn,'按时间倒序']]){
      const previous=el.value;
      el.replaceChildren(new Option(label,''),...numeric.map(c=>new Option(c.label,c.key)));
      if(numeric.some(c=>c.key===previous))el.value=previous;
    }
  }
  const update=()=>{
    unlock.open.disabled=busy||!!scope;unlock.key.disabled=busy||!!scope;lockButton.disabled=!busy&&!key;
    panel.hidden=!scope;
    for(const el of [f.query,f.from,f.to])el.disabled=busy||!scope;
    f.query.disabled=f.query.disabled||filters()===null;
    f.filterColumn.disabled=f.sortColumn.disabled=busy||!scope||!numeric.length;
    f.filterOp.disabled=f.filterColumn.disabled||!f.filterColumn.value;
    f.filterValue.disabled=f.filterOp.disabled||f.filterOp.value==='missing';
    f.sortDir.disabled=f.sortColumn.disabled||!f.sortColumn.value;
    f.more.disabled=busy||!scope||!next;
    f.save.disabled=busy||!scope||!snapshot;
    f.column.disabled=f.save.disabled||!f.column.options.length;
    f.trend.disabled=f.column.disabled||!f.column.value||!bounded();
  };
  const clear=()=>{snapshot='';next='';rows.replaceChildren();trend.replaceChildren();f.column.replaceChildren();};
  const leave=()=>{
    generation++;key='';scope=null;busy=false;unlock.key.value='';f.from.value='';f.to.value='';f.filterValue.value='';f.filterOp.value='eq';f.sortDir.value='asc';loadNumeric([]);clear();update();
  };
  function render(data,refresh){
    const table=document.createElement('table'), header=table.createTHead().insertRow(), body=table.createTBody();
    for(const name of ['终端','入库时间 (UTC)',...data.columns.map(x=>x.label)]){
      const th=document.createElement('th');th.textContent=name;header.append(th);
    }
    for(const row of data.rows){
      const tr=body.insertRow();
      for(const value of [row.device,row.at,...row.values])tr.insertCell().textContent=value===null?'空值':String(value);
    }
    rows.replaceChildren(table);snapshot=data.snapshot;next=data.next??'';
    if(refresh){
      loadNumeric(data.columns);
      f.column.replaceChildren(...numeric.map(x=>new Option(x.label,x.key)));
    }
    notice.textContent='共 '+data.total+' 条，本页 '+data.rows.length+' 条。';
  }
  async function run(action){
    if(busy)return;
    if(action==='scope'){
      key=unlock.key.value.trim();unlock.key.value='';
      if(!/^[0-9a-f]{64}$/i.test(key)){key='';notice.textContent='请输入有效的本机只读密钥';return;}
    }else if(!scope||!key){return;}
    const current=++generation;
    const headers={Authorization:'Bearer '+key};
    let body=null, endpoint=action;
    if(action==='query'){
      const chosen=filters();
      if(!chosen)return;
      body={filter:{dataset:scope.dataset,device:scope.device,...chosen,...(f.from.value?{from:utc(f.from.value)}:{}),...(f.to.value?{to:utc(f.to.value)}:{})},limit:25};
      clear();
    }
    if(action==='next'){endpoint='query';body={cursor:next,limit:25};}
    if(action==='export')body={snapshot};
    if(action==='trend'){body={snapshot,column:f.column.value};trend.replaceChildren();}
    busy=true;update();notice.textContent='正在读取…';
    try{
      const r=await fetch('/api/viewer/'+endpoint,{cache:'no-store',
        headers:body?{...headers,'Content-Type':'application/json'}:headers,
        ...(body?{method:'POST',body:JSON.stringify(body)}:{})});
      const data=action==='export'&&r.ok?await r.blob():await r.json();
      if(current!==generation)return;
      if(!r.ok){
        if(r.status===401)leave();else if(r.status===409)clear();
        notice.textContent=data.error??'未读取到数据';
        return;
      }
      if(action==='scope'){
        scope=data;by('reader-scope').textContent='终端 '+scope.device+' / '+scope.dataset;
        notice.textContent='已读取授权。点击查询查看数据。';
      }else if(action==='export'){
        const a=document.createElement('a'),url=URL.createObjectURL(data);
        a.href=url;a.download='deviceworkbench-view.csv';document.body.append(a);a.click();a.remove();
        setTimeout(()=>URL.revokeObjectURL(url),1000);notice.textContent='同筛选 CSV 已生成。';
      }else if(action==='trend'){
        renderDeviceTrend(trend,data);notice.textContent='趋势来自本次筛选，缺测不连线。';
      }else{render(data,action==='query');}
    }catch{
      if(current===generation){if(action==='scope')leave();notice.textContent='未能读取，未显示替代数据。';}
    }finally{
      if(current===generation){busy=false;update();}
    }
  }
  by('reader-unlock').addEventListener('submit',e=>{e.preventDefault();if(!unlock.open.disabled)run('scope');});
  lockButton.addEventListener('click',()=>{leave();notice.textContent='已退出只读。';});
  form.addEventListener('submit',e=>{e.preventDefault();if(!f.query.disabled)run('query');});
  f.more.addEventListener('click',()=>{if(!f.more.disabled)run('next');});
  f.save.addEventListener('click',()=>{if(!f.save.disabled)run('export');});
  f.trend.addEventListener('click',()=>{if(!f.trend.disabled)run('trend');});
  f.column.addEventListener('change',()=>{trend.replaceChildren();update();});
  for(const input of [f.from,f.to,...filterFields])input.addEventListener('input',()=>{
    clear();notice.textContent='查询条件已改，请重新查询。';update();
  });
  update();
}
</script></body></html>`
