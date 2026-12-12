package app

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"github.com/downmygo/downmygo/internal/model"
	"github.com/downmygo/downmygo/internal/torrent"
	"github.com/downmygo/downmygo/internal/version"
	"github.com/downmygo/downmygo/locales"
)

// Version is the app's version, shown in About and the API.
const Version = version.Version

// apiServer is the local automation API and the page a phone on the same
// network opens. It never listens on a public address: loopback only,
// unless the user turns remote control on.
type apiServer struct {
	srv   *http.Server
	app   *App
	token string
	port  int
	lan   bool
	// locale and pageHTML are the app's language and the remote page in
	// it, read once when the server starts, on the main thread.
	locale   string
	pageHTML string
}

type apiDownload struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	URL      string  `json:"url"`
	Size     int64   `json:"size"`
	Done     int64   `json:"done"`
	Percent  float64 `json:"percent"`
	Speed    float64 `json:"speed"`
	Status   string  `json:"status"`
	State    string  `json:"statusText"`
	Error    string  `json:"error,omitempty"`
	Category string  `json:"category"`
	Queue    string  `json:"queue,omitempty"`
	Dir      string  `json:"dir"`
	Added    string  `json:"added"`
}

// StartAPI starts the local API. lan makes it listen on every private
// address for the remote page; otherwise it stays on 127.0.0.1.
func (a *App) StartAPI(lan bool) error {
	if a.api != nil {
		a.api.Close()
	}
	s := &a.st.Settings
	if s.APIToken == "" {
		s.APIToken = model.NewID() + model.NewID()
		a.markDirty()
	}
	port := s.RemotePort
	if port == 0 {
		port = 8463
	}
	addr := "127.0.0.1:" + strconv.Itoa(port)
	if lan {
		addr = "0.0.0.0:" + strconv.Itoa(port)
	}
	locale := mygo.App.Locale()
	api := &apiServer{app: a, token: s.APIToken, port: port, lan: lan,
		locale: locale, pageHTML: remotePageHTML(locale)}
	mux := http.NewServeMux()
	mux.HandleFunc("/", api.page)
	mux.HandleFunc("/api/health", api.auth(api.health))
	mux.HandleFunc("/api/downloads", api.auth(api.downloads))
	mux.HandleFunc("/api/add", api.auth(api.add))
	mux.HandleFunc("/api/pause", api.auth(api.pause))
	mux.HandleFunc("/api/resume", api.auth(api.resume))
	mux.HandleFunc("/api/remove", api.auth(api.remove))
	mux.HandleFunc("/api/queues", api.auth(api.queues))
	mux.HandleFunc("/api/queue", api.auth(api.queue))
	mux.HandleFunc("/api/options", api.auth(api.options))
	api.srv = &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w", addr, err)
	}
	go func() { _ = api.srv.Serve(ln) }()
	a.api = api
	return nil
}

// Close stops the API.
func (s *apiServer) Close() {
	if s != nil && s.srv != nil {
		_ = s.srv.Close()
	}
}

// onMain runs fn on the main thread and waits for it.
func (a *App) onMain(fn func()) {
	win := a.win
	if win == nil {
		return
	}
	done := make(chan struct{})
	var claimed atomic.Bool
	win.Update(func() {
		if !claimed.CompareAndSwap(false, true) {
			return
		}
		defer close(done)
		fn()
	})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		// Cancel a queued callback or wait until the running one has finished
		// writing its result before reading that result on the HTTP goroutine.
		if !claimed.CompareAndSwap(false, true) {
			<-done
		}
	}
}

func (s *apiServer) auth(next func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || s.token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/add", "/api/pause", "/api/resume", "/api/remove", "/api/queue":
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				http.Error(w, "POST only", http.StatusMethodNotAllowed)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *apiServer) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"ok": true, "app": "downmygo", "version": Version, "locale": s.locale})
}

func (s *apiServer) downloadList() []apiDownload {
	out := make([]apiDownload, 0, len(s.app.st.Downloads))
	for _, d := range s.app.st.Downloads {
		out = append(out, apiDownload{
			ID: d.ID, Name: d.FileName, URL: d.URL, Size: d.Size, Done: d.Done,
			Percent: d.Percent(), Speed: d.Speed, Status: d.Status.String(),
			State: statusText(d), Error: s.app.errorText(d), Category: d.Category,
			Queue: d.Queue, Dir: d.Dir,
			Added: d.Added.Format(time.RFC3339),
		})
	}
	return out
}

func (s *apiServer) downloads(w http.ResponseWriter, r *http.Request) {
	var list []apiDownload
	var speed float64
	s.app.onMain(func() {
		list = s.downloadList()
		speed = s.app.TotalSpeed()
	})
	writeJSON(w, map[string]any{"downloads": list, "speed": speed})
}

func isLocalRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && net.ParseIP(host).IsLoopback()
}

func (s *apiServer) add(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		URL       string `json:"url"`
		Queue     string `json:"queue"`
		Start     *bool  `json:"start"`
		Dir       string `json:"dir"`
		Name      string `json:"name"`
		Referer   string `json:"referer"`
		Cookies   string `json:"cookies"`
		Duplicate bool   `json:"duplicate"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	body.URL = strings.TrimSpace(body.URL)
	u, err := url.Parse(body.URL)
	if err != nil || !(u.Scheme == "magnet" || (looksLikeURL(body.URL) && u.Hostname() != "")) {
		http.Error(w, "not an http(s) link", http.StatusBadRequest)
		return
	}
	if body.Dir != "" && (s.lan || !isLocalRequest(r)) {
		http.Error(w, "custom directory requires loopback API", http.StatusForbidden)
		return
	}
	var id, name, reason string
	capture := func(d *model.Download) {
		if d != nil {
			id, name = d.ID, d.FileName
		}
	}
	if torrent.IsTorrent(body.URL) {
		s.app.onMain(func() { capture(s.app.addLink(body.URL)) })
		if id == "" {
			http.Error(w, "could not add the torrent", http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"id": id, "name": name})
		return
	}
	s.app.onMain(func() {
		s.app.add = AddForm{
			URL: body.URL, Dir: body.Dir, FileName: body.Name,
			Category: "general", Connections: s.app.st.Settings.Connections,
			UserAgent: s.app.st.Settings.UserAgent, Referer: body.Referer,
			Cookies: body.Cookies, Queue: body.Queue, StartNow: true,
			Duplicate: body.Duplicate,
		}
		if body.Start != nil {
			s.app.add.StartNow = *body.Start
		}
		capture(s.app.commitAdd())
		if id == "" {
			reason = s.app.add.Err
		}
	})
	if id == "" {
		if reason == "" {
			reason = "could not add the link"
		}
		http.Error(w, reason, http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"id": id, "name": name})
}

func (s *apiServer) pause(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		var body struct{ ID string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		id = body.ID
	}
	s.app.onMain(func() { s.app.Pause(id) })
	writeJSON(w, map[string]any{"ok": true})
}

func (s *apiServer) resume(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		var body struct{ ID string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		id = body.ID
	}
	s.app.onMain(func() { s.app.Resume(id) })
	writeJSON(w, map[string]any{"ok": true})
}

func (s *apiServer) remove(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	del := r.URL.Query().Get("delete") == "1"
	s.app.onMain(func() { s.app.Remove(id, del) })
	writeJSON(w, map[string]any{"ok": true})
}

func (s *apiServer) queues(w http.ResponseWriter, r *http.Request) {
	type q struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Running bool   `json:"running"`
		Count   int    `json:"count"`
	}
	var out []q
	s.app.onMain(func() {
		for _, queue := range s.app.st.Queues {
			n := 0
			for _, d := range s.app.st.Downloads {
				if d.Queue == queue.ID {
					n++
				}
			}
			out = append(out, q{queue.ID, queue.Name, s.app.queueRunning[queue.ID], n})
		}
	})
	writeJSON(w, out)
}

func (s *apiServer) queue(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	action := r.URL.Query().Get("action")
	s.app.onMain(func() {
		if action == "stop" {
			s.app.StopQueue(id)
		} else {
			s.app.StartQueue(id)
		}
	})
	writeJSON(w, map[string]any{"ok": true})
}

func (s *apiServer) options(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	s.app.onMain(func() {
		body = map[string]any{
			"downloadDir": s.app.st.Settings.DownloadDir,
			"connections": s.app.st.Settings.Connections,
			"globalLimit": s.app.st.Settings.GlobalLimit,
		}
	})
	writeJSON(w, body)
}

// page serves a credential-free document. Only the per-response nonce changes.
func (s *apiServer) page(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	nonce := rand.Text()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'")
	page := s.pageHTML
	if page == "" {
		page = remotePageHTML("en")
	}
	_, _ = w.Write([]byte(strings.Replace(page, "__NONCE__", nonce, 1)))
}

// remotePageHTML says the remote page in the language of msgs.
func remotePageHTML(tag string) string {
	msgs := locales.In(tag)
	return strings.NewReplacer(
		"__LANG__", tag,
		"__TITLE__", msgs.RemoteTitle(),
		"__PLACEHOLDER__", msgs.RemotePlaceholder(),
		"__ADD__", msgs.RemoteAdd(),
		"__LOADING__", msgs.RemoteLoading(),
		"__EMPTY__", msgs.RemoteEmpty(),
		"__PAUSE__", msgs.Pause(),
		"__RESUME__", msgs.Resume(),
		"__REMOVE__", msgs.Remove(),
		"__OF__", msgs.RemoteOf("__DONE__", "__SIZE__"),
	).Replace(remotePage)
}

const remotePage = `<!doctype html>
<html lang="__LANG__"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta name="theme-color" content="#0e1116">
<title>__TITLE__</title>
<style>
:root{color-scheme:light dark;--bg:#f6f7fb;--card:#fff;--ink:#10131a;--muted:#667085;--line:#e3e7ef;--accent:#3b6ef6;--ok:#12b76a;--bad:#f04438}
@media(prefers-color-scheme:dark){:root{--bg:#0e1116;--card:#171b22;--ink:#edf1f7;--muted:#98a2b3;--line:#262c36;--accent:#6e93ff}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--ink);font:16px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:16px;padding-bottom:40px}
header{display:flex;align-items:center;gap:10px;margin:4px 0 18px}
.logo{width:34px;height:34px;border-radius:10px;background:linear-gradient(135deg,#3b6ef6,#12b8a6);display:grid;place-items:center;color:#fff;font-weight:800;font-size:18px}
h1{font-size:20px;margin:0;letter-spacing:-.02em}
.sub{color:var(--muted);font-size:13px;margin-left:auto}
form{display:flex;gap:8px;background:var(--card);border:1px solid var(--line);border-radius:14px;padding:8px;margin-bottom:16px}
input{flex:1;min-width:0;border:0;background:transparent;color:inherit;font:inherit;padding:10px;outline:none}
button{border:0;border-radius:10px;padding:10px 16px;font:inherit;font-weight:600;background:var(--accent);color:#fff}
button.ghost{background:transparent;color:var(--muted);padding:6px 10px;font-size:13px}
.card{background:var(--card);border:1px solid var(--line);border-radius:14px;padding:12px 14px;margin-bottom:10px}
.row{display:flex;align-items:center;gap:10px}
.name{font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.meta{color:var(--muted);font-size:13px;margin-top:3px}
.bar{height:6px;border-radius:99px;background:var(--line);overflow:hidden;margin-top:10px}
.bar>i{display:block;height:100%;background:var(--accent);border-radius:99px;transition:width .4s}
.done .bar>i{background:var(--ok)}.err .bar>i{background:var(--bad)}
.pct{margin-left:auto;font-variant-numeric:tabular-nums;color:var(--muted);font-size:13px}
.empty{color:var(--muted);text-align:center;padding:40px 0}
</style></head><body>
<header><div class="logo">d</div><h1>downmygo</h1><span class="sub" id="speed"></span></header>
<form id="add"><input id="url" placeholder="__PLACEHOLDER__" autocomplete="off" autocapitalize="off"><button>__ADD__</button></form>
<div id="list"><div class="empty">__LOADING__</div></div>
<script nonce="__NONCE__">
// Discard credentials cached by older versions. Keep the token only in this tab's memory.
try { localStorage.removeItem("downmygo-token"); } catch {}
let token = "";
let busy = false;
async function api(path, options = {}) {
  if (!token) token = prompt("downmygo token (Options → Advanced)") || "";
  if (!token) throw Error("Authorization required");
  const response = await fetch(path, {...options, redirect:"error", headers:{Authorization:"Bearer "+token, "Content-Type":"application/json"}});
  if (response.status === 401) token = "";
  if (!response.ok) throw Error(response.status + " " + response.statusText);
  return response.json();
}
const fmt = n => n>=1073741824?(n/1073741824).toFixed(1)+" GB":n>=1048576?(n/1048576).toFixed(1)+" MB":n>=1024?(n/1024).toFixed(0)+" KB":n+" B";
const spd = n => n>0?fmt(n)+"/s":"";
const of = x => "__OF__".replace("__DONE__", fmt(x.done)).replace("__SIZE__", x.size>0?fmt(x.size):"?");
const list = document.getElementById("list");
const speed = document.getElementById("speed");
function node(parent, tag, cls, text = "") {
  const el = document.createElement(tag);
  el.className = cls;
  el.textContent = text;
  parent.append(el);
  return el;
}
function card(x) {
  const pct = x.status === "Complete" ? 100 : Math.max(0, Math.min(100, Math.round(x.percent*100)));
  const el = node(list, "div", x.status === "Complete" ? "card done" : x.status === "Error" ? "card err" : "card");
  const title = node(el, "div", "row");
  node(title, "div", "name", x.name);
  node(title, "div", "pct", pct+"%");
  const state = x.status === "Downloading" ? spd(x.speed) : x.statusText;
  node(el, "div", "meta", [of(x), state, x.error].filter(Boolean).join(" · "));
  node(node(el, "div", "bar"), "i", "").style.width = pct+"%";
  const row = node(el, "div", "row");
  row.style.marginTop = "8px";
  function action(name, label) {
    const button = node(row, "button", "ghost", label);
    if (name === "remove") button.style.marginLeft = "auto";
    button.addEventListener("click", async () => {
      try { await api("/api/"+name+"?id="+encodeURIComponent(x.id), {method:"POST"}); await load(); }
      catch (err) { speed.textContent = err.message; }
    });
  }
  if (["Downloading", "Connecting", "Seeding"].includes(x.status)) action("pause", "__PAUSE__");
  if (["Paused", "Error"].includes(x.status)) action("resume", "__RESUME__");
  action("remove", "__REMOVE__");
}
async function load() {
  if (busy) return;
  busy = true;
  try {
    const result = await api("/api/downloads");
    speed.textContent = spd(result.speed);
    list.replaceChildren();
    if (!result.downloads.length) node(list,"div","empty","__EMPTY__");
    result.downloads.forEach(card);
  } catch (err) {
    list.replaceChildren();
    node(list,"button","ghost",err.message+" ↻").addEventListener("click",load);
  } finally { busy = false; }
}
document.getElementById("add").addEventListener("submit", async event => {
  event.preventDefault();
  const u = document.getElementById("url");
  if (!u.value.trim()) return;
  try {
    await api("/api/add",{method:"POST",body:JSON.stringify({url:u.value.trim()})});
    u.value = "";
    await load();
  } catch (err) { speed.textContent = err.message; }
});
load(); setInterval(() => { if (token) load(); }, 2000);
</script></body></html>`
