package lab

const simControlEditor = `<section class="preview" id="setup-receipt" tabindex="-1"><h2>模拟控制验收</h2>
<p>只测试固定绑定的 101 号模拟指示灯。不会连接真机，202 号旧协议终端没有模拟控制绑定。刷新不会发送指令。</p>
<form id="sim-control" method="post" autocomplete="off">
<label>操作密钥 <input data-key type="password" autocomplete="off" maxlength="64" required></label>
<button type="button" name="load">读取状态</button>
<label>目标开关 <select name="value"><option value="on">开</option><option value="off">关</option></select></label>
<label>模拟情景 <select name="scenario"><option value="normal">正常回执</option><option value="missing">不返回回执</option><option value="mismatch">回执数值不匹配</option></select></label>
<button type="submit" name="send" disabled>提交模拟指令</button>
</form><p id="sim-control-status" role="status"></p></section>`

const simControlScript = `
const simForm=document.querySelector('#sim-control');
if(simForm){
  const simStatus=document.querySelector('#sim-control-status'), simKey=simForm.querySelector('[data-key]');
  let simView=null, simBusy=false, simPoll=0, keyRev=0;
  function simLocks(){
    simForm.elements.load.disabled=simBusy;
    simForm.elements.send.disabled=simBusy||!simView||simView.state==='pending';
  }
  function renderSimView(view){
    simView=view;
    const target=view.requested?'开':'关', id=view.sequence?' #'+view.sequence:'';
    if(view.state==='pending'){
      simStatus.textContent='模拟指令'+id+'已受理：'+target+'，等待模拟回执';
      simPoll=setTimeout(listSimView,350);
    }else if(view.state==='applied'){
      simStatus.textContent='模拟指令'+id+'已验证：'+(view.observed?'开':'关')+'（不代表真机执行）';
    }else if(view.state==='unknown'){
      simStatus.textContent='模拟指令'+id+'结果未知：没有匹配的回执；未重发';
    }else{
      simStatus.textContent='101 号模拟指示灯尚未提交指令';
    }
  }
  async function sendSimView(input){
    if(simBusy)return;
    clearTimeout(simPoll);
    simBusy=true;
    simLocks();
    const rev=keyRev;
    try{
      const headers={Authorization:'Bearer '+simKey.value.trim()};
      if(input)headers['Content-Type']='application/json';
      const response=await fetch('/api/lab/simulated-control',{
        cache:'no-store',method:input?'POST':'GET',headers,body:input?JSON.stringify(input):undefined
      });
      const data=await response.json();
      if(rev!==keyRev)return;
      if(!response.ok)throw Error(data.error);
      renderSimView(data);
    }catch(err){
      if(rev!==keyRev)return;
      simView=null;
      simStatus.textContent=input?'未能确认本次提交，请先读取状态，不要重复提交。':'读取失败：'+(err?.message||'请检查连接和密钥');
    }finally{
      simBusy=false;
      simLocks();
    }
  }
  function listSimView(){void sendSimView(null);}
  simKey.addEventListener('input',()=>{
    keyRev++;
    clearTimeout(simPoll);
    simView=null;
    simStatus.textContent='请重新读取模拟状态。';
    simLocks();
  });
  simForm.elements.load.addEventListener('click',listSimView);
  simForm.addEventListener('submit',event=>{
    event.preventDefault();
    if(simBusy||!simView||simView.state==='pending')return;
    void sendSimView({binding:'101-indicator',device:101,token:simView.token,
      on:simForm.elements.value.value==='on',scenario:simForm.elements.scenario.value});
  });
  simLocks();
}
`
