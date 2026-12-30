// probe makes one connection and says how it went. The Windows test runs two
// copies under different names to check rules for single programs.
package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

func main() {
	if len(os.Args) < 3 {
		os.Exit(2)
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	if len(os.Args) > 3 { // source address
		d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(os.Args[3])}
	}
	kind := os.Args[1]
	network := "tcp4"
	if kind == "udp" || kind == "ntp" {
		network = "udp4"
	}
	c, err := d.Dial(network, os.Args[2])
	if err != nil {
		fmt.Println("no:", err)
		return
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	switch kind {
	case "http":
		fmt.Fprintf(c, "GET / HTTP/1.0\r\nHost: x\r\n\r\n")
	case "udp":
		c.Write([]byte("hi"))
	case "ntp":
		c.Write(append([]byte{0x1b}, make([]byte, 47)...))
	case "tls":
		// An open connection proves nothing: with app rules openinit accepts it
		// first and then dials the target.
		host, _, _ := net.SplitHostPort(os.Args[2])
		if err := tls.Client(c, &tls.Config{ServerName: host, InsecureSkipVerify: true}).Handshake(); err != nil {
			fmt.Println("no:", err)
			return
		}
		fmt.Println("yes")
		return
	default:
		os.Exit(2)
	}
	b := make([]byte, 512)
	n, err := c.Read(b)
	if kind == "http" && n > 0 {
		rest, _ := io.ReadAll(c)
		b = append(b[:n:n], rest...)
	} else {
		b = b[:n]
	}
	if len(b) == 0 {
		fmt.Println("no:", err)
		return
	}
	fmt.Printf("yes %q\n", b)
}
