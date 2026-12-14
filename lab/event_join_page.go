package lab

const eventPairEditor = `<section class="preview"><h2>关联同一次上报</h2>
<p>选择同一台设备的两张自建表。只连同一条原始上报的记录，不按相似数值或相同时间猜测。每张表本次最多 500 条。CSV 导出当前显示的结果，空值留空，0 按实测值导出。</p>
<form id="event-pair-editor" method="post" autocomplete="off">
<label>操作密钥 <input type="password" data-key maxlength="64" autocomplete="off"></label>
<button name="load" type="button">读取关联数据源</button>
<div class="metric-grid">
<label>表 A / 数值字段 <select name="left" required disabled></select></label>
<label>表 B / 数值字段 <select name="right" required disabled></select></label>
<label>终端 <select name="device" required disabled></select></label>
<label>起始（UTC，含） <input name="from" type="datetime-local" required disabled></label>
<label>截止（UTC，不含） <input name="to" type="datetime-local" required disabled></label>
</div><button name="run" type="submit" disabled>读取关联结果</button> <button name="export" type="button" disabled>导出本次结果 CSV</button></form>
<p id="event-pair-status" role="status"></p><div id="event-pair-result" style="overflow:auto"></div></section>`

const eventPairScript = `
{
  const form=document.querySelector('#event-pair-editor');
  if(form){
    const f=form.elements,key=form.querySelector('[data-key]'),status=document.querySelector('#event-pair-status'),
      result=document.querySelector('#event-pair-result');
    let sources=[],busy=false,csv=null;
    const selection=el=>el.value===''?null:sources[Number(el.value)];
    function lock(){
      const a=selection(f.left),b=selection(f.right);
      f.load.disabled=busy;f.export.disabled=busy||csv===null;
      for(const el of [f.left,f.right,f.device,f.from,f.to])el.disabled=busy||sources.length<2;
      f.run.disabled=busy||!a||!b||a.dataset===b.dataset||!f.device.value||!f.from.value||!f.to.value;
    }
    async function read(url,secret,value){
      const init={headers:{Authorization:'Bearer '+secret},cache:'no-store'};
      if(value!==undefined){
        init.method='POST';init.headers['Content-Type']='application/json';init.body=JSON.stringify(value);
      }
      const res=await fetch(url,init),data=await res.json();
      if(!res.ok)throw Error(data.error||'读取失败');
      return data;
    }
    for(const el of [f.left,f.right,f.device,f.from,f.to])el.addEventListener('input',()=>{
      csv=null;result.replaceChildren();status.textContent='条件已变更，请重新读取。';lock();
    });
    function render(data,a,b){
      // Use only schema keys in CSV headings, never user-supplied labels.
      const ident=s=>typeof s==='string'&&/^[a-z][a-z0-9_]{0,23}$/.test(s);
      const timestamp=s=>typeof s==='string'&&/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,6})?Z$/.test(s);
      const number=v=>v===null||Number.isFinite(v);
      const count=n=>Number.isInteger(n)&&n>=0&&n<=500;
      if(![a.dataset,a.column,b.dataset,b.column].every(ident)||!count(data.leftRows)||!count(data.rightRows)||
          data.pairs.length>Math.min(data.leftRows,data.rightRows)||
          !data.pairs.every(p=>p&&timestamp(p.at)&&number(p.left)&&number(p.right)))
        throw Error('关联结果格式不正确，未生成 CSV。');
      const lines=[['received_at_utc','device','A_'+a.dataset+'.'+a.column,'B_'+b.dataset+'.'+b.column].join(',')];
      for(const p of data.pairs)lines.push([p.at,data.device,p.left??'',p.right??''].join(','));
      const summary='表 A '+data.leftRows+' 条、表 B '+data.rightRows+' 条；共同上报 '+data.pairs.length+' 条。';
      status.textContent=summary+(data.pairs.length?'':' 不用相同时间的记录补齐。');
      if(!data.pairs.length)return;
      const create=tag=>document.createElement(tag),table=create('table'),head=create('thead'),tr=create('tr'),body=create('tbody');
      for(const label of ['入库时间 (UTC)',a.label,b.label]){
        const cell=create('th');cell.textContent=label;tr.append(cell);
      }
      head.append(tr);
      for(const p of data.pairs){
        const row=create('tr');
        for(const value of [p.at,p.left,p.right]){
          const cell=create('td');cell.textContent=value===null?'未记录':String(value);row.append(cell);
        }
        body.append(row);
      }
      table.append(head,body);result.replaceChildren(table);
      csv=lines.join('\r\n')+'\r\n';
    }
    async function run(loadOnly){
      if(busy||!loadOnly&&f.run.disabled)return;
      csv=null;result.replaceChildren();lock();
      const secret=key.value.trim();key.value='';
      if(!/^[0-9a-f]{64}$/i.test(secret)){status.textContent='请输入 64 个十六进制字符的操作密钥。';return;}
      busy=true;lock();status.textContent='正在读取…';
      try{
        if(loadOnly){
          sources=[];for(const el of [f.left,f.right,f.device])el.replaceChildren();
          const [tables,devices]=await Promise.all([read('/api/lab/datasets',secret),read('/api/lab/binding-sources',secret)]);
          sources=tables.flatMap(t=>t.columns.filter(c=>c.kind==='number').map(c=>({
            dataset:t.key,column:c.key,label:t.label+' / '+c.label+' ['+t.key+'.'+c.key+']'
          })));
          for(const el of [f.left,f.right])el.replaceChildren(new Option('请选择数据源',''),...sources.map((o,i)=>new Option(o.label,String(i))));
          f.device.replaceChildren(new Option('请选择终端',''),...devices.map(d=>new Option(d.label,String(d.device))));
          status.textContent='请选择不同表中的数值字段。';
        }else{
          const a=selection(f.left),b=selection(f.right),device=Number(f.device.value);
          const from=Date.parse(f.from.value+'Z'),to=Date.parse(f.to.value+'Z');
          if(!a||!b||a.dataset===b.dataset||!Number.isInteger(device)||device<=0||!(to>from&&to-from<=86400000))
            throw Error('请选择两个不同的表及不超过 24 小时的有效 UTC 时段。');
          const choose=o=>({dataset:o.dataset,column:o.column});
          const data=await read('/api/lab/datasets/event-pairs',secret,{device,from:new Date(from).toISOString(),
            to:new Date(to).toISOString(),left:choose(a),right:choose(b)});
          if(data.device!==device||!Array.isArray(data.pairs))throw Error('结果与终端不匹配');
          render(data,a,b);
        }
      }catch(e){status.textContent=e.message||'读取失败，不显示替代结果。';}
      finally{busy=false;lock();}
    }
    f.export.addEventListener('click',()=>{
      if(busy||csv===null)return;
      const url=URL.createObjectURL(new Blob([csv],{type:'text/csv;charset=utf-8'}));
      const a=document.createElement('a');a.href=url;a.download='deviceworkbench-event-pairs.csv';
      try{document.body.append(a);a.click();}
      finally{a.remove();setTimeout(()=>URL.revokeObjectURL(url),1000);}
    });
    f.load.addEventListener('click',()=>run(true));
    form.addEventListener('submit',e=>{e.preventDefault();run(false);});
    lock();
  }
}
`
