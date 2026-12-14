package lab

const compareEditor = `<section class="preview"><h2>同一终端的双趋势对照</h2>
<p>用同一段 UTC 时间比较两项读数。两张图时间轴对齐，数值轴各自缩放，不直接比较线条高度。缺测留空。</p>
<form id="compare-editor" method="post" autocomplete="off">
<label>操作密钥 <input type="password" data-key maxlength="64" autocomplete="off"></label>
<button name="load" type="button">读取可用数据源</button>
<div class="metric-grid">
<label>数据源 A <select name="a" required disabled></select></label>
<label>数据源 B <select name="b" required disabled></select></label>
<label>终端 <select name="device" required disabled></select></label>
<label>起始（UTC，含） <input name="start" type="datetime-local" required disabled></label>
<label>截止（UTC，不含） <input name="end" type="datetime-local" required disabled></label>
</div>
<button type="submit" name="compare" disabled>对照趋势</button>
</form>
<p id="compare-status" role="status"></p><div id="compare-output"></div></section>`

const compareEditorScript = `
{
  const form=document.querySelector('#compare-editor');
  if(form){
    const e=form.elements, keyBox=form.querySelector('[data-key]'),
      status=document.querySelector('#compare-status'), output=document.querySelector('#compare-output');
    const settings=[e.a,e.b,e.device,e.start,e.end];
    let options=[],busy=false;
    function locks(){
      e.load.disabled=busy;
      for(const el of settings)el.disabled=busy||options.length<2;
      e.compare.disabled=busy||options.length<2||!e.a.value||!e.b.value||
        e.a.value===e.b.value||!e.device.value;
    }
    async function ask(route,key,payload){
      const headers={Authorization:'Bearer '+key};
      const config={headers,cache:'no-store'};
      if(payload!==undefined){
        headers['Content-Type']='application/json';config.method='POST';config.body=JSON.stringify(payload);
      }
      const response=await fetch(route,config), result=await response.json();
      if(!response.ok)throw Error(result.error||'查询未完成');
      return result;
    }
    for(const el of settings)el.addEventListener('input',()=>{
      output.replaceChildren();status.textContent='条件已变更，请重新对照。';locks();
    });
    async function run(loadOnly){
      if(busy)return;
      output.replaceChildren();
      const key=keyBox.value.trim();keyBox.value='';
      if(!/^[0-9a-f]{64}$/i.test(key)){status.textContent='请输入 64 个十六进制字符的操作密钥。';return;}
      busy=true;locks();status.textContent=loadOnly?'正在读取目录…':'正在读取两组趋势…';
      try{
        if(loadOnly){
          options=[];
          for(const el of [e.a,e.b,e.device])el.replaceChildren();
          const [tables,devices]=await Promise.all([
            ask('/api/lab/datasets',key),ask('/api/lab/binding-sources',key)]);
          options=tables.flatMap(t=>t.columns.filter(c=>c.kind==='number').map(c=>({
            dataset:t.key,column:c.key,label:t.label+' / '+c.label+' ['+t.key+'.'+c.key+']'
          })));
          for(const el of [e.a,e.b]){
            el.append(new Option('请选择数据源',''),...options.map((o,i)=>new Option(o.label,String(i))));
          }
          e.device.append(new Option('请选择一台终端',''),...devices.map(d=>new Option(d.label,String(d.device))));
          status.textContent=options.length<2?'至少需要两个不同的数值数据源。':'请选择两个数值数据源和一台终端。';
        }else{
          const device=Number(e.device.value), from=e.start.value+'Z', to=e.end.value+'Z';
          const span=Date.parse(to)-Date.parse(from);
          if(!(span>0&&span<=7*24*3600*1000))throw Error('请填写有效的起止 UTC 时间，最长七天。');
          const chosen=[options[Number(e.a.value)],options[Number(e.b.value)]];
          if(!e.a.value||!e.b.value||!Number.isInteger(device)||device<1||!chosen[0]||!chosen[1]||chosen[0]===chosen[1])throw Error('请选择同一终端的两个不同数据源。');
          const snapshots=new Map();
          for(const o of chosen){
            if(!snapshots.has(o.dataset)){
              const page=await ask('/api/lab/datasets/query',key,{filter:{dataset:o.dataset,device,from:new Date(from).toISOString(),to:new Date(to).toISOString()},limit:1});
              snapshots.set(o.dataset,page.snapshot);
            }
          }
          const [a,b]=chosen.map(o=>({snapshot:snapshots.get(o.dataset),column:o.column}));
          const result=await ask('/api/lab/datasets/compare',key,{a,b});
          const charts=result.sources.map((source,i)=>{
            const part=document.createElement('article'),heading=document.createElement('h3'),
              body=document.createElement('div');
            heading.textContent=(i===0?'A · ':'B · ')+chosen[i].label;
            renderDeviceTrend(body,source.trend);part.append(heading,body);return part;
          });
          output.replaceChildren(...charts);
          status.textContent='终端 '+result.device+' · 同一 UTC 窗口 · 各数据源独立取快照。';
        }
      }catch(err){status.textContent=err.message||'读取失败，未显示部分结果。';}
      finally{busy=false;locks();}
    }
    e.load.addEventListener('click',()=>run(true));
    form.addEventListener('submit',event=>{event.preventDefault();run(false);});
    locks();
  }
}
`
