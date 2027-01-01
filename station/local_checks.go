package station

import (
	"strconv"
	"strings"
	"unicode"

	"wscompute/vmproto"
)

// LocalChecksCap identifies only the disposable station's fixed worker.
// It is not the VM command capability and never authorizes a shell.
const LocalChecksCap = "offline-fixed-checks"

// EnvironmentQuery recognizes only guest environment reads. In particular
// env with arguments could start a command and is never a local check.
func EnvironmentQuery(argv []string) bool {
	if len(argv) == 0 || len(argv) > 65 {
		return false
	}
	switch argv[0] {
	case "env":
		return len(argv) == 1
	case "printenv":
		for _, name := range argv[1:] {
			if !vmproto.ValidEnvironmentName(name) {
				return false
			}
		}
		return true
	}
	return false
}

// ValidLocalCheck restricts the synthetic worker to an enumerated operation.
// The assistant still has to resolve ownership of the project and file.
func ValidLocalCheck(c NativeCommand) bool {
	if len(c.Env) != 0 || len(c.Argv) == 0 || len(c.Argv) > 65 {
		return false
	}
	if _, err := c.Start("local-check"); err != nil {
		return false
	}
	op, args := c.Argv[0], c.Argv[1:]
	if c.Project != "" {
		if !ValidSharedName(c.Project) || InternalLeaf(c.Project) || strings.EqualFold(c.Project, ".wscompute-replay") {
			return false
		}
		switch {
		case op == "pwd" && len(args) == 0:
			return true
		case op == "sha256sum" && len(args) == 1, op == "wc" && len(args) == 2 && args[0] == "-c":
			leaf := args[len(args)-1]
			return ValidSharedName(leaf) && !InternalLeaf(leaf) &&
				!strings.EqualFold(leaf, ".pc") && !strings.EqualFold(leaf, ".wscompute-replay") &&
				(vmproto.ProjectSyncEntry{Kind: "dir", Path: leaf}).Validate() == nil
		}
		return false
	}
	switch op {
	case "env", "printenv":
		return EnvironmentQuery(c.Argv)
	case "pwd", "true", "false":
		return len(args) == 0
	case "sleep":
		if len(args) != 1 || args[0] == "" {
			return false
		}
		for _, r := range args[0] {
			if r < '0' || r > '9' {
				return false
			}
		}
		n, err := strconv.ParseUint(args[0], 10, 8)
		return err == nil && n <= 30
	case "echo":
		// Only bounded literal words are copied to the worker's stdin.
		size := 0
		for i, arg := range args {
			if i > 0 {
				size++
			}
			size += len(arg)
			if size > 4096 || strings.IndexFunc(arg, unicode.IsControl) >= 0 {
				return false
			}
		}
		return true
	}
	return false
}
