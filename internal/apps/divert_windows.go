package apps

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"openinit/internal/mark"
	"openinit/internal/netcfg"
	"openinit/internal/winproc"
)

// WinDivert hands us the packets that programs send. TCP connections of the
// listed ones are reflected to a local listener, which dials the real target
// on the other interface; for UDP the payload is forwarded the same way.
// Packets of everyone else are put back untouched.

var (
	dll          = windows.NewLazyDLL(dllPath())
	divertOpen   = dll.NewProc("WinDivertOpen")
	divertRecv   = dll.NewProc("WinDivertRecv")
	divertSend   = dll.NewProc("WinDivertSend")
	divertClose  = dll.NewProc("WinDivertClose")
	divertParam  = dll.NewProc("WinDivertSetParam")
	checksumProc = dll.NewProc("WinDivertHelperCalcChecksums")
)

func dllPath() string {
	self, err := os.Executable()
	if err != nil {
		return "WinDivert.dll"
	}
	return filepath.Join(filepath.Dir(self), "WinDivert.dll")
}

// address is WINDIVERT_ADDRESS. The flag bits sit in the second field.
type address struct {
	timestamp int64
	bits      uint32
	_         uint32
	ifIdx     uint32
	subIfIdx  uint32
	_         [56]byte
}

const (
	bitOutbound = 1 << 17
	// Tells WinDivert that the checksums are valid.
	bitsChecksum = 1<<21 | 1<<22 | 1<<23
)

type flow struct {
	udp           bool
	local, remote netip.AddrPort
}

type divert struct {
	handle     uintptr
	onlyListed bool
	index      uint32 // tunnel interface when opened
	selected   func(exe string) bool
	direct     func(netip.Addr) bool
	ln         net.Listener
	port       uint16
	closed     atomic.Bool

	mu  sync.Mutex
	tcp map[flow]time.Time // reflected connections; key: app's port and target
	// The listener sees the target's address with the app's port.
	targets map[netip.AddrPort]flow
	udp     map[flow]*udpFlow
}

type udpFlow struct {
	conn net.Conn // nil: not ours, leave it alone
	last time.Time
}

func tunnelIndex() uint32 {
	i, err := net.InterfaceByName(netcfg.Device())
	if err != nil {
		return 0
	}
	return uint32(i.Index)
}

const firewallRule = "openinit app rules"

func netsh(args ...string) error {
	c := exec.Command("netsh", args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return c.Run()
}

func newDivert(onlyListed bool, selected func(string) bool, direct func(netip.Addr) bool) (*divert, error) {
	if err := dll.Load(); err != nil {
		return nil, fmt.Errorf("app rules need WinDivert.dll: %w", err)
	}
	d := &divert{onlyListed: onlyListed, index: tunnelIndex(), selected: selected, direct: direct,
		tcp: map[flow]time.Time{}, targets: map[netip.AddrPort]flow{}, udp: map[flow]*udpFlow{}}
	if d.index == 0 {
		return nil, errors.New("the openinit network adapter is missing")
	}
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		return nil, err
	}
	d.ln, d.port = ln, uint16(ln.Addr().(*net.TCPAddr).Port)

	// Reflected connections look like incoming ones to Windows Firewall. The
	// listener itself turns everything else away.
	self, _ := os.Executable()
	netsh("advfirewall", "firewall", "delete", "rule", "name="+firewallRule)
	if err := netsh("advfirewall", "firewall", "add", "rule", "name="+firewallRule, "dir=in", "action=allow",
		"program="+self, "protocol=TCP", fmt.Sprintf("localport=%d", d.port)); err != nil {
		log.Printf("app rules: Windows Firewall: %v", err)
	}

	op := "=="
	if onlyListed {
		op = "!="
	}
	filter := fmt.Sprintf("outbound and !loopback and !impostor and (tcp or udp) and ifIdx %s %d", op, d.index)
	f := append([]byte(filter), 0)
	h, _, err := divertOpen.Call(uintptr(unsafe.Pointer(&f[0])), 0, 0, 0)
	if h == uintptr(windows.InvalidHandle) {
		ln.Close()
		return nil, fmt.Errorf("the WinDivert driver did not start: %w", err)
	}
	d.handle = h
	divertParam.Call(h, 0, 16384)  // queue length
	divertParam.Call(h, 2, 32<<20) // queue bytes
	go d.accept()
	go d.loop()
	go d.expire()
	return d, nil
}

// current reports whether the interface it was opened for is still right.
func (d *divert) current() bool { return !d.closed.Load() && d.index == tunnelIndex() }

func (d *divert) close() {
	if d.closed.Swap(true) {
		return
	}
	divertClose.Call(d.handle)
	d.ln.Close()
	netsh("advfirewall", "firewall", "delete", "rule", "name="+firewallRule)
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, u := range d.udp {
		if u.conn != nil {
			u.conn.Close()
		}
	}
}

func (d *divert) loop() {
	buf := make([]byte, 65575)
	for {
		var n uint32
		var a address
		ok, _, err := divertRecv.Call(d.handle, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)),
			uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&a)))
		if ok == 0 {
			if d.closed.Load() || errors.Is(err, windows.ERROR_NO_DATA) || errors.Is(err, windows.ERROR_INVALID_HANDLE) {
				return
			}
			continue
		}
		pkt := buf[:n]
		if p, ok := parse(pkt); ok && d.handlePacket(p, &a) {
			continue
		}
		d.send(pkt, &a)
	}
}

func (d *divert) send(pkt []byte, a *address) {
	divertSend.Call(d.handle, uintptr(unsafe.Pointer(&pkt[0])), uintptr(len(pkt)), 0, uintptr(unsafe.Pointer(a)))
}

// inject delivers a rewritten packet to a local socket.
func (d *divert) inject(pkt []byte, a address) {
	a.bits &^= bitOutbound | bitsChecksum
	checksumProc.Call(uintptr(unsafe.Pointer(&pkt[0])), uintptr(len(pkt)), uintptr(unsafe.Pointer(&a)), 0)
	d.send(pkt, &a)
}

// packet gives access to the addresses inside a raw IP packet.
type packet struct {
	b        []byte
	src, dst []byte // address bytes
	l4       []byte
	udp      bool
}

func parse(b []byte) (packet, bool) {
	p := packet{b: b}
	var proto byte
	switch {
	case len(b) >= 20 && b[0]>>4 == 4:
		h := int(b[0]&15) * 4
		if h < 20 || len(b) < h || binary.BigEndian.Uint16(b[6:])&0x1fff != 0 { // later fragment
			return p, false
		}
		proto, p.src, p.dst, p.l4 = b[9], b[12:16], b[16:20], b[h:]
	case len(b) >= 40 && b[0]>>4 == 6:
		proto, p.src, p.dst, p.l4 = b[6], b[8:24], b[24:40], b[40:]
	default:
		return p, false
	}
	p.udp = proto == windows.IPPROTO_UDP
	return p, (p.udp && len(p.l4) >= 8) || (proto == windows.IPPROTO_TCP && len(p.l4) >= 20)
}

func (p packet) flow() flow {
	s, _ := netip.AddrFromSlice(p.src)
	r, _ := netip.AddrFromSlice(p.dst)
	return flow{p.udp, netip.AddrPortFrom(s, binary.BigEndian.Uint16(p.l4)), netip.AddrPortFrom(r, binary.BigEndian.Uint16(p.l4[2:]))}
}

func (p packet) rewrite(src, dst netip.AddrPort) {
	copy(p.src, src.Addr().AsSlice())
	copy(p.dst, dst.Addr().AsSlice())
	binary.BigEndian.PutUint16(p.l4, src.Port())
	binary.BigEndian.PutUint16(p.l4[2:], dst.Port())
}

func (d *divert) handlePacket(p packet, a *address) bool {
	f := p.flow()
	if p.udp {
		return d.handleUDP(p, f, *a)
	}
	if f.local.Port() == d.port { // our listener answers: restore the real target
		d.mu.Lock()
		orig, ok := d.targets[f.remote]
		d.mu.Unlock()
		if !ok {
			return false
		}
		p.rewrite(orig.remote, orig.local)
		d.inject(p.b, *a)
		return true
	}
	flags := p.l4[13]
	syn := flags&0x12 == 0x02
	d.mu.Lock()
	_, ours := d.tcp[f]
	d.mu.Unlock()
	if syn { // ports are reused, so decide anew for every connection
		ours = d.wanted(winproc.TCPOwner(f.local), f.remote.Addr())
	}
	if !ours { // not listed, or it existed before the rule did
		if syn {
			d.mu.Lock()
			delete(d.tcp, f)
			d.mu.Unlock()
		}
		return false
	}
	reflected := netip.AddrPortFrom(f.remote.Addr(), f.local.Port())
	d.mu.Lock()
	d.tcp[f] = time.Now()
	d.targets[reflected] = f
	d.mu.Unlock()
	p.rewrite(reflected, netip.AddrPortFrom(f.local.Addr(), d.port))
	d.inject(p.b, *a)
	return true
}

func (d *divert) wanted(pid uint32, remote netip.Addr) bool {
	if pid == 0 || pid == uint32(os.Getpid()) || remote.IsPrivate() || remote.IsLinkLocalUnicast() || remote.IsMulticast() {
		return false
	}
	return d.selected(winproc.Path(pid)) && !(d.onlyListed && d.direct(remote))
}

func (d *divert) dialer() *net.Dialer {
	m := mark.OwnDirect
	if d.onlyListed {
		m = mark.OwnVPN
	}
	return &net.Dialer{Timeout: 12 * time.Second, Control: mark.Control(m, "")}
}

func (d *divert) accept() {
	for {
		c, err := d.ln.Accept()
		if err != nil {
			if d.closed.Load() {
				return
			}
			time.Sleep(20 * time.Millisecond)
			continue
		}
		go d.serve(c.(*net.TCPConn))
	}
}

func (d *divert) serve(c *net.TCPConn) {
	defer c.Close()
	peer := c.RemoteAddr().(*net.TCPAddr).AddrPort()
	peer = netip.AddrPortFrom(peer.Addr().Unmap().WithZone(""), peer.Port())
	d.mu.Lock()
	f, ok := d.targets[peer]
	d.mu.Unlock()
	if !ok {
		return // not a reflected connection
	}
	up, err := d.dialer().DialContext(context.Background(), "tcp", f.remote.String())
	if err != nil {
		c.SetLinger(0) // the app sees a reset, as if the target had refused
		return
	}
	defer up.Close()
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		io.Copy(dst, src)
		dst.(*net.TCPConn).CloseWrite()
		done <- struct{}{}
	}
	go pipe(up, c)
	go pipe(c, up)
	<-done
	t := time.Now().Add(2 * time.Minute)
	c.SetReadDeadline(t)
	up.SetReadDeadline(t)
	<-done
}

func (d *divert) handleUDP(p packet, f flow, a address) bool {
	if f.remote.Port() == 53 {
		return false
	}
	d.mu.Lock()
	u := d.udp[f]
	d.mu.Unlock()
	if u == nil {
		u = &udpFlow{}
		if d.wanted(winproc.UDPOwner(f.local), f.remote.Addr()) {
			conn, err := d.dialer().Dial("udp", f.remote.String())
			if err != nil {
				return true // drop rather than send it the wrong way
			}
			u.conn = conn
			go d.udpReplies(f, conn, a)
		}
		d.mu.Lock()
		d.udp[f] = u
		d.mu.Unlock()
	}
	d.mu.Lock()
	u.last = time.Now()
	d.mu.Unlock()
	if u.conn == nil {
		return false
	}
	u.conn.Write(p.l4[8:])
	return true
}

func (d *divert) udpReplies(f flow, conn net.Conn, a address) {
	defer conn.Close()
	head := 28
	if f.local.Addr().Is6() {
		head = 48
	}
	buf := make([]byte, 65575)
	for {
		n, err := conn.Read(buf[head:])
		if err != nil {
			if errors.Is(err, windows.WSAECONNRESET) { // an ICMP error, not the end
				continue
			}
			return
		}
		pkt := buf[:head+n]
		clear(pkt[:head])
		ip := head - 8
		if ip == 20 {
			pkt[0] = 0x45
			binary.BigEndian.PutUint16(pkt[2:], uint16(len(pkt)))
			pkt[8], pkt[9] = 64, windows.IPPROTO_UDP
		} else {
			pkt[0] = 0x60
			binary.BigEndian.PutUint16(pkt[4:], uint16(8+n))
			pkt[6], pkt[7] = windows.IPPROTO_UDP, 64
		}
		binary.BigEndian.PutUint16(pkt[ip+4:], uint16(8+n))
		if p, ok := parse(pkt); ok {
			p.rewrite(f.remote, f.local)
			d.inject(pkt, a)
			d.mu.Lock()
			if u := d.udp[f]; u != nil {
				u.last = time.Now()
			}
			d.mu.Unlock()
		}
	}
}

// expire forgets idle flows.
func (d *divert) expire() {
	for !d.closed.Load() {
		time.Sleep(5 * time.Second)
		now := time.Now()
		d.mu.Lock()
		for f, u := range d.udp {
			// Decisions against a flow are short-lived, because the port may
			// soon belong to another program.
			if idle := now.Sub(u.last); idle > 3*time.Minute || (u.conn == nil && idle > 10*time.Second) {
				if u.conn != nil {
					u.conn.Close()
				}
				delete(d.udp, f)
			}
		}
		for f, last := range d.tcp {
			if now.Sub(last) > 2*time.Hour {
				delete(d.tcp, f)
				delete(d.targets, netip.AddrPortFrom(f.remote.Addr(), f.local.Port()))
			}
		}
		d.mu.Unlock()
	}
}
