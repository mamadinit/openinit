package hotspot

import "testing"

func TestParseARP(t *testing.T) {
	out := "\r\nInterface: 192.168.137.1 --- 0x12\r\n  Internet Address      Physical Address      Type\r\n" +
		"  192.168.137.24        02-00-5e-10-00-01     dynamic\r\n" +
		"  192.168.137.255       ff-ff-ff-ff-ff-ff     static\r\n  224.0.0.22            01-00-5e-00-00-16     static\r\n"
	got := parseARP(out)
	if len(got) != 1 || got[0].IP != "192.168.137.24" || got[0].MAC != "02:00:5e:10:00:01" {
		t.Errorf("got %+v", got)
	}
}
