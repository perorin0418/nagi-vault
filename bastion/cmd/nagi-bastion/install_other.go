//go:build !linux

package main

import "errors"

func installService() error {
	return errors.New("install-service は Linux 用です。Windows では nagi-bastion-tray を使ってください")
}
