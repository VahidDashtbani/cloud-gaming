//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procSetWindowTextW   = user32.NewProc("SetWindowTextW")
	procGetWindowTextW   = user32.NewProc("GetWindowTextW")
	procGetWindowTextLen = user32.NewProc("GetWindowTextLengthW")
	procMessageBoxW      = user32.NewProc("MessageBoxW")
)

const (
	wsOverlappedWindow = 0x00CF0000
	wsVisible          = 0x10000000
	wsChild            = 0x40000000
	wsTabstop          = 0x00010000
	esAutohscroll      = 0x0080
	wsExClientEdge     = 0x00000200

	wmCreate  = 0x0001
	wmDestroy = 0x0002
	wmCommand = 0x0111

	idEditToken = 101
	idBtnRun    = 102
	idBtnEnd    = 103
	idLblStatus = 104
)

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     syscall.Handle
	HIcon         syscall.Handle
	HCursor       syscall.Handle
	HbrBackground syscall.Handle
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       syscall.Handle
}

type point struct {
	X int32
	Y int32
}

type msg struct {
	Hwnd    syscall.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

var (
	guiServerURL string
	hEditToken   syscall.Handle
	hLblStatus   syscall.Handle
)

func mustUTF16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func setWinText(hwnd syscall.Handle, text string) {
	procSetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(mustUTF16Ptr(text))))
}

func getWinText(hwnd syscall.Handle) string {
	n, _, _ := procGetWindowTextLen.Call(uintptr(hwnd))
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), n+1)
	return syscall.UTF16ToString(buf)
}

func showMsgBox(hwnd syscall.Handle, title, text string) {
	procMessageBoxW.Call(
		uintptr(hwnd),
		uintptr(unsafe.Pointer(mustUTF16Ptr(text))),
		uintptr(unsafe.Pointer(mustUTF16Ptr(title))),
		0,
	)
}

func callServerRun(serverURL, token string) error {
	endpoint := strings.TrimRight(serverURL, "/") + "/api/run"
	payload, _ := json.Marshal(map[string]string{"token": strings.TrimSpace(token)})
	client := &http.Client{Timeout: 6 * time.Second}
	resp, err := client.Post(endpoint, "application/json", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func callServerEnd(serverURL string) error {
	endpoint := strings.TrimRight(serverURL, "/") + "/api/end"
	client := &http.Client{Timeout: 6 * time.Second}
	resp, err := client.Post(endpoint, "application/json", strings.NewReader(`{}`))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func wndProc(hwnd syscall.Handle, uMsg uint32, wParam, lParam uintptr) uintptr {
	switch uMsg {
	case wmCreate:
		procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(mustUTF16Ptr("STATIC"))),
			uintptr(unsafe.Pointer(mustUTF16Ptr("Token (cg1_...):"))),
			wsChild|wsVisible,
			20, 18, 420, 22,
			uintptr(hwnd), 0, 0, 0,
		)

		eHwnd, _, _ := procCreateWindowExW.Call(
			wsExClientEdge,
			uintptr(unsafe.Pointer(mustUTF16Ptr("EDIT"))),
			uintptr(unsafe.Pointer(mustUTF16Ptr(""))),
			wsChild|wsVisible|wsTabstop|esAutohscroll,
			20, 44, 420, 28,
			uintptr(hwnd), idEditToken, 0, 0,
		)
		hEditToken = syscall.Handle(eHwnd)

		procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(mustUTF16Ptr("BUTTON"))),
			uintptr(unsafe.Pointer(mustUTF16Ptr("Run Stream"))),
			wsChild|wsVisible|wsTabstop,
			20, 88, 195, 36,
			uintptr(hwnd), idBtnRun, 0, 0,
		)

		procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(mustUTF16Ptr("BUTTON"))),
			uintptr(unsafe.Pointer(mustUTF16Ptr("End Stream"))),
			wsChild|wsVisible|wsTabstop,
			245, 88, 195, 36,
			uintptr(hwnd), idBtnEnd, 0, 0,
		)

		sHwnd, _, _ := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(mustUTF16Ptr("STATIC"))),
			uintptr(unsafe.Pointer(mustUTF16Ptr("Status: Idle"))),
			wsChild|wsVisible,
			20, 138, 420, 24,
			uintptr(hwnd), idLblStatus, 0, 0,
		)
		hLblStatus = syscall.Handle(sHwnd)
		return 0

	case wmCommand:
		ctrlID := int(wParam & 0xFFFF)
		switch ctrlID {
		case idBtnRun:
			tok := strings.TrimSpace(getWinText(hEditToken))
			if tok == "" {
				showMsgBox(hwnd, "OBS Client", "Please paste cg1_... token first.")
				return 0
			}
			setWinText(hLblStatus, "Status: Starting stream...")
			if err := callServerRun(guiServerURL, tok); err != nil {
				setWinText(hLblStatus, "Status: Error")
				showMsgBox(hwnd, "Run Stream Error", err.Error())
				return 0
			}
			setWinText(hLblStatus, "Status: Streaming")
			go openBrowser(strings.TrimRight(guiServerURL, "/"))
			return 0

		case idBtnEnd:
			setWinText(hLblStatus, "Status: Stopping stream...")
			if err := callServerEnd(guiServerURL); err != nil {
				setWinText(hLblStatus, "Status: Error")
				showMsgBox(hwnd, "End Stream Error", err.Error())
				return 0
			}
			setWinText(hLblStatus, "Status: Idle")
			return 0
		}

	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(uMsg), wParam, lParam)
	return ret
}

func runWindowsGUI(serverURL string) {
	guiServerURL = serverURL
	className := mustUTF16Ptr("CloudGamingOBSClientWindow")
	wc := wndClassExW{
		LpfnWndProc:   syscall.NewCallback(wndProc),
		HbrBackground: syscall.Handle(6), // COLOR_WINDOW + 1
		LpszClassName: className,
	}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(mustUTF16Ptr("OBS Stream Client"))),
		wsOverlappedWindow|wsVisible,
		200, 200, 475, 220,
		0, 0, 0, 0,
	)
	if hwnd == 0 {
		return
	}

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}
