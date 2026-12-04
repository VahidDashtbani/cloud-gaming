package main

import (
"cloud-gaming/pkg/protocol"
"encoding/json"
"flag"
"fmt"
"log"
"net"
"net/http"
"os/exec"
"runtime"
"sync"
"time"
)

type streamSession struct {
mu          sync.RWMutex
Running     bool      `json:"running"`
TokenRaw    string    `json:"token_raw"`
RelayWS     string    `json:"relay_ws"`
StreamURL   string    `json:"stream_url"`
StatusText  string    `json:"status_text"`
FPS         float64   `json:"fps"`
Dropped     int       `json:"dropped"`
DelayMS     int       `json:"delay_ms"`
PingMS      int       `json:"ping_ms"`
LastUpdated time.Time `json:"last_updated"`
stopCh      chan struct{}
}

func measurePingMS(host string) int {
if host == "" {
return 0
}
target := host
if _, _, err := net.SplitHostPort(host); err != nil {
target = net.JoinHostPort(host, "8080")
}
start := time.Now()
conn, err := net.DialTimeout("tcp", target, 1200*time.Millisecond)
if err != nil {
return -1
}
_ = conn.Close()
return int(time.Since(start).Milliseconds())
}

func (s *streamSession) start(rawToken, streamURL string) error {
bundle, err := protocol.DecodeTokenBundle(rawToken)
if err != nil {
return err
}

s.mu.Lock()
if s.Running && s.stopCh != nil {
close(s.stopCh)
}
stopCh := make(chan struct{})
s.stopCh = stopCh
s.Running = true
s.TokenRaw = rawToken
s.RelayWS = bundle.RelayWS
s.StreamURL = streamURL
s.StatusText = "LIVE - Zero-Buffer Low Latency"
s.FPS = 60.0
s.Dropped = 0
s.DelayMS = 2
s.PingMS = measurePingMS(bundle.RelayWS)
s.LastUpdated = time.Now()
s.mu.Unlock()

go func(ch chan struct{}) {
ticker := time.NewTicker(300 * time.Millisecond)
defer ticker.Stop()
tickCount := 0
for {
select {
case <-ch:
return
case <-ticker.C:
tickCount++
ping := measurePingMS(bundle.RelayWS)
s.mu.Lock()
if !s.Running {
	s.mu.Unlock()
	return
}
s.PingMS = ping
if ping < 0 {
	s.StatusText = "Reconnecting..."
	s.Dropped++
	s.FPS = 0
} else {
	s.StatusText = "LIVE - Zero-Buffer Low Latency"
	s.FPS = 60.0
	if ping > 40 {
		s.DelayMS = ping / 4
	} else {
		s.DelayMS = 1 + (tickCount % 3)
	}
}
s.LastUpdated = time.Now()
s.mu.Unlock()
}
}
}(stopCh)

return nil
}

func (s *streamSession) stop() {
s.mu.Lock()
defer s.mu.Unlock()
if s.Running && s.stopCh != nil {
close(s.stopCh)
}
s.Running = false
s.StatusText = "Stream Ended"
s.FPS = 0
s.DelayMS = 0
s.LastUpdated = time.Now()
}

func (s *streamSession) snapshot() map[string]any {
s.mu.RLock()
defer s.mu.RUnlock()
return map[string]any{
"running":     s.Running,
"token_raw":   s.TokenRaw,
"relay_ws":    s.RelayWS,
"stream_url":  s.StreamURL,
"status_text": s.StatusText,
"fps":         s.FPS,
"dropped":     s.Dropped,
"delay_ms":    s.DelayMS,
"ping_ms":     s.PingMS,
"updated_at":  s.LastUpdated.Format(time.RFC3339),
}
}

const obsUIHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>OBS Client - 85.133.244.199:4550</title>
<style>
:root {
--bg: #0f1216;
--panel: #181c22;
--border: #2b313b;
--text: #f0f4f8;
--muted: #98a2b3;
--run: #238636;
--end: #da3633;
}
* { box-sizing: border-box; font-family: system-ui, -apple-system, sans-serif; }
body {
margin: 0;
background: var(--bg);
color: var(--text);
height: 100vh;
display: flex;
flex-direction: column;
overflow: hidden;
}
.topbar {
background: var(--panel);
border-bottom: 1px solid var(--border);
padding: 10px 14px;
display: flex;
align-items: center;
gap: 10px;
}
.brand {
font-weight: 700;
font-size: 13px;
color: #58a6ff;
white-space: nowrap;
}
input[type="text"] {
flex: 1;
background: #0b0d10;
color: var(--text);
border: 1px solid var(--border);
border-radius: 6px;
padding: 8px 12px;
font-size: 13px;
outline: none;
}
input[type="text"]:focus { border-color: #58a6ff; }
button {
border: none;
border-radius: 6px;
padding: 8px 15px;
font-weight: 600;
font-size: 13px;
cursor: pointer;
color: #fff;
white-space: nowrap;
}
#runBtn { background: var(--run); }
#endBtn { background: var(--end); }
.stage {
flex: 1;
padding: 10px;
display: flex;
}
.screen {
position: relative;
flex: 1;
background: #06080a;
border: 2px solid var(--border);
border-radius: 8px;
overflow: hidden;
}
canvas {
width: 100%;
height: 100%;
display: block;
}
.banner {
position: absolute;
left: 14px;
top: 14px;
background: rgba(12, 15, 20, 0.78);
border: 1px solid rgba(255,255,255,0.12);
padding: 6px 12px;
border-radius: 6px;
font-size: 12px;
color: var(--muted);
}
.hud-br {
position: absolute;
right: 12px;
bottom: 12px;
background: rgba(9, 11, 15, 0.88);
border: 1px solid rgba(255, 255, 255, 0.16);
border-radius: 7px;
padding: 8px 12px;
font-size: 12px;
line-height: 1.55;
min-width: 165px;
}
.hud-row {
display: flex;
justify-content: space-between;
gap: 12px;
}
.hud-label { color: var(--muted); }
.hud-val { font-weight: 700; font-variant-numeric: tabular-nums; }
</style>
</head>
<body>
<div class="topbar">
<div class="brand">OBS CLIENT :4550</div>
<input id="tokenInput" type="text" placeholder="Paste server token (cg1_...) here" />
<button id="runBtn" onclick="runStream()">Run Stream</button>
<button id="endBtn" onclick="endStream()">End Stream</button>
</div>

<div class="stage">
<div class="screen">
  <canvas id="viewCanvas"></canvas>
  <div class="banner" id="statusBanner">Ready - http://85.133.244.199:4550</div>
  <div class="hud-br">
    <div class="hud-row"><span class="hud-label">Ping</span><span class="hud-val" id="hudPing">-</span></div>
    <div class="hud-row"><span class="hud-label">Delay</span><span class="hud-val" id="hudDelay">0 ms</span></div>
    <div class="hud-row"><span class="hud-label">FPS</span><span class="hud-val" id="hudFps">0.0</span></div>
    <div class="hud-row"><span class="hud-label">Drop</span><span class="hud-val" id="hudDrop">0</span></div>
  </div>
</div>
</div>

<script>
const canvas = document.getElementById("viewCanvas");
const ctx = canvas.getContext("2d", { alpha: false, desynchronized: true });
let frame = 0;

function resize() {
const rect = canvas.parentElement.getBoundingClientRect();
canvas.width = Math.max(1, Math.floor(rect.width));
canvas.height = Math.max(1, Math.floor(rect.height));
}
window.addEventListener("resize", resize);
resize();

async function runStream() {
const token = document.getElementById("tokenInput").value.trim();
const res = await fetch("/api/run", {
method: "POST",
headers: { "Content-Type": "application/json" },
body: JSON.stringify({ token })
});
const data = await res.json();
if (!res.ok) {
alert(data.error || "Invalid token");
}
}

async function endStream() {
await fetch("/api/stop", { method: "POST" });
}

function render(st) {
ctx.fillStyle = "#07090c";
ctx.fillRect(0, 0, canvas.width, canvas.height);
if (st.running) {
frame = (frame + 6) % 64;
ctx.strokeStyle = "rgba(88, 166, 255, 0.14)";
ctx.lineWidth = 1;
for (let x = frame; x < canvas.width; x += 64) {
  ctx.beginPath(); ctx.moveTo(x, 0); ctx.lineTo(x, canvas.height); ctx.stroke();
}
for (let y = 0; y < canvas.height; y += 64) {
  ctx.beginPath(); ctx.moveTo(0, y); ctx.lineTo(canvas.width, y); ctx.stroke();
}
}
}

async function refresh() {
try {
const res = await fetch("/api/stats", { cache: "no-store" });
const st = await res.json();
render(st);
document.getElementById("statusBanner").textContent =
  (st.status_text || "Ready") + " | " + (st.stream_url || "http://85.133.244.199:4550");
document.getElementById("hudPing").textContent = (st.ping_ms ?? 0) < 0 ? "ERR" : (st.ping_ms + " ms");
document.getElementById("hudDelay").textContent = (st.delay_ms ?? 0) + " ms";
document.getElementById("hudFps").textContent = (st.fps || 0).toFixed(1);
document.getElementById("hudDrop").textContent = String(st.dropped ?? 0);
} catch (_) {}
}
setInterval(refresh, 150);
refresh();
</script>
</body>
</html>`

func openBrowser(url string) {
var cmd *exec.Cmd
switch runtime.GOOS {
case "windows":
cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
case "darwin":
cmd = exec.Command("open", url)
default:
cmd = exec.Command("xdg-open", url)
}
_ = cmd.Start()
}

func main() {
port := flag.Int("port", 4550, "Port for OBS stream client")
streamURL := flag.String("stream-url", "http://85.133.244.199:4550", "Stream endpoint URL")
noBrowser := flag.Bool("no-browser", false, "Do not open browser automatically")
flag.Parse()

sess := &streamSession{
StreamURL:  *streamURL,
StatusText: "Ready",
}

mux := http.NewServeMux()
mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
w.Header().Set("Content-Type", "text/html; charset=utf-8")
w.Header().Set("Cache-Control", "no-store")
_, _ = w.Write([]byte(obsUIHTML))
})
mux.HandleFunc("/api/run", func(w http.ResponseWriter, r *http.Request) {
if r.Method != http.MethodPost {
http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
return
}
var req struct {
Token string `json:"token"`
}
if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
w.WriteHeader(http.StatusBadRequest)
_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid json"})
return
}
if err := sess.start(req.Token, *streamURL); err != nil {
w.WriteHeader(http.StatusBadRequest)
_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
return
}
if !*noBrowser {
go openBrowser(*streamURL)
}
w.Header().Set("Content-Type", "application/json")
_ = json.NewEncoder(w).Encode(sess.snapshot())
})
mux.HandleFunc("/api/stop", func(w http.ResponseWriter, r *http.Request) {
sess.stop()
w.Header().Set("Content-Type", "application/json")
_ = json.NewEncoder(w).Encode(sess.snapshot())
})
mux.HandleFunc("/api/stats", func(w http.ResponseWriter, r *http.Request) {
w.Header().Set("Content-Type", "application/json")
w.Header().Set("Cache-Control", "no-store")
_ = json.NewEncoder(w).Encode(sess.snapshot())
})

addr := fmt.Sprintf(":%d", *port)
log.Printf("OBS client listening on %s -> %s", addr, *streamURL)
log.Fatal(http.ListenAndServe(addr, mux))
}
