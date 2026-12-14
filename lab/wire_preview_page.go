package lab

const wirePreviewPage = `<section class="preview" id="setup-template" tabindex="-1"><h2>自定义遥测帧演练</h2>
<p>用合成报文核对设备地址、字节序和字段转换。只做预览，不替换采集设置、不入库、不发送命令。</p>
<form id="wire-preview-form" method="post" autocomplete="off">
<div class="metric-grid">
<label>帧格式 <select name="layout"><option value="v2">V2（总长度、序号）</option><option value="legacy">旧版（按命令定长）</option></select></label>
<label>字节序 <select name="order"><option value="little">小端</option><option value="big">大端</option></select></label>
<label>帧头（两字节 HEX）<input name="head" pattern="[0-9a-fA-F]{4}" maxlength="4" required></label>
<label>帧尾（两字节 HEX）<input name="tail" pattern="[0-9a-fA-F]{4}" maxlength="4" required></label>
<label>设备地址（十进制）<input name="address" type="number" min="1" max="65535" required></label>
<label>命令字（十进制）<input name="command" type="number" min="0" max="65535" required></label>
<label>载荷字数（每字 4 字节）<input name="words" type="number" min="1" max="124" required></label>
</div><p>校验固定为 CRC-16/MODBUS，按所选字节序读取校验值；校验范围止于 CRC 字段之前。</p>
<div data-wire-fields></div>
<template id="wire-field-template"><fieldset><legend>字段</legend><div class="metric-grid">
<label>字段标识 <input data-field="id" pattern="[a-z][a-z0-9_]{0,31}" maxlength="32" required></label>
<label>显示名称 <input data-field="label" maxlength="80" required></label>
<label>所在字（从 1 开始）<input data-field="word" type="number" min="1" max="124" required></label>
<label>类型 <select data-field="kind"><option value="u32">无符号 32 位整数</option><option value="i32">有符号 32 位整数</option><option value="f32">32 位浮点数</option><option value="bool">开关（仅 0/1）</option></select></label>
<label>倍率 <input data-field="scale" type="number" step="any" placeholder="默认 1"></label>
<label>偏移 <input data-field="offset" type="number" step="any" placeholder="默认 0"></label>
<label>单位 <input data-field="unit" maxlength="24"></label>
</div><button type="button" data-wire-remove>移除字段</button></fieldset></template>
<button type="button" name="addField">加一个字段</button>
<label>单帧十六进制报文 <textarea name="hex" maxlength="2048" required></textarea></label>
<button type="button" name="example">载入三字段合成样例</button>
<button type="submit" name="preview">预览字段</button><!-- wire-catalog --></form>
<pre data-wire-result aria-live="polite"></pre></section><!-- wire-ingress-controls -->`

const wireCatalogControls = `<details><summary>保存到本机模板目录</summary>
<p>校验成功后保存第一个版本。不会保存贴入的报文，也不会启动监听或接入设备。</p>
<label>本机操作密钥 <input name="wireKey" type="password" autocomplete="off" maxlength="64"></label>
<button type="submit" name="saveWire">验证并保存模板</button>
<button type="button" name="loadWire">读取已存模板</button>
<pre data-wire-list aria-live="polite"></pre></details>`

const wirePreviewScript = `
{
  const panel=document.querySelector('#wire-preview-form');
  const slots=panel.querySelector('[data-wire-fields]'), template=document.querySelector('#wire-field-template');
  const output=document.querySelector('[data-wire-result]'), send=panel.elements.preview;
  const save=panel.elements.saveWire, load=panel.elements.loadWire, keyBox=panel.elements.wireKey;
  const listing=panel.querySelector('[data-wire-list]');
  let ticket=0;
  function actionKey(){
    const token=keyBox.value.trim();
    keyBox.value='';
    return /^[a-fA-F0-9]{64}$/.test(token)?token:null;
  }
  if(load){load.addEventListener('click',async()=>{
    const key=actionKey();if(key===null){listing.textContent='请输入有效的本机操作密钥';return;}
    load.disabled=true;listing.textContent='正在读取已存模板';
    try{
      const res=await fetch('/api/lab/wire-templates',{headers:{Authorization:'Bearer '+key},cache:'no-store'});
      const rows=await res.json();
      if(!res.ok){listing.textContent=rows.error||'读取失败';return;}
      listing.textContent=rows.length?rows.map(x=>'地址 '+x.address+' · 版本 '+x.revision+' · '+x.fields.map(f=>f.label).join('、')).join('\n'):'尚未保存模板';
    }catch{listing.textContent='模板目录暂不可用';}
    finally{load.disabled=false;}
  });}
  function changed(){
    ticket++;send.disabled=false;
    output.textContent='配置已变更，请重新预览';
  }
  function add(items={}){
    if(slots.children.length>=64)return;
    const row=template.content.cloneNode(true);
    for(const [key,value] of Object.entries(items))row.querySelector('[data-field="'+key+'"]').value=value;
    const kind=row.querySelector('[data-field="kind"]');
    const optional=['scale','offset','unit'].map(key=>row.querySelector('[data-field="'+key+'"]'));
    function toggle(){for(const input of optional)input.disabled=kind.value==='bool';}
    kind.addEventListener('change',toggle);toggle();
    const remove=row.querySelector('[data-wire-remove]');
    remove.addEventListener('click',()=>{remove.closest('fieldset').remove();changed();});
    slots.append(row);
  }
  panel.elements.addField.addEventListener('click',()=>{add();changed();});
  panel.addEventListener('input',changed);
  panel.addEventListener('change',changed);
  panel.elements.example.addEventListener('click',()=>{
    for(const [key,value] of Object.entries({layout:'v2',order:'big',head:'81F1',tail:'E181',address:303,command:42,words:3,
      hex:'81 F1 00 1A 01 2F 00 2A 00 00 FF FF FF F1 41 CC 00 00 00 00 00 01 14 2F E1 81'}))panel.elements[key].value=value;
    slots.replaceChildren();
    add({id:'delta',label:'温差',word:1,kind:'i32',scale:0.5,offset:2,unit:'°C'});
    add({id:'temp',label:'温度',word:2,kind:'f32',unit:'°C'});
    add({id:'running',label:'运行',word:3,kind:'bool'});
    changed();
  });
  panel.addEventListener('submit',async e=>{
    e.preventDefault();
    if(!slots.children.length){output.textContent='请至少添加一个字段';return;}
    const preserving=e.submitter?.name==='saveWire';
    const key=preserving?actionKey():null;
    if(preserving&&key===null){listing.textContent='请输入有效的本机操作密钥';return;}
    const seq=++ticket,v=panel.elements;
    const data={layout:v.layout.value,order:v.order.value,head:v.head.value,tail:v.tail.value,
      address:Number(v.address.value),command:Number(v.command.value),words:Number(v.words.value),hex:v.hex.value,
      fields:[...slots.children].map(el=>{
        const val=k=>el.querySelector('[data-field="'+k+'"]').value.trim();
        const f={id:val('id'),label:val('label'),word:Number(val('word'))-1,kind:val('kind')};
        if(f.kind!=='bool'){
          f.unit=val('unit');
          if(val('scale')!=='')f.scale=Number(val('scale'));
          if(val('offset')!=='')f.offset=Number(val('offset'));
        }
        return f;
      })};
    if(preserving){
      save.disabled=true;listing.textContent='正在校验并保存';
      try{
        const res=await fetch('/api/lab/wire-templates',{method:'POST',cache:'no-store',
          headers:{'Content-Type':'application/json',Authorization:'Bearer '+key},body:JSON.stringify(data)});
        const row=await res.json();
        listing.textContent=res.ok?'已保存地址 '+row.address+' 的模板 v'+row.revision+'，未接入设备':(row.error||'保存未确认');
      }catch{listing.textContent='保存未确认，请读取目录核对';}
      finally{save.disabled=false;}
      return;
    }
    send.disabled=true;output.textContent='正在核对单帧报文';
    try{
      const res=await fetch('/api/mapping/wire-preview',{method:'POST',cache:'no-store',
        headers:{'Content-Type':'application/json'},body:JSON.stringify(data)});
      const view=await res.json();if(seq!==ticket)return;
      if(!res.ok){output.textContent=view.error||'预览失败';return;}
      if(view.mode!=='preview-only'||view.address!==data.address)throw Error();
      output.textContent=['设备 '+view.address+' · 仅预览',...view.values.map(f=>f.label+'：'+String(f.boolean===undefined?f.number:(f.boolean?'开':'关'))+(f.unit?' '+f.unit:''))].join('\n');
    }catch{if(seq===ticket)output.textContent='预览暂不可用';}
    finally{if(seq===ticket)send.disabled=false;}
  });
  add();
}
`
