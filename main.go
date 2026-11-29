// Saga – schlanker Git-Server mit CI. POC, nur lokal.
package main

import (
	"fmt"
	"os"
)

const usage = "usage: saga server|runner|wait|land|token|user|secret|schedule|run|mr|import|backup|credential|loadtest [flags]"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	cmd := command(os.Args[1])
	args := os.Args[2:]
	switch cmd {
	case "server":
		runServer(args)
	case "runner":
		runRunner(args)
	case "wait":
		runWait(args)
	case "loadtest":
		runLast(args)
	case "land":
		runLand(args)
	case "token":
		runToken(args)
	case "user":
		runNutzer(args)
	case "secret":
		runGeheimnis(args)
	case "schedule":
		runZeitplan(args)
	case "run":
		runLauf(args)
	case "mr":
		runMR(args)
	case "import":
		runImport(args)
	case "backup":
		runSicherung(args)
	case "credential":
		runCredential(args)
	case "-h", "-help", "--help", "help":
		fmt.Println(usage)
	default:
		fmt.Fprintln(os.Stderr, "unknown command:", os.Args[1])
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
}
