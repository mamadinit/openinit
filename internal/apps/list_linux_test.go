package apps

import (
	"slices"
	"testing"
)

func TestParseList(t *testing.T) {
	out, bad := ParseList("# browsers\nfirefox, chrome\n/opt/App, Inc/app\nsnap:code\nflatpak:org.x.Y\n")
	if want := []string{"name:firefox", "name:chrome", "/opt/App, Inc/app", "snap:code", "flatpak:org.x.Y"}; !slices.Equal(out, want) || bad != nil {
		t.Errorf("got %q, bad %q", out, bad)
	}
	if out, bad = ParseList("ok\nbin/x\n"); len(out) != 1 || len(bad) != 1 {
		t.Errorf("got %q, bad %q", out, bad)
	}
}
