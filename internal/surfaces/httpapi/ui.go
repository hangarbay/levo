package httpapi

import (
	"net/http"

	"github.com/hangarbay/levo/internal/core/eventbus"
)

func eventbusOptions() eventbus.Options { return eventbus.Options{Audit: false} }

func (s *Server) handleUI(w http.ResponseWriter, r *http.Request) {
	if s.frontend != nil {
		s.frontend.ServeHTTP(w, r)
		return
	}
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(uiHTML))
}

const uiHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>levo · local control</title>
<style>
:root{--crust:#11111b;--mantle:#181825;--base:#1e1e2e;--surface0:#313244;--surface1:#45475a;--overlay0:#6c7086;--text:#cdd6f4;--sub:#a6adc8;--lav:#cba6f7;--blue:#89b4fa;--green:#a6e3a1;--red:#f38ba8;--yellow:#f9e2af;--mono:ui-monospace,"SF Mono",Menlo,monospace}
*{box-sizing:border-box}body{margin:0;background:var(--crust);color:var(--text);font-family:var(--mono);font-size:14px;line-height:1.6}
main{max-width:880px;margin:0 auto;padding:28px 20px 60px}
h1{font-size:20px;margin:0 0 4px}.sub{color:var(--sub);margin:0 0 20px}
.card{background:var(--base);border:1px solid var(--surface0);border-radius:12px;padding:16px 18px;margin:0 0 14px}
input,textarea{width:100%;background:var(--mantle);border:1px solid var(--surface1);border-radius:8px;color:var(--text);font-family:var(--mono);font-size:13px;padding:8px 10px;margin:4px 0 10px}
button{font-family:var(--mono);font-size:13px;border-radius:8px;border:1px solid var(--surface1);background:var(--base);color:var(--text);padding:7px 13px;cursor:pointer;margin:0 6px 6px 0}
button.primary{background:linear-gradient(120deg,var(--lav),var(--blue));color:var(--crust);border-color:transparent;font-weight:600}
button.danger{color:var(--red)}button:disabled{opacity:.4;cursor:default}
pre{background:var(--mantle);border:1px solid var(--surface0);border-radius:8px;padding:10px 12px;white-space:pre-wrap;word-break:break-word;margin:6px 0 10px;font-family:var(--mono);font-size:13px}
.state{color:var(--yellow)}.ok{color:var(--green)}.err{color:var(--red)}
</style></head><body><main>
<h1>levo</h1><p class="sub">local control surface — token-protected API on 127.0.0.1 · reviews show full content, nothing is truncated</p>
<div class="card"><b>API token</b><input id="token" type="password" placeholder="token from levo serve">
<b>Goal</b><input id="goal" value="put 4820 into the expense sheet">
<button class="primary" onclick="startRun()">Start run</button><button onclick="step()">Step</button><button class="danger" onclick="cancelRun()">Stop</button>
<div id="msg" class="sub"></div></div>
<div class="card"><b>Run</b> <span id="state" class="state">none</span><pre id="runinfo">no run yet</pre></div>
<div class="card" id="reviewCard" style="display:none"><b>Review required —</b> <span id="reviewTitle"></span>
<pre id="reviewBody"></pre>
<button class="primary" onclick="decide('approve')">Approve</button><button onclick="decide('renew')">Renew</button><button onclick="decide('deny')">Deny</button><button onclick="handoff()">Hand off</button></div>
<div class="card"><b>Events</b><pre id="events" style="max-height:220px;overflow:auto"></pre></div>
</main><script>
let runId=null;
const $=id=>document.getElementById(id);
const tok=()=>$("token").value.trim();
async function api(path,opts={}){opts.headers=Object.assign({"Content-Type":"application/json","X-Levo-Token":tok()},opts.headers||{});const r=await fetch(path,opts);const j=await r.json().catch(()=>({}));if(!r.ok)throw new Error(j.error||r.status);return j;}
function say(t,cls){$("msg").textContent=t;$("msg").className=cls||"sub";}
async function startRun(){try{say("starting…");const j=await api("/api/runs",{method:"POST",body:JSON.stringify({goal:$("goal").value})});runId=j.run_id;say("run "+runId,"ok");await refresh();}catch(e){say(e.message,"err");}}
async function refresh(){if(!runId)return;try{const j=await api("/api/runs/"+runId);$("state").textContent=j.state;$("runinfo").textContent=JSON.stringify(j,null,2);const rc=$("reviewCard");if(j.review){rc.style.display="block";$("reviewTitle").textContent=j.review.kind+" ("+j.review.class+") on "+j.review.app;let b="arguments:\n";for(const k of Object.keys(j.review.arguments||{}))b+="  "+k+"="+j.review.arguments[k]+"\n";b+="content:\n"+(j.review.content||"(none)");$("reviewBody").textContent=b;}else{rc.style.display="none";}}catch(e){say(e.message,"err");}}
async function step(){try{const j=await api("/api/runs/"+runId+"/step",{method:"POST"});say(j.note||(j.done?"done":"step ok"),"ok");await refresh();}catch(e){say(e.message,"err");}}
async function decide(kind){try{const j=await api("/api/runs/"+runId+"/review",{method:"POST",body:JSON.stringify({kind})});say(j.note||kind,"ok");await refresh();}catch(e){say(e.message,"err");}}
async function handoff(){try{await api("/api/runs/"+runId+"/handoff",{method:"POST"});say("handed off","ok");await refresh();}catch(e){say(e.message,"err");}}
async function cancelRun(){if(!runId)return;try{await api("/api/runs/"+runId+"/cancel",{method:"POST"});say("cancelled","ok");await refresh();}catch(e){say(e.message,"err");}}
function connect(){const es=new EventSource("/api/events?token="+encodeURIComponent(tok()));es.onmessage=m=>{const p=$("events");p.textContent=(m.data+"\n")+p.textContent;refresh();};}
$("token").addEventListener("change",connect);
</script></body></html>`
