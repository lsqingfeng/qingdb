//go:build production || dev

package main

import "embed"

//go:embed all:frontend/dist
var desktopAssets embed.FS

func init() {
	assets = desktopAssets
}
