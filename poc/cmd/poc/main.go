// Command poc is a proof of concept for the edge gateway's store-and-forward
// path: durable group commit before acknowledgment, prioritized idempotent
// upload, and verification that no acknowledged record is lost.
package main

import (
	"fmt"
	"log"
	"os"

	"edgegw-poc/internal/gateway"
	"edgegw-poc/internal/sim"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: poc <gateway|cloud|devices|verify> [flags]")
		os.Exit(2)
	}
	cmds := map[string]func([]string) error{
		"gateway": gateway.Run,
		"cloud":   sim.Cloud,
		"devices": sim.Devices,
		"verify":  sim.Verify,
	}
	run, ok := cmds[os.Args[1]]
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		os.Exit(2)
	}
	log.SetPrefix(os.Args[1] + ": ")
	if err := run(os.Args[2:]); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
