// Package main is the entry point of read_sma.
package main

import (
	"os"

	"read_sma/cmd"

	log "github.com/sirupsen/logrus"
)

func main() {
	if err := cmd.Execute(); err != nil {
		log.Error(err)
		os.Exit(1)
	}
}
