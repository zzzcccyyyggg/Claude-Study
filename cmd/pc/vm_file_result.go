package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"wscompute/station"
)

// A missing or null bytes field must not be decoded as a successful copy
// of an empty file. Reject conflicting names before unmarshalling a struct.
func decodeVMFileResult(raw json.RawMessage) (station.VMFileResult, error) {
	var out station.VMFileResult
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return out, errors.New("本地算力站回复不对，稍后再试")
	}
	fields, clean := exactPCFields(raw, "path", "bytes", "renamed")
	if !clean || fields["bytes"] == nil || string(fields["bytes"]) == "null" ||
		string(fields["renamed"]) == "null" || json.Unmarshal(raw, &out) != nil || out.Path == "" {
		return station.VMFileResult{}, errVMFileResult
	}
	return out, nil
}

func validateVMFileResult(put bool, guest string, out station.VMFileResult) error {
	if _, ok := station.GuestFilePath(guest, put); !ok || out.Bytes < 0 || out.Bytes > station.MaxVMFileBytes {
		return errVMFileResult
	}
	if put {
		if out.Path != guest || out.Renamed {
			return errVMFileResult
		}
		return nil
	}
	name, ok := strings.CutPrefix(out.Path, "成果/")
	if !ok || !station.ValidSharedName(name) || station.InternalLeaf(name) {
		return errVMFileResult
	}
	return nil
}

func reportVMFile(put bool, q station.VMFileRequest, out station.VMFileResult, jsonOut bool) error {
	if err := validateVMFileResult(put, q.Guest, out); err != nil {
		return err
	}
	if !q.Yes && out.Bytes > station.ConfirmFileBytes {
		return errVMFileResult
	}
	if jsonOut {
		return printJSON(map[string]any{"path": out.Path, "bytes": out.Bytes, "renamed": out.Renamed, "guest": q.Guest})
	}
	verb, note := "已保存到", ""
	if put {
		verb = "已放到"
	}
	if out.Renamed {
		note = "（已使用新的安全文件名）"
	}
	_, err := fmt.Fprintf(os.Stdout, "%s %s\n%s%s\n", verb, safeScriptText(out.Path), transferSize(out.Bytes), note)
	return err
}
