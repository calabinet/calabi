//go:build !windows

package main

import "errors"

func rdpCopyDownloadDirectory() (string, error) {
	return "", errors.New("remote download requires a Windows user agent")
}
