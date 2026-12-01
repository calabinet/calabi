package main

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

func rdpCopyDownloadDirectory() (string, error) {
	path, err := windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(path, "Calabi"), nil
}
