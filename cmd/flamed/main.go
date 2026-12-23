// Command flamed — see PLAN.md section 2. Built slice by slice (PLAN.md section 8).
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "flamed: not built yet")
	os.Exit(1)
}
