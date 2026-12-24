//go:build linux

package metrics

import "syscall"

func statfs(path string) (total, used uint64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, false
	}
	bs := uint64(st.Bsize)
	total = st.Blocks * bs
	// Used as `df` reports it: blocks minus free (including root-reserved).
	used = (st.Blocks - st.Bfree) * bs
	return total, used, true
}
