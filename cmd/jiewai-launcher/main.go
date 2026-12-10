package main

import (
	"os"

	"jiewai-api/internal/selfupdate"
)

func main() {
	os.Exit(selfupdate.RunLauncher(os.Args[1:]))
}
