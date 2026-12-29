package workspace

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestCLICommandShapes(t *testing.T) {
	check := func(want Command, argv ...string) {
		t.Helper()
		saved := slices.Clone(argv)
		got, err := ParseCommand(argv)
		if err != nil || got != want || !slices.Equal(saved, argv) {
			t.Fatalf("argv %q returned %#v %v, want %#v", saved, got, err, want)
		}
	}
	for _, name := range strings.Fields("host-status allocate host-packages comm-packages fw-compat files-list port-group open-ports-list") {
		check(Command{Name: name}, name)
	}
	for _, name := range strings.Fields("provision setup start stop status link pair-offer rdp-password wxbridge-status set-egress clear-egress test-egress set-identity clear-identity set-resources set-contacts set-sshkey clear-sshkey files-info repair-agents set-open-ports") {
		check(Command{Name: name, ID: "ws08"}, name, "ws08")
	}
	for name, tokens := range map[string]string{
		"orca-runtime": "status update run restart-stale",
		"host-clean":   "scan run auto",
		"mihomo":       "list add update refresh remove default test reconcile",
	} {
		for _, option := range strings.Fields(tokens) {
			check(Command{Name: name, Option: option}, name, option)
		}
	}
	for name, tokens := range map[string]string{
		"orcalink": "add remove pair",
		"filelink": "add remove key",
		"compute":  "pair-file set remove revoke-pair status register-key renew stations",
		"mihomo":   "verify ready",
	} {
		for _, option := range strings.Fields(tokens) {
			check(Command{Name: name, ID: "ws02", Option: option}, name, option, "ws02")
		}
	}
	for name, tokens := range map[string]string{"destroy": "--keep-home --delete-home", "wxbridge-mode": "manual auto"} {
		for _, option := range strings.Fields(tokens) {
			check(Command{Name: name, ID: "ws03", Option: option}, name, "ws03", option)
		}
	}
	for _, component := range []string{"desktop", "rdp", "files", "wxbridge"} {
		for _, option := range []string{"on", "off"} {
			check(Command{Name: "set-component", ID: "ws01", Option: option, Component: component}, "set-component", "ws01", component, option)
		}
	}
	for _, agent := range []string{"codex", "claude", "grok", "antigravity"} {
		for _, option := range []string{"install", "update", "uninstall"} {
			check(Command{Name: "agent", ID: "ws08", Option: option, Component: agent}, "agent", "ws08", option, agent)
		}
	}
	check(Command{Name: "agent", ID: "ws08", Option: "check", Component: "all"}, "agent", "ws08", "check", "all")
}

func TestCLIWorkspaceIDAndPort(t *testing.T) {
	for i := 0; i <= 99; i++ {
		id := fmt.Sprintf("ws%02d", i)
		cmd, err := ParseCommand([]string{"status", id})
		if (err == nil) != (i >= 1 && i <= 8) || err == nil && cmd.ID != id {
			t.Fatal(i, cmd, err)
		}
	}
	count := 0
	for n := 0; n <= 9999; n++ {
		cmd, err := ParseCommand([]string{"set-port", "ws04", fmt.Sprintf("%04d", n)})
		valid := false
		for _, base := range []int{6768, 7768, 8768, 9768} {
			valid = valid || (n >= base && n < base+8)
		}
		if (err == nil) != valid {
			t.Fatal(n, cmd, err)
		}
		if valid {
			count++
			if cmd != (Command{Name: "set-port", ID: "ws04", Port: n}) {
				t.Fatal(cmd)
			}
		}
	}
	if count != 32 {
		t.Fatal("wrong port cardinality", count)
	}
	for _, token := range []string{"06768", "+6768", "６７６８", "6768\n", "6768 ", "6_768", "-768", strconv.Itoa(1 << 28)} {
		if c, err := ParseCommand([]string{"set-port", "ws01", token}); err == nil || c != (Command{}) {
			t.Fatal("bad port accepted")
		}
	}
}

func TestCLIRejectsExtraArgumentsAndReturnsFixedErrors(t *testing.T) {
	for _, argv := range [][]string{
		nil, {}, {""}, {"status ws01"}, {"START", "ws01"}, {"start"}, {"status", "ws0１"}, {"status", "ws01\n"},
		{"host-status", "ws01"}, {"allocate", "{}"}, {"destroy", "ws01"}, {"destroy", "ws02", "--keep-home", "extra"},
		{"set-component", "ws01", "rdp", "yes"}, {"set-component", "ws01", "unset", "on"},
		{"agent", "ws01", "check", "codex"}, {"agent", "ws01", "update", "all"}, {"agent", "ws01", "install", "other"},
		{"wxbridge-mode", "ws02", "off"}, {"orcalink", "ws01", "add"}, {"orcalink", "add", "ws02", "ws01"},
		{"filelink", "pair", "ws01"}, {"compute", "renew"}, {"compute", "register-key", "ws00"},
		{"mihomo", "verify"}, {"mihomo", "reconcile", "ws01"}, {"host-clean", "list"}, {"orca-runtime", "auto"},
		{"host-status", "ARGUMENT_MARKER"}, {"set-port", "ARGUMENT_MARKER", "ARGUMENT_MARKER"},
		{"set-port", "ws01", "ARGUMENT_MARKER"}, {"status", "ws01\x00"}, {"ARGUMENT_MARKER"},
	} {
		cmd, err := ParseCommand(argv)
		var usage *UsageError
		if cmd != (Command{}) || !errors.Is(err, ErrInvalid) || !errors.As(err, &usage) || usage.Code != 2 || usage.Step != "参数校验" ||
			usage.Message == "" || strings.Contains(usage.Message, "ARGUMENT_MARKER") {
			t.Fatal("unexpected error contract", argv, cmd, err)
		}
	}
	for _, tc := range []struct {
		argv []string
		want string
	}{
		{nil, "缺少子命令"}, {[]string{"status"}, "该子命令只接受一个编号"},
		{[]string{"set-port", "bad", "bad"}, "编号必须是 ws01 到 ws08"},
		{[]string{"destroy", "bad", "bad"}, "destroy 需要编号和 --keep-home 或 --delete-home 之一"},
	} {
		_, err := ParseCommand(tc.argv)
		if err == nil || err.Error() != tc.want {
			t.Fatal("error priority", tc.argv, err)
		}
	}
}
