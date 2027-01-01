package vmagent

import (
	"os"
	"syscall"
)

const toolReadFlags = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK

func toolOwner(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Geteuid())
}

func toolFileOwner(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink == 1 && st.Uid == uint32(os.Geteuid())
}

func toolFileHandleOK(*os.File) bool { return true }

// ToolProxyHelper is the original standalone Linux guest entry point.
// Do not infer an account or a directory from HOME or a caller-supplied path.
func ToolProxyHelper() int {
	if os.Getpid() == 1 || os.Getuid() != 1000 || os.Geteuid() != 1000 || os.Getgid() != 1000 || os.Getegid() != 1000 {
		return 64
	}
	groups, err := os.Getgroups()
	if err != nil {
		return 64
	}
	for _, g := range groups {
		if g != 1000 {
			return 64
		}
	}
	const home = "/home/dev"
	st, err := os.Lstat(home)
	if err != nil || !st.IsDir() {
		return 3
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return 3
	}
	defer root.Close()
	current, err := root.Stat(".")
	if err != nil || !os.SameFile(st, current) {
		return 3
	}
	return configureToolFiles(root)
}
