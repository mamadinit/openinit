package apps

import "testing"

func TestMatches(t *testing.T) {
	ff := &proc{exe: "/snap/firefox/42/usr/lib/firefox/firefox", cgroup: "user.slice/snap.firefox.firefox-abc.scope"}
	py := &proc{exe: "/usr/bin/python3.14", args: []string{"python3", "-u", "/usr/bin/tool"}}
	for _, c := range []struct {
		m    string
		p    *proc
		want bool
	}{
		{"snap:firefox", ff, true}, {"snap:fire", ff, false}, {"name:tool", py, true}, {"name:-u", py, false},
		{"dir:/snap/firefox", ff, true}, {"dir:/snap/fire", ff, false}, {"/usr/bin/python3.14", py, true},
		{"flatpak:org.a.b-c", &proc{cgroup: `x/app-flatpak-org.a.b\x2dc-12.scope`}, true},
	} {
		if matches(c.m, c.p) != c.want {
			t.Errorf("%s vs %s: want %v", c.m, c.p.exe, c.want)
		}
	}
}

func TestValidMatcher(t *testing.T) {
	for m, ok := range map[string]bool{"/usr/bin/x": true, "/": false, "dir:/opt/x": true, "dir:/": false, "dir:/usr": false,
		"snap:a": true, "snap:": false, "name:a/b": false, "foo": false, "/a/../b": false, "/a\"b": false} {
		if (ValidMatcher(m) == nil) != ok {
			t.Errorf("%q: want %v", m, ok)
		}
	}
}
