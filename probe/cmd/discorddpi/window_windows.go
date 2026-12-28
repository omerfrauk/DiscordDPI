package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"discorddpi/probe/internal/launcher"
)

const (
	appTitle  = "DiscordDPI"
	className = "DiscordDPIWindow"

	idMain   = 1 // IDOK, so Enter presses it
	idRescan = 101

	iconID          = 1 // GROUP_ID in packaging/icon/windows_resource.py
	imageIcon       = 1
	metricIcon      = 11 // SM_CXICON
	metricSmallIcon = 49 // SM_CXSMICON

	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmSetFont        = 0x0030
	wmCommand        = 0x0111
	wmCtlColorStatic = 0x0138
	wmShow           = 0x8000 // WM_APP: the launcher has a new view
	wmFinished       = 0x8001 // the launcher has ended

	styleWindow  = 0x00CA0000 // caption, system menu, minimize box
	styleChild   = 0x50000000 // child, visible
	styleTabStop = 0x00010000
	styleDefault = 0x00000001

	boxYesNo    = 0x04
	boxError    = 0x10
	boxWarning  = 0x30
	boxDefault2 = 0x100
	answerYes   = 6

	colorText    = 0x00202020 // 0x00BBGGRR
	colorMuted   = 0x00606060
	colorGood    = 0x003C7A1E
	colorProblem = 0x001A5CB4

	swHide, swShow, swRestore = 0, 5, 9
	systemDPIAware            = ^uintptr(1) // DPI_AWARENESS_CONTEXT_SYSTEM_AWARE, -2
	useDefaultPosition        = 0x80000000
	alreadyExists             = syscall.Errno(183)
	baseDPI                   = 96
	windowWidth               = 380
	windowHeight              = 232
)

// commonControls asks for the current button style instead of the Windows 95 one.
const commonControls = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0"><dependency><dependentAssembly>
<assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
</dependentAssembly></dependency></assembly>`

var (
	user32 = syscall.NewLazyDLL("user32.dll")
	gdi32  = syscall.NewLazyDLL("gdi32.dll")
	kernel = syscall.NewLazyDLL("kernel32.dll")

	registerClass    = user32.NewProc("RegisterClassExW")
	createWindow     = user32.NewProc("CreateWindowExW")
	defWindowProc    = user32.NewProc("DefWindowProcW")
	destroyWindow    = user32.NewProc("DestroyWindow")
	getMessage       = user32.NewProc("GetMessageW")
	isDialogMessage  = user32.NewProc("IsDialogMessageW")
	translateMessage = user32.NewProc("TranslateMessage")
	dispatchMessage  = user32.NewProc("DispatchMessageW")
	postMessage      = user32.NewProc("PostMessageW")
	postQuitMessage  = user32.NewProc("PostQuitMessage")
	sendMessage      = user32.NewProc("SendMessageW")
	setWindowText    = user32.NewProc("SetWindowTextW")
	enableWindow     = user32.NewProc("EnableWindow")
	showWindow       = user32.NewProc("ShowWindow")
	setForeground    = user32.NewProc("SetForegroundWindow")
	findWindow       = user32.NewProc("FindWindowW")
	invalidateRect   = user32.NewProc("InvalidateRect")
	adjustWindowRect = user32.NewProc("AdjustWindowRectEx")
	loadImage        = user32.NewProc("LoadImageW")
	getSystemMetrics = user32.NewProc("GetSystemMetrics")
	loadCursor       = user32.NewProc("LoadCursorW")
	messageBox       = user32.NewProc("MessageBoxW")
	setDPIAwareness  = user32.NewProc("SetProcessDpiAwarenessContext")
	getDPI           = user32.NewProc("GetDpiForSystem")
	createFont       = gdi32.NewProc("CreateFontW")
	getStockObject   = gdi32.NewProc("GetStockObject")
	setTextColor     = gdi32.NewProc("SetTextColor")
	createMutex      = kernel.NewProc("CreateMutexW")
	releaseMutex     = kernel.NewProc("ReleaseMutex")
	createActCtx     = kernel.NewProc("CreateActCtxW")
	activateActCtx   = kernel.NewProc("ActivateActCtx")
	getModuleHandle  = kernel.NewProc("GetModuleHandleW")
)

type wndClass struct {
	size, style                        uint32
	proc                               uintptr
	classExtra, windowExtra            int32
	instance, icon, cursor, background uintptr
	menuName, className                *uint16
	smallIcon                          uintptr
}

type message struct {
	window         uintptr
	id             uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
	private        uint32
}

type actCtx struct {
	size, flags          uint32
	source               *uint16
	architecture, langID uint16
	directory            *uint16
	resource             uintptr
	application          *uint16
	module               uintptr
}

type rect struct{ left, top, right, bottom int32 }

// window is the only window. Everything except show and close runs on its thread.
type window struct {
	do func(launcher.Command)

	handle, title, detail, main, rescan, note uintptr
	dpi                                       int

	mu     sync.Mutex
	latest launcher.View // written by the launcher
	view   launcher.View // what is on screen
}

func text(s string) *uint16 {
	pointer, err := syscall.UTF16PtrFromString(s)
	if err != nil { // only for a NUL inside s
		return new(uint16)
	}
	return pointer
}

func pointer(s *uint16) uintptr { return uintptr(unsafe.Pointer(s)) }

// claimSingleInstance brings an already open window forward and returns false.
func claimSingleInstance() bool {
	_, _, err := createMutex.Call(0, 0, pointer(text(`Local\DiscordDPI`)))
	if !errors.Is(err, alreadyExists) {
		return true
	}
	if open, _, _ := findWindow.Call(pointer(text(className)), 0); open != 0 {
		showWindow.Call(open, swRestore)
		setForeground.Call(open)
	}
	return false
}

func showError(s string) {
	messageBox.Call(0, pointer(text(s)), pointer(text(appTitle)), boxError)
}

func newWindow() (*window, error) {
	runtime.LockOSThread() // a window belongs to the thread that made it
	setDPIAwareness.Call(systemDPIAware)
	useCurrentControls()
	w := &window{do: func(launcher.Command) {}, dpi: baseDPI}
	if dpi, _, _ := getDPI.Call(); dpi != 0 {
		w.dpi = int(dpi)
	}
	instance, _, _ := getModuleHandle.Call(0)
	cursor, _, _ := loadCursor.Call(0, 32512) // IDC_ARROW
	white, _, _ := getStockObject.Call(0)     // WHITE_BRUSH
	class := wndClass{
		proc: syscall.NewCallback(w.handleMessage), instance: instance,
		cursor: cursor, background: white, className: text(className),
		icon: icon(instance, metricIcon), smallIcon: icon(instance, metricSmallIcon),
	}
	class.size = uint32(unsafe.Sizeof(class))
	if atom, _, err := registerClass.Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return nil, err
	}
	frame := rect{right: int32(w.scale(windowWidth)), bottom: int32(w.scale(windowHeight))}
	adjustWindowRect.Call(uintptr(unsafe.Pointer(&frame)), styleWindow, 0, 0)
	handle, _, err := createWindow.Call(0, pointer(text(className)), pointer(text(appTitle)), styleWindow,
		useDefaultPosition, useDefaultPosition, uintptr(frame.right-frame.left), uintptr(frame.bottom-frame.top),
		0, 0, instance, 0)
	if handle == 0 {
		return nil, err
	}
	w.handle = handle
	big, normal, small := w.font(20, 600), w.font(11, 400), w.font(9, 400)
	w.title = w.child("STATIC", "", 0, 0, 24, 18, 332, 36, big)
	w.detail = w.child("STATIC", "", 0, 0, 24, 58, 332, 44, normal)
	w.main = w.child("BUTTON", "", styleTabStop|styleDefault, idMain, 24, 108, 332, 36, normal)
	w.rescan = w.child("BUTTON", "Yeniden tara", styleTabStop, idRescan, 24, 152, 120, 28, small)
	w.note = w.child("STATIC", "Ayar ararken Discord'un adresleri Cloudflare veya Google DNS'e sorulur.",
		0, 0, 24, 190, 332, 32, small)
	w.draw()
	showWindow.Call(handle, swShow)
	return w, nil
}

// icon loads the program's own icon at a system size. Without it Windows shows a plain one.
func icon(instance, metric uintptr) uintptr {
	size, _, _ := getSystemMetrics.Call(metric)
	handle, _, _ := loadImage.Call(instance, iconID, imageIcon, size, size, 0)
	return handle
}

func useCurrentControls() {
	path := filepath.Join(os.TempDir(), "DiscordDPI.manifest")
	if os.WriteFile(path, []byte(commonControls), 0o600) != nil {
		return // the buttons only look older
	}
	defer os.Remove(path)
	context := actCtx{source: text(path)}
	context.size = uint32(unsafe.Sizeof(context))
	handle, _, _ := createActCtx.Call(uintptr(unsafe.Pointer(&context)))
	if handle == ^uintptr(0) {
		return
	}
	var cookie uintptr
	activateActCtx.Call(handle, uintptr(unsafe.Pointer(&cookie)))
	syscall.NewLazyDLL("comctl32.dll").Load()
}

func (w *window) scale(n int) int { return n * w.dpi / baseDPI }

func (w *window) font(points, weight int) uintptr {
	height := -points * w.dpi / 72
	font, _, _ := createFont.Call(uintptr(height), 0, 0, 0, uintptr(weight), 0, 0, 0,
		1, 0, 0, 5, 0, pointer(text("Segoe UI"))) // default charset, ClearType
	return font
}

func (w *window) child(class, label string, style, id uintptr, x, y, width, height int, font uintptr) uintptr {
	handle, _, _ := createWindow.Call(0, pointer(text(class)), pointer(text(label)), styleChild|style,
		uintptr(w.scale(x)), uintptr(w.scale(y)), uintptr(w.scale(width)), uintptr(w.scale(height)),
		w.handle, id, 0, 0)
	sendMessage.Call(handle, wmSetFont, font, 1)
	return handle
}

func (w *window) loop() {
	var m message
	for {
		got, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(got) <= 0 {
			return
		}
		if handled, _, _ := isDialogMessage.Call(w.handle, uintptr(unsafe.Pointer(&m))); handled != 0 {
			continue
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&m)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// show is called by the launcher from its own goroutine.
func (w *window) show(view launcher.View) {
	w.mu.Lock()
	w.latest = view
	w.mu.Unlock()
	postMessage.Call(w.handle, wmShow, 0, 0)
}

func (w *window) close() { postMessage.Call(w.handle, wmFinished, 0, 0) }

func (w *window) handleMessage(handle, id, wParam, lParam uintptr) uintptr {
	switch id {
	case wmShow:
		w.mu.Lock()
		w.view = w.latest
		w.mu.Unlock()
		w.draw()
		return 0
	case wmCommand:
		w.pressed(wParam & 0xFFFF)
		return 0
	case wmClose:
		if w.view.Status != launcher.Connected || w.confirm("DiscordDPI kapanınca Discord da kapanacak.") {
			w.do(launcher.Quit)
		}
		return 0
	case wmFinished:
		destroyWindow.Call(handle)
		return 0
	case wmDestroy:
		postQuitMessage.Call(0)
		return 0
	case wmCtlColorStatic:
		setTextColor.Call(wParam, w.color(lParam))
		white, _, _ := getStockObject.Call(0)
		return white
	}
	result, _, _ := defWindowProc.Call(handle, id, wParam, lParam)
	return result
}

func (w *window) color(control uintptr) uintptr {
	switch {
	case control != w.title:
		return colorMuted
	case w.view.Status == launcher.Connected:
		return colorGood
	case w.view.Status >= launcher.DiscordMissing:
		return colorProblem
	}
	return colorText
}

func (w *window) pressed(id uintptr) {
	if w.view.Busy() {
		return
	}
	switch id {
	case idRescan:
		w.do(launcher.Rescan)
	case idMain:
		command := wordsFor(w.view).command
		if command == launcher.Close && !w.confirm("Discord kapanacak.") {
			return
		}
		if command == launcher.Restart && !w.confirm("Discord kapanıp yeniden açılacak.") {
			return
		}
		w.do(command)
	}
}

func (w *window) confirm(what string) bool {
	answer, _, _ := messageBox.Call(w.handle, pointer(text(what+" Sesli görüşmedeysen görüşme sona erer.\n\nDevam edilsin mi?")),
		pointer(text(appTitle)), boxYesNo|boxWarning|boxDefault2)
	return answer == answerYes
}

func (w *window) draw() {
	words := wordsFor(w.view)
	setWindowText.Call(w.title, pointer(text(words.title)))
	setWindowText.Call(w.detail, pointer(text(words.detail)))
	setWindowText.Call(w.main, pointer(text(words.button)))
	enabled := uintptr(1)
	if w.view.Busy() {
		enabled = 0
	}
	enableWindow.Call(w.main, enabled)
	enableWindow.Call(w.rescan, enabled)
	invalidateRect.Call(w.handle, 0, 1)
}

type words struct {
	title, detail, button string
	command               launcher.Command
}

func wordsFor(view launcher.View) words {
	const open, again = "Discord'u Aç", "Yeniden Dene"
	switch view.Status {
	case launcher.Scanning:
		return words{"Ayar aranıyor", "Ağında çalışan ayar deneniyor.", "Bekle...", launcher.Open}
	case launcher.Starting:
		return words{"Başlatılıyor", "Windows izin isterse Evet'e bas. Discord'un güncellenmesi için gerekli.", "Bekle...", launcher.Open}
	case launcher.Stopping:
		return words{"Kapatılıyor", "Discord'un kapanması bekleniyor.", "Bekle...", launcher.Open}
	case launcher.Ready:
		return words{"Hazır", "Discord kapalı. Buradan açabilirsin.", open, launcher.Open}
	case launcher.Connected:
		detail := "Yalnızca Discord'un trafiği yönlendiriliyor. Bu pencere açık kalsın."
		if view.RescanFailed {
			detail = "Tarama sonuç vermedi. Önceki ayar kullanılıyor."
		}
		return words{"Discord bağlı", detail, "Kapat", launcher.Close}
	case launcher.NeedsRestart:
		return words{"Discord bağlı değil", "Discord bu uygulama olmadan açılmış. Yeniden başlatınca bağlanır.", "Discord'u Yeniden Başlat", launcher.Restart}
	case launcher.DiscordMissing:
		return words{"Discord bulunamadı", "Discord'u discord.com adresinden kur, sonra yeniden dene.", again, launcher.Open}
	case launcher.NoStrategy:
		return words{"Çalışan ayar yok", "Bu ağda çalışan ayar bulunamadı. Başka bir ağda yeniden dene.", again, launcher.Rescan}
	case launcher.ScanFailed:
		return words{"Tarama yapılamadı", "İnternet bağlantını ve antivirüs uyarılarını kontrol et.", again, launcher.Rescan}
	case launcher.EngineFailed:
		return words{"Bağlantı aracı durdu", "Antivirüs programın engellemiş olabilir. Kontrol edip yeniden dene.", again, launcher.Open}
	case launcher.DiscordWontQuit:
		return words{"Discord kapanmadı", "Discord'u sağ alttaki simgesinden kapat, sonra yeniden dene.", again, launcher.Open}
	case launcher.LaunchFailed:
		return words{"Discord açılamadı", "Yeniden açmayı dene.", again, launcher.Open}
	case launcher.PermissionDenied:
		return words{"İzin gerekli", "İzin olmadan Discord güncelleme ekranında kalır. Yeniden deneyip Evet'e bas.", again, launcher.Open}
	case launcher.RedirectFailed:
		return words{"Ayar yapılamadı", "Antivirüs programın hosts dosyasını koruyor olabilir. Uyarı çıktıysa bize gönder.", again, launcher.Open}
	default:
		return words{"Kapalı", "Discord'u aç, gerekli ayarı uygulama bulsun.", open, launcher.Open}
	}
}
