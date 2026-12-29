// Package unix models just the Linux amd64/arm64 Timespec fields in projectVersion.
// The deployed vm-agent used golang.org/x/sys/unix. No system calls are emulated.
package unix

type Timespec struct {
	Sec  int64
	Nsec int64
}
