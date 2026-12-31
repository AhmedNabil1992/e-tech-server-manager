//go:build !linux

package native

func diskUsage(path string) Disk { return Disk{Path: path, State: "unavailable"} }
