//go:build !darwin

package wakelan

import "syscall"

const canSend = false

func networks() []network { return nil }

func boundTo(int) func(string, string, syscall.RawConn) error { return nil }
