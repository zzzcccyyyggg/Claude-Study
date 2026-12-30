package main

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// Recursive put sees only the current turn's inbound receipts. Never enumerate
// a host directory, another pending turn or the bridge's shared inbox.
func parsePCPutTree(c pcCommand, roots []string, dir string, files []labFile) (pcCommand, error) {
	root := strings.TrimSuffix(nativeInput, "/")
	for _, src := range roots {
		if src != root && src != nativeInput {
			return pcCommand{}, errNoTurn
		}
	}
	if dir == "" || strings.HasSuffix(dir, "/") {
		dir += path.Base(root)
	}
	if len(files) > 5 || !pcPutLocation(dir) {
		return pcCommand{}, errNoTurn
	}
	// Retain each spelling for the empty-directory diagnostic. All accepted
	// roots select the same immutable set of receipts and the same target.
	c.Params = append(slices.Clone(roots), dir)
	return c, nil
}

type pcPutBatch struct {
	files []labFile
	paths []string
	roots []string
	force bool
}

func (b pcPutBatch) count() int { return max(1, len(b.roots)) }

func planPCPut(q zoneInput, inputs []labFile) (pcPutBatch, error) {
	b := pcPutBatch{force: q.Mode == "f" || q.Mode == "fr"}
	n := len(q.Params)
	if q.Mode == "r" || q.Mode == "fr" {
		if n < 2 || n > 6 || len(inputs) > 5 {
			return pcPutBatch{}, errNoTurn
		}
		b.roots = q.Params[:n-1]
		b.files = slices.Clone(inputs)
		slices.SortFunc(b.files, func(a, b labFile) int { return strings.Compare(a.Name, b.Name) })
		for i, file := range b.files {
			dst := q.Params[n-1] + "/" + file.Name
			if !pcPutName(file.Name, dst) {
				return pcPutBatch{}, errNoTurn
			}
			for _, other := range b.files[:i] {
				if strings.EqualFold(other.Name, file.Name) {
					return pcPutBatch{}, errNoTurn
				}
			}
			b.paths = append(b.paths, dst)
		}
		return b, nil
	}
	if (q.Mode != "" && q.Mode != "f") || n < 2 || n%2 != 0 || n > 10 {
		return pcPutBatch{}, errNoTurn
	}
	for i := 0; i < n; i += 2 {
		index := slices.IndexFunc(inputs, func(f labFile) bool { return f.Name == q.Params[i] })
		if index < 0 {
			return pcPutBatch{}, errNoTurn
		}
		b.files = append(b.files, inputs[index])
		b.paths = append(b.paths, q.Params[i+1])
	}
	return b, nil
}

func (b pcPutBatch) receipt(q zoneInput, work string, slot int, replies []*pcPutReply) row {
	var lines []string
	paths, sizes, trace := []string{}, []int64{}, []string{}
	for i := range b.count() {
		if len(b.files) == 0 {
			lines = append(lines, "「"+b.roots[i]+"」里没有文件（空文件夹不会建）", "共：放好 0 个（0 B）。")
			continue
		}
		v := replies[i]
		paths = append(paths, b.paths...)
		sizes = append(sizes, v.Sizes...)
		trace = append(trace, v.Trace...)
		if len(b.roots) == 0 {
			lines = append(lines, v.Messages...)
			continue
		}
		var total int64
		var same int
		for j, line := range v.Messages {
			if v.Same[j] {
				same++
				continue
			}
			total += v.Sizes[j]
			lines = append(lines, line)
		}
		summary := fmt.Sprintf("共：放好 %d 个（%s）", len(v.Sizes)-same, pcSize(float64(total)))
		if same > 0 {
			summary += fmt.Sprintf("，同样内容没有再传 %d 个", same)
		}
		lines = append(lines, summary+"。")
	}
	out := pcReply(q.Op, work, slot, 0, strings.Join(lines, "\n"))
	out["id"], out["paths"], out["sizes"], out["requests"] = q.ID, paths, sizes, trace
	return out
}
