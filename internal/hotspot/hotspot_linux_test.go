package hotspot

import "testing"

func TestParseClients(t *testing.T) {
	got := parseClients("Station aa:bb:cc:dd:ee:01 (on oi-ap0)\n\tinactive time: 4 ms\nStation aa:bb:cc:dd:ee:02 (on oi-ap0)\n",
		"1700000000 aa:bb:cc:dd:ee:01 10.42.0.7 Pixel-8 01:aa\n1700000000 aa:bb:cc:dd:ee:09 10.42.0.9 * *\n")
	if len(got) != 2 || got[0] != (Client{"aa:bb:cc:dd:ee:01", "10.42.0.7", "Pixel-8"}) || got[1].IP != "" {
		t.Errorf("%+v", got)
	}
}
