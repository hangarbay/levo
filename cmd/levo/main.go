// Command levo is the CLI entry point. Phase 0 ships only the skeleton: the
// runnable commands arrive with their ascii contracts (surfaces.cli-tui).
package main

import (
	"fmt"
	"os"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "0.0.0-dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Println("levo", version)
			return
		}
	}
	fmt.Printf("levo %s - design preview, no runnable commands yet\n", version)
	fmt.Println("contracts: ascii/   plan: docs/implementation-plan.md")
}
