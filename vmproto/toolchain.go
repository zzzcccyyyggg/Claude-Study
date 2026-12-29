package vmproto

import (
	"embed"
	"encoding/json"
	"errors"
	"regexp"
)

//go:embed catalog/*.json
var toolchains embed.FS
var packageName = regexp.MustCompile("^[a-z0-9][a-z0-9+.-]+$")

func ValidAptPackage(name string) bool { return len(name) <= 128 && packageName.MatchString(name) }

// Catalog exposes the two embedded datasets for offline comparison only.
func Catalog(arch string) ([]ToolchainPin, error) {
	if arch != "amd64" && arch != "arm64" {
		return nil, errors.New("unknown toolchain architecture")
	}
	data, err := toolchains.ReadFile("catalog/" + arch + ".json")
	if err != nil {
		return nil, err
	}
	var out []ToolchainPin
	if err = json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}
