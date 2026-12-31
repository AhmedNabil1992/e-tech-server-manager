//go:build !linux

package nativebackup

import (
	"errors"
	"os"
)

func openStatus(string) (*os.File, error) {
	return nil, errors.New("native backup status requires Linux")
}

func lockStatus(string) (*os.File, error) { return nil, errors.New("native backup requires Linux") }
