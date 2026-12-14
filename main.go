package main

import (
	"fmt"
	"os"
)

func main() {
	loadConfig()
	loadAudit()
	if err := prepareTLS(); err != nil {
		fmt.Fprintln(os.Stderr, "tls error:", err)
		os.Exit(1)
	}
	go statusLoop()
	go ddnsLoop()
	if err := serve(); err != nil {
		fmt.Fprintln(os.Stderr, "server error:", err)
		os.Exit(1)
	}
}
