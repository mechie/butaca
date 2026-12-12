//go:build !js

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "butaca-wasm runs in a browser: build it with GOOS=js GOARCH=wasm (make site)")
	os.Exit(2)
}
