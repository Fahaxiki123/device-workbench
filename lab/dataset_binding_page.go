package lab

const bindingEditorScript = `
const binder=document.querySelector('#dataset-binder');
if(binder){
  const bindingKey=binder.querySelector('[data-key]'), f=binder.elements,
    targets=binder.querySelector('[data-links]'), status=document.querySelector('#binding-status');
  let tables=[], profiles=[], current=null, busy=false;
  const selected=()=>tables.find(t=>t.key===f.table.value);
  const profile=()=>profiles.find(x=>x.device===Number(f.device.value));
  const editable=()=>[...targets.querySelectorAll('select')];
  function locks(){
    f.loadTargets.disabled=busy;f.table.disabled=busy||!tables.length;f.device.disabled=busy||!profiles.length;
    f.inspect.disabled=busy||!selected()||!profile();
    editable().forEach(el=>el.disabled=busy);
    f.bind.disabled=busy||!current||!editable().some(el=>el.value);
  }
  function invalidate(message){
    current=null;targets.replaceChildren();status.textContent=message;locks();
  }
  function render(){
    targets.replaceChildren();
    if(!current||!selected()||!profile()){locks();return;}
    for(const col of selected().columns){
      if(col.kind==='text')continue;
      const link=current.fields.find(x=>x.column===col.key), wrapper=document.createElement('label');
      if(link){
        const field=profile().fields.find(x=>x.id===link.field);
        wrapper.textContent=col.label+' ← '+(field?.label??link.field)+'（已绑定，保留）';
      }else{
        const select=document.createElement('select'), sources=profile().fields.filter(field=>(field.kind==='bool')===(col.kind==='boolean'));
        wrapper.textContent=col.label+' ';
        select.dataset.column=col.key;
        select.append(new Option(sources.length?'不添加映射':'暂无可映射的同类字段',''));
        for(const field of sources)select.append(new Option(field.label+' · '+field.id,field.id));
        select.addEventListener('change',locks);
        wrapper.append(select);
      }
      targets.append(wrapper);
    }
    locks();
  }
  function token(){
    const value=bindingKey.value.trim();bindingKey.value='';
    if(!/^[0-9a-f]{64}$/i.test(value)){status.textContent='请输入 64 个十六进制字符的操作密钥';return null;}
    return value;
  }
  async function run(action){
    if(busy)return;
    const key=token();
    if(!key)return;
    busy=true;locks();
    const auth={Authorization:'Bearer '+key};
    const dataset=f.table.value, device=Number(f.device.value);
    const route='/api/lab/dataset-bindings';
    try{
      if(action==='load'){
        invalidate('正在读取数据表和终端字段');
        const [t,p]=await Promise.all([
          fetch('/api/lab/datasets',{headers:auth,cache:'no-store'}),
          fetch('/api/lab/binding-sources',{headers:auth,cache:'no-store'})
        ]);
        if(!t.ok||!p.ok)throw Error('无法读取表和字段');
        [tables,profiles]=await Promise.all([t.json(),p.json()]);
        f.table.replaceChildren(new Option('请选择目标表',''),...tables.map(x=>new Option(x.label,x.key)));
        f.device.replaceChildren(new Option('请选择终端',''),...profiles.map(x=>new Option(x.label,String(x.device))));
        if(profiles.some(x=>x.device===device))f.device.value=String(device);
        if(tables.some(x=>x.key===dataset))f.table.value=dataset;
        status.textContent=!tables.length?'先创建一张自建表':!profiles.length?'没有可映射的终端':'明确选择目标表和终端，再读取它们的映射';
      }else if(action==='inspect'){
        if(!selected()||!profile())throw Error('请明确选择目标表和终端');
        invalidate('正在读取所选终端的映射');
        const url=route+'?'+new URLSearchParams({dataset,device:String(device)});
        const res=await fetch(url,{headers:auth,cache:'no-store'});
        if(!res.ok&&res.status!==404)throw Error((await res.json()).error);
        current=res.ok?await res.json():{dataset,device,revision:0,fields:[]};
        if(current.dataset!==dataset||current.device!==device)throw Error('返回映射和所选终端不一致');
        render();
        status.textContent=current.revision?'已有映射已锁定；只可为未绑定列添加来源':'尚未绑定，选择源字段后可创建';
      }else{
        if(!current||current.dataset!==dataset||current.device!==device)throw Error('请重新读取所选终端');
        const fields=editable().filter(el=>el.value).map(el=>({column:el.dataset.column,field:el.value}));
        if(!fields.length)throw Error('至少选择一个新字段');
        const existing=current.revision>0;
        const payload={dataset,device,fields,...(existing?{expectedRevision:current.revision}:{})};
        const res=await fetch(existing?route+'/extend':route,{method:'POST',body:JSON.stringify(payload),
          headers:{...auth,'Content-Type':'application/json'}});
        if(!res.ok)throw Error((await res.json()).error);
        current=await res.json();
        if(current.dataset!==dataset||current.device!==device)throw Error('返回映射和所选终端不一致');
        render();status.textContent='映射版本 '+current.revision+' 已保存，只影响后续样本';
      }
    }catch(err){
      if(action==='load'){
        tables=[];profiles=[];
        f.table.replaceChildren(new Option('未读取目标表',''));f.device.replaceChildren(new Option('未读取终端',''));
      }
      invalidate((action==='save'?'未确认保存，请重新读取映射。':'读取失败。')+(err?.message?' '+err.message:''));
    }finally{busy=false;locks();}
  }
  f.table.addEventListener('change',()=>invalidate('目标表已切换，请读取这个终端的映射'));
  f.device.addEventListener('change',()=>invalidate('终端已切换，请读取实际绑定'));
  f.loadTargets.addEventListener('click',()=>void run('load'));
  f.inspect.addEventListener('click',()=>{if(!f.inspect.disabled)void run('inspect');});
  binder.addEventListener('submit',e=>{e.preventDefault();if(!f.bind.disabled)void run('save');});
  locks();
}
`
