//go:build windows

package main

import "errors"

func reexec(string) error {
	return errors.New("start hemb again to run the new build")
}
