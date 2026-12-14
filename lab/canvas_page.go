package lab

const canvasEditor = `<section class="preview" id="free-canvas" aria-labelledby="canvas-title"><h2 id="canvas-title">自由画布（本机仿真）</h2>
<p>从上面的设备看板挑选已保存卡片。桌面可拖动卡片，或点选后填写坐标；窄屏按位置顺序显示，仍可用坐标调整。</p>
<div id="canvas-tools"><label>操作密钥 <input type="password" maxlength="64" data-canvas-key autocomplete="off"></label>
<button type="button" data-canvas-load>读取 / 刷新画布</button>
<div data-canvas-editor hidden>
<label>加入卡片 <select data-canvas-source></select></label><button type="button" data-canvas-add>加入草稿</button>
<fieldset data-canvas-fields hidden><legend>调整选中卡片</legend>
<div class="canvas-inputs"><label>左 X <input type="number" min="0" max="84" step="1" required data-geometry="x"></label>
<label>上 Y <input type="number" min="0" max="50" step="1" required data-geometry="y"></label>
<label>宽 <input type="number" min="16" max="100" step="1" required data-geometry="width"></label>
<label>高 <input type="number" min="10" max="60" step="1" required data-geometry="height"></label></div>
<p data-canvas-binding></p>
<button type="button" data-canvas-rebind hidden>确认采用当前卡片来源</button>
<button type="button" data-canvas-remove>从画布移除</button></fieldset>
<button type="button" data-canvas-save disabled>保存画布</button>
<button type="button" data-canvas-discard disabled>放弃草稿</button>
</div><p role="status" data-canvas-status></p>
<p data-canvas-asof hidden></p><div class="canvas-board" role="group" aria-label="画布卡片" data-canvas-board hidden></div></div></section>`

const canvasEditorStyle = `
.canvas-inputs{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,8em),1fr));gap:8px}
.canvas-inputs input{display:block;width:100%}
.canvas-board{position:relative;aspect-ratio:5/3;border:1px solid #aec3ca;border-radius:8px;background:#f2f7f8;margin-top:14px;overflow:hidden}
.canvas-board button{position:absolute;box-sizing:border-box;inset:var(--cy) auto auto var(--cx);width:var(--cw);height:var(--ch);overflow:auto;text-align:left;background:#fff;color:#172c39;border:1px solid #aec3ca;border-radius:6px;padding:4px 7px;overflow-wrap:anywhere;line-height:1.2}
.canvas-board button span{display:block}
.canvas-board button[data-canvas-movable]{cursor:grab}
.canvas-board button[data-drag-state]{cursor:grabbing;user-select:none;z-index:1}
.canvas-board button[data-drag-state=valid]{outline:2px dashed #176a79;outline-offset:-3px}
.canvas-board button[data-drag-state=blocked]{outline:2px dashed #a6342a;outline-offset:-3px}
.canvas-board button[aria-pressed=true]{border:2px solid #176a79;background:#e6f4f5}
.canvas-board button:focus-visible{outline:2px solid #172c39;outline-offset:-4px}
.canvas-board.canvas-invalid{aspect-ratio:auto;display:grid;gap:6px;padding:8px}
.canvas-board.canvas-invalid button{position:static;inset:auto;width:100%;height:auto;min-height:44px}
@media(max-width:620px){.canvas-board button[data-canvas-movable]{cursor:pointer}.canvas-board{aspect-ratio:auto;display:grid;gap:6px;padding:8px}.canvas-board button{position:static;inset:auto;width:100%;height:auto;min-height:44px}}
`

const canvasEditorScript = `
{
const canvas=document.querySelector('#canvas-tools');
if(canvas){
  const at=name=>canvas.querySelector('[data-canvas-'+name+']'),
    key=at('key'),load=at('load'),editor=at('editor'),source=at('source'),add=at('add'),
    fields=at('fields'),binding=at('binding'),rebind=at('rebind'),remove=at('remove'),
    save=at('save'),discard=at('discard'),board=at('board'),status=at('status'),stamp=at('asof');
  const endpoint='/api/lab/dashboard/canvas', keys=['x','y','width','height'],
    geometry=Object.fromEntries(keys.map(k=>[k,fields.querySelector('[data-geometry="'+k+'"]')]));
  let prior=null,draft=[],cards=[],readings=[],selected='',busy=false,conflict=false,asOf='',catalogEpoch=0,drag=null;
  const card=k=>cards.find(c=>c.key===k), tile=()=>draft.find(t=>t.key===selected);
  const dirty=()=>prior!==null&&JSON.stringify(prior.tiles)!==JSON.stringify(draft);
  const valid=t=>keys.every(k=>Number.isInteger(t[k]))&&t.x>=0&&t.y>=0&&t.width>=16&&t.height>=10&&t.x+t.width<=100&&t.y+t.height<=60;
  const overlaps=(a,b)=>a.x<b.x+b.width&&b.x<a.x+a.width&&a.y<b.y+b.height&&b.y<a.y+a.height;
  const positionsOK=ts=>ts.every((t,i)=>valid(t)&&!ts.slice(0,i).some(u=>u.key===t.key||overlaps(u,t)));
  const sourcesOK=()=>draft.every(t=>card(t.key)?.revision===t.cardRevision);
  const copy=ts=>ts.map(t=>({...t}));
  const lineFor=t=>{
    const c=card(t.key);
    if(c?.revision!==t.cardRevision)return '来源已变化，未显示读数';
    const v=readings.find(r=>r.key===t.key)?.reading;
    if(v?.card?.key!==t.key||v.card.revision!==t.cardRevision)return '保存并刷新后显示读数';
    if(v.state==='ready'&&Number.isFinite(v.value))return new Intl.NumberFormat('zh-CN',{maximumSignificantDigits:12}).format(v.value);
    return ({empty:'暂无样本',limit:'请缩短时段',unavailable:'当前无法计算'})[v.state]??'当前无法计算';
  };
  const narrow=window.matchMedia('(max-width: 620px)');
  function drawPosition(el,t){
    el.style.setProperty('--cx',t.x+'%');el.style.setProperty('--cy',(t.y/60*100)+'%');
  }
  function stopDrag(){
    const d=drag;if(!d)return;
    drag=null;
    drawPosition(d.el,d.tile);d.el.removeAttribute('data-drag-state');
    if(d.el.hasPointerCapture(d.id))d.el.releasePointerCapture(d.id);
  }
  function installDrag(el,t){
    let swallowClick=false;
    el.addEventListener('pointerdown',e=>{
      if(drag)return;
      swallowClick=false;
      if(busy||conflict||narrow.matches||e.pointerType!=='mouse'||!e.isPrimary||e.button!==0)return;
      if(!board.clientWidth||!board.clientHeight)return;
      try{el.setPointerCapture(e.pointerId);}catch{return;}
      drag={el,tile:t,id:e.pointerId,x:e.clientX,y:e.clientY,
        width:board.clientWidth,height:board.clientHeight,moved:false,candidate:null};
    });
    function preview(e){
      const d=drag;
      if(!d||d.el!==el||d.id!==e.pointerId)return;
      if(narrow.matches||d.width!==board.clientWidth||d.height!==board.clientHeight){stopDrag();return;}
      const dx=e.clientX-d.x,dy=e.clientY-d.y;
      if(!Number.isFinite(dx)||!Number.isFinite(dy)){stopDrag();return;}
      if(!d.moved&&Math.hypot(dx,dy)<6)return;
      d.moved=true;swallowClick=true;
      const x=Math.max(0,Math.min(100-t.width,t.x+Math.round(dx/d.width*100)));
      const y=Math.max(0,Math.min(60-t.height,t.y+Math.round(dy/d.height*60)));
      const next={...t,x,y};
      d.candidate=draft.every(u=>u===t||!overlaps(u,next))?next:null;
      el.setAttribute('data-drag-state',d.candidate?'valid':'blocked');
      drawPosition(el,d.candidate??t);
    }
    el.addEventListener('pointermove',preview);
    el.addEventListener('pointerup',e=>{
      preview(e);
      const d=drag;if(!d||d.el!==el||d.id!==e.pointerId)return;
      stopDrag();
      if(!d.moved)return;
      if(!d.candidate){
        status.textContent='卡片会重叠，位置未改。';return;
      }
      t.x=d.candidate.x;t.y=d.candidate.y;selected=t.key;changed(true,true);
    });
    for(const type of ['pointercancel','lostpointercapture'])el.addEventListener(type,e=>{
      if(drag?.el===el&&drag.id===e.pointerId)stopDrag();
    });
    return e=>{
      if(!swallowClick||!e?.detail)return false;
      swallowClick=false;return true;
    };
  }
  function render(syncInputs=false,focusField=false,focusTile=false){
    stopDrag();
    const current=tile(), available=cards.filter(c=>!draft.some(t=>t.key===c.key)), chosen=source.value, ok=positionsOK(draft);
    editor.hidden=prior===null;board.hidden=prior===null||!draft.length;
    stamp.hidden=prior===null||!asOf||conflict;stamp.textContent='画布读数截至 '+asOf;
    board.className='canvas-board'+(ok?'':' canvas-invalid');
    load.disabled=busy||dirty();save.disabled=busy||conflict||!dirty()||!ok||!sourcesOK();discard.disabled=busy||!dirty();
    source.replaceChildren(new Option('请选择已保存卡片',''),...available.map(c=>new Option(c.label+' ['+c.key+']',c.key)));
    if(available.some(c=>c.key===chosen))source.value=chosen;
    source.disabled=busy||conflict||!available.length;add.disabled=source.disabled||!source.value||draft.length>=6||!ok;
    fields.hidden=!current;remove.disabled=busy||conflict||!current;
    const c=current&&card(current.key), changed=current&&c?.revision!==current.cardRevision;
    rebind.hidden=!changed||!c;rebind.disabled=busy||conflict;
    binding.textContent=current?(changed?('该卡片来源已变更。'+(c?'当前为「'+c.label+'」，表 '+c.dataset+'，字段 '+c.column+'，'+(c.device?'终端 '+c.device:'全部模拟终端')+'。':'卡片已不可用。')+'核对后确认采用新来源，或移除卡片。'):'正在编辑：'+(c?.label??current.key)):'';
    for(const k of keys){
      geometry[k].disabled=busy||conflict||!current;
      if(syncInputs&&current)geometry[k].value=current[k]===null?'':String(current[k]);
    }
    let restore;
    const ordered=[...draft].sort((a,b)=>(a.y??0)-(b.y??0)||(a.x??0)-(b.x??0));
    board.replaceChildren(...ordered.map(t=>{
      const el=document.createElement('button'),label=document.createElement('span'),value=document.createElement('span');
      el.type='button';el.disabled=busy;el.setAttribute('aria-pressed',String(t.key===selected));
      const hit=card(t.key);
      label.textContent=hit?.revision===t.cardRevision?hit.label:t.key;
      value.textContent=lineFor(t);
      if(ok){
        drawPosition(el,t);
        el.style.setProperty('--cw',t.width+'%');el.style.setProperty('--ch',(t.height/60*100)+'%');
      }
      el.append(label,value);
      const canDrag=ok&&!busy&&!conflict&&hit?.revision===t.cardRevision;
      if(canDrag)el.setAttribute('data-canvas-movable','');
      const ignoreClick=canDrag?installDrag(el,t):()=>false;
      el.addEventListener('click',e=>{if(!ignoreClick(e)){selected=t.key;render(true,!conflict,conflict);}});
      if(t.key===selected)restore=el;
      return el;
    }));
    if(focusField)geometry.x.focus();
    if(focusTile)restore?.focus();
  }
  function changed(syncInputs=false,focusTile=false){
    status.textContent=!positionsOK(draft)?'卡片超出边界、太小或重叠；修正后才能保存。':
      !sourcesOK()?'处理来源已变化的卡片后才能保存。':dirty()?'草稿未保存。':'与已保存画布一致。';
    render(syncInputs,false,focusTile);
  }
  function accept(data){
    const p=data?.layout;
    if(data?.width!==100||data?.height!==60||!p||!Number.isSafeInteger(p.revision)||p.revision<0||
      !Array.isArray(p.tiles)||p.tiles.length>6||p.tiles.some(t=>!t||!valid(t)||typeof t.key!=='string'||!Number.isSafeInteger(t.cardRevision)||t.cardRevision<1)||
      !positionsOK(p.tiles)||!Array.isArray(data.cards)||data.cards.length>6||data.cards.some(c=>!c||typeof c.key!=='string'||typeof c.label!=='string'||!Number.isSafeInteger(c.revision)||c.revision<1)||
      new Set(data.cards.map(c=>c.key)).size!==data.cards.length||!Array.isArray(data.readings)||data.readings.some(r=>!r||typeof r.key!=='string'))throw Error('画布返回格式无效');
    prior={revision:p.revision,tiles:copy(p.tiles)};draft=copy(p.tiles);cards=data.cards;readings=data.readings;
    asOf=new Date(data.asOf).toLocaleTimeString();conflict=false;
    if(!tile())selected='';
  }
  async function run(writing=false){
    if(busy||(writing?save.disabled:load.disabled))return;
    const secret=key.value.trim();
    key.value='';
    if(!/^[0-9a-f]{64}$/i.test(secret)){status.textContent='请输入有效的本机操作密钥。';return;}
    busy=true;render();const epoch=catalogEpoch,headers={Authorization:'Bearer '+secret};let confirmed=false;
    try{
      if(writing){
        const r=await fetch(endpoint,{method:'POST',headers:{...headers,'Content-Type':'application/json'},body:JSON.stringify({revision:prior.revision,tiles:draft})});
        if(!r.ok){
          if(r.status===409){conflict=true;readings=[];status.textContent='版本冲突，草稿保留。放弃草稿后重新读取。';return;}
          throw Error('未确认保存。');
        }
        confirmed=true;
      }
      const r=await fetch(endpoint,{headers,cache:'no-store'});
      if(!r.ok)throw Error('无法读取画布。');
      const data=await r.json();
      if(epoch!==catalogEpoch)throw Error('卡片配置已变化。');
      accept(data);
      status.textContent=(writing?'画布已保存。':'')+(draft.length?'读数截至 '+asOf:'画布为空，可加入已保存卡片。');
    }catch{
      readings=[];conflict=writing||prior!==null;
      status.textContent=confirmed?'画布已保存，但刷新失败。放弃本地草稿后重新读取。':
        writing?'未确认保存。草稿已保留，请放弃后重新读取实际状态。':'无法读取画布，未显示旧读数。';
    }finally{busy=false;render(true);}
  }
  load.addEventListener('click',()=>void run());
  save.addEventListener('click',()=>void run(true));
  discard.addEventListener('click',()=>{
    if(discard.disabled)return;
    draft=copy(prior.tiles);if(!tile())selected='';render(true);
    status.textContent=conflict?'已放弃草稿。请重新读取画布。':'已放弃草稿。';
  });
  source.addEventListener('change',()=>{add.disabled=source.disabled||!source.value||draft.length>=6||!positionsOK(draft);});
  add.addEventListener('click',()=>{
    if(add.disabled)return;
    const c=card(source.value);if(!c||draft.some(t=>t.key===c.key))return;
    const t={key:c.key,cardRevision:c.revision,x:0,y:0,width:25,height:15};
    let placed=false;
    for(let y=0;y<=45&&!placed;y++)for(let x=0;x<=75;x++){
      t.x=x;t.y=y;if(draft.every(u=>!overlaps(u,t))){placed=true;break;}
    }
    if(!placed){status.textContent='没有足够的空位，请先缩小或移动已有卡片。';return;}
    draft.push(t);selected=t.key;changed();render(true,true);
  });
  remove.addEventListener('click',()=>{
    if(remove.disabled)return;
    draft=draft.filter(t=>t.key!==selected);selected='';changed();source.focus();
  });
  rebind.addEventListener('click',()=>{
    if(rebind.disabled||rebind.hidden||!tile())return;
    const c=card(selected);if(!c)return;
    tile().cardRevision=c.revision;changed();geometry.x.focus();
  });
  for(const k of keys)geometry[k].addEventListener('input',()=>{
    if(geometry[k].disabled||!tile())return;
    const n=geometry[k].valueAsNumber;tile()[k]=Number.isInteger(n)?n:null;changed();
  });
  window.addEventListener('dw-dashboard-card-update',()=>{
    catalogEpoch++;
    if(prior===null)return;
    readings=[];conflict=true;
    status.textContent=dirty()?'看板卡片可能已变化。草稿保留，请放弃后重新读取画布。':'看板卡片可能已变化，请重新读取画布。';
    render(true);
  });
  for(const type of ['blur','resize'])window.addEventListener(type,stopDrag);
  window.addEventListener('keydown',e=>{
    if(e.key==='Escape'&&drag){e.preventDefault();stopDrag();}
  });
  window.addEventListener('beforeunload',event=>{if(dirty()){event.preventDefault();event.returnValue='';}});
  render();
}
}
`
