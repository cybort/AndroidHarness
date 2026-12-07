//go:build wasip1 && wasm

package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	if os.Getenv("KEEL_HOST_PROBE") != "" {
		panic("host environment leaked")
	}
	if f, e := os.Open("/etc/passwd"); e == nil {
		f.Close()
		panic("host file readable")
	}
	if f, e := os.Create("/keel-host-probe"); e == nil {
		f.Close()
		panic("host write available")
	}
	b, e := io.ReadAll(os.Stdin)
	if e != nil {
		panic(e)
	}
	fmt.Printf("WASI:%s", b)
}
