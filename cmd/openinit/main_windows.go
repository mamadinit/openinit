package main

import "openinit/internal/sysproxy"

const (
	appHelp      = "a program name, a path, dir:FOLDER or name:FILE.exe"
	platformHelp = `
Windows
  openinit system-proxy on|off                  use the local proxy as the Windows proxy while connected
`
)

func platformCommand(cmd string, args []string) (bool, error) {
	if cmd != "system-proxy" {
		return false, nil
	}
	if len(args) == 1 {
		switch args[0] {
		case "on":
			return true, sysproxy.Enable()
		case "off":
			return true, sysproxy.Disable()
		case "guard": // started by "on"
			return true, sysproxy.Guard()
		}
	}
	return true, usageError{}
}
