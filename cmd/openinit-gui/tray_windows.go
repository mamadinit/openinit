package main

import (
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"

	"openinit/internal/core"
)

// The window's close button only hides it, as people know from other V2Ray
// programs. An icon next to the clock brings it back.

var shell32 = windows.NewLazySystemDLL("shell32.dll")

const (
	wmDestroy         = 0x0002
	wmClose           = 0x0010
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmShowWindow      = 0x0018
	wmLeftUp          = 0x0202
	wmRightUp         = 0x0205
	wmTray            = 0x8001 // ours; the webview package uses 0x8000

	swHide     = 0
	swShow     = 5
	swMinimize = 6
	swRestore  = 9
)

type notifyIcon struct {
	size            uint32
	hwnd            uintptr
	id              uint32
	flags           uint32
	callback        uint32
	icon            uintptr
	tip             [128]uint16
	state, mask     uint32
	info            [256]uint16
	version         uint32
	infoTitle       [64]uint16
	infoFlags       uint32
	guid            windows.GUID
	largeIconHandle uintptr
}

// trayTexts come from the page, which knows the language.
type trayTexts struct {
	Open, Connect, Disconnect, Exit, Hint, Tip string
}

type tray struct {
	a       *app
	hwnd    uintptr
	next    uintptr // the window procedure of the webview package
	icon    uintptr
	shown   bool   // the icon is there
	created uint32 // message: the taskbar was started again
	quit    bool
	texts   atomic.Pointer[trayTexts]
}

//go:uintptrescapes
func call(name string, args ...uintptr) uintptr {
	r, _, _ := user32.NewProc(name).Call(args...)
	return r
}

func wide(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		p = new(uint16)
	}
	return p
}

// newTray has to run on the thread of the window.
func newTray(a *app, hwnd uintptr) *tray {
	t := &tray{a: a, hwnd: hwnd}
	t.texts.Store(&trayTexts{Open: "Open openinit", Connect: "Connect", Disconnect: "Disconnect", Exit: "Exit",
		Hint: "openinit keeps running here.", Tip: title})
	var self windows.Handle
	windows.GetModuleHandleEx(0, nil, &self)
	const image, width, height = 1, 49, 50 // SM_CXSMICON, SM_CYSMICON
	t.icon = call("LoadImageW", uintptr(self), 1, image, call("GetSystemMetrics", width), call("GetSystemMetrics", height), 0)
	if t.icon == 0 { // built without resources
		const application = 32512
		t.icon = call("LoadIconW", 0, application)
	}
	t.created = uint32(call("RegisterWindowMessageW", uintptr(unsafe.Pointer(wide("TaskbarCreated")))))
	index := -4 // GWLP_WNDPROC
	t.next = call("SetWindowLongPtrW", hwnd, uintptr(index), windows.NewCallback(t.proc))
	t.add()
	return t
}

func (t *tray) notify(action uintptr, flags uint32, info string) bool {
	d := notifyIcon{hwnd: t.hwnd, id: 1, flags: flags, callback: wmTray, icon: t.icon}
	d.size = uint32(unsafe.Sizeof(d))
	put := func(dst []uint16, s string) {
		u, _ := windows.UTF16FromString(s)
		copy(dst[:len(dst)-1], u)
	}
	put(d.tip[:], t.texts.Load().Tip)
	put(d.info[:], info)
	put(d.infoTitle[:], title)
	r, _, _ := shell32.NewProc("Shell_NotifyIconW").Call(action, uintptr(unsafe.Pointer(&d)))
	return r != 0
}

const (
	nimAdd, nimModify, nimDelete        = 0, 1, 2
	nifMessage, nifIcon, nifTip, nifTxt = 1, 2, 4, 16
)

func (t *tray) add() { t.shown = t.notify(nimAdd, nifMessage|nifIcon|nifTip, "") }

func (t *tray) setTexts(x trayTexts) {
	t.texts.Store(&x)
	t.a.w.Dispatch(func() { t.notify(nimModify, nifTip, "") })
}

func (t *tray) proc(hwnd, msg, wp, lp uintptr) uintptr {
	switch {
	case msg == wmClose && !t.quit:
		t.hide()
		return 0
	case msg == wmQueryEndSession:
		return 1
	case msg == wmEndSession: // Windows shuts down, or an installer needs our files
		if wp != 0 {
			t.exit()
		}
		return 0
	case msg == wmShowWindow:
		t.a.w.Eval(map[bool]string{true: "window._shown && _shown(true)", false: "window._shown && _shown(false)"}[wp != 0])
	case msg == wmDestroy:
		t.notify(nimDelete, 0, "")
	case msg == wmTray && lp&0xffff == wmLeftUp:
		t.show()
		return 0
	case msg == wmTray && lp&0xffff == wmRightUp:
		go func() { // the service may take a moment to answer
			s, err := t.a.c.State()
			t.a.w.Dispatch(func() { t.menu(s.Status, err == nil) })
		}()
		return 0
	case msg == uintptr(t.created) && t.created != 0:
		t.add()
	}
	return call("CallWindowProcW", t.next, hwnd, msg, wp, lp)
}

func (t *tray) hide() {
	if !t.shown {
		if t.add(); !t.shown { // no taskbar: never lose the window
			call("ShowWindow", t.hwnd, swMinimize)
			return
		}
	}
	call("ShowWindow", t.hwnd, swHide)
	if t.a.load()["tray_hint"] == nil {
		t.a.store("tray_hint", "shown")
		t.notify(nimModify, nifTxt, t.texts.Load().Hint)
	}
}

func (t *tray) show() { present(t.hwnd) }

func (t *tray) hidden() bool {
	return call("IsWindowVisible", t.hwnd) == 0 || call("IsIconic", t.hwnd) != 0
}

// present brings a window to the front, also one of another openinit process.
func present(hwnd uintptr) {
	how := uintptr(swShow)
	if call("IsIconic", hwnd) != 0 {
		how = swRestore
	}
	call("ShowWindow", hwnd, how)
	call("SetForegroundWindow", hwnd)
}

func (t *tray) exit() {
	t.quit = true
	call("DestroyWindow", t.hwnd)
}

func active(status string) bool { return status != core.Disconnected && status != core.Disconnecting }

func (t *tray) menu(status string, running bool) {
	const (
		open = iota + 1
		toggle
		exit
	)
	x := t.texts.Load()
	m := call("CreatePopupMenu")
	defer call("DestroyMenu", m)
	const text, separator = 0, 0x800
	call("AppendMenuW", m, text, open, uintptr(unsafe.Pointer(wide(x.Open))))
	if running {
		call("AppendMenuW", m, text, toggle, uintptr(unsafe.Pointer(wide(map[bool]string{true: x.Disconnect, false: x.Connect}[active(status)]))))
	}
	call("AppendMenuW", m, separator, 0, 0)
	call("AppendMenuW", m, text, exit, uintptr(unsafe.Pointer(wide(x.Exit))))
	call("SetMenuDefaultItem", m, open, 0)
	var p struct{ x, y int32 }
	call("GetCursorPos", uintptr(unsafe.Pointer(&p)))
	call("SetForegroundWindow", t.hwnd) // or the menu stays open after a click elsewhere
	const returnChoice, rightButton = 0x100, 0x2
	switch call("TrackPopupMenu", m, returnChoice|rightButton, uintptr(p.x), uintptr(p.y), 0, t.hwnd, 0) {
	case open:
		t.show()
	case toggle:
		go func() {
			var err error
			if active(status) {
				err = t.a.c.Call("Disconnect", nil)
			} else {
				err = t.a.c.Call("Connect", nil, "")
			}
			if err != nil { // the window explains it
				t.a.w.Dispatch(t.show)
			}
		}()
	case exit:
		if active(status) && running {
			t.show()
			t.a.w.Eval("window._quit && _quit()") // asks what to do with the connection
		} else {
			t.exit()
		}
	}
}

// pages that the window may open in the browser.
var pages = map[string]string{
	"telegram": "https://t.me/mamadinit",
	"github":   "https://github.com/mamadinit/openinit",
}

func openPage(name string) error {
	u, ok := pages[name]
	if !ok {
		return windows.ERROR_FILE_NOT_FOUND
	}
	verb, _ := windows.UTF16PtrFromString("open")
	file, _ := windows.UTF16PtrFromString(u)
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}
