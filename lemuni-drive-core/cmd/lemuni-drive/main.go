package main

import (
	"fmt"

	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/all"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

func main() {
	fmt.Println(version.Product, version.Version)
}
