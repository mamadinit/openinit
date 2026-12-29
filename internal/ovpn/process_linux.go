package ovpn

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"openinit/internal/mark"
)

func listenManagement(runDir string) (net.Listener, []string, error) {
	sock := filepath.Join(runDir, "mgmt.sock")
	os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, nil, err
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return nil, nil, err
	}
	return ln, []string{"--management", sock, "unix"}, nil
}

// The socket's file mode keeps everyone else out.
func fromProcess(net.Conn, int) bool { return true }

func platformArgs(dev string) []string {
	return []string{"--dev", dev, "--mark", strconv.Itoa(mark.OwnDirect)}
}

func hookCommand(hook, file string) string { return hook + " up-hook " + file }

func processAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

func (p *Process) terminate() { p.cmd.Process.Signal(syscall.SIGTERM) }
