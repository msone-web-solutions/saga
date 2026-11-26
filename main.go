// Saga – schlanker Git-Server mit CI. POC, nur lokal.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "Aufruf: saga server|runner|wait|land|token|nutzer|geheimnis|zeitplan|lauf|mr|import|sicherung|credential|last [Optionen]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "server":
		runServer(os.Args[2:])
	case "runner":
		runRunner(os.Args[2:])
	case "wait":
		runWait(os.Args[2:])
	case "last":
		runLast(os.Args[2:])
	case "land":
		runLand(os.Args[2:])
	case "token":
		runToken(os.Args[2:])
	case "nutzer":
		runNutzer(os.Args[2:])
	case "geheimnis":
		runGeheimnis(os.Args[2:])
	case "zeitplan":
		runZeitplan(os.Args[2:])
	case "lauf":
		runLauf(os.Args[2:])
	case "mr":
		runMR(os.Args[2:])
	case "import":
		runImport(os.Args[2:])
	case "sicherung":
		runSicherung(os.Args[2:])
	case "credential":
		runCredential(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, "unbekannter Befehl:", os.Args[1])
		os.Exit(2)
	}
}
