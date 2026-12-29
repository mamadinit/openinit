// Package gui holds the parts of the user interface that Go programs embed: the
// page of the Windows app and the Persian translation both apps share.
package gui

import (
	_ "embed"
	"strings"
)

//go:embed web/index.html
var index string

//go:embed web/style.css
var style string

//go:embed web/app.js
var script string

//go:embed openinit_gui/fa.json
var persian string

// HTML returns the page as one document. extra is a script that runs first.
func HTML(extra string) string {
	return strings.NewReplacer(
		"/*STYLE*/", style,
		"/*FA*/", "const FA = "+persian+";\n"+extra,
		"/*SCRIPT*/", script,
	).Replace(index)
}
