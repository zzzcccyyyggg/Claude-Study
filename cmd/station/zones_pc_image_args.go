package main

import (
	"path"
	"strings"

	"wscompute/gate"
	"wscompute/station"
)

func parsePCImageBatch(c pcCommand, args []string, files []labFile, staged bool) (pcCommand, error) {
	if len(args) == 0 {
		return pcCommand{}, errNoTurn
	}
	c.Op, c.Task, c.Params = "pc-image-batch", "图片"+args[0], args[1:]
	inputs, err := pcImageInputs(c.Task, c.Params, files)
	if err != nil {
		return pcCommand{}, errNoTurn
	}
	if !staged {
		for _, f := range inputs {
			if f.Name == "" {
				return pcCommand{}, errNoTurn
			}
		}
	}
	return c, nil
}

// The client takes options before the paths. The station takes one path
// followed by the same options for each task. Keep the original order and
// spelling, including repeated paths and the caller's format capitalization.
func splitPCImageArgs(task string, params []string) (options, paths []string, err error) {
	n := 1
	switch task {
	case "图片改尺寸", "图片转格式":
	case "图片裁剪":
		n = 4
	default:
		return nil, nil, errNoTurn
	}
	if len(params) < n+2 || len(params) > n+20 {
		return nil, nil, errNoTurn
	}
	options, paths = params[:n:n], params[n:]
	for _, src := range paths {
		// The offline station supports JPEG and PNG inputs. Its validator
		// also enforces the canonical decimal and crop coordinate bounds.
		q := station.TaskRequest{Task: task, Args: append([]string{src}, options...)}
		if q.Validate() != nil {
			return nil, nil, errNoTurn
		}
		if name, direct := strings.CutPrefix(src, nativeInput); direct {
			if !station.ValidSharedName(name) {
				return nil, nil, errNoTurn
			}
		} else if !strings.HasPrefix(src, "素材/") || !pcPutName(path.Base(src), src) {
			return nil, nil, errNoTurn
		}
	}
	return options, paths, nil
}

// A zero entry is an unresolved station path, not permission to use it.
// The dispatcher must check that path against this turn's live pcStage.
// Never bind a nested or renamed path by stripping directories.
func pcImageInputs(task string, params []string, files []labFile) ([]labFile, error) {
	_, paths, err := splitPCImageArgs(task, params)
	if err != nil {
		return nil, err
	}
	inputs := make([]labFile, len(paths))
	for i, src := range paths {
		name, direct := strings.CutPrefix(src, nativeInput)
		if !direct {
			name = strings.TrimPrefix(src, "素材/")
			if strings.Contains(name, "/") {
				continue
			}
		}
		for _, f := range files {
			if f.Name == name {
				if inputs[i].Name != "" || len(f.Data) > gate.LocalAttachmentLimit {
					return nil, errNoTurn
				}
				inputs[i] = f
			}
		}
		if direct && inputs[i].Name == "" {
			return nil, errNoTurn
		}
	}
	return inputs, nil
}
