// Command profile-helper runs the standalone profile compiler and migration recovery.
package main

import "github.com/wellboard/wellboard/internal/profilecmd"

var version = "dev"

func main() { profilecmd.Main(version) }
