// Package lab glues the codec to loopback-only TCP/UDP and a synthetic status API.
// This is not a production listener: there is no device auth or control dispatch.
package lab

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fahaxiki123/device-workbench/mapping"
	"github.com/Fahaxiki123/device-workbench/protocol"
	"github.com/Fahaxiki123/device-workbench/storage"
)

type Reading struct {
	Projection mapping.Projection `json:"projection"`
	Device     uint16             `json:"device"`
	Route      string             `json:"route"`
	Value      uint32             `json:"value"`
	Samples    uint64             `json:"samples"`
	At         time.Time          `json:"at"`
}

type Bench struct {
	profiles     *mapping.Registry
	operator     *operatorGate
	viewers      []datasetAccess
	simControl   *simControl
	mu           sync.RWMutex
	observed     observations
	journal      *journal
	pg           *storage.LabDB
	storageErr   error
	demoAccepted uint8
	tcp          net.Listener
	udp          *net.UDPConn
	http         net.Listener
	server       *http.Server
	closing      chan struct{}
	once         sync.Once
	wireUDP      *labWireUDP
	wireTCP      *labWireTCP
}

func codec(v protocol.Version) *protocol.Codec {
	c, err := protocol.New(protocol.Config{Version: v, Head: [2]byte{0xa5, 0x5a}, Tail: [2]byte{13, 10},
		CRC: protocol.CRC16Modbus, LegacyWords: map[uint16]int{7: 1}})
	if err != nil {
		panic(err)
	}
	return c
}

func Start(ctx context.Context) (*Bench, error) {
	return StartWithJournal(ctx, "")
}

// StartWithJournal optionally saves synthetic observations to a local file.
// Production or shared storage must use a separate database implementation.
func StartWithJournal(ctx context.Context, path string) (*Bench, error) {
	return start(ctx, path, nil, nil, nil)
}

func start(ctx context.Context, path string, pg *storage.LabDB, operator *operatorGate, viewers []datasetAccess) (*Bench, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		tcp.Close()
		return nil, err
	}
	web, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		tcp.Close()
		udp.Close()
		return nil, err
	}
	j, initial, err := openJournal(path)
	if err != nil {
		tcp.Close()
		udp.Close()
		web.Close()
		return nil, err
	}
	profiles := benchProfiles()
	if pg != nil {
		loaded, readErr := pg.ActiveProfiles(ctx)
		if readErr == nil {
			profiles, readErr = mapping.NewRegistryFromActive(loaded)
		}
		if readErr != nil {
			tcp.Close()
			udp.Close()
			web.Close()
			return nil, errors.New("could not restore PostgreSQL mapping profiles")
		}
		initial, err = pgInitial(ctx, pg)
		if err != nil {
			tcp.Close()
			udp.Close()
			web.Close()
			return nil, errors.New("could not restore PostgreSQL history")
		}
	}
	b := &Bench{profiles: profiles, observed: initial, journal: j, pg: pg, operator: operator, viewers: viewers, tcp: tcp, udp: udp, http: web, closing: make(chan struct{})}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/readings", b.demoAccess(false, b.readings))
	mux.HandleFunc("GET /api/history", b.demoAccess(false, b.history))
	mux.HandleFunc("GET /api/mapping/profiles", b.demoAccess(false, func(w http.ResponseWriter, r *http.Request) { jsonReply(w, 200, b.profiles.List()) }))
	mux.HandleFunc("POST /api/mapping/preview", b.demoAccess(true, b.mappingPreview))
	mux.HandleFunc("POST /api/mapping/wire-preview", b.wirePreview)
	mux.HandleFunc("GET /api/mapping/example", b.mappingExample)
	if len(viewers) > 0 {
		mux.HandleFunc("GET /viewer", b.serveViewerPage)
		mux.HandleFunc("GET /api/viewer/scope", b.viewerScope)
		mux.HandleFunc("POST /api/viewer/query", b.scopedRead(b.queryDatasetAs))
		mux.HandleFunc("POST /api/viewer/export", b.scopedRead(b.exportDatasetAs))
		mux.HandleFunc("POST /api/viewer/summary", b.scopedRead(b.summarizeDatasetAs))
		mux.HandleFunc("POST /api/viewer/trend", b.scopedRead(b.trendDatasetAs))
	}
	html := page
	if operator != nil {
		b.simControl = newSimControl()
		mux.HandleFunc("GET /api/lab/health", b.labHealth)
		mux.HandleFunc("GET /api/lab/wire-templates", b.listWireTemplates)
		mux.HandleFunc("POST /api/lab/wire-templates", b.saveWireTemplate)
		mux.HandleFunc("GET /api/lab/wire-ingress", b.wireIngressStatus)
		mux.HandleFunc("POST /api/lab/wire-ingress/start", b.startWireIngress)
		mux.HandleFunc("POST /api/lab/wire-ingress/stop", b.stopWireIngress)
		mux.HandleFunc("POST /api/lab/wire-ingress/sample", b.sendWireSample)
		mux.HandleFunc("GET /api/lab/simulated-control", b.simulatedControlStatus)
		mux.HandleFunc("POST /api/lab/simulated-control", b.submitSimulatedControl)
		mux.HandleFunc("POST /api/mapping/activate", b.activateMapping)
		mux.HandleFunc("GET /api/lab/datasets", b.listDatasets)
		mux.HandleFunc("POST /api/lab/datasets", b.createDataset)
		mux.HandleFunc("POST /api/lab/dataset-columns", b.changeDatasetColumn)
		mux.HandleFunc("GET /api/lab/binding-sources", b.listBindingSources)
		mux.HandleFunc("GET /api/lab/dataset-bindings", b.readDatasetBinding)
		mux.HandleFunc("POST /api/lab/dataset-bindings", b.saveDatasetBinding)
		mux.HandleFunc("POST /api/lab/dataset-bindings/extend", b.extendDatasetBinding)
		mux.HandleFunc("POST /api/lab/datasets/query", b.queryDataset)
		mux.HandleFunc("GET /api/lab/query-presets", b.readQueryPresets)
		mux.HandleFunc("POST /api/lab/query-presets", b.saveQueryPreset)
		mux.HandleFunc("POST /api/lab/datasets/export", b.exportDataset)
		mux.HandleFunc("POST /api/lab/datasets/summary", b.summarizeDataset)
		mux.HandleFunc("POST /api/lab/datasets/trend", b.trendDataset)
		mux.HandleFunc("POST /api/lab/datasets/compare", b.compareDatasetTrends)
		mux.HandleFunc("POST /api/lab/datasets/event-pairs", b.eventPairs)
		mux.HandleFunc("GET /api/lab/dashboard", b.readDashboard)
		mux.HandleFunc("POST /api/lab/dashboard", b.saveDashboard)
		mux.HandleFunc("POST /api/lab/dashboard/layout", b.saveDashboardLayout)
		mux.HandleFunc("GET /api/lab/dashboard/canvas", b.readCanvas)
		mux.HandleFunc("POST /api/lab/dashboard/canvas", b.saveCanvas)
		mux.HandleFunc("GET /api/lab/site-grid", b.readSiteGrid)
		mux.HandleFunc("POST /api/lab/site-grid", b.saveSiteGrid)
		mux.HandleFunc("GET /api/lab/geo-map", b.readGeoMap)
		mux.HandleFunc("POST /api/lab/geo-map", b.saveGeoMap)
		html = strings.Replace(page, "<!-- profile-editor -->", labHealthEditor+profileEditor+datasetEditor+columnEditor+bindingEditor+lookupEditor+compareEditor+eventPairEditor+dashboardEditor+canvasEditor+siteGridEditor+geoMapEditor+simControlEditor, 1)
		html = strings.Replace(html, "<!-- setup-navigation -->", operatorSetupNavigation, 1)
		html = strings.Replace(html, "<!-- wire-catalog -->", wireCatalogControls, 1)
		html = strings.Replace(html, "<!-- wire-ingress-controls -->", wireIngressControls, 1)
	}
	if len(viewers) > 0 {
		html = strings.Replace(html, "<!-- viewer-link -->", `<p><a href="/viewer">打开终端只读查询</a> · 自建表请使用对应的本机密钥。</p>`, 1)
		html = strings.Replace(html, "<body>", "<body data-scoped-demo>", 1)
		html = strings.Replace(html, "<!-- preview-restricted-key -->", `<label>本机操作密钥 <input type="password" name="key" maxlength="64" autocomplete="off"></label>`, 1)
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = io.WriteString(w, html)
	})
	b.server = &http.Server{Handler: mux, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8 << 10}
	go func() { _ = b.server.Serve(web) }()
	go b.readTCP()
	go b.readUDP()
	go func() {
		select {
		case <-ctx.Done():
			b.Close()
		case <-b.closing:
		}
	}()
	return b, nil
}

func (b *Bench) Close() {
	b.once.Do(func() {
		close(b.closing)
		if b.simControl != nil {
			b.simControl.close()
		}
		_ = b.http.Close()
		_ = b.server.Close()
		_ = b.tcp.Close()
		_ = b.udp.Close()
		b.mu.Lock()
		wireUDP := b.wireUDP
		wireTCP := b.wireTCP
		if wireTCP != nil {
			close(wireTCP.stop)
			_ = wireTCP.listener.Close()
		}
		if wireUDP != nil {
			_ = wireUDP.conn.Close()
		}
		b.mu.Unlock()
		if wireUDP != nil {
			<-wireUDP.done
		}
		if wireTCP != nil {
			<-wireTCP.done
		}
		b.mu.Lock()
		b.journal.close()
		if b.pg != nil {
			b.pg.Close()
		}
		b.mu.Unlock()
	})
}
func (b *Bench) URL() string        { return "http://" + b.http.Addr().String() }
func (b *Bench) TCPAddress() string { return b.tcp.Addr().String() }
func (b *Bench) UDPAddress() string { return b.udp.LocalAddr().String() }

func (b *Bench) accept(route string, f protocol.Frame) {
	expected := f.Address
	if route != deviceRoute(expected) || f.Sequence != 0 || f.Command != 7 || len(f.Words) != 1 {
		return
	}
	id, _, ok := routeInfo(route)
	if !ok {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closing:
		return
	default:
	}
	if b.storageErr != nil {
		return
	}
	profile, ok := b.profiles.Get(id)
	if !ok {
		return
	}
	projection, err := profile.Map(f)
	if err != nil {
		return
	}
	row := Reading{Device: expected, Route: route, Value: f.Words[0], Projection: projection,
		Samples: b.observed.latest[expected].Samples + 1, At: time.Now().UTC()}
	if err := b.persist(row); err != nil {
		b.storageErr = err
		return
	}
	b.observed.add(row)
	if expected == 101 {
		b.demoAccepted |= 1
	} else if expected == 202 {
		b.demoAccepted |= 2
	}
}

func (b *Bench) readings(w http.ResponseWriter, r *http.Request) {
	rows := make([]Reading, 0, 2)
	b.mu.RLock()
	for _, id := range []uint16{101, 202} {
		if v, ok := b.observed.latest[id]; ok {
			rows = append(rows, v)
		}
	}
	b.mu.RUnlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(rows)
}

func (b *Bench) readTCP() {
	c := codec(protocol.LengthAndSequence)
	slots := make(chan struct{}, 4)
	for {
		conn, err := b.tcp.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { conn.Close(); <-slots }()
				d, _ := protocol.NewStream(c, 250*time.Millisecond)
				buf := make([]byte, 1024)
				emit := func(f protocol.Frame) { b.accept("tcp-v2", f) }
				idle := time.Now().Add(3 * time.Second)
				for {
					select {
					case <-b.closing:
						return
					default:
					}
					_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
					n, err := conn.Read(buf)
					now := time.Now()
					if n > 0 {
						d.Feed(now, buf[:n], emit)
						idle = now.Add(3 * time.Second)
					}
					if err == nil {
						continue
					}
					var networkError net.Error
					if !errors.As(err, &networkError) || !networkError.Timeout() || now.After(idle) {
						return
					}
					d.Tick(now, emit)
				}
			}()
		default:
			_ = conn.Close()
		}
	}
}

func (b *Bench) readUDP() {
	c := codec(protocol.Legacy)
	// An oversized datagram can be truncated by the socket API.
	// A cap+1 buffer ensures every datagram presented at the cap is complete.
	buf := make([]byte, protocol.MaxFrame+1)
	for {
		n, _, err := b.udp.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n > protocol.MaxFrame {
			continue
		}
		if frame, err := c.DecodeDatagram(buf[:n]); err == nil {
			b.accept("udp-legacy", frame)
		}
	}
}

const page = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>DeviceWorkbench</title><style>body{font:16px system-ui;color:#172c39;background:#f2f6f7;max-width:960px;margin:40px auto;padding:0 20px}header{border-bottom:1px solid #cbd6d9;margin-bottom:24px}small{color:#475b67}main{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,240px),1fr));gap:16px}article{background:white;padding:22px;border-radius:12px;border:1px solid #cbd6d9}strong{font-size:32px;display:block;margin:12px 0}p{line-height:1.55}.preview{margin-top:24px;padding:20px;border-radius:12px;background:white;border:1px solid #cbd6d9}.preview label{display:block;margin:12px 0}.preview [hidden]{display:none}.preview textarea{display:block;box-sizing:border-box;width:100%;margin-top:8px}.preview button{padding:8px 16px}.preview fieldset{min-inline-size:0}.preview input,.preview select,.preview button{box-sizing:border-box;max-inline-size:100%}.preview select{inline-size:min(100%,30rem)}#setup-navigation{margin:16px 0;padding:14px 16px;background:#fff;border:1px solid #cbd6d9;border-radius:12px}#setup-navigation h2{margin:0;font-size:19px}#setup-navigation ol{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,230px),1fr));column-gap:32px;padding-inline-start:24px}#setup-navigation li{margin:5px 0}#setup-navigation a{color:#15596b}#setup-navigation a:focus-visible,.preview:target,#setup-submit:target{outline:2px solid #176a79;outline-offset:2px}.preview[id]{scroll-margin-top:12px}.preview pre{white-space:pre-wrap;overflow-wrap:anywhere}#dataset-results table{border-collapse:collapse;min-width:100%;font-size:14px}#dataset-results td,#dataset-results th{padding:8px 10px;border-bottom:1px solid #e1e8e9;text-align:left;white-space:nowrap}#dataset-results th{background:#f4f7f8;color:#314957}.metric-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,180px),1fr));gap:12px}.metric-grid article{padding:12px;overflow-wrap:anywhere}.metric-grid h4{margin:0}.metric-grid dl{display:grid;grid-template-columns:1fr 1fr;gap:5px;margin-bottom:0}.metric-grid dd{margin:0;text-align:right}.dashboard-grid{grid-template-columns:repeat(2,minmax(0,1fr));grid-auto-flow:row}.dashboard-wide{grid-column:1/-1}.dashboard-order-buttons{display:flex;gap:6px;flex-wrap:wrap;margin-top:10px}.dashboard-order-buttons button{padding:5px 10px}.site-plan-grid{width:100%;height:auto;max-width:540px;display:block}.site-plan-grid text{font:700 12px system-ui;fill:#123c47}.site-plan-grid .grid-line{stroke:#cbd6d9;stroke-width:1}.site-plan-grid .grid-pin{fill:#cce9eb;stroke:#176a79}.site-plan-grid .is-selected{fill:#387e92}.site-plan-grid text.is-selected{fill:#fff}@media(max-width:620px){.dashboard-grid{grid-template-columns:minmax(0,1fr)}}` + canvasEditorStyle + `</style></head><body><header><small>DEVICE WORKBENCH / 本地仿真</small><h1>设备读数</h1><p>概览显示两台内置模拟终端。自定义终端可在自建表查询或看板中查看；本页不控制真实设备。</p><!-- viewer-link --><!-- setup-navigation --></header><p id="status" role="status"></p><main id="cards"></main><section class="preview"><h2>报文映射预览</h2><p>粘贴一帧合成报文，验证字段解析。预览不会改设置或写库。</p>
<form id="preview-form"><label>模拟协议 <select name="route"><option value="tcp-v2">TCP V2</option><option value="udp-legacy">UDP 旧版</option></select></label>
<label>十六进制报文 <textarea name="hex" rows="3" maxlength="2048" required placeholder="例如 A5 5A …"></textarea></label><button type="button" id="preview-demo">填入合成样例</button>
<details><summary>试用字段设置</summary><p>只试解析，不替换采集配置。当前两种演示报文均含一个数据字。</p>
<label>字段名 <input name="label" maxlength="80" placeholder="留空则用当前模板"></label>
<label>数据类型 <select name="kind"><option value="u32">无符号整数</option><option value="i32">有符号整数</option><option value="f32">浮点数</option><option value="bool">开关值</option></select></label>
<label>倍率 <input name="scale" type="number" step="any" placeholder="默认 1"></label>
<label>单位 <input name="unit" maxlength="24"></label>
</details><!-- preview-restricted-key --><button>解析预览</button></form>
<pre id="preview-result" aria-live="polite"></pre></section>
` + wirePreviewPage + `
<!-- profile-editor -->
<section class="preview" id="legacy-history"><h2>最近读数</h2>
<label>终端 <select id="history-device"><option value="101">101 / TCP V2</option><option value="202">202 / UDP 旧版</option></select></label>
<button type="button" id="history-refresh">刷新历史</button><pre id="history-output" aria-live="polite"></pre></section><script>
const live=document.querySelector('#status'), cards=document.querySelector('#cards');
async function refresh(){try{const res=await fetch('/api/readings',{cache:'no-store'});if(!res.ok)throw Error();const rows=await res.json();cards.replaceChildren();for(const row of rows){const card=document.createElement('article'),label=document.createElement('small'),value=document.createElement('strong'),detail=document.createElement('p');label.textContent='终端 '+row.device+' / '+row.route;const field=row.projection.values.find(v=>v.id==='reading')??row.projection.values[0];value.textContent=String(field.number??field.boolean)+(field.unit?' '+field.unit:'');const at=new Date(row.at);detail.textContent='累计 '+row.samples+' 条 · '+at.toLocaleTimeString()+(Date.now()-at.getTime()>3500?' · 数据已过时':'');card.append(label,value,detail);cards.append(card);}live.textContent=rows.length?'合成数据 · 每秒刷新':'等待模拟报文';}catch{live.textContent='连接中断，已清除上次读数';cards.replaceChildren();}finally{setTimeout(refresh,1000);}}
const restrictedDemo=document.body.hasAttribute('data-scoped-demo');
if(restrictedDemo){
  live.textContent='已开启只读范围隔离，内置演示读数不再匿名显示。';
  document.querySelector('#legacy-history').hidden=true;
}else{refresh();}
const form=document.querySelector('#preview-form'), result=document.querySelector('#preview-result');
document.querySelector('#preview-demo').addEventListener('click',async()=>{try{const route=form.elements.route.value;const r=await fetch('/api/mapping/example?route='+encodeURIComponent(route));if(!r.ok)throw Error();const demo=await r.json();form.elements.hex.value=demo.hex;}catch{result.textContent='样例暂不可用';}});
form.addEventListener('submit',async(event)=>{event.preventDefault();const data=new FormData(form);const request={route:data.get('route'),hex:data.get('hex')};const label=data.get('label').trim();if(label){const field={id:'reading',label,word:0,kind:data.get('kind'),unit:data.get('unit')};const scale=data.get('scale');if(scale!=='')field.scale=Number(scale);request.draft={id:'preview',revision:1,command:7,words:1,fields:[field]};}const headers={'Content-Type':'application/json'};
if(restrictedDemo){
  const key=form.elements.key.value.trim();form.elements.key.value='';
  if(!/^[0-9a-f]{64}$/i.test(key)){result.textContent='请输入有效的本机操作密钥';return;}
  headers.Authorization='Bearer '+key;
}
result.textContent='解析中';try{const res=await fetch('/api/mapping/preview',{method:'POST',headers,body:JSON.stringify(request)});const decoded=await res.json();result.textContent=res.ok?decoded.values.map(x=>x.label+'：'+String(x.number??x.boolean)+(x.unit?' '+x.unit:'')).join('\n'):decoded.error;}catch{result.textContent='预览暂不可用';}});
const historyDevice=document.querySelector('#history-device'), historyOutput=document.querySelector('#history-output'), historyRefresh=document.querySelector('#history-refresh');
let historyRequest=0;
async function showHistory(){const ticket=++historyRequest;historyOutput.textContent='正在加载';try{const res=await fetch('/api/history?limit=12&device='+encodeURIComponent(historyDevice.value),{cache:'no-store'});if(!res.ok)throw Error();const data=await res.json();if(ticket!==historyRequest)return;const mode=data.storage==='postgres-lab'?'PostgreSQL 仿真数据库':data.storage==='lab-file'?'本地仿真文件':'内存（重启清空）';const head=data.healthy?mode:mode+' · 写入已停止，下方为最后成功的数据';historyOutput.textContent=head+'\n'+(data.rows.length?data.rows.map(row=>{const f=row.projection.values.find(v=>v.id==='reading')??row.projection.values[0];return '#'+row.samples+'  '+new Date(row.at).toLocaleTimeString()+'  '+String(f.number??f.boolean)+(f.unit?' '+f.unit:'')+'  /  映射 v'+row.projection.revision;}).join('\n'):'暂无样本');}catch{if(ticket===historyRequest)historyOutput.textContent='历史暂不可用';}}
historyRefresh.addEventListener('click',showHistory);historyDevice.addEventListener('change',showHistory);
const editor=document.querySelector('#profile-editor-form');
if(editor){
  let active=null, loadTicket=0, saving=false;
  const select=editor.elements.route, label=editor.elements.label, save=editor.elements.save, keyBox=editor.querySelector('#profile-key'), status=document.querySelector('#profile-editor-status');
  async function loadProfile(){
    const ticket=++loadTicket;active=null;save.disabled=true;label.value='';status.textContent='正在读取现有版本';
    try{
      const headers={};
      if(restrictedDemo){
        const key=keyBox.value.trim();keyBox.value='';
        if(!/^[0-9a-f]{64}$/i.test(key)){status.textContent='输入操作密钥后点重新载入';return;}
        headers.Authorization='Bearer '+key;
      }
      const res=await fetch('/api/mapping/profiles',{cache:'no-store',headers});
      if(!res.ok)throw Error();
      const rows=await res.json();
      if(ticket!==loadTicket)return;
      active=rows.find(x=>x.id===(select.value==='tcp-v2'?'tcp_v2':'udp_legacy'));
      if(!active)throw Error();
      label.value=active.fields.find(f=>f.id==='reading')?.label??'';
      save.disabled=!label.value;status.textContent='当前生效版本：'+active.revision;
    }catch{if(ticket===loadTicket)status.textContent='暂时无法读取当前配置';}
  }
  select.addEventListener('change',loadProfile);
  editor.addEventListener('submit',async e=>{
    e.preventDefault(); if(!active||saving)return;
    const key=keyBox.value.trim(); keyBox.value='';
    if(!/^[0-9a-f]{64}$/i.test(key)){status.textContent='请输入 64 位十六进制操作密钥';return;}
    saving=true;save.disabled=true;select.disabled=true;label.disabled=true;
    const route=select.value, revision=active.revision;
    const profile={...active,revision:revision+1,fields:active.fields.map(f=>f.id==='reading'?{...f,label:label.value.trim()}:f)};
    status.textContent='正在保存';
    try{
      const res=await fetch('/api/mapping/activate',{method:'POST',headers:{'Content-Type':'application/json','Authorization':'Bearer '+key},body:JSON.stringify({route,expectedRevision:revision,profile})});
      const answer=await res.json();
      if(!res.ok){
        if(res.status===409||res.status>=500)active=null;
        status.textContent=answer.error??'保存未确认';return;
      }
      active=answer;
      status.textContent='已生效：版本 '+active.revision+'，旧样本不变';
    }catch{active=null;status.textContent='保存未确认，请重新载入核对';}
    finally{saving=false;select.disabled=false;label.disabled=false;save.disabled=!active;}
  });
  editor.elements.reload.addEventListener('click',()=>{if(!saving)loadProfile();});
  loadProfile();
}
const datasetForm=document.querySelector('#dataset-editor');
if(datasetForm){
  const fields=datasetForm.querySelector('[data-columns]'), add=datasetForm.elements.addColumn,
    keyInput=datasetForm.querySelector('[data-key]'), state=document.querySelector('#dataset-status');
  const template=document.querySelector('#dataset-field-template'), list=document.querySelector('#dataset-list');
  let busy=false;
  function addField(){
    if(fields.children.length>=12)return;
    const shell=template.content.cloneNode(true);
    const remove=shell.querySelector('button');
    remove.addEventListener('click',e=>{if(fields.children.length>1){e.currentTarget.closest('fieldset').remove();add.disabled=false;}});
    fields.append(shell);add.disabled=fields.children.length>=12;
  }
  add.addEventListener('click',addField);addField();
  datasetForm.elements.saveTable.disabled=false;datasetForm.elements.reloadTables.disabled=false;
  async function datasets(create){
    if(busy)return;
    const key=keyInput.value.trim();keyInput.value='';
    if(!/^[0-9a-f]{64}$/i.test(key)){state.textContent='请输入 64 个十六进制字符的操作密钥';return;}
    busy=true;
    const controls=[...datasetForm.querySelectorAll('button')];
    controls.forEach(x=>x.disabled=true);
    state.textContent=create?'创建中':'读取已建数据表';
    try{
      const headers={'Authorization':'Bearer '+key};
      const opts={headers,cache:'no-store'};
      if(create){
        const columns=[...fields.children].map(el=>({key:el.querySelector('[data-field-key]').value.trim(),
          label:el.querySelector('[data-field-label]').value.trim(),kind:el.querySelector('select').value}));
        opts.method='POST';headers['Content-Type']='application/json';
        opts.body=JSON.stringify({key:datasetForm.elements.datasetKey.value.trim(),label:datasetForm.elements.datasetLabel.value.trim(),columns});
      }
      const response=await fetch('/api/lab/datasets',opts);
      const result=await response.json();
      if(!response.ok){state.textContent=result.error??'操作未确认';return;}
      if(create){
        state.textContent='已创建空表：'+result.label+'（尚未配置入库）';
      }else{
        list.replaceChildren(...result.map(row=>{
          const item=document.createElement('li');
          item.textContent=row.label+' ('+row.key+')：'+row.columns.map(f=>f.label).join('、');return item;
        }));
        state.textContent=result.length?'已读取数据表':'当前没有自建数据表';
      }
    }catch{state.textContent='未确认操作结果，请重新载入核对';}
    finally{busy=false;controls.forEach(x=>x.disabled=false);add.disabled=fields.children.length>=12;}
  }
  datasetForm.addEventListener('submit',e=>{e.preventDefault();datasets(true);});
  datasetForm.elements.reloadTables.addEventListener('click',()=>datasets(false));
}
` + bindingEditorScript + trendChartScript + `
const lookup=document.querySelector('#dataset-lookup');
if(lookup){
  const keyBox=lookup.querySelector('[data-key]'), table=lookup.elements.table, device=lookup.elements.device,
    start=lookup.elements.from, end=lookup.elements.to, nextButton=lookup.elements.more, exportButton=lookup.elements.download,
    status=document.querySelector('#dataset-lookup-status'), view=document.querySelector('#dataset-results'),
    field=lookup.elements.numberField, operator=lookup.elements.numberOp, threshold=lookup.elements.numberValue,
    sortField=lookup.elements.sortField, sortDirection=lookup.elements.sortDirection,
    metric=lookup.elements.metric, sumButton=lookup.elements.summarize, trendButton=lookup.elements.trend,
    sumStatus=document.querySelector('#dataset-summary-status'), sumView=document.querySelector('#dataset-summary-view');
  const p=lookup.elements, presets=p.presetList, presetStatus=document.querySelector('#query-preset-status');
  let cursor='',snapshot='',busy=false,tables=[],knownDevices=[],savedPresets=[];
  const selectedPreset=()=>savedPresets.find(x=>x.key===presets.value);
  function presetLocks(){
    p.presetRead.disabled=busy;
    for(const el of [presets,p.presetKey,p.presetLabel,p.presetMinutes])el.disabled=busy;
    p.presetApply.disabled=busy||!selectedPreset()||!tables.length;
    p.presetSave.disabled=busy||p.query.disabled||!/^[a-z][a-z0-9_]{0,23}$/.test(p.presetKey.value)||
      !p.presetLabel.value.trim();
  }
  const canTrend=()=>start.value&&end.value&&Date.parse(utc(end.value))>Date.parse(utc(start.value))&&
    Date.parse(utc(end.value))-Date.parse(utc(start.value))<=7*24*3600*1000;
  function locks(){
    for(const control of [table,device,start,end,lookup.elements.load])control.disabled=busy;
    field.disabled=busy||field.options.length<2;
    sortField.disabled=busy||sortField.options.length<2;sortDirection.disabled=busy||!sortField.value;
    operator.disabled=busy||!field.value;
    threshold.disabled=operator.disabled||operator.value==='missing';
    lookup.elements.query.disabled=busy||!table.value||
      (!!field.value&&operator.value!=='missing'&&(!threshold.value.trim()||!Number.isFinite(Number(threshold.value))));
    nextButton.disabled=busy||!cursor;exportButton.disabled=busy||!snapshot;
    metric.disabled=busy||!snapshot||!metric.options.length;sumButton.disabled=metric.disabled||!metric.value;
    trendButton.disabled=sumButton.disabled||!canTrend();presetLocks();
  }
  function reset(){
    cursor='';snapshot='';view.replaceChildren();
    metric.replaceChildren();sumView.replaceChildren();sumStatus.textContent='';
    status.textContent='筛选条件已变更，请重新查询';locks();
  }
  function setFields(){
    const source=tables.find(t=>t.key===table.value);
    const numeric=(source?.columns??[]).filter(c=>c.kind==='number');
    field.replaceChildren(new Option('不筛数值',''),...numeric.map(c=>new Option(c.label,c.key)));
    sortField.replaceChildren(new Option('按入库倒序',''),...numeric.map(c=>new Option(c.label,c.key)));
    field.value='';operator.value='ge';threshold.value='';sortField.value='';sortDirection.value='asc';
    reset();
  }
  table.addEventListener('change',setFields);
  for(const control of [device,start,end,field,operator,sortField,sortDirection])control.addEventListener('change',reset);
  threshold.addEventListener('input',reset);
  function numberCondition(){
    if(!field.value)return {};
    const condition={column:field.value,operator:operator.value};
    if(operator.value!=='missing'){
      const v=Number(threshold.value);
      if(!threshold.value.trim()||!Number.isFinite(v))throw Error('请输入有限数值。');
      condition.value=v;
    }
    return {number:condition};
  }
  function sortCondition(){
    return sortField.value?{sort:{column:sortField.value,direction:sortDirection.value}}:{};
  }
  function selectPreset(){
    const x=selectedPreset();
    p.presetKey.value=x?.key??'';p.presetLabel.value=x?.label??'';p.presetMinutes.value=String(x?.minutes??60);
    presetLocks();
  }
  function showPresets(preferred){
    presets.replaceChildren(new Option('新建预设',''),...savedPresets.map(x=>new Option(x.label+' ['+x.key+']',x.key)));
    presets.value=preferred;
    selectPreset();
  }
  function applyPreset(){
    if(p.presetApply.disabled)return;
    const x=selectedPreset(),q=x.query,t=tables.find(t=>t.key===q.dataset);
    const valid=c=>!c||t?.columns.some(f=>f.key===c.column&&f.kind==='number');
    if(!t||!valid(q.number)||!valid(q.sort)||(q.device&&!knownDevices.some(d=>d.device===q.device))){
      presetStatus.textContent='预设的设备或字段当前不可用，不会替换成其他来源。';
      reset();return;
    }
    table.value=q.dataset;setFields();device.value=String(q.device??0);
    field.value=q.number?.column??'';operator.value=q.number?.operator??'ge';threshold.value=String(q.number?.value??'');
    sortField.value=q.sort?.column??'';sortDirection.value=q.sort?.direction??'asc';
    const now=Math.floor(Date.now()/60000)*60000;
    start.value=x.minutes?new Date(now-(x.minutes-1)*60000).toISOString().slice(0,16):'';
    end.value=x.minutes?new Date(now+60000).toISOString().slice(0,16):'';
    reset();presetStatus.textContent='已套用预设。点击「查询」获取新结果。';
  }
  async function presetRequest(save){
    if(busy||(save&&p.presetSave.disabled))return;
    const secret=token(presetStatus);if(secret===null)return;
    const config={headers:{Authorization:'Bearer '+secret},cache:'no-store'};
    busy=true;locks();
    try{
      const preferred=presets.value;
      if(save){
        const key=p.presetKey.value;
        const selected=selectedPreset();
        config.method='POST';config.headers['Content-Type']='application/json';
        config.body=JSON.stringify({key,label:p.presetLabel.value.trim(),
          revision:selected?.key===key?selected.revision:0,minutes:Number(p.presetMinutes.value),
          query:{dataset:table.value,device:Number(device.value),...numberCondition(),...sortCondition()}});
      }
      const res=await fetch('/api/lab/query-presets',config),data=await res.json();
      if(!res.ok)throw Error(data.error||'预设操作未确认');
      if(save){
        savedPresets=[...savedPresets.filter(x=>x.key!==data.key),data];
        showPresets(data.key);presetStatus.textContent='已保存查询规则，没有保存查询结果。';
      }else{
        savedPresets=data;showPresets(data.some(x=>x.key===preferred)?preferred:'');
        presetStatus.textContent=data.length?'选择预设后点「套用条件」。':'还没有查询预设。';
      }
    }catch(err){presetStatus.textContent=err.message||'预设操作未完成';}
    finally{busy=false;locks();}
  }
  for(const el of [p.presetKey,p.presetLabel])el.addEventListener('input',presetLocks);
  presets.addEventListener('change',selectPreset);
  p.presetApply.addEventListener('click',applyPreset);
  p.presetRead.addEventListener('click',()=>presetRequest(false));
  p.presetSave.addEventListener('click',()=>presetRequest(true));
  function token(node=status){
    const k=keyBox.value.trim();keyBox.value='';
    if(!/^[0-9a-f]{64}$/i.test(k)){node.textContent='请输入 64 个十六进制字符的操作密钥';return null;}
    return k;
  }
  const utc=value=>value.length===16?value+':00Z':value+'Z';
  function render(page){
    const tableEl=document.createElement('table'),head=document.createElement('thead'),tr=document.createElement('tr'),body=document.createElement('tbody');
    for(const title of ['终端','入库时间 (UTC)',...page.columns.map(c=>c.label)]){
      const th=document.createElement('th');th.textContent=title;tr.append(th);
    }
    head.append(tr);
    for(const row of page.rows){
      const line=document.createElement('tr');
      for(const val of [row.device,row.at,...row.values]){
        const td=document.createElement('td');td.textContent=val===null?'空值':String(val);line.append(td);
      }
      body.append(line);
    }
    tableEl.append(head,body);view.replaceChildren(tableEl);
  }
  function renderSummary(data){
    const display=value=>value===null?'暂无样本':new Intl.NumberFormat('zh-CN',{maximumSignificantDigits:12}).format(value);
    const cards=[['总计',data.total],...data.devices.map(d=>['终端 '+d.device,d])];
    sumView.replaceChildren(...cards.map(([title,m])=>{
      const card=document.createElement('article'),heading=document.createElement('h4'),list=document.createElement('dl');
      heading.textContent=title;
      for(const [label,value] of [['筛中记录',m.rows],['有效样本',m.samples],['平均值',m.mean],['最小值',m.minimum],['最大值',m.maximum]]){
        const k=document.createElement('dt'),v=document.createElement('dd');
        k.textContent=label;v.textContent=display(value);list.append(k,v);
      }
      card.append(heading,list);return card;
    }));
    sumStatus.textContent=data.column.label+' · 来自本次查询快照，空值不参加计算';
  }
  async function run(action){
    if(busy)return;
    const analysis=action==='summary'||action==='trend';
    const key=token(analysis?sumStatus:status);if(key===null)return;
    if(action==='query'||action==='load')reset();
    if(action==='load'){
      tables=[];knownDevices=[];table.replaceChildren();setFields();
    }
    if(analysis){sumView.replaceChildren();sumStatus.textContent='正在统计本次筛选';}
    busy=true;locks();
    const auth={'Authorization':'Bearer '+key};
    try{
      if(action==='load'){
        const [res,sources]=await Promise.all([
          fetch('/api/lab/datasets',{headers:auth,cache:'no-store'}),
          fetch('/api/lab/binding-sources',{headers:auth,cache:'no-store'})
        ]);
        const rows=await res.json();
        if(!res.ok||!sources.ok)throw Error(rows.error||'无法读取数据表和已安装终端');
        const all=await sources.json(), prior=device.value;knownDevices=all;
        device.replaceChildren(new Option('全部模拟终端','0'),...all.map(x=>new Option(x.label,String(x.device))));
        if(all.some(x=>String(x.device)===prior))device.value=prior;
        tables=rows;table.replaceChildren(...rows.map(row=>new Option(row.label,row.key)));setFields();
        status.textContent=rows.length?'已读取表列表':'尚未创建自定义数据表';
        return;
      }
      const payload=action==='export'?{snapshot}:analysis?{snapshot,column:metric.value}:
        action==='next'?{cursor,limit:25}:
        {filter:{dataset:table.value,device:Number(device.value),...numberCondition(),
          ...sortCondition(),
          ...(start.value?{from:utc(start.value)}:{}),...(end.value?{to:utc(end.value)}:{})},limit:25};
      const res=await fetch('/api/lab/datasets/'+(action==='export'||analysis?action:'query'),{
        method:'POST',headers:{...auth,'Content-Type':'application/json'},body:JSON.stringify(payload)
      });
      if(!res.ok){
        if(res.status===409){reset();status.textContent='查询快照已失效，请重新查询';}
        throw Error((await res.json()).error??'读取失败');
      }
      if(action==='summary'){renderSummary(await res.json());return;}
      if(action==='trend'){
        const result=await res.json();
        const block=document.createElement('article');renderDeviceTrend(block,result);sumView.replaceChildren(block);
        sumStatus.textContent='来自本次筛选快照 · 时间为 UTC，空值不画点、不连线';return;
      }
      if(action==='export'){
        const blob=await res.blob(),url=URL.createObjectURL(blob),a=document.createElement('a');
        a.href=url;a.download='deviceworkbench-dataset.csv';document.body.append(a);a.click();a.remove();
        setTimeout(()=>URL.revokeObjectURL(url),1000);status.textContent='同筛选 CSV 已生成';return;
      }
      const page=await res.json();
      snapshot=page.snapshot;cursor=page.next??'';
      render(page);
      if(action==='query'){
        metric.replaceChildren(...page.columns.filter(c=>c.kind==='number').map(c=>new Option(c.label,c.key)));
        sumStatus.textContent=metric.options.length?'选择数值字段，可查看与此页相同口径的统计':'本表没有可统计的数值字段';
      }
      status.textContent='共 '+page.total+' 条，本页 '+page.rows.length+' 条'+(sortField.value?'（自定义数值排序，空值在末尾）':'（按入库倒序）');
    }catch(err){
      if(analysis){
        sumView.replaceChildren();sumStatus.textContent=err?.message||'统计未完成，不显示替代数据';
      }else{
        if(action!=='export')reset();
        status.textContent=err?.message||'操作未完成，请重试';
      }
    }finally{busy=false;locks();}
  }
  lookup.elements.load.addEventListener('click',()=>run('load'));
  lookup.addEventListener('submit',e=>{e.preventDefault();if(!lookup.elements.query.disabled)run('query');});
  nextButton.addEventListener('click',()=>run('next'));
  exportButton.addEventListener('click',()=>run('export'));
  metric.addEventListener('change',()=>{sumView.replaceChildren();sumStatus.textContent='数值字段已变更，请查看统计';locks();});
  sumButton.addEventListener('click',()=>{if(!sumButton.disabled)run('summary');});
  trendButton.addEventListener('click',()=>{if(!trendButton.disabled)run('trend');});
  locks();
}
` + wirePreviewScript + wireIngressControlsScript + columnEditorScript + dashboardEditorScript + canvasEditorScript + compareEditorScript + eventPairScript + siteGridScript + geoMapScript + simControlScript + `</script></body></html>`

const profileEditor = `<section class="preview"><h2>保存采集配置（本机仿真）</h2>
<p>本次仅修改字段显示名称。保存后新样本使用新版本，历史记录不变；不会下发任何设备指令。</p>
<form id="profile-editor-form" method="post" autocomplete="off">
<label>模拟协议 <select name="route"><option value="tcp-v2">TCP V2</option><option value="udp-legacy">UDP 旧版</option></select></label>
<label>显示名称 <input name="label" maxlength="80" required></label>
<label>操作密钥 <input id="profile-key" type="password" autocomplete="off" maxlength="64" spellcheck="false" required></label>
<button type="button" name="reload">重新载入</button> <button name="save" type="submit" disabled>保存并生效</button>
</form><p id="profile-editor-status" role="status"></p></section>`

const datasetEditor = `<section class="preview" id="setup-table" tabindex="-1"><h2>新建数据表（本机仿真）</h2>
<p>自定义表和字段，会在实验数据库里建立空表；暂不自动写入设备数据。表标识及字段标识只能用小写字母、数字、下划线，字母开头。</p>
<form id="dataset-editor" method="post" autocomplete="off">
<label>表标识 <input name="datasetKey" pattern="[a-z][a-z0-9_]{0,23}" maxlength="24" required></label>
<label>表名称 <input name="datasetLabel" maxlength="80" required></label>
<div data-columns></div><button name="addColumn" type="button">添加字段</button>
<label>操作密钥 <input data-key type="password" autocomplete="off" maxlength="64" required></label>
<button type="submit" name="saveTable" disabled>创建空表</button> <button name="reloadTables" type="button" disabled>读取数据表</button>
</form><template id="dataset-field-template"><fieldset><legend>字段</legend>
<label>字段标识 <input data-field-key pattern="[a-z][a-z0-9_]{0,23}" maxlength="24" required></label>
<label>显示名称 <input data-field-label maxlength="80" required></label>
<label>类型 <select><option value="number">数值</option><option value="boolean">开关</option><option value="text">文本</option></select></label>
<button type="button">删除此字段</button>
</fieldset></template><p id="dataset-status" role="status"></p><ul id="dataset-list"></ul></section>`

const bindingEditor = `<section class="preview" id="setup-bind" tabindex="-1"><h2>配置设备入库映射（本机仿真）</h2>
<p>选表和终端后读取当前映射。可新建映射或给现有映射追加字段；不会覆盖旧连接，也不回填历史。文本列暂不接收设备字段。</p>
<form id="dataset-binder" method="post" autocomplete="off">
<label>操作密钥 <input data-key type="password" autocomplete="off" maxlength="64"></label>
<button type="button" name="loadTargets" disabled>载入目标表</button>
<label>目标表 <select name="table" required disabled><option value="">请先读取数据表</option></select></label>
<label>终端 <select name="device" required disabled><option value="">请先读取终端</option></select></label>
<button type="button" name="inspect" disabled>读取此终端的映射</button>
<div data-links></div><button type="submit" name="bind" disabled>保存入库映射</button>
</form><p id="binding-status" role="status"></p></section>`

const lookupEditor = `<section class="preview" id="setup-query" tabindex="-1"><h2>查询自建表与导出（本机仿真）</h2>
<p>可按终端和 UTC 时间筛选。导出使用同一次查询的条件和快照，不只导出当前页。</p>
<form id="dataset-lookup" method="post" autocomplete="off">
<label>操作密钥 <input data-key type="password" autocomplete="off" maxlength="64"></label>
<button type="button" name="load" disabled>载入数据表</button>
<label>数据表 <select name="table"></select></label>
<label>终端 <select name="device"><option value="0">全部模拟终端</option><option value="101">101 / TCP V2</option><option value="202">202 / UDP 旧版</option></select></label>
<label>起始 (UTC，含) <input type="datetime-local" name="from"></label>
<label>截止 (UTC，不含) <input type="datetime-local" name="to"></label>
<fieldset><legend>可选数值条件</legend>
<label>数值字段 <select name="numberField" disabled><option value="">不筛数值</option></select></label>
<label>条件 <select name="numberOp" disabled><option value="ge">大于等于</option><option value="le">小于等于</option><option value="eq">等于</option><option value="missing">未记录</option></select></label>
<label>阈值 <input name="numberValue" type="number" step="any" disabled></label>
</fieldset>
<fieldset><legend>排序</legend>
<label>排序字段 <select name="sortField" disabled><option value="">按入库倒序</option></select></label>
<label>方向 <select name="sortDirection" disabled><option value="asc">从低到高</option><option value="desc">从高到低</option></select></label>
<small>数值排序最多 20,000 条；空值总在末尾，相同值按入库倒序。</small>
</fieldset>
<details><summary>查询预设</summary>
<p>保存表、终端、条件、排序和相对时段，不保存结果。先载入数据表，再套用预设并点击查询。</p>
<div class="metric-grid">
<label>已保存预设 <select name="presetList"><option value="">新建预设</option></select></label>
<label>预设标识 <input name="presetKey" maxlength="24" placeholder="early_shift"></label>
<label>显示名称 <input name="presetLabel" maxlength="80"></label>
<label>相对时段 <select name="presetMinutes"><option value="60">最近 1 小时（按 UTC 分钟）</option><option value="15">最近 15 分钟</option><option value="1440">最近 24 小时</option><option value="0">全部历史</option></select></label>
</div>
<button type="button" name="presetRead">读取预设</button>
<button type="button" name="presetApply" disabled>套用条件</button>
<button type="button" name="presetSave" disabled>保存预设</button>
<p id="query-preset-status" role="status"></p></details>
<button type="submit" name="query" disabled>查询</button>
<button type="button" name="more" disabled>下一页</button>
<button type="button" name="download" disabled>导出 CSV</button>
<div><h3>本次筛选统计</h3><label>数值字段 <select name="metric" disabled></select></label>
<button type="button" name="summarize" disabled>查看统计</button>
<button type="button" name="trend" disabled>查看趋势</button><small>趋势需要起止时间，最长七天。</small></div>
</form><p id="dataset-summary-status" role="status"></p><div id="dataset-summary-view" class="metric-grid"></div>
<p id="dataset-lookup-status" role="status"></p><div id="dataset-results" style="overflow:auto"></div></section>`
