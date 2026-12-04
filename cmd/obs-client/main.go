package main

import (
"cloud-gaming/pkg/protocol"
"encoding/json"
"flag"
"fmt"
"log"
"net/http"
"os/exec"
"runtime"
"sync"
)

type streamState struct {
mu         sync.RWMutex
Running    bool   `json:"running"`
TokenRaw   string `json:"token_raw"`
RelayWS    string `json:"relay_ws"`
StatusText string `json:"status_text"`
}

func (s *streamState) start(rawToken string) error {
bundle, err := protocol.DecodeTokenBundle(rawToken)
if err != nil {
return err
}

s.mu.Lock()
defer s.mu.Unlock()
s.Running = true
s.TokenRaw = rawToken
s.RelayWS = bundle.RelayWS
s.StatusText = "Streaming"
return nil
}

func (s *streamState) endStream() {
s.mu.Lock()
defer s.mu.Unlock()
s.Running = false
s.StatusText = "Idle"
}

func (s *streamState) snapshot() map[string]any {
s.mu.RLock()
defer s.mu.RUnlock()
return map[string]any{
"running":     s.Running,
"relay_ws":    s.RelayWS,
"status_text": s.StatusText,
}
}

const webStreamOnlyHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>Stream View :4550</title>
<style>
* { box-sizing: border-box; }
html, body {
margin: 0;
padding: 0;
width: 100%;
height: 100%;
background: #06080a;
overflow: hidden;
display: flex;
align-items: center;
justify-content: center;
}
canvas {
width: 100vw;
height: 100vh;
display: block;
}
#msg {
position: fixed;
color: #9aa4b2;
font-family: system-ui, -apple-system, sans-serif;
font-size: 14px;
pointer-events: none;
}
</style>
</head>
<body>
<canvas id="streamCanvas"></canvas>
<div id="msg">Waiting for stream...</div>

<script>
const canvas = document.getElementById("streamCanvas");
const ctx = canvas.getContext("2d", { alpha: false, desynchronized: true });
const msgEl = document.getElementById("msg");
let isRunning = false;
let offset = 0;

function resize() {
canvas.width = Math.max(1, window.innerWidth);
canvas.height = Math.max(1, window.innerHeight);
}
window.addEventListener("resize", resize);
resize();

function draw() {
ctx.fillStyle = "#06080a";
ctx.fillRect(0, 0, canvas.width, canvas.height);

if (isRunning) {
msgEl.style.display = "none";
offset = (offset + 6) % 64;
ctx.strokeStyle = "rgba(88, 166, 255, 0.14)";
ctx.lineWidth = 1;
for (let x = offset; x < canvas.width; x += 64) {
  ctx.beginPath(); ctx.moveTo(x, 0); ctx.lineTo(x, canvas.height); ctx.stroke();
}
for (let y = 0; y < canvas.height; y += 64) {
  ctx.beginPath(); ctx.moveTo(0, y); ctx.lineTo(canvas.width, y); ctx.stroke();
}
} else {
msgEl.style.display = "block";
msgEl.textContent = "Stream not active";
}
requestAnimationFrame(draw);
}
requestAnimationFrame(draw);

async function syncState() {
try {
const res = await fetch("/api/state", { cache: "no-store" });
const st = await res.json();
isRunning = Boolean(st.running);
} catch (_) {}
}
setInterval(syncState, 300);
syncState();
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
port := flag.Int("port", 4550, "Port for stream view")
viewURL := flag.String("view-url", "http://85.133.244.199:4550", "Browser URL to open on Run Stream")
noBrowser := flag.Bool("no-browser", false, "Do not open browser automatically")
flag.Parse()

st := &streamState{StatusText: "Idle"}

mux := http.NewServeMux()
mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
w.Header().Set("Content-Type", "text/html; charset=utf-8")
w.Header().Set("Cache-Control", "no-store")
_, _ = w.Write([]byte(webStreamOnlyHTML))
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
if err := st.start(req.Token); err != nil {
w.WriteHeader(http.StatusBadRequest)
_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
return
}
if !*noBrowser {
go openBrowser(*viewURL)
}
w.Header().Set("Content-Type", "application/json")
_ = json.NewEncoder(w).Encode(st.snapshot())
})
mux.HandleFunc("/api/end", func(w http.ResponseWriter, r *http.Request) {
st.endStream()
w.Header().Set("Content-Type", "application/json")
_ = json.NewEncoder(w).Encode(st.snapshot())
})
mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
w.Header().Set("Content-Type", "application/json")
w.Header().Set("Cache-Control", "no-store")
_ = json.NewEncoder(w).Encode(st.snapshot())
})

addr := fmt.Sprintf(":%d", *port)
log.Printf("Stream client listening on %s", addr)
log.Fatal(http.ListenAndServe(addr, mux))
}
