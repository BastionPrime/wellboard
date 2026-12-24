// Command profile-helper runs the standalone profile compiler and migration recovery.
package main

import (
	"os"

	"github.com/wellboard/wellboard/internal/profilecmd"
)

var version = "dev"

func main() {
	if code, handled := profilecmd.ManualRecoveryCommand(os.Args[1:], os.Stdout); handled {
		os.Exit(code)
	}
	profilecmd.Main(version)
}
