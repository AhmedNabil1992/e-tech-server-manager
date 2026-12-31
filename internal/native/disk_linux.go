//go:build linux

package native

import "syscall"

func diskUsage(path string) Disk {
	d := Disk{Path: path, State: "unavailable"}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Bsize <= 0 || st.Blocks < st.Bfree || st.Blocks == 0 {
		return d
	}
	d.Total = st.Blocks * uint64(st.Bsize)
	d.Used = (st.Blocks - st.Bfree) * uint64(st.Bsize)
	d.Available = st.Bavail * uint64(st.Bsize)
	if total := float64(d.Used) + float64(d.Available); total > 0 {
		d.Percent = 100 * float64(d.Used) / total
	}
	d.State = "ok"
	return d
}
