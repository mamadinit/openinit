package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"openinit/internal/apps"
	"openinit/internal/core"
	"openinit/internal/hotspot"
	"openinit/internal/netcfg"
	"openinit/internal/ovpn"
	"openinit/internal/pipe"
)

const serviceName = "openinitd"

func main() {
	log.SetFlags(0)
	isService, err := svc.IsWindowsService()
	if err != nil {
		log.Fatal(err)
	}
	if isService {
		if err := svc.Run(serviceName, handler{}); err != nil {
			log.Fatal(err)
		}
		return
	}
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "up-hook": // run by openvpn; it appends its own arguments
		if len(os.Args) > 2 {
			err = ovpn.WriteUpFile(os.Args[2])
		}
	case "cleanup":
		netcfg.Cleanup()
	case "install":
		err = install()
	case "uninstall":
		err = uninstall()
	case "run": // in the foreground, for development
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt)
		var d *daemon
		if d, err = start(os.Stderr); err == nil {
			<-stop
			d.stop()
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: openinitd install|uninstall|cleanup|run\nThe service is controlled with the openinit command.")
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

type daemon struct {
	e  *core.Engine
	ln io.Closer
}

func (d *daemon) stop() {
	d.ln.Close()
	d.e.Shutdown()
}

// stateDir returns our data directory after making it private: it holds keys
// and passwords, and ProgramData is readable for everyone by default.
func stateDir() (string, error) {
	dir := filepath.Join(os.Getenv("ProgramData"), "openinit")
	private, err := windows.SecurityDescriptorFromString("O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return "", err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", err
	}
	err = windows.CreateDirectory(name, &windows.SecurityAttributes{
		Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: private})
	if err == nil {
		return dir, nil
	}
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return "", err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%s is not a real directory", dir)
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return "", err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return "", err
	}
	// Someone else could have prepared the directory before we were installed.
	if !owner.IsWellKnown(windows.WinLocalSystemSid) && !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return "", fmt.Errorf("%s belongs to %s; remove it and try again", dir, owner)
	}
	dacl, _, err := private.DACL()
	if err != nil {
		return "", err
	}
	return dir, windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

func start(out io.Writer) (*daemon, error) {
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	if out == nil {
		file := filepath.Join(dir, "service.log")
		if fi, err := os.Stat(file); err == nil && fi.Size() > 1<<20 {
			os.Rename(file, file+".old")
		}
		if f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			log.SetOutput(f)
			log.SetFlags(log.LstdFlags)
		}
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	run := filepath.Join(dir, "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		return nil, err
	}
	ln, err := pipe.Listen()
	if err != nil {
		return nil, fmt.Errorf("openinitd is already running or lacks administrator rights: %w", err)
	}
	service := &pipe.Service{}
	e, err := core.New(core.Config{StateDir: dir, RunDir: run, OpenVPN: netcfg.OpenVPN(), Hook: self,
		V2Ray:        filepath.Join(filepath.Dir(self), "mihomo.exe"),
		StartHotspot: func(o hotspot.Options) (hotspot.Hotspot, error) { return hotspot.Start(netcfg.Device, o) },
		OnChange:     service.Changed})
	if err != nil {
		ln.Close()
		return nil, err
	}
	service.E = e
	go service.Serve(ln)
	go e.AutoConnect()
	return &daemon{e, ln}, nil
}

type handler struct{}

func (handler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	d, err := start(nil)
	if err != nil {
		log.Print(err)
		return false, 1
	}
	const accepts = svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPowerEvent
	status <- svc.Status{State: svc.Running, Accepts: accepts}
	for r := range req {
		switch r.Cmd {
		case svc.Interrogate:
			status <- r.CurrentStatus
		case svc.PowerEvent:
			const resumed = 0x12 // PBT_APMRESUMEAUTOMATIC
			if r.EventType == resumed {
				go d.e.Resume()
			}
		case svc.Stop, svc.Shutdown:
			status <- svc.Status{State: svc.StopPending, WaitHint: 20000}
			d.stop()
			return false, 0
		}
	}
	return false, 0
}

func install() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if _, err := stateDir(); err != nil {
		return err
	}
	if err := netcfg.Prepare(netcfg.OpenVPN()); err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		s, err = m.CreateService(serviceName, self, mgr.Config{DisplayName: "openinit", StartType: mgr.StartAutomatic,
			Description: "Runs OpenVPN connections for openinit.", Dependencies: []string{"Dnscache", "BFE", "nsi"}})
		if err != nil {
			return err
		}
	}
	defer s.Close()
	s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 2 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second}}, 86400)
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("the service did not start: %w", err)
	}
	return nil
}

func uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return nil // not installed
	}
	defer s.Close()
	s.Control(svc.Stop)
	for range 100 {
		if q, err := s.Query(); err != nil || q.State == svc.Stopped {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	netcfg.Cleanup()
	apps.RemoveDriver()
	return s.Delete()
}
