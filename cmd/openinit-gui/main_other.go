//go:build !windows

package main

import "fmt"

func main() { fmt.Println("openinit-gui is the Windows app; on Linux run data/openinit-gui") }
