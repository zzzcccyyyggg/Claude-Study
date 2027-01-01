package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"wscompute/station"
)

const (
	archiveBadDigest    = "算力站返回的 SHA-256 或文件大小不正确"
	archiveBadDirectory = "算力站返回的解包目录或文件数、大小不正确"
)

// A missing member or null cannot stand in for an explicit zero byte count or empty archive.
func validateArchiveFields(raw json.RawMessage, job station.JobInfo) error {
	if job.State != "done" || strings.HasPrefix(job.ID, "vm-") {
		return nil
	}
	var key, failure string
	var required []string
	var valid bool
	switch job.Task {
	case "文件校验":
		key, required, failure = "checksum", []string{"sha256", "bytes"}, archiveBadDigest
		v := job.Checksum
		valid = v != nil && syncDigest(v.SHA256) && v.Bytes >= 0 && v.Bytes <= 4<<30
	case "ZIP解包":
		key, required, failure = "unpacked", []string{"path", "files", "bytes"}, archiveBadDirectory
		v := job.Unpacked
		valid = v != nil && v.Path == "成果/unpacked-"+job.ID && v.Files >= 0 && v.Files <= 2048 && v.Bytes >= 0 && v.Bytes <= 1<<30
	default:
		return nil
	}
	fields, clean := exactPCFields(raw, "id", "task", "state", "step", "message", key)
	if !clean {
		return errors.New("算力站回复格式无效")
	}
	result := fields[key]
	if !valid || !fixedResultFields(result, required...) ||
		key == "checksum" && json.Unmarshal(result, new(station.ArchiveDigest)) != nil ||
		key == "unpacked" && json.Unmarshal(result, new(station.UnpackedArchive)) != nil {
		return errors.New(failure)
	}
	return nil
}

// Only the submission carries the optional expected digest. Keep it through
// the foreground poll without persisting it across independent commands.
func archiveSummary(job station.JobInfo, expected string) (string, error) {
	if job.State != "done" || strings.HasPrefix(job.ID, "vm-") {
		return "", nil
	}
	switch job.Task {
	case "文件校验":
		v := job.Checksum
		if v == nil {
			return "", errors.New(archiveBadDigest)
		}
		if expected != "" && v.SHA256 != strings.ToLower(expected) {
			return "", errors.New("算力站返回的 SHA-256 与指定值不一致：" + v.SHA256)
		}
		return fmt.Sprintf("SHA-256：%s\n大小：%d 字节", v.SHA256, v.Bytes), nil
	case "ZIP解包":
		v := job.Unpacked
		if v == nil {
			return "", errors.New(archiveBadDirectory)
		}
		return fmt.Sprintf("目录：%s\n文件：%d 个，%s", v.Path, v.Files, transferSize(v.Bytes)), nil
	}
	return "", nil
}
