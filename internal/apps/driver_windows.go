package apps

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// RemoveDriver unloads the WinDivert driver if it is our copy. Other programs
// may have installed theirs under the same name.
func RemoveDriver() {
	m, err := mgr.Connect()
	if err != nil {
		return
	}
	defer m.Disconnect()
	s, err := m.OpenService("WinDivert")
	if err != nil {
		return
	}
	defer s.Close()
	c, err := s.Config()
	if err != nil || !strings.Contains(strings.ToLower(c.BinaryPathName), strings.ToLower(filepath.Dir(dllPath()))) {
		return
	}
	s.Control(svc.Stop)
	s.Delete()
}
