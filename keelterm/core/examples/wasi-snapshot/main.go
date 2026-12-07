package main

import (
	"fmt"
	"os"
)

func main() {
	b, e := os.ReadFile("/docs/input.txt")
	if e != nil {
		panic(e)
	}
	if _, e = os.ReadFile("/etc/passwd"); e == nil {
		panic("host file leaked")
	}
	if e = os.WriteFile("/docs/input.txt", []byte("changed"), 0600); e == nil {
		panic("snapshot unexpectedly writable")
	}
	fmt.Printf("SNAPSHOT:%s", b)
}
