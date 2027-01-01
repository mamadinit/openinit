package v2ray

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

// controller is a local port with a random password.
func controller(string) (map[string]any, dialFunc, string, error) {
	port, err := freePort("tcp4")
	if err != nil {
		return nil, nil, "", err
	}
	b := make([]byte, 24)
	rand.Read(b)
	secret, addr := hex.EncodeToString(b), fmt.Sprintf("127.0.0.1:%d", port)
	return map[string]any{"external-controller": addr, "secret": secret}, func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp4", addr)
	}, secret, nil
}

// job ends its members when the last handle closes, that is when we do.
var job = sync.OnceValues(func() (windows.Handle, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return h, err
})

func launch(cmd *exec.Cmd) (<-chan string, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	j, err := job()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(j, h)
		windows.CloseHandle(h)
	}
	if err != nil {
		cmd.Process.Kill()
		cmd.Process.Wait()
		return nil, err
	}
	exited := make(chan string, 1)
	go func() {
		state, err := cmd.Process.Wait()
		if err != nil {
			exited <- err.Error()
			return
		}
		exited <- state.String()
	}()
	return exited, nil
}

// terminate kills: a process without a console cannot be asked. The driver
// removes the network adapter together with its owner.
func terminate(cmd *exec.Cmd) { cmd.Process.Kill() }

func deviceExists(name string) bool {
	_, err := net.InterfaceByName(name)
	return err == nil
}
