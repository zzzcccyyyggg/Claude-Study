package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"wscompute/internal/recoveredstation/cedarcsv"
	"wscompute/internal/recoveredstation/cedarquant"
	"wscompute/internal/recoveredstation/fence"
)

const cedarBytes = 16 * fence.MiB

var cedarUsage = rpcFailure{"bad_request", "use pc task cedar for fixed task syntax"}

func windowsList(arg string, grid bool) ([]int, error) {
	if len(arg) > 500 {
		return nil, cedarUsage
	}
	parts := strings.Split(arg, ",")
	if len(parts) > 100 || (!grid && len(parts) != 1) {
		return nil, cedarUsage
	}
	values := make([]int, len(parts))
	for i, p := range parts {
		n, e := strconv.ParseUint(p, 10, 32)
		if e != nil || n == 0 || n > 250000 {
			return nil, cedarUsage
		}
		values[i] = int(n)
	}
	return values, nil
}

func (s *station) cedar(ctx context.Context, name string, args []string) (any, error) {
	if name == "cedar" && len(args) == 0 {
		return map[string]any{"name": s.name, "version": stationVersion, "tasks": []string{
			"summary FILE.csv COLUMN [GROUP]", "batch COLUMN FILE.csv [FILE.csv ...]",
			"backtest FILE.csv PRICE FAST SLOW FEE_BPS", "grid FILE.csv PRICE FAST_LIST SLOW_LIST FEE_BPS"},
			"input":  "UTF-8 CSV; ascending unique YYYY-MM-DD date for strategies; comma-separated windows; 16 MiB total",
			"limits": "one active calculation, 30s, 250000 rows/file, 16 files/batch, 100 strategies; task only"}, nil
	}
	if len(args) < 2 || len(args) > 17 {
		return nil, cedarUsage
	}
	for _, arg := range args {
		if arg == "" || len(arg) > 512 {
			return nil, cedarUsage
		}
	}
	if !s.computing.CompareAndSwap(false, true) {
		return nil, rpcFailure{"busy", "Cedar is computing; retry later"}
	}
	defer s.computing.Store(false)
	if _, available, e := windowsMemory(ctx); e != nil || available < 512*fence.MiB {
		return nil, rpcFailure{"busy", "insufficient free memory for calculation"}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	budget := int64(cedarBytes)
	open := func(rel string) (io.ReadCloser, error) {
		if !strings.EqualFold(filepath.Ext(rel), ".csv") {
			return nil, cedarUsage
		}
		f, info, e := s.openFile(rel)
		if e != nil {
			return nil, e
		}
		if info.Size() <= 0 || info.Size() > budget {
			f.Close()
			return nil, rpcFailure{"input_limit", "empty file or 16 MiB budget exceeded"}
		}
		budget -= info.Size()
		return struct {
			io.Reader
			io.Closer
		}{contextReader{ctx, io.LimitReader(f, info.Size())}, f}, nil
	}
	summary := func(rel, col, group string) (any, error) {
		f, e := open(rel)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		return cedarcsv.Summary(ctx, f, col, group)
	}
	var result any
	var err error
	switch name {
	case "summary":
		if len(args) > 3 {
			return nil, cedarUsage
		}
		group := ""
		if len(args) == 3 {
			group = args[2]
		}
		result, err = summary(args[0], args[1], group)
	case "batch":
		rows := make([]any, 0, len(args)-1)
		for _, rel := range args[1:] {
			var item any
			item, err = summary(rel, args[0], "")
			if err != nil {
				break
			}
			rows = append(rows, item)
		}
		result = map[string]any{"results_in_input_order": rows}
	case "backtest", "grid":
		if len(args) != 5 {
			return nil, cedarUsage
		}
		fast, e := windowsList(args[2], name == "grid")
		if e != nil {
			return nil, e
		}
		slow, e := windowsList(args[3], name == "grid")
		if e != nil {
			return nil, e
		}
		fee, e := strconv.ParseUint(args[4], 10, 16)
		if e != nil || fee > 1000 || len(fast)*len(slow) > 100 {
			return nil, cedarUsage
		}
		f, e := open(args[0])
		if e != nil {
			return nil, e
		}
		defer f.Close()
		var prices []float64
		prices, err = cedarcsv.Prices(ctx, f, args[1])
		if err == nil {
			result, err = cedarquant.Run(ctx, prices, fast, slow, int(fee))
		}
	default:
		return nil, cedarUsage
	}
	if ctx.Err() != nil {
		return nil, rpcFailure{"canceled", "Cedar paused, stopped or exceeded 30s"}
	}
	if err != nil {
		var failure rpcFailure
		if errors.As(err, &failure) {
			return nil, failure
		}
		return nil, rpcFailure{"invalid_data", "check CSV, date order, numeric fields, window sizes and workload limits"}
	}
	return result, nil
}
