package web

import (
	"embed"
	"io/fs"
)

//go:embed static/*
var rawFiles embed.FS

// StaticFS returns the embedded frontend assets rooted at static/.
func StaticFS() fs.FS {
	sub, err := fs.Sub(rawFiles, "static")
	if err != nil {
		panic("calabi-manager: embedded web assets missing: " + err.Error())
	}
	return sub
}
