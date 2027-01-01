package apps

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A matcher is one of:
//
//	/usr/bin/foo      this executable
//	dir:/opt/foo      any executable below the directory
//	snap:firefox      a snap
//	flatpak:org.x.Y   a flatpak app
//	name:foo          a process or script with this file name
func ValidMatcher(m string) error {
	kind, v, ok := strings.Cut(m, ":")
	switch {
	case strings.ContainsAny(m, "\n\"\x00"):
	case strings.HasPrefix(m, "/") && filepath.Clean(m) == m && len(m) > 1:
		return nil
	case ok && kind == "dir" && filepath.Clean(v) == v && strings.Count(v, "/") >= 2 && v[0] == '/':
		return nil
	case ok && (kind == "snap" || kind == "flatpak" || kind == "name") && v != "" && !strings.Contains(v, "/"):
		return nil
	}
	return fmt.Errorf("%q is not a valid app", m)
}

func processName(s string) string { return s }

// Resolve turns a command name or path into a matcher.
func Resolve(command string) (string, error) {
	if ValidMatcher(command) == nil && !strings.HasPrefix(command, "/") {
		return command, nil
	}
	path, err := exec.LookPath(command)
	if err != nil {
		return "", fmt.Errorf("program %q was not found", command)
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("use an absolute path or a program name")
	}
	if name, ok := strings.CutPrefix(path, "/snap/bin/"); ok {
		name, _, _ = strings.Cut(name, ".")
		return "snap:" + name, nil
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if real == "/usr/bin/snap" {
		return "snap:" + filepath.Base(path), nil
	}
	// Big apps start through a wrapper script and run helpers from their own directory.
	for _, base := range []string{"/opt/", "/usr/lib/", "/usr/share/", "/usr/lib64/", "/usr/libexec/"} {
		if rest, ok := strings.CutPrefix(real, base); ok {
			parts := strings.Split(rest, "/")
			if base == "/opt/" && len(parts) > 2 { // /opt/vendor/product/...
				return "dir:" + base + parts[0] + "/" + parts[1], nil
			}
			if len(parts) > 1 && !strings.HasSuffix(parts[0], "-linux-gnu") {
				return "dir:" + base + parts[0], nil
			}
		}
	}
	f, err := os.Open(real)
	if err != nil {
		return "", err
	}
	defer f.Close()
	head := make([]byte, 4096)
	n, _ := f.Read(head)
	text := string(head[:n])
	if strings.HasPrefix(text, "#!") {
		if strings.Contains(text, "/snap/bin/") { // Ubuntu's transitional packages
			return "snap:" + filepath.Base(path), nil
		}
		return "name:" + filepath.Base(real), nil
	}
	return real, nil
}

type proc struct {
	pid, ppid int
	exe       string
	cgroup    string // relative, without leading slash
	args      []string
}

func matches(m string, p *proc) bool {
	kind, v, ok := strings.Cut(m, ":")
	if !ok || m[0] == '/' {
		return p.exe == m
	}
	leaf := filepath.Base(p.cgroup)
	switch kind {
	case "dir":
		return strings.HasPrefix(p.exe, v+"/")
	case "snap":
		return strings.HasPrefix(leaf, "snap."+v+".") || strings.HasPrefix(p.exe, "/snap/"+v+"/")
	case "flatpak":
		return strings.HasPrefix(leaf, "app-flatpak-"+strings.ReplaceAll(v, "-", `\x2d`)+"-")
	case "name":
		if filepath.Base(p.exe) == v {
			return true
		}
		// Scripts: the interpreter's first non-option argument.
		for i, a := range p.args {
			if i > 0 && !strings.HasPrefix(a, "-") {
				return filepath.Base(a) == v
			}
		}
	}
	return false
}

func readProc(pid int) *proc {
	dir := "/proc/" + strconv.Itoa(pid)
	exe, err := os.Readlink(dir + "/exe")
	if err != nil { // kernel thread, or gone
		return nil
	}
	p := &proc{pid: pid, exe: strings.TrimSuffix(exe, " (deleted)")}
	stat, _ := os.ReadFile(dir + "/stat")
	if i := strings.LastIndexByte(string(stat), ')'); i > 0 {
		if f := strings.Fields(string(stat[i+1:])); len(f) > 1 {
			p.ppid, _ = strconv.Atoi(f[1])
		}
	}
	cg, _ := os.ReadFile(dir + "/cgroup")
	for l := range strings.Lines(string(cg)) {
		if rest, ok := strings.CutPrefix(l, "0::/"); ok {
			p.cgroup = strings.TrimSuffix(strings.TrimSpace(rest), " (deleted)")
		}
	}
	cmd, _ := os.ReadFile(dir + "/cmdline")
	p.args = strings.Split(strings.TrimRight(string(cmd), "\x00"), "\x00")
	return p
}

func snapshot() map[int]*proc {
	all := map[int]*proc{}
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		if pid, err := strconv.Atoi(e.Name()); err == nil {
			if p := readProc(pid); p != nil {
				all[pid] = p
			}
		}
	}
	return all
}

// Tracker keeps the scopes up to date while it runs.
type Tracker struct {
	Options

	mu       sync.Mutex
	matchers []string
	scopes   []string
	wake     chan struct{}
	stop     chan struct{}
}

func (t *Tracker) own() string    { return t.Base + "/apps" }
func (t *Tracker) parked() string { return t.Base + "/other" }

func (t *Tracker) Start() error {
	for _, d := range []string{t.own(), t.parked()} {
		if err := os.MkdirAll(filepath.Join(t.Root, d), 0o755); err != nil {
			return fmt.Errorf("cannot create a cgroup for app rules: %w", err)
		}
	}
	t.wake = make(chan struct{}, 1)
	t.stop = make(chan struct{})
	go t.watchExec(t.stop)
	go func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-t.stop:
				return
			case <-t.wake:
			case <-tick.C:
			}
			t.scan(false)
		}
	}()
	return nil
}

func (t *Tracker) Stop() {
	if t.stop == nil {
		return
	}
	close(t.stop)
	t.stop = nil
	t.mu.Lock()
	defer t.mu.Unlock()
	t.matchers, t.scopes = nil, nil
	t.park()
}

// Set replaces the app list and rescans at once. What the list means is up to
// the firewall.
func (t *Tracker) Set(matchers []string, _ bool) error {
	t.mu.Lock()
	changed := !slices.Equal(t.matchers, matchers)
	t.matchers = slices.Clone(matchers)
	if changed {
		t.park() // a removed app must leave the cgroup; the scan brings the rest back
	}
	t.mu.Unlock()
	t.scan(true)
	return nil
}

func (t *Tracker) park() {
	data, _ := os.ReadFile(filepath.Join(t.Root, t.own(), "cgroup.procs"))
	for _, pid := range strings.Fields(string(data)) {
		os.WriteFile(filepath.Join(t.Root, t.parked(), "cgroup.procs"), []byte(pid), 0o644)
	}
}

func (t *Tracker) scan(force bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var scopes []string
	if len(t.matchers) > 0 {
		scopes = t.collect(snapshot())
	}
	if force || !slices.Equal(scopes, t.scopes) {
		t.scopes = scopes
		t.OnChange(scopes)
	}
}

// collect returns the cgroups that hold the selected apps. A cgroup that
// contains nothing else (the usual case for desktop apps, snaps and flatpaks)
// is used in place. Otherwise, e.g. for a program started in a terminal, its
// processes are moved to our own cgroup.
func (t *Tracker) collect(all map[int]*proc) []string {
	selected := map[int]bool{}
	var isSelected func(p *proc, depth int) bool
	isSelected = func(p *proc, depth int) bool {
		if v, ok := selected[p.pid]; ok {
			return v
		}
		v := slices.ContainsFunc(t.matchers, func(m string) bool { return matches(m, p) })
		if parent := all[p.ppid]; !v && parent != nil && p.ppid > 1 && depth < 64 {
			v = isSelected(parent, depth+1)
		}
		selected[p.pid] = v
		return v
	}
	mixed, hit := map[string]bool{}, map[string]bool{}
	self := os.Getpid()
	for _, p := range all {
		if isSelected(p, 0) && p.pid != self {
			hit[p.cgroup] = true
		} else {
			mixed[p.cgroup] = true
		}
	}
	var scopes []string
	useOwn := false
	for cg := range hit {
		if cg == t.own() || cg == "" {
			useOwn = useOwn || cg != ""
			continue
		}
		if _, err := os.Stat(filepath.Join(t.Root, cg)); err == nil && !mixed[cg] && cg != t.parked() {
			scopes = append(scopes, cg)
			continue
		}
		for _, p := range all {
			if p.cgroup == cg && selected[p.pid] && p.pid != self {
				if err := os.WriteFile(filepath.Join(t.Root, t.own(), "cgroup.procs"),
					[]byte(strconv.Itoa(p.pid)), 0o644); err == nil {
					useOwn = true
				} else if !errors.Is(err, syscall.ESRCH) {
					log.Printf("apps: cannot move process %d (%s): %v", p.pid, p.exe, err)
				}
			}
		}
	}
	if useOwn {
		scopes = append(scopes, t.own())
	}
	slices.Sort(scopes)
	return scopes
}

// watchExec asks the kernel to report new programs, so that rules apply
// within milliseconds. Without it the periodic scan still finds them.
func (t *Tracker) watchExec(stop chan struct{}) {
	const (
		connector  = 11 // NETLINK_CONNECTOR
		cnIdxProc  = 1
		cnValProc  = 1
		mcastOn    = 1
		evExec     = 0x2
		headerSize = syscall.NLMSG_HDRLEN + 20
	)
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, connector)
	if err != nil {
		return
	}
	defer syscall.Close(fd)
	if syscall.Bind(fd, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK, Groups: cnIdxProc}) != nil {
		return
	}
	msg := make([]byte, headerSize+4)
	le := func(off int, v uint32) {
		msg[off], msg[off+1], msg[off+2], msg[off+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
	}
	le(0, uint32(len(msg)))
	msg[4] = syscall.NLMSG_DONE
	le(12, uint32(os.Getpid()))
	le(16, cnIdxProc)
	le(20, cnValProc)
	msg[32] = 4 // payload length
	le(36, mcastOn)
	if syscall.Sendto(fd, msg, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}) != nil {
		return
	}
	syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Sec: 1})
	buf := make([]byte, 4096)
	for {
		select {
		case <-stop:
			return
		default:
		}
		n, _, err := syscall.Recvfrom(fd, buf, 0)
		if err != nil {
			if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) || errors.Is(err, syscall.ENOBUFS) {
				continue
			}
			return
		}
		if n < headerSize+24 || buf[headerSize] != evExec {
			continue
		}
		pid := int(buf[headerSize+16]) | int(buf[headerSize+17])<<8 | int(buf[headerSize+18])<<16
		p := readProc(pid)
		if p == nil {
			continue
		}
		t.mu.Lock()
		hit := slices.ContainsFunc(t.matchers, func(m string) bool { return matches(m, p) })
		t.mu.Unlock()
		if hit {
			select {
			case t.wake <- struct{}{}:
			default:
			}
		}
	}
}
