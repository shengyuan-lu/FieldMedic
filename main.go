package main

import (
	"os"

	"github.com/shengyuan-lu/fieldmedic/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:]))
}
