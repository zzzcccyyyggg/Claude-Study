package workspace

import (
	"os"
	"syscall"
)

const offlineReadFlags = os.O_RDONLY

func offlineSingleLink(file *os.File, _ os.FileInfo) bool {
	var info syscall.ByHandleFileInformation
	return syscall.GetFileInformationByHandle(syscall.Handle(file.Fd()), &info) == nil && info.NumberOfLinks == 1
}
