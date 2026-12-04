package main

import (
	"fmt"
	"runtime"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

func init() {
	register(command{Name: "version", Usage: "version                                     显示版本", Run: cmdVersion})
}

func cmdVersion(string, []string) int {
	fmt.Printf("%s %s", version.Product, version.Version)
	if version.Commit != "" {
		fmt.Printf(" (%s %s)", version.Commit, version.Date)
	}
	fmt.Printf(" %s/%s\n", runtime.GOOS, runtime.GOARCH)
	return 0
}
