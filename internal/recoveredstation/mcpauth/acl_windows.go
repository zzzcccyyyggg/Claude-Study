package mcpauth

import (
	"errors"
	"os/exec"
	"os/user"
	"strings"
)

func ownerOnly(dir string) error {
	current, err := user.Current()
	if err != nil {
		return errors.New("cannot identify the MCP token store owner")
	}
	const readACL = `$ErrorActionPreference = 'Stop'
$acl = [System.IO.Directory]::GetAccessControl($env:COMPUTE_MCP_TOKEN_DIR)
$sid = [Security.Principal.SecurityIdentifier]
$acl.GetOwner($sid).Value
$acl.GetAccessRules($true, $false, $sid) | ForEach-Object { $_.IdentityReference.Value }`
	cmd := exec.Command(`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-NonInteractive", "-Command", readACL)
	cmd.Env = append(cmd.Environ(), "COMPUTE_MCP_TOKEN_DIR="+dir)
	out, err := cmd.Output()
	fields := strings.Fields(string(out))
	if err != nil || len(fields) == 0 || fields[0] != current.Uid {
		return errors.New("cannot verify the MCP token store owner")
	}
	icacls := func(args ...string) error {
		err := exec.Command(`C:\Windows\System32\icacls.exe`, append([]string{dir}, args...)...).Run()
		if err != nil {
			return errors.New("cannot restrict the MCP token store ACL")
		}
		return nil
	}
	if err := icacls("/inheritance:r", "/grant:r", "*"+current.Uid+":(OI)(CI)F"); err != nil {
		return err
	}
	removed := make(map[string]bool)
	for _, sid := range fields[1:] {
		if sid != current.Uid && !removed[sid] {
			if err := icacls("/remove", "*"+sid); err != nil {
				return err
			}
			removed[sid] = true
		}
	}
	return icacls("/remove:d", "*"+current.Uid)
}
