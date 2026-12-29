package main

import (
	"slices"
	"testing"
	"unicode/utf16"
)

func TestSplitSelection(t *testing.T) {
	for in, want := range map[string][]string{
		"C:\\a b\\x.ovpn\x00\x00":             {`C:\a b\x.ovpn`},
		"C:\\a\x00x.ovpn\x00y.ovpn\x00\x00zz": {`C:\a\x.ovpn`, `C:\a\y.ovpn`},
		"\x00\x00":                            nil,
	} {
		if got := splitSelection(utf16.Encode([]rune(in))); !slices.Equal(got, want) {
			t.Errorf("%q: got %q", in, got)
		}
	}
}
