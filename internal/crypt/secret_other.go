//go:build unix && !linux

package crypt

func noDump([]byte) {}
func noTrace()      {}
