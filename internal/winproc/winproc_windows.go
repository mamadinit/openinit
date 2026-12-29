// Package winproc answers which program owns a socket on Windows.
package winproc

import (
	"encoding/binary"
	"net/netip"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi = windows.NewLazySystemDLL("iphlpapi.dll")
	tcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
	udpTable = iphlpapi.NewProc("GetExtendedUdpTable")
)

const (
	tcpTableOwnerPidAll = 5
	udpTableOwnerPid    = 1
)

// read returns the rows of a table whose layout is a count and fixed-size rows.
func read(proc *windows.LazyProc, family, class uint32) []byte {
	size := uint32(64 << 10)
	for range 5 {
		buf := make([]byte, size)
		r, _, _ := proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0,
			uintptr(family), uintptr(class), 0)
		if r == 0 {
			return buf
		}
		if windows.Errno(r) != windows.ERROR_INSUFFICIENT_BUFFER {
			return nil
		}
		size += 16 << 10
	}
	return nil
}

func rows(buf []byte, size int, f func(row []byte) bool) {
	if len(buf) < 4 {
		return
	}
	n := int(binary.LittleEndian.Uint32(buf))
	for i := 0; i < n && 4+(i+1)*size <= len(buf); i++ {
		if f(buf[4+i*size : 4+(i+1)*size]) {
			return
		}
	}
}

func port(b []byte) uint16 { return binary.BigEndian.Uint16(b) }

// TCPOwner returns the process that owns the TCP socket bound to local, or 0.
func TCPOwner(local netip.AddrPort) uint32 {
	a := local.Addr().Unmap()
	var pid uint32
	if a.Is4() { // state, laddr, lport, raddr, rport, pid
		want := a.As4()
		rows(read(tcpTable, windows.AF_INET, tcpTableOwnerPidAll), 24, func(r []byte) bool {
			if port(r[8:]) == local.Port() && [4]byte(r[4:8]) == want {
				pid = binary.LittleEndian.Uint32(r[20:])
			}
			return pid != 0
		})
		if pid != 0 {
			return pid
		}
	}
	want := a.As16() // an IPv4 connection of a dual-stack socket is listed here, mapped
	rows(read(tcpTable, windows.AF_INET6, tcpTableOwnerPidAll), 56, func(r []byte) bool {
		// laddr 16, scope 4, lport 4, raddr 16, scope 4, rport 4, state 4, pid 4
		if port(r[20:]) == local.Port() && [16]byte(r[:16]) == want {
			pid = binary.LittleEndian.Uint32(r[52:])
		}
		return pid != 0
	})
	return pid
}

// UDPOwner returns the process that owns the UDP port on this address.
func UDPOwner(local netip.AddrPort) uint32 {
	a := local.Addr().Unmap()
	var exact, wildcard uint32
	if a.Is4() { // laddr, lport, pid
		want := a.As4()
		rows(read(udpTable, windows.AF_INET, udpTableOwnerPid), 12, func(r []byte) bool {
			if port(r[4:]) == local.Port() {
				switch [4]byte(r[:4]) {
				case want:
					exact = binary.LittleEndian.Uint32(r[8:])
				case [4]byte{}:
					wildcard = binary.LittleEndian.Uint32(r[8:])
				}
			}
			return exact != 0
		})
	}
	if exact == 0 && wildcard == 0 {
		want := a.As16()
		rows(read(udpTable, windows.AF_INET6, udpTableOwnerPid), 28, func(r []byte) bool {
			// laddr 16, scope 4, lport 4, pid 4
			if port(r[20:]) == local.Port() {
				switch [16]byte(r[:16]) {
				case want:
					exact = binary.LittleEndian.Uint32(r[24:])
				case [16]byte{}:
					wildcard = binary.LittleEndian.Uint32(r[24:])
				}
			}
			return exact != 0
		})
	}
	if exact != 0 {
		return exact
	}
	return wildcard
}

type cached struct {
	path string
	at   time.Time
}

var (
	pathMu sync.Mutex
	paths  = map[uint32]cached{}
)

// Path returns the executable of a process, or "". Results are cached briefly,
// because process ids are reused.
func Path(pid uint32) string {
	pathMu.Lock()
	defer pathMu.Unlock()
	if c, ok := paths[pid]; ok && time.Since(c.at) < 5*time.Second {
		return c.path
	}
	p := query(pid)
	if len(paths) > 2000 {
		clear(paths)
	}
	paths[pid] = cached{p, time.Now()}
	return p
}

func query(pid uint32) string {
	if pid < 8 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// List returns the executables of all running processes.
func List() []string {
	pids := make([]uint32, 8192)
	var n uint32
	if windows.EnumProcesses(pids, &n) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, pid := range pids[:n/4] {
		if p := Path(pid); p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
