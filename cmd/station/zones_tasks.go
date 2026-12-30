package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"slices"
	"strings"
	"wscompute/gate"
	"wscompute/station"
)

var errJobArgs = errors.New("请检查任务类型、附件和参数")

// Only the attachments of the current turn can occupy file positions. The
// remaining arguments are validated by the station's fixed-task parser.
func zoneTask(kind, dir string, files []labFile, params []string) (station.TaskRequest, []string, []labFile, error) {
	var q station.TaskRequest
	if len(files) > 5 {
		return q, nil, nil, errJobArgs
	}
	var tables []string
	if kind == "表格查询" && len(params) > 1 {
		selected, err := querySelection(files, params)
		if err != nil {
			return q, nil, nil, err
		}
		files = selected
		for _, name := range params[:len(params)-1] {
			tables = append(tables, dir+strings.TrimPrefix(name, nativeInput))
		}
		params = params[len(params)-1:]
	}
	paths := []string{}
	used := map[string]bool{}
	for _, f := range files {
		if !station.ValidSharedName(f.Name) || len(f.Data) > gate.LocalAttachmentLimit || used[strings.ToLower(f.Name)] {
			return q, nil, nil, errJobArgs
		}
		used[strings.ToLower(f.Name)] = true
		paths = append(paths, dir+f.Name)
	}
	inputs := paths
	if tables != nil {
		// The query can refer to one uploaded file in multiple positions.
		inputs = tables
	}
	if kind == "按剪辑单渲染" {
		if len(files) < 2 {
			return q, nil, nil, errJobArgs
		}
		data, err := bindEditList(files[0].Data, dir, paths[1:])
		if err != nil {
			return q, nil, nil, err
		}
		files = slices.Clone(files)
		files[0].Data = data
		inputs = paths[:1]
	}
	q = station.TaskRequest{Task: kind, Args: append(slices.Clone(inputs), params...)}
	if err := q.Validate(); err != nil {
		return q, nil, nil, err
	}
	if args, err, known := q.ExternalArguments(); known {
		if err != nil || !slices.Equal(args, inputs) {
			return q, nil, nil, errJobArgs
		}
	} else {
		n := len(inputs)
		switch kind {
		case "自检":
			if n != 0 {
				return q, nil, nil, errJobArgs
			}
		case "ZIP打包":
			if len(params) != 0 {
				return q, nil, nil, errJobArgs
			}
		case "表格查询":
			if len(params) != 1 {
				return q, nil, nil, errJobArgs
			}
		default:
			if n != 1 {
				return q, nil, nil, errJobArgs
			}
		}
	}
	return q, paths, files, nil
}

// In a communication upload the first CSV names the accompanying videos
// by basename. Bind each reference to this batch before staging anything.
func bindEditList(raw []byte, dir string, videos []string) ([]byte, error) {
	if len(raw) > 65536 {
		return nil, errJobArgs
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})))
	records, e := r.ReadAll()
	if e != nil || len(records) < 2 || len(records) > 11 || len(records[0]) != 3 {
		return nil, errJobArgs
	}
	for _, row := range records[1:] {
		if !station.ValidSharedName(row[0]) || !slices.Contains(videos, dir+row[0]) {
			return nil, errJobArgs
		}
		row[0] = dir + row[0]
	}
	var b bytes.Buffer
	if e = csv.NewWriter(&b).WriteAll(records); e != nil {
		return nil, e
	}
	if _, e = station.ParseEditList(b.Bytes()); e != nil {
		return nil, fmt.Errorf("剪辑单校验失败 %w", e)
	}
	return b.Bytes(), nil
}
