package lab

const columnEditor = `<section class="preview"><h2>编辑自建表字段（本机仿真）</h2>
<p>可以增设可空字段，或只修改显示名称。旧记录不会补值、删除或改类型。保存后请重新查询再翻页或导出。</p>
<form id="column-editor" method="post" autocomplete="off">
<label>操作密钥 <input data-key type="password" autocomplete="off" maxlength="64"></label>
<button type="button" name="load">载入数据表</button>
<label>数据表 <select name="table" required></select></label>
<label>操作 <select name="action"><option value="add">添加一个字段</option><option value="label">修改显示名称</option></select></label>
<label data-new-key>新字段标识 <input name="newKey" pattern="[a-z][a-z0-9_]{0,23}" maxlength="24" required></label>
<label data-known-key hidden>已有字段 <select name="knownKey" disabled></select></label>
<label>字段显示名称 <input name="label" maxlength="80" required></label>
<label data-kind>类型 <select name="kind"><option value="number">数值</option><option value="boolean">开关</option><option value="text">文本</option></select></label>
<button type="submit" name="save" disabled>保存字段变更</button>
</form><p id="column-editor-status" role="status"></p><ul id="column-list"></ul></section>`

const columnEditorScript = `
const columnForm=document.querySelector('#column-editor');
if(columnForm){
  const f=columnForm.elements,keyBox=columnForm.querySelector('[data-key]'),
    status=document.querySelector('#column-editor-status'),list=document.querySelector('#column-list');
  const types={number:'数值',boolean:'开关',text:'文本'};
  let catalog=[],busy=false;
  const chosen=()=>catalog.find(x=>x.key===f.table.value);
  const isAdd=()=>f.action.value==='add';
  function lock(){
    const table=chosen(), add=isAdd();
    for(const control of [f.load,f.table,f.action,f.label])control.disabled=busy;
    f.newKey.disabled=busy||!add;f.knownKey.disabled=busy||add;f.kind.disabled=busy||!add;
    f.save.disabled=busy||!table||(add?table.columns.length>=12:!f.knownKey.value);
    columnForm.querySelector('[data-new-key]').hidden=!add;
    columnForm.querySelector('[data-known-key]').hidden=add;
    columnForm.querySelector('[data-kind]').hidden=!add;
  }
  function reflect(keep){
    const row=chosen(),prev=keep?f.knownKey.value:'';
    f.knownKey.replaceChildren(...(row?.columns??[]).map(x=>new Option(x.label+' ['+x.key+']',x.key)));
    if(prev&&row?.columns.some(x=>x.key===prev))f.knownKey.value=prev;
    list.replaceChildren(...(row?.columns??[]).map(c=>{
      const entry=document.createElement('li');entry.textContent=c.label+' ['+c.key+'] · '+(types[c.kind]??c.kind);return entry;
    }));
    f.label.value=isAdd()?'':(row?.columns.find(x=>x.key===f.knownKey.value)?.label??'');
    lock();
  }
  function identify(){const key=keyBox.value.trim();keyBox.value='';return /^[0-9a-f]{64}$/i.test(key)?key:null;}
  async function edit(payload){
    if(busy)return;
    const key=identify();
    if(!key){status.textContent='请输入有效的本机操作密钥';return;}
    busy=true;lock();
    const headers={Authorization:'Bearer '+key};
    try{
      if(payload)headers['Content-Type']='application/json';
      const res=await fetch(payload?'/api/lab/dataset-columns':'/api/lab/datasets',{
        cache:'no-store',method:payload?'POST':'GET',headers,body:payload?JSON.stringify(payload):undefined
      });
      const data=await res.json();
      if(!res.ok){
        if(res.status===409||res.status>=500){
          catalog=[];f.table.replaceChildren();reflect(false);
        }
        throw Error(data.error);
      }
      if(payload){
        catalog=catalog.map(d=>d.key===payload.dataset?data:d);
        reflect(true);
        f.newKey.value='';
        status.textContent='已保存字段版本 '+data.revision+'；请重新查询再翻页或导出。';
      }else{
        const prev=f.table.value;
        catalog=data;
        f.table.replaceChildren(...data.map(d=>new Option(d.label,d.key)));
        if(data.some(d=>d.key===prev))f.table.value=prev;
        reflect(false);
        status.textContent=data.length?'选择表后可添加字段或改显示名称。':'还没有自建表。';
      }
    }catch(err){
      status.textContent=(payload?'未确认字段变更，请重新读取数据表。':'读取失败。')+(err?.message?' '+err.message:'');
      // A lost response may have committed. Require a fresh CAS version.
      if(payload){catalog=[];f.table.replaceChildren();reflect(false);}
    }finally{busy=false;lock();}
  }
  f.load.addEventListener('click',()=>void edit(null));
  f.table.addEventListener('change',()=>reflect(false));
  f.action.addEventListener('change',()=>reflect(true));
  f.knownKey.addEventListener('change',()=>reflect(true));
  columnForm.addEventListener('submit',event=>{
    event.preventDefault();
    const row=chosen(),add=isAdd();
    if(busy||!row||f.save.disabled)return;
    void edit({dataset:row.key,expectedRevision:row.revision,action:f.action.value,column:{
      key:add?f.newKey.value.trim():f.knownKey.value,label:f.label.value.trim(),...(add?{kind:f.kind.value}:{})}});
  });
  lock();
}
`
