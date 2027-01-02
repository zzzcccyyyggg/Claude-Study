// In-memory comparison adapter for scripts/workspace_file_service_compare.py.
package main

import (
	"encoding/json"
	"io"
	"os"
	"reflect"

	"wscompute/workspace"
)

func main() {
	var inputs []json.RawMessage
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 16384)).Decode(&inputs); err != nil || len(inputs) != 8 {
		panic("invalid comparison set")
	}
	manager := workspace.New()
	work, err := manager.Create(workspace.CreateRequest{})
	if err != nil {
		panic(err)
	}
	enc := json.NewEncoder(os.Stdout)
	for _, input := range inputs {
		v, err := manager.StartObserved(work.ID, input)
		if err != nil || v.Lifecycle.Files == nil || !v.ServiceLive || v.DerivedState != "running" {
			panic("unexpected workspace startup")
		}
		item, err := manager.FilesInfo(work.ID)
		rows := manager.FilesList().Workspaces
		if err != nil || len(rows) != 1 || !reflect.DeepEqual(item.Files, rows[0].Files) ||
			*v.Lifecycle.Files != (workspace.FileServiceStatus{Unit: item.Files.Unit, OK: item.Files.OK}) {
			panic("inconsistent file channel views")
		}
		if err = enc.Encode(map[string]any{"id": v.ID, "state": v.State, "files": v.Lifecycle.Files}); err != nil {
			panic(err)
		}
	}
}
