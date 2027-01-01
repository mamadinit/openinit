package v2ray

import (
	"context"
	"net"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
)

type dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

// controller is a socket in the private directory, which only root can enter.
func controller(dir string) (map[string]any, dialFunc, string, error) {
	sock := filepath.Join(dir, "api.sock")
	return map[string]any{"external-controller-unix": "api.sock"}, func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}, "", nil
}

// launch starts cmd so that it ends together with this process. The kernel
// ties that to the thread that started it, which therefore has to stay.
func launch(cmd *exec.Cmd) (<-chan string, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	started, exited := make(chan error, 1), make(chan string, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		started <- err
		if err != nil {
			return
		}
		state, err := cmd.Process.Wait()
		if err != nil {
			exited <- err.Error()
			return
		}
		exited <- state.String()
	}()
	return exited, <-started
}

func terminate(cmd *exec.Cmd) { cmd.Process.Signal(syscall.SIGTERM) }

func deviceExists(name string) bool {
	_, err := net.InterfaceByName(name)
	return err == nil
}
