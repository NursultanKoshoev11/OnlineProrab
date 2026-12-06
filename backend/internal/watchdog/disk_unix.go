//go:build linux || darwin

package watchdog

import "syscall"

// diskUsage asks the kernel how full the filesystem holding path is. Blocks
// reserved for root count as used, the same way df reports them, so the
// number here matches what an operator sees on the box.
func diskUsage(path string) (DiskUsage, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return DiskUsage{}, err
	}
	blockSize := uint64(stat.Bsize)
	total := stat.Blocks * blockSize
	free := stat.Bavail * blockSize
	used := (stat.Blocks - stat.Bfree) * blockSize
	return DiskUsage{TotalBytes: total, FreeBytes: free, UsedBytes: used}, nil
}
