package lab

const wireIngressControls = `<section class="preview" id="setup-listener" tabindex="-1"><h2>启动自定义采集（仅本机仿真）</h2>
<p>选已保存的模板，再显式启动。只监听 127.0.0.1 的临时端口，不向设备发命令。停止不会删除已存的映射或历史。</p>
<form id="wire-ingress-controls" method="post" autocomplete="off">
<label>操作密钥 <input data-key type="password" autocomplete="off" maxlength="64"></label>
<button type="button" name="refresh">读取模板与采集状态</button>
<label>已保存的模板 <select name="target" required disabled></select></label>
<button type="submit" name="start" disabled>启动所选仿真采集</button>
<button type="button" name="halt" disabled>停止所选仿真采集</button>
<label id="setup-submit" tabindex="-1">合成上报样本 <textarea name="sampleHex" maxlength="2048" disabled></textarea></label>
<button type="button" name="sample" disabled>手动送出一帧</button>
<small>只送到选中终端的本机接收端。送出不代表已入库，请刷新查询确认。</small></form>
<p role="status" id="wire-ingress-status"></p><ul id="wire-ingress-active"></ul></section>`

const wireIngressControlsScript = `
{
  const f=document.querySelector('#wire-ingress-controls');
  if(f){
    const fields=f.elements,keyBox=f.querySelector('[data-key]'),
      status=document.querySelector('#wire-ingress-status'),list=document.querySelector('#wire-ingress-active');
    const root='/api/lab/wire-ingress', pathFor={v2:'tcp',legacy:'udp'};
    let catalog=[], active=[], busy=false;
    const template=()=>catalog.find(x=>String(x.address)===fields.target.value);
    const running=()=>active.find(x=>String(x.address)===fields.target.value);
    const lock=()=>{
      fields.refresh.disabled=busy;
      fields.target.disabled=busy||catalog.length===0;
      const t=template();
      fields.start.disabled=busy||!t||active.some(x=>x.transport===pathFor[t.layout]);
      fields.halt.disabled=busy||!running();
      fields.sampleHex.disabled=fields.halt.disabled;
      fields.sample.disabled=fields.halt.disabled||!fields.sampleHex.value.trim();
    };
    const paint=()=>{
      const chosen=fields.target.value;
      fields.target.replaceChildren(new Option('选择模板',''),
        ...catalog.map(x=>new Option(x.address+' / '+pathFor[x.layout].toUpperCase(),String(x.address))));
      if(catalog.some(x=>String(x.address)===chosen))fields.target.value=chosen;
      list.replaceChildren(...active.map(x=>{
        const row=document.createElement('li');
        row.textContent=x.address+' / '+x.transport.toUpperCase()+'：'+x.endpoint+'（写入 '+x.persisted+'，拒收 '+x.rejected+'，失败 '+x.failed+'）';
        return row;
      }));
    };
    async function run(action){
      if(busy||action==='start'&&fields.start.disabled||action==='stop'&&fields.halt.disabled||action==='sample'&&fields.sample.disabled)return;
      const t=template(), old=running(), secret=keyBox.value.trim(), hex=fields.sampleHex.value.trim();
      keyBox.value='';
      if(!/^[0-9a-f]{64}$/i.test(secret)){status.textContent='请输入有效的本机操作密钥';return;}
      busy=true;lock();
      const auth={Authorization:'Bearer '+secret};
      async function json(url,body){
        const response=await fetch(url,{cache:'no-store',headers:body?{...auth,'Content-Type':'application/json'}:auth,
          ...(body?{method:'POST',body:JSON.stringify(body)}:{})});
        const data=await response.json();
        if(!response.ok)throw Error(data.error||'状态未能确认');
        return data;
      }
      let changed=false;
      try{
        if(action==='start'){await json(root+'/start',{address:t.address});changed=true;}
        if(action==='stop'){await json(root+'/stop',{address:old.address,instance:old.instance});changed=true;}
        if(action==='sample'){
          const result=await json(root+'/sample',{address:old.address,instance:old.instance,hex});
          if(result.state!=='sent'||result.persistence!=='unconfirmed')throw Error('无法确认发送状态');
          fields.sampleHex.value='';changed=true;
        }
        const [saved,tcp,udp]=await Promise.all([json('/api/lab/wire-templates'),json(root+'?transport=tcp'),json(root+'?transport=udp')]);
        catalog=saved.filter(x=>x.layout==='v2'||x.layout==='legacy');
        active=[tcp,udp].filter(x=>x.active===true);
        paint();
        status.textContent=changed?(action==='start'?'已启动本机仿真采集。':action==='stop'?'已停止；历史数据保留。':
          '已送出一帧。入库尚未确认，请重新查询。'):
          (catalog.length?'状态已读取，请选择模板。':'还没有已保存的合成模板。');
      }catch(error){
        catalog=[];active=[];fields.sampleHex.value='';paint();
        status.textContent=(changed?'操作已受理，状态未能刷新。':'状态未确认。')+' '+(error?.message??'')+' 请重新读取。';
      }finally{busy=false;lock();}
    }
    fields.refresh.addEventListener('click',()=>run('refresh'));
    fields.target.addEventListener('change',()=>{fields.sampleHex.value='';lock();});
    fields.sampleHex.addEventListener('input',lock);
    fields.sample.addEventListener('click',()=>run('sample'));
    fields.halt.addEventListener('click',()=>run('stop'));
    f.addEventListener('submit',e=>{e.preventDefault();run('start');});
    lock();
  }
}
`
