package main

import (
	"OpenLinkHub/src/controller"
	"os"
	"os/signal"
	"syscall"
)

// waitForExit listens for a program termination and switches the device back to hardware mode
func waitForExit() {
	terminateSignals := make(chan os.Signal, 1)
	signal.Notify(terminateSignals, syscall.SIGINT, syscall.SIGKILL, syscall.SIGTERM)
	for {
		select {
		case <-terminateSignals:
			if err := controller.Stop(); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
}

// main entry point
func main() {
	go waitForExit()
	controller.Start()
}
