// Package setuputil holds what the core's and the agent's `setup` commands share.
package setuputil

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"servergate/internal/docker"
)

// HostPath finds where dir comes from on the host, by inspecting this container.
func HostPath(ctx context.Context, dc *docker.Client, dockerOK bool, dir string) string {
	if dockerOK {
		if self, err := os.Hostname(); err == nil {
			if c, err := dc.Inspect(ctx, self); err == nil {
				for _, m := range c.Mounts {
					if filepath.Clean(m.Destination) == filepath.Clean(dir) {
						return m.Source
					}
				}
			}
		}
	}
	return "<the folder you mounted>"
}

// Port80Container returns the running container that publishes host port 80, if any.
func Port80Container(ctx context.Context, dc *docker.Client) string {
	list, err := dc.Containers(ctx, false)
	if err != nil {
		return ""
	}
	for _, c := range list {
		for _, p := range c.Ports {
			if p.PublicPort == 80 && len(c.Names) > 0 {
				return strings.TrimPrefix(c.Names[0], "/")
			}
		}
	}
	return ""
}

// WriteFile writes data unless the file exists and force is false.
func WriteFile(path string, data []byte, mode fs.FileMode, force bool) (bool, error) {
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if !force {
		flags |= os.O_EXCL
	}
	f, err := os.OpenFile(path, flags, mode)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return false, err
	}
	return true, f.Close()
}

// MkdirAll creates each folder under dir.
func MkdirAll(dir string, sub ...string) error {
	for _, d := range sub {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			return err
		}
	}
	return nil
}
