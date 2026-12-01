//go:build windows

package main

import "errors"

func reexec(string) error { return errors.New("a server cannot restart itself on Windows") }
