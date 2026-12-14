package lab

import (
	"context"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

// Ingress counters are scoped to the current listener and never assert target-table results.
type labWireHealth struct {
	Transport            string     `json:"transport"`
	Address              uint16     `json:"address"`
	Persisted            uint64     `json:"persisted"`
	Rejected             uint64     `json:"rejected"`
	Failed               uint64     `json:"failed"`
	Unserved             uint64     `json:"unserved"`
	LastPersistedFrameAt *time.Time `json:"lastPersistedFrameAt"`
}

func knownFrameTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (b *Bench) labHealth(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, false) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 1300*time.Millisecond)
	defer cancel()
	state := struct {
		Database       string          `json:"database"`
		Ingest         string          `json:"ingest"`
		Readers        string          `json:"readers"`
		ReaderScopes   int             `json:"readerScopes"`
		VerifiedScopes int             `json:"verifiedScopes"`
		Custom         []labWireHealth `json:"custom"`
	}{"unavailable", "awaiting_samples", "disabled", 0, 0, make([]labWireHealth, 0, 2)}
	if b.pg.LabConnectionAvailable(ctx) {
		state.Database = "reachable"
	}
	// This snapshot does not assert recent writes just because SQL connects.
	b.mu.RLock()
	stopped := b.storageErr != nil
	observedThisRun := b.demoAccepted == 3
	now := time.Now()
	deviceA, a := b.observed.latest[101]
	deviceB, other := b.observed.latest[202]
	if tcp := b.wireTCP; tcp != nil {
		state.Custom = append(state.Custom, labWireHealth{"tcp", tcp.address, tcp.accepted.Load(), tcp.rejected.Load(), tcp.failed.Load(), tcp.unserved.Load(), knownFrameTime(tcp.lastAcceptedAt)})
	}
	if udp := b.wireUDP; udp != nil {
		state.Custom = append(state.Custom, labWireHealth{"udp", udp.address, udp.accepted.Load(), udp.rejected.Load(), udp.failed.Load(), 0, knownFrameTime(udp.lastAcceptedAt)})
	}
	b.mu.RUnlock()
	if stopped {
		state.Ingest = "stopped"
	} else if state.Database == "reachable" && observedThisRun && a && other &&
		now.Sub(deviceA.At) < 4*time.Second && now.Sub(deviceB.At) < 4*time.Second {
		state.Ingest = "recent_demo_samples"
	}
	if len(b.viewers) > 0 {
		state.Readers = "unavailable"
		unique := make(map[readerScope]bool)
		for _, viewer := range b.viewers {
			scope := *viewer.scope
			if unique[scope] {
				continue
			}
			unique[scope] = true
			state.ReaderScopes++
			if b.pg.ProbeLabViewer(ctx, storage.LabQuery{Dataset: scope.Dataset, Device: scope.Device}) {
				state.VerifiedScopes++
			}
		}
		if state.ReaderScopes == state.VerifiedScopes {
			state.Readers = "ready"
		}
	}
	status := http.StatusServiceUnavailable
	if state.Database == "reachable" && state.Ingest == "recent_demo_samples" && state.Readers != "unavailable" {
		status = http.StatusOK
	}
	jsonReply(w, status, state)
}

const labHealthEditor = `<section class="preview" id="setup-health" tabindex="-1"><h2>本机运行检查</h2>
<p>分开检查连接、内置模拟、自定义监听和只读授权。自定义计数和时间只统计本次监听。历史入库时间不代表终端当前在线，也不代表已写入指定自建表。不发送控制命令，也不修复数据。</p>
<form id="lab-health-form" method="post" autocomplete="off"><label>本机操作密钥 <input type="password" name="key" maxlength="64" required></label><button>检查运行状态</button></form>
<p id="lab-health-output" role="status"></p>
<script>
(()=>{const form=document.querySelector('#lab-health-form'), out=document.querySelector('#lab-health-output');
 const view={reachable:'数据库可连接',unavailable:'不可用',awaiting_samples:'未确认近期写入',stopped:'内置采集已停止，先排查再重启',recent_demo_samples:'两台内置模拟终端有近期入库记录',ready:'已授权',disabled:'未启用'};
 let version=0;form.elements.key.addEventListener('input',()=>{version++;out.textContent='';});
 form.addEventListener('submit',async event=>{event.preventDefault();const stamp=++version;const key=form.elements.key.value.trim();
 if(!/^[0-9a-f]{64}$/i.test(key)){out.textContent='请输入有效的本机操作密钥';return;}
 out.textContent='正在检查…';
 try{const r=await fetch('/api/lab/health',{headers:{Authorization:'Bearer '+key},cache:'no-store'});
 if(r.status===401){if(stamp===version)out.textContent='操作密钥未通过验证';return;}
 if(r.status!==200&&r.status!==503)throw Error();
 const h=await r.json();if(stamp!==version)return;
 if(!Object.hasOwn(view,h.database)||!Object.hasOwn(view,h.ingest)||!Object.hasOwn(view,h.readers)||!Number.isInteger(h.verifiedScopes)||!Number.isInteger(h.readerScopes))throw Error();
 const count=v=>Number.isSafeInteger(v)&&v>=0;
 const utc=s=>typeof s==='string'&&/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(s)&&Number.isFinite(Date.parse(s));
 if(!Array.isArray(h.custom)||h.custom.length>2||new Set(h.custom.map(d=>d?.transport)).size!==h.custom.length||
    !h.custom.every(d=>d&&(d.transport==='tcp'||d.transport==='udp')&&Number.isInteger(d.address)&&d.address>0&&d.address<=65535&&
      [d.persisted,d.rejected,d.failed,d.unserved].every(count)&&
      (d.persisted===0?d.lastPersistedFrameAt===null:utc(d.lastPersistedFrameAt))))throw Error();
 const listeners=h.custom.length?h.custom.map(d=>{
   const label=d.failed?'存在入库失败':d.rejected||d.unserved?'存在拒收或未处理':d.persisted?'已收到并入库':'监听中，尚无入库记录';
   return d.transport.toUpperCase()+' '+d.address+' '+label+'（入库 '+d.persisted+'，拒收 '+d.rejected+'，失败 '+d.failed+
     (d.transport==='tcp'?'，未接入会话 '+d.unserved:'')+'）'+(d.lastPersistedFrameAt?' · 最近已入库上报时间（UTC） '+d.lastPersistedFrameAt:'');
 }).join('；'):'无自定义监听';
 out.textContent='连接：'+view[h.database]+'；入库：'+view[h.ingest]+'；只读：'+view[h.readers]+(h.readerScopes?'（'+h.verifiedScopes+'/'+h.readerScopes+' 个范围）':'')+'。自定义监听：'+listeners+'。';
 }catch{if(stamp===version)out.textContent='无法完成本次检查';}});})();
</script></section>`
