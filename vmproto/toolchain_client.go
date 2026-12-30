package vmproto

import (
	"errors"
	"slices"
)

// The PC command and both Windows station builds use the same 13 pins.
// The sampled Linux guests only have 10. Keep that validation separate:
// a client-accepted request can still be declined by the installed VM.
func ClientCatalog() ([]ToolchainPin, error) {
	pins, err := Catalog("amd64")
	if err != nil {
		return nil, err
	}
	pins = slices.Insert(pins, 4, ToolchainPin{ID: "node@24", Version: "24.22.2", URL: "https://nodejs.org/dist/v24.22.2/node-v24.22.2-linux-x64.tar.xz", SHA256: "48cc0e21e048790e54c0cf5749c2725005313d652651c40b7a21feb9697aaf75", Format: "tar.xz", Root: "node-v24.22.2-linux-x64"})
	pins = slices.Insert(pins, 5, ToolchainPin{ID: "python@3.10", Version: "3.10.22+20261009", URL: "https://github.com/astral-sh/python-build-standalone/releases/download/20261009/cpython-3.10.22%2B20261009-x86_64-unknown-linux-gnu-install_only.tar.gz", SHA256: "1780de9ddda04e956d2a4a0ad09b7f5667d92f4f12cd0881ec939de5d542903f", Format: "tar.gz", Root: "python"})
	pins = slices.Insert(pins, 8, ToolchainPin{ID: "python@3.13", Version: "3.13.18+20261124", URL: "https://github.com/astral-sh/python-build-standalone/releases/download/20261124/cpython-3.13.18%2B20261124-x86_64-unknown-linux-gnu-install_only.tar.gz", SHA256: "86ed5fcc8f99d3d85dad7336af68e914d9ce3559dc760dd6cf1f2d06df6601d5", Format: "tar.gz", Root: "python"})

	return pins, nil
}

func (q ToolchainRequest) ValidateClient() error {
	if q.Op != "add" {
		return q.Validate()
	}
	pins, err := ClientCatalog()
	if err != nil {
		return err
	}
	for _, p := range pins {
		if p.ID == q.Tool && p.SHA256 == q.SHA256 && len(q.Packages) == 0 {
			return nil
		}
	}
	return errors.New("invalid toolchain request")
}
