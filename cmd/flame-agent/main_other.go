//go:build !linux

// Command flame-agent runs only on Linux (KVM, cgroup v2).
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "flame-agent: Linux only")
	os.Exit(1)
}
