// Command cmd writes Orrby's 3D sample files into a folder:
//
//	go run ./internal/model3d/samples/cmd -out <folder>
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/quelquun667/orrby/internal/model3d/samples"
)

func main() {
	out := flag.String("out", "", "the folder to write the samples into")
	flag.Parse()
	if *out == "" {
		fmt.Fprintln(os.Stderr, "usage: go run ./internal/model3d/samples/cmd -out <folder>")
		os.Exit(2)
	}
	if err := samples.Write(*out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
