//go:build !linux

package main

func exchangeDirs(_, _ string) (bool, error) {
	return false, nil
}
