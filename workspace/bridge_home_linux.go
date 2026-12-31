package workspace

import (
	"os"
	"syscall"
)

// Open every component relative to its pinned parent. A rename between
// opens cannot cause a later lookup to traverse the replacement directory.
func openBridgeHome(base string, dirs []string, user string) (*os.File, error) {
	const flags = syscall.O_RDONLY | syscall.O_CLOEXEC | syscall.O_NOFOLLOW
	fd, err := syscall.Open(base, flags|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, bridgeHomeOpenError(err)
	}
	var home syscall.Stat_t
	for i, name := range append(dirs, user, ".wxbridge") {
		next, err := syscall.Openat(fd, name, flags|syscall.O_DIRECTORY, 0)
		syscall.Close(fd)
		if err != nil {
			return nil, bridgeHomeOpenError(err)
		}
		fd = next
		if i == len(dirs) && syscall.Fstat(fd, &home) != nil {
			syscall.Close(fd)
			return nil, ErrHomeUnreadable
		}
	}
	// Do not wait for a writer if status.json has become a FIFO.
	file, err := syscall.Openat(fd, "status.json", flags|syscall.O_NONBLOCK, 0)
	syscall.Close(fd)
	if err != nil {
		return nil, bridgeHomeOpenError(err)
	}
	var st syscall.Stat_t
	if syscall.Fstat(file, &st) != nil {
		syscall.Close(file)
		return nil, ErrHomeUnreadable
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Size > BridgeStatusLimit || st.Uid != home.Uid {
		syscall.Close(file)
		return nil, ErrHomeNotOurs
	}
	return os.NewFile(uintptr(file), "status.json"), nil
}
