package main

import (
	"flag"
	"fmt"
	"os"

	"tiny-cut/internal/app"
)

func main() {
	showVersion := flag.Bool("version", false, "print application version and exit")
	waitPID := flag.Int("wait-pid", 0, "wait for previous process PID to exit during self-update")
	cleanupOld := flag.String("cleanup-old", "", "remove previous backup executable after self-update")
	flag.Parse()

	if *showVersion {
		fmt.Println(app.NewMetadata().VersionString())
		return
	}

	app.HandleUpdateHandoff(*waitPID, *cleanupOld)

	if err := app.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", app.Name, err)
		os.Exit(1)
	}
}
