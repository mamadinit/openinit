package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"rsc.io/qr"

	"openinit/gui"
	"openinit/internal/client"
	"openinit/internal/hotspot"
	"openinit/internal/sysproxy"
	"openinit/internal/version"
	"openinit/internal/winproc"
)

const title = "openinit"

type app struct {
	w  webview2.WebView
	c  client.Client
	t  *tray
	mu sync.Mutex // guards the settings file
}

func main() {
	runtime.LockOSThread()
	c, _ := client.Dial()
	a := &app{c: c}
	files := os.Args[1:]
	name, _ := windows.UTF16PtrFromString(`Local\openinit-gui`)
	if _, err := windows.CreateMutex(nil, false, name); errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		// Already open: hand over what was double-clicked and bring it to the front.
		for _, r := range a.importAll(files) {
			if e, ok := r.(map[string]string); ok {
				message(e["error"])
			}
		}
		activate()
		return
	}
	scale := systemDPI()
	a.w = webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath: filepath.Join(os.Getenv("LOCALAPPDATA"), "openinit", "webview"), AutoFocus: true,
		WindowOptions: webview2.WindowOptions{Title: title, Width: 476 * scale / 96, Height: 820 * scale / 96, IconId: 1, Center: true}})
	if a.w == nil {
		message("openinit needs the Microsoft Edge WebView2 Runtime. Install it from https://aka.ms/webview2 and start openinit again.")
		return
	}
	darkTitle(uintptr(a.w.Window()))
	a.w.SetSize(int(380*scale/96), int(460*scale/96), webview2.HintMin)
	a.t = newTray(a, uintptr(a.w.Window()))
	a.w.Bind("_call", func(id int, method, args string) { go a.serve(id, method, args, files) })
	a.w.SetHtml(gui.HTML(""))
	go a.follow()
	if sysproxy.Enabled() {
		sysproxy.StartGuard()
	}
	a.w.Run()
}

func (a *app) eval(js string) { a.w.Dispatch(func() { a.w.Eval(js) }) }

func (a *app) follow() {
	ch, err := a.c.Changes()
	if err != nil {
		return
	}
	for range ch {
		a.eval("window._changed && _changed()")
	}
}

func encode(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

// serve runs one call of the page and answers it.
func (a *app) serve(id int, method, args string, files []string) {
	v, err := a.call(method, args, files)
	if err != nil {
		code, ce := "internal", (*client.Error)(nil)
		if errors.As(err, &ce) {
			code = ce.Code
		} else if errors.Is(err, client.NotRunning) {
			code = "not_running"
		}
		a.eval(fmt.Sprintf("_done(%d, false, %s)", id, encode(map[string]string{"code": code, "msg": err.Error()})))
		return
	}
	a.eval(fmt.Sprintf("_done(%d, true, %s)", id, encode(v)))
}

func (a *app) call(method, raw string, files []string) (any, error) {
	var args []any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, err
	}
	str := func(i int) string {
		if i < len(args) {
			s, _ := args[i].(string)
			return s
		}
		return ""
	}
	switch method {
	case "GetState", "GetSettings", "ListProfiles", "HotspotClients", "AddServers", "SaveProxyServer", "AddSubscription", "UpdateSubscription", "TestServers": // JSON in a string
		var out json.RawMessage
		err := a.c.JSON(method, &out, args...)
		return out, err
	case "GetLogs", "UpdateSettings", "EditList", "Connect", "Disconnect", "SubmitAuth", "RenameProfile", "SetCredentials",
		"DeleteProfile", "SelectServer", "ResolveApp", "UpdateLists", "StartHotspot", "StopHotspot":
		var out json.RawMessage
		err := a.c.Call(method, &out, args...)
		return out, err
	case "ready":
		if len(files) > 0 {
			a.eval("_imported(" + encode(a.importAll(files)) + ")")
		}
		return nil, nil
	case "getLocal":
		l := a.load()
		l["system_proxy"], l["version"] = sysproxy.Enabled(), version.String
		return l, nil
	case "setLocal":
		return nil, a.store(str(0), str(1))
	case "setSystemProxy":
		if len(args) > 0 && args[0] == true {
			return true, sysproxy.Enable()
		}
		return true, sysproxy.Disable()
	case "pickConfigs":
		return a.importAll(openFiles(uintptr(a.w.Window()), "*.ovpn, *.conf, *.yaml, *.yml, *.txt\x00*.ovpn;*.conf;*.yaml;*.yml;*.txt\x00", true)), nil
	case "pickProgram":
		if l := openFiles(uintptr(a.w.Window()), "*.exe\x00*.exe\x00", false); len(l) > 0 {
			return l[0], nil
		}
		return "", nil
	case "importText":
		name := str(0)
		r, err := a.c.ImportText(strings.TrimSuffix(name, filepath.Ext(name)), str(1))
		if err != nil {
			return []any{map[string]string{"error": err.Error()}}, nil
		}
		return []any{r}, nil
	case "runningApps":
		return runningApps(), nil
	case "qr":
		code, err := qr.Encode(hotspot.JoinText(str(0), str(1)), qr.M)
		if err != nil {
			return nil, err
		}
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG()), nil
	case "startService":
		return nil, startService()
	case "openPage":
		return nil, openPage(str(0))
	case "setTray":
		var x trayTexts
		if err := json.Unmarshal([]byte(str(0)), &x); err != nil {
			return nil, err
		}
		a.t.setTexts(x)
		return nil, nil
	case "attention": // something waits for an answer
		a.w.Dispatch(func() {
			if a.t.hidden() {
				a.t.show()
			}
		})
		return nil, nil
	case "exit":
		a.w.Dispatch(a.t.exit)
		return nil, nil
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

func (a *app) importAll(files []string) []any {
	out := []any{}
	for _, f := range files {
		if r, err := a.c.ImportFile(f, ""); err != nil {
			out = append(out, map[string]string{"error": filepath.Base(f) + ": " + err.Error()})
		} else {
			out = append(out, r)
		}
	}
	return out
}

// ---- this user's own settings ----

func settingsFile() string {
	dir, _ := os.UserConfigDir()
	return filepath.Join(dir, "openinit", "gui.json")
}

func (a *app) load() map[string]any {
	l := map[string]any{}
	if b, err := os.ReadFile(settingsFile()); err == nil {
		json.Unmarshal(b, &l)
	}
	return l
}

func (a *app) store(key, value string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	l := a.load()
	l[key] = value
	if err := os.MkdirAll(filepath.Dir(settingsFile()), 0o700); err != nil {
		return err
	}
	return os.WriteFile(settingsFile(), []byte(encode(l)), 0o600)
}

// ---- Windows ----

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	comdlg32 = windows.NewLazySystemDLL("comdlg32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
)

func systemDPI() uint {
	if p := user32.NewProc("GetDpiForSystem"); p.Find() == nil {
		if d, _, _ := p.Call(); d >= 96 {
			return uint(d)
		}
	}
	return 96
}

func message(text string) {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(title)
	windows.MessageBox(0, t, c, windows.MB_ICONINFORMATION|windows.MB_SETFOREGROUND)
}

func activate() {
	class, _ := windows.UTF16PtrFromString("webview")
	name, _ := windows.UTF16PtrFromString(title)
	h, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(name)))
	if h != 0 {
		present(h)
	}
}

// darkTitle matches the title bar to the page, which follows the system theme.
func darkTitle(hwnd uintptr) {
	k := registryDword(`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, "AppsUseLightTheme", 1)
	if k == 0 {
		on := int32(1)
		const useImmersiveDarkMode = 20
		if p := dwmapi.NewProc("DwmSetWindowAttribute"); p.Find() == nil {
			p.Call(hwnd, useImmersiveDarkMode, uintptr(unsafe.Pointer(&on)), 4)
		}
	}
}

type openFileName struct {
	size                       uint32
	owner, instance            uintptr
	filter, customFilter       *uint16
	maxCustFilter, filterIndex uint32
	file                       *uint16
	maxFile                    uint32
	fileTitle                  *uint16
	maxFileTitle               uint32
	initialDir, title          *uint16
	flags                      uint32
	fileOffset, fileExtension  uint16
	defExt                     *uint16
	custData, hook             uintptr
	templateName               *uint16
	reserved                   uintptr
	reservedInt, flagsEx       uint32
}

// openFiles shows the file dialog on a thread of its own, so that the page
// stays alive behind it.
func openFiles(owner uintptr, filter string, multiple bool) []string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	defer windows.CoUninitialize()
	var f []uint16
	for _, part := range strings.Split(filter, "\x00") {
		u, _ := windows.UTF16FromString(part)
		f = append(f, u...)
	}
	buf := make([]uint16, 32<<10)
	const explorer, fileMustExist, noChangeDir, allowMulti = 0x80000, 0x1000, 0x8, 0x200
	o := openFileName{owner: owner, filter: &f[0], file: &buf[0], maxFile: uint32(len(buf)), flags: explorer | fileMustExist | noChangeDir}
	if multiple {
		o.flags |= allowMulti
	}
	o.size = uint32(unsafe.Sizeof(o))
	if ok, _, _ := comdlg32.NewProc("GetOpenFileNameW").Call(uintptr(unsafe.Pointer(&o))); ok == 0 {
		return nil
	}
	return splitSelection(buf)
}

// splitSelection reads "path" or "directory\0name\0name\0".
func splitSelection(buf []uint16) []string {
	var parts []string
	for len(buf) > 0 && buf[0] != 0 {
		s := windows.UTF16ToString(buf)
		parts = append(parts, s)
		buf = buf[len(windows.StringToUTF16(s)):]
	}
	if len(parts) < 2 {
		return parts
	}
	var out []string
	for _, n := range parts[1:] {
		out = append(out, filepath.Join(parts[0], n))
	}
	return out
}

func startService() error {
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString("sc.exe")
	args, _ := windows.UTF16PtrFromString("start openinitd")
	return windows.ShellExecute(0, verb, file, args, nil, windows.SW_HIDE)
}

type program struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// runningApps lists programs that are open, without Windows' own.
func runningApps() []program {
	win := strings.ToLower(os.Getenv("SystemRoot")) + `\`
	self, _ := os.Executable()
	own := strings.ToLower(filepath.Dir(self)) + `\`
	out := []program{}
	for _, p := range winproc.List() {
		if l := strings.ToLower(p); strings.HasPrefix(l, win) || strings.HasPrefix(l, own) {
			continue
		}
		name := description(p)
		if name == "" {
			name = strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		}
		out = append(out, program{name, p})
	}
	slices.SortFunc(out, func(a, b program) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

// description reads the product name out of a program file.
func description(path string) string {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 {
		return ""
	}
	info := make([]byte, size)
	if windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&info[0])) != nil {
		return ""
	}
	var tr *[2]uint16
	var n uint32
	if windows.VerQueryValue(unsafe.Pointer(&info[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&tr), &n) != nil || n < 4 {
		return ""
	}
	var s *uint16
	if windows.VerQueryValue(unsafe.Pointer(&info[0]), fmt.Sprintf(`\StringFileInfo\%04x%04x\FileDescription`, tr[0], tr[1]), unsafe.Pointer(&s), &n) != nil || n == 0 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16PtrToString(s))
}
