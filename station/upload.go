// Package station reconstructs the desktop-side protocol adapters for offline tests.
package station

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"wscompute/vmproto"
)

// preparePut, beginProjectUpload and projectUpload.deliver use two different block sizes.
const (
	ChunkSize      = 8 << 20
	MaxTransfers   = 2
	MaxConnections = 4
)

func Blocks(size int64) int {
	if size <= 0 || size > vmproto.MaxSyncFile {
		return 0
	}
	return int((size + ChunkSize - 1) / ChunkSize)
}

func Connections(missing int) int { return min(MaxConnections, max(1, missing)) }

func ChunkLength(size int64, index int) int {
	if index < 0 || index >= Blocks(size) {
		return 0
	}
	return int(min(int64(ChunkSize), size-int64(index)*ChunkSize))
}

// ProjectUpload spools out-of-order chunks into one private file. Temp paths,
// locking and cleanup are local implementation choices. There is no persistent cache.
type ProjectUpload struct {
	mu     sync.Mutex
	file   *os.File
	size   int64
	hash   string
	seen   map[int][sha256.Size]byte
	sealed bool
}

func NewProjectUpload(dir string, size int64, hash string) (*ProjectUpload, error) {
	if n, err := hex.DecodeString(hash); err != nil || len(n) != sha256.Size || size <= vmproto.MaxSyncInline || Blocks(size) == 0 {
		return nil, errors.New("项目文件参数无效")
	}
	f, err := os.CreateTemp(dir, "station-upload-*")
	if err != nil {
		return nil, err
	}
	return &ProjectUpload{file: f, size: size, hash: hash, seen: make(map[int][sha256.Size]byte)}, nil
}

// Put accepts a repeated delivery only if it agrees with the already accepted bytes.
func (u *ProjectUpload) Put(index int, data []byte) error {
	if len(data) == 0 || len(data) != ChunkLength(u.size, index) {
		return errors.New("分块序号或长度无效")
	}
	sum := sha256.Sum256(data)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sealed || u.file == nil {
		return errors.New("传输已结束")
	}
	if prev, ok := u.seen[index]; ok {
		if prev != sum {
			return errors.New("重复分块内容不一致")
		}
		return nil
	}
	if _, err := u.file.WriteAt(data, int64(index)*ChunkSize); err != nil {
		return err
	}
	u.seen[index] = sum
	return nil
}

// Deliver checks the whole file before sending any data. The consumer must
// process the slice synchronously because the next frame reuses its storage.
func (u *ProjectUpload) Deliver(send func(offset int64, data []byte, final bool) error) error {
	return u.DeliverWithProgress(nil, send)
}

// DeliverWithProgress reports cumulative bytes read from the private file.
// Both callbacks are synchronous and must not re-enter this upload. A failed
// progress write aborts verification before any project bytes are sent.
func (u *ProjectUpload) DeliverWithProgress(checked func(int64) error, send func(offset int64, data []byte, final bool) error) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sealed || u.file == nil {
		return errors.New("传输已结束")
	}
	if len(u.seen) != Blocks(u.size) {
		return errors.New("分块尚未收齐")
	}
	u.sealed = true
	digest := sha256.New()
	buf := make([]byte, vmproto.MaxSyncInline)
	for off := int64(0); off < u.size; {
		data := buf[:min(int64(len(buf)), u.size-off)]
		if _, err := u.file.ReadAt(data, off); err != nil {
			return err
		}
		_, _ = digest.Write(data)
		off += int64(len(data))
		if checked != nil {
			if err := checked(off); err != nil {
				return err
			}
		}
	}
	if fmt.Sprintf("%x", digest.Sum(nil)) != u.hash {
		return errors.New("整份文件校验不符")
	}
	for off := int64(0); off < u.size; {
		data := buf[:min(int64(len(buf)), u.size-off)]
		if _, err := u.file.ReadAt(data, off); err != nil {
			return err
		}
		next := off + int64(len(data))
		if err := send(off, data, next == u.size); err != nil {
			return err
		}
		off = next
	}
	return nil
}

func (u *ProjectUpload) Close() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.file == nil {
		return nil
	}
	f := u.file
	u.file = nil
	return errors.Join(f.Close(), os.Remove(f.Name()))
}
