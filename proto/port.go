package proto

import (
	"strconv"
	"strings"
)

const MaxVMPorts = 8

func (q VMPortRequest) Valid() bool {
	return q.Op == "list" && q.Port == 0 || (q.Op == "open" || q.Op == "close") && q.Port > 0 && q.Port <= 65535
}
func ParseListenTarget(target string) (int, bool) {
	s, ok := strings.CutPrefix(target, "listen:")
	if !ok || len(s) == 0 || len(s) > 5 {
		return 0, false
	}
	n, e := strconv.Atoi(s)
	if e != nil || n <= 0 || n > 65535 || strconv.Itoa(n) != s {
		return 0, false
	}
	return n, true
}
