//go:build !linux

package main

import "log"

func main() {
	log.Fatal("logstore is only supported on Linux")
}
