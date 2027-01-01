package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/godbus/dbus/v5"

	"openinit/internal/bus"
	"openinit/internal/core"
	"openinit/internal/hotspot"
	"openinit/internal/netcfg"
	"openinit/internal/ovpn"
)

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func main() {
	log.SetFlags(0)
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "up-hook": // run by openvpn; it appends its own arguments
			if len(os.Args) > 2 {
				if err := ovpn.WriteUpFile(os.Args[2]); err != nil {
					log.Fatal(err)
				}
			}
			return
		case "cleanup":
			netcfg.Cleanup()
			return
		default:
			fmt.Fprintln(os.Stderr, "openinitd is started by systemd; use the openinit command instead")
			os.Exit(2)
		}
	}
	if os.Geteuid() != 0 {
		log.Fatal("openinitd must run as root")
	}
	self, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		log.Fatalf("system bus: %v", err)
	}
	openvpn, err := exec.LookPath("openvpn")
	if err != nil {
		openvpn = "/usr/sbin/openvpn"
	}
	svc := &bus.Service{Conn: conn}
	e, err := core.New(core.Config{
		StateDir:   env("OPENINIT_STATE_DIR", "/var/lib/openinit"),
		RunDir:     env("OPENINIT_RUN_DIR", "/run/openinit"),
		OpenVPN:    openvpn,
		V2Ray:      env("OPENINIT_CORE", filepath.Join(filepath.Dir(self), "mihomo")),
		Hook:       self,
		CgroupRoot: "/sys/fs/cgroup",
		CgroupBase: env("OPENINIT_CGROUP", "openinit"),
		StartHotspot: func(o hotspot.Options) (hotspot.Hotspot, error) {
			return hotspot.Start(conn, o)
		},
		OnChange: svc.Changed,
	})
	if err != nil {
		log.Fatal(err)
	}
	svc.E = e
	if err := svc.Export(); err != nil {
		log.Fatal(err)
	}

	sleep := make(chan *dbus.Signal, 4)
	conn.Signal(sleep)
	conn.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.login1.Manager"), dbus.WithMatchMember("PrepareForSleep"))
	go func() {
		for s := range sleep {
			if len(s.Body) == 1 && s.Body[0] == false && s.Name == "org.freedesktop.login1.Manager.PrepareForSleep" {
				e.Resume()
			}
		}
	}()

	go e.AutoConnect()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	select {
	case <-stop:
	case <-conn.Context().Done():
		log.Print("lost the system bus")
	}
	e.Shutdown()
}
