// Command flame is the Flamethrower CLI: preflight, run-local, image push, job and node
// commands. See `flame --help`.
package main

import (
	"os"

	"github.com/nickstrad/flamethrower/internal/cli"
)

func main() { os.Exit(cli.Main(os.Args[1:], os.Stdout, os.Stderr)) }
