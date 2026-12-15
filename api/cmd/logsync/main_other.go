//go:build !linux

package main

import "log"

func main() {
	log.Fatal("logsync is only supported on Linux")
}
