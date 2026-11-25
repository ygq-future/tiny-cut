package main

import (
	"flag"
	"fmt"
	"os"

	"tiny-cut/internal/app"
)

func main() {
	showVersion := flag.Bool("version", false, "print application version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(app.NewMetadata().VersionString())
		return
	}

	if err := app.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", app.Name, err)
		os.Exit(1)
	}
}
