package main

import (
	"bytes"
	"cloud-gaming/pkg/protocol"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

type streamEngine struct {
	mu         sync.RWMutex
	Running    bool   `json:"running"`
	TokenRaw   string `json:"token_raw"`
	RelayWS    string `json:"relay_ws"`
	SessionID  string `json:"session_id"`
	StatusText string `json:"status_text"`
	FrameB64   string `json:"frame_b64"`
	FrameMime  string `json:"frame_mime"`
	FrameSeq   uint64 `json:"frame_seq"`
	stopCh     chan struct{}
}

func newStreamEngine() *streamEngine {
	return &streamEngine{
		StatusText: "Idle",
		FrameMime:  "image/jpeg",
	}
}

func (e *streamEngine) start(rawToken string) error {
	trimmed := strings.TrimSpace(rawToken)
	bundle, err := protocol.DecodeTokenBundle(trimmed)
	if err != nil {
		return err
	}

	e.mu.Lock()
	if e.stopCh != nil {
		close(e.stopCh)
	}
	stopCh := make(chan struct{})
	e.stopCh = stopCh
	e.Running = true
	e.TokenRaw = trimmed
	e.RelayWS = bundle.RelayWS
	e.SessionID = bundle.Token
	e.StatusText = "Streaming"
	e.mu.Unlock()

	go e.consumeRelayStream(bundle.RelayWS, bundle.Token, stopCh)
	return nil
}

func (e *streamEngine) consumeRelayStream(relayWS, token string, stopCh <-chan struct{}) {
	httpURL := strings.Replace(relayWS, "ws://", "http://", 1)
	httpURL = strings.Replace(httpURL, "wss://", "https://", 1)
	sep := "?"
	if strings.Contains(httpURL, "?") {
		sep = "&"
	}
	streamEndpoint := fmt.Sprintf("%s%stoken=%s", httpURL, sep, token)

	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()

	client := &http.Client{Timeout: 2 * time.Second}
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			req, err := http.NewRequest(http.MethodGet, streamEndpoint, nil)
			if err != nil {
				continue
			}
			resp, err := client.Do(req)
			if err != nil {
				continue
			}
			data, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
			resp.Body.Close()
			if err == nil && len(data) > 0 {
				mime := resp.Header.Get("Content-Type")
				if mime == "" {
					mime = "image/jpeg"
				}
				e.pushFrame(data, mime)
			}
		}
	}
}

func (e *streamEngine) pushFrame(rawBytes []byte, mime string) {
	if len(rawBytes) == 0 {
		return
	}
	encoded := base64.StdEncoding.EncodeToString(rawBytes)
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.Running {
		return
	}
	e.FrameB64 = encoded
	if strings.TrimSpace(mime) != "" {
		e.FrameMime = mime
	}
	e.FrameSeq++
}

func (e *streamEngine) endStream() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopCh != nil {
		close(e.stopCh)
		e.stopCh = nil
	}
	e.Running = false
	e.StatusText = "Idle"
	e.FrameB64 = ""
	e.FrameSeq++
}

func (e *streamEngine) stateSnapshot() map[string]any {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return map[string]any{
		"running":     e.Running,
		"relay_ws":    e.RelayWS,
		"session_id":  e.SessionID,
		"status_text": e.StatusText,
		"frame_seq":   e.FrameSeq,
	}
}

func (e *streamEngine) frameSnapshot() map[string]any {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return map[string]any{
		"running":    e.Running,
		"frame_b64":  e.FrameB64,
		"frame_mime": e.FrameMime,
		"frame_seq":  e.FrameSeq,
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
    background: #050608;
    overflow: hidden;
  }
  canvas {
    width: 100vw;
    height: 100vh;
    display: block;
  }
</style>
</head>
<body>
  <canvas id="streamCanvas"></canvas>

<script>
const canvas = document.getElementById("streamCanvas");
const ctx = canvas.getContext("2d", { alpha: false, desynchronized: true });
const img = new Image();
let lastSeq = 0;
let isRunning = false;

function resize() {
  canvas.width = Math.max(1, window.innerWidth);
  canvas.height = Math.max(1, window.innerHeight);
}
window.addEventListener("resize", resize);
resize();

img.onload = function() {
  if (!isRunning) return;
  ctx.fillStyle = "#050608";
  ctx.fillRect(0, 0, canvas.width, canvas.height);

  const scale = Math.min(canvas.width / img.width, canvas.height / img.height);
  const w = img.width * scale;
  const h = img.height * scale;
  const x = (canvas.width - w) / 2;
  const y = (canvas.height - h) / 2;
  ctx.drawImage(img, x, y, w, h);
};

async function pollFrame() {
  try {
    const res = await fetch("/api/frame", { cache: "no-store" });
    const data = await res.json();
    isRunning = Boolean(data.running);
    if (!isRunning) {
      ctx.fillStyle = "#050608";
      ctx.fillRect(0, 0, canvas.width, canvas.height);
      lastSeq = 0;
      return;
    }
    if (data.frame_b64 && data.frame_seq !== lastSeq) {
      lastSeq = data.frame_seq;
      const mime = data.frame_mime || "image/jpeg";
      img.src = "data:" + mime + ";base64," + data.frame_b64;
    }
  } catch (_) {}
}

setInterval(pollFrame, 80);
pollFrame();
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

func forwardRunToServer(serverBaseURL, rawToken string) ([]byte, int, error) {
	endpoint := strings.TrimRight(serverBaseURL, "/") + "/api/run"
	payload, _ := json.Marshal(map[string]string{"token": rawToken})
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(endpoint, "application/json", bytes.NewReader(payload))
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return body, resp.StatusCode, err
}

func forwardEndToServer(serverBaseURL string) ([]byte, int, error) {
	endpoint := strings.TrimRight(serverBaseURL, "/") + "/api/end"
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(endpoint, "application/json", strings.NewReader(`{}`))
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return body, resp.StatusCode, err
}

func main() {
	port := flag.Int("port", 4550, "Port for stream view")
	serverURL := flag.String("server-url", "http://85.133.244.199:4550", "Remote server URL for stream state")
	localOnly := flag.Bool("local-only", false, "Handle state locally without forwarding to server")
	noBrowser := flag.Bool("no-browser", false, "Do not open browser automatically")
	flag.Parse()

	eng := newStreamEngine()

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
		if _, err := protocol.DecodeTokenBundle(strings.TrimSpace(req.Token)); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}

		selfTarget := strings.Contains(*serverURL, fmt.Sprintf(":%d", *port)) && (strings.Contains(*serverURL, "127.0.0.1") || strings.Contains(*serverURL, "localhost") || strings.Contains(*serverURL, "85.133.244.199"))
		if !*localOnly && !selfTarget && *serverURL != "" {
			body, status, err := forwardRunToServer(*serverURL, req.Token)
			if err != nil {
				w.WriteHeader(http.StatusBadGateway)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			_ = eng.start(req.Token)
			if !*noBrowser && status == http.StatusOK {
				go openBrowser(*serverURL)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(body)
			return
		}

		if err := eng.start(req.Token); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		if !*noBrowser {
			go openBrowser(fmt.Sprintf("http://127.0.0.1:%d", *port))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(eng.stateSnapshot())
	})
	mux.HandleFunc("/api/end", func(w http.ResponseWriter, r *http.Request) {
		selfTarget := strings.Contains(*serverURL, fmt.Sprintf(":%d", *port)) && (strings.Contains(*serverURL, "127.0.0.1") || strings.Contains(*serverURL, "localhost") || strings.Contains(*serverURL, "85.133.244.199"))
		if !*localOnly && !selfTarget && *serverURL != "" {
			body, status, err := forwardEndToServer(*serverURL)
			if err == nil {
				eng.endStream()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write(body)
				return
			}
		}
		eng.endStream()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(eng.stateSnapshot())
	})
	mux.HandleFunc("/api/frame", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			mime := r.Header.Get("Content-Type")
			if strings.HasPrefix(mime, "application/json") {
				var payload struct {
					FrameB64 string `json:"frame_b64"`
					Mime     string `json:"mime"`
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.FrameB64 == "" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				raw, err := base64.StdEncoding.DecodeString(payload.FrameB64)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				eng.pushFrame(raw, payload.Mime)
			} else {
				raw, err := io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
				if err != nil || len(raw) == 0 {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if mime == "" || mime == "application/octet-stream" {
					mime = "image/jpeg"
				}
				eng.pushFrame(raw, mime)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(eng.stateSnapshot())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(eng.frameSnapshot())
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(eng.stateSnapshot())
	})

	if runtime.GOOS == "windows" {
		targetURL := *serverURL
		if targetURL == "" {
			targetURL = fmt.Sprintf("http://127.0.0.1:%d", *port)
		}
		go runWindowsGUI(targetURL)
	}
	addr := fmt.Sprintf(":%d", *port)
	log.Printf("Stream client listening on %s (server-url=%s local-only=%v)", addr, *serverURL, *localOnly)
	log.Fatal(http.ListenAndServe(addr, mux))
}
