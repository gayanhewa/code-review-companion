package main

import (
	"os"

	"crc/internal/cli"
)

func main() { os.Exit(cli.Main(os.Args[1:], os.Stdout)) }
