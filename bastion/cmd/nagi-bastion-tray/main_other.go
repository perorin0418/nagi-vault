//go:build !windows

// nagi-bastion-tray は Windows 用。Linux では nagi-bastion を systemd のユーザーのサービスとして動かす。
package main

import (
	"fmt"
	"os"
)

var _ = makeIcon // Windows 以外ではアイコンを使わない

func main() {
	fmt.Fprintln(os.Stderr, "nagi-bastion-tray は Windows 用です。Linux では nagi-bastion install-service で、systemd のユーザーのサービスとして動かしてください")
	os.Exit(2)
}
