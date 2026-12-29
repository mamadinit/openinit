// webui serves the page of the Windows app with a pretend service behind it,
// so the page can be developed and tested in any browser on any system.
//
//	go run ./test/webui [-addr 127.0.0.1:8099]
//
// Add ?lang=fa, ?page=routing or ?state=blocked to the address.
package main

import (
	_ "embed"
	"flag"
	"log"
	"net/http"

	"openinit/gui"
)

//go:embed mock.js
var mock string

func main() {
	addr := flag.String("addr", "127.0.0.1:8099", "")
	flag.Parse()
	log.Println("http://" + *addr)
	log.Fatal(http.ListenAndServe(*addr, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(gui.HTML(mock)))
	})))
}
