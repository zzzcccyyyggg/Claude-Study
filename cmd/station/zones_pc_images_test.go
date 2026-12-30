package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"

	"wscompute/gate"
	"wscompute/proto"
)

func imageBatchTurn(t *testing.T) (*collectionFlow, row) {
	t.Helper()
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":true}`, "")
	for i, name := range []string{"a.png", "b.png"} {
		canvas := image.NewNRGBA(image.Rect(0, 0, 32-i*24, 24))
		for y := 0; y < 24; y++ {
			for x := 0; x < canvas.Bounds().Dx(); x++ {
				canvas.SetNRGBA(x, y, color.NRGBA{uint8(80 * i), uint8(x + 3), uint8(y + 2), 255})
			}
		}
		var data bytes.Buffer
		if err := png.Encode(&data, canvas); err != nil {
			t.Fatal(err)
		}
		f.send(inboundMsg("image-"+name, name, data.String(), 0), "buffer")
	}
	f.send(dispatchMsg("batch-caption", "@claude 处理两张图"), "buffer")
	b := f.inFlush(4)
	if len(b) != 1 || b[0]["uploaded"] != 2 {
		t.Fatal(b)
	}
	return f, f.send(assistCommand(b[0]["id"].(string), ""), "assistant")
}

const firstPNG = nativeInput + "a.png"
const secondPNG = nativeInput + "b.png"

func TestZoneImageBatchBackground(t *testing.T) {
	f, sent := imageBatchTurn(t)
	q := pcObservation(sent, "run", "图片批量", "改尺寸", "16", secondPNG, firstPNG, secondPNG, "--bg")
	f.reject(pcObservation(sent, "run", "图片批量", "转格式", "png", firstPNG, "素材/不存在/a.png"))
	if len(f.z.slots) != 0 {
		t.Fatal("bad path started a station")
	}
	f.reject(zoneInput{Op: "pc-image-batch", ID: q.ID, Task: "图片改尺寸", Params: []string{"16", firstPNG, secondPNG}})
	v := f.send(q, "submitted")
	jobs := v["jobs"].([]row)
	if len(jobs) != 3 || v["remaining"] != 3 || v["exit_code"] != 0 {
		t.Fatal(v)
	}
	ids := []string{}
	for _, item := range jobs {
		id := item["job"].(string)
		if id == "" || slices.Contains(ids, id) || !slices.Equal(item["requests"].([]string), []string{"put", "run"}) {
			t.Fatal(item)
		}
		ids = append(ids, id)
	}
	f.reject(q)
	f.reject(pcObservation(sent, "wait", "not-ours"))
	var names [3]string
	for i := 2; i >= 0; i-- {
		items := f.send(pcObservation(sent, "jobs"), "jobs")["jobs"].([]proto.ActiveJob)
		if len(items) != 3 {
			t.Fatal(items)
		}
		f.reject(zoneInput{Op: "assistant", ID: q.ID, Assistant: &assistantInput{UseResult: true}})
		wait := pcObservation(sent, "wait", ids[i])
		out := f.send(wait, "completed")
		names[i] = out["name"].(string)
		if out["remaining"] != i || out["source"] != jobs[i]["source"] || out["job"] != ids[i] ||
			names[i] != "image-"+ids[i]+".png" || (f.z.turns[q.ID].output == nil) != (i != 0) {
			t.Fatal(out)
		}
		f.reject(wait)
	}
	f.restart()
	if len(f.z.slots) != 0 {
		t.Fatal("station recreated on replay")
	}
	finishGet(f, q.ID)
	for i, name := range names {
		action := "notice"
		if i == 0 {
			action = "outbox"
		}
		out := f.send(zoneInput{Op: "dispatch-peek"}, action)
		img := out["attachment"].(*labFile)
		decoded, e := png.Decode(bytes.NewReader(img.Data))
		want := image.Rect(0, 0, 5, 16)
		if i == 1 {
			want = image.Rect(0, 0, 16, 12)
		}
		if e != nil || img.Name != name || decoded.Bounds() != want {
			t.Fatal(i, img.Name, e)
		}
		f.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestZoneImageBatchPartial(t *testing.T) {
	f, sent := imageBatchTurn(t)
	q := pcObservation(sent, "run", "图片批量", "裁剪", "2", "1", "20", "11", secondPNG, firstPNG)
	out := f.send(q, "failed")
	jobs := out["jobs"].([]row)
	if out["exit_code"] != 1 || jobs[0]["state"] != "failed" || jobs[0]["name"] != nil || jobs[1]["state"] != "done" {
		t.Fatal(out)
	}
	f.restart()
	finishGet(f, q.ID)
	result := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	file := result["attachment"].(*labFile)
	im, e := png.Decode(bytes.NewReader(file.Data))
	if e != nil || im.Bounds() != image.Rect(0, 0, 20, 11) || file.Name != jobs[1]["name"] ||
		color.NRGBAModel.Convert(im.At(0, 0)) != (color.NRGBA{0, 5, 3, 255}) {
		t.Fatal(file.Name, e)
	}
	f.send(zoneInput{Op: "ack", ID: result["id"].(string)}, "ack")
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestZoneImageBatchStaged(t *testing.T) {
	f, sent := imageBatchTurn(t)
	f.send(pcObservation(sent, "put", firstPNG, "素材/子目录/c.png"), "pc-put")
	f.send(pcObservation(sent, "put", secondPNG, "素材/a.png"), "pc-put")
	before := len(f.z.history.Events)
	for _, p := range []string{"素材/b.png", "素材/不存在/a.png", "素材/c.png"} {
		f.reject(pcObservation(sent, "run", "图片批量", "转格式", "png", "素材/a.png", p))
	}
	if len(f.z.history.Events) != before || len(f.send(pcObservation(sent, "jobs"), "jobs")["jobs"].([]proto.ActiveJob)) != 0 {
		t.Fatal("launched an unbound image")
	}
	got := f.send(pcObservation(sent, "run", "图片批量", "转格式", "png", "素材/a.png", "素材/子目录/c.png", firstPNG), "completed")
	jobs := got["jobs"].([]row)
	for i, v := range jobs {
		trace := v["requests"].([]string)
		if slices.Contains(trace, "put") != (i == 2) || v["state"] != "done" {
			t.Fatal(v)
		}
	}
	if jobs[0]["sha256"] == jobs[2]["sha256"] || jobs[1]["sha256"] != jobs[2]["sha256"] {
		t.Fatal("wrong image binding", jobs)
	}
	f.restart()
	f.reject(pcObservation(sent, "wait", jobs[1]["job"].(string)))
}

func TestZoneImageBatchSchedule(t *testing.T) {
	for _, tc := range []struct {
		bg      bool
		problem error
		want    string
	}{
		{false, nil, "r0 r1 r2 w0 w1 w2"},
		{true, nil, "r0 r1 r2"},
		{false, gate.ErrLocalBusy, "r0 r1 w0 r1 r2 w1 w2"},
		{true, gate.ErrLocalBusy, "r0 r1"},
		{false, errors.New("badimage invalid"), "r0 r1 r2 w0 w2"},
		{true, errors.New("notfound absent"), "r0 r1 r2"},
		{false, errors.New("badpath missing"), "r0 r1 r2 w0 w2"},
		{false, gate.ErrLocalStreamsBroken, "r0 r1 w0"},
	} {
		var steps []string
		failure := tc.problem
		out := drivePCImages(t.Context(), "图片转格式", 3, tc.bg, func(i int) (labTask, error) {
			steps = append(steps, fmt.Sprint("r", i))
			if i == 1 && failure != nil {
				e := failure
				failure = nil
				return labTask{}, e
			}
			return labTask{ID: fmt.Sprint(i), State: "queued"}, nil
		}, func(j labTask) labTask { steps = append(steps, "w"+j.ID); j.State = "done"; return j })
		if strings.Join(steps, " ") != tc.want || len(out.Members) != 3 {
			t.Fatal(tc.want, steps)
		}
	}
}
func TestZoneImageBatchReplay(t *testing.T) {
	f, sent := imageBatchTurn(t)
	q := pcObservation(sent, "run", "图片批量", "转格式", "jpg", firstPNG, secondPNG)
	f.send(q, "completed")
	last := f.z.history.Events[len(f.z.history.Events)-1]
	if !last.validOutcome() {
		t.Fatal("unreadable batch")
	}
	for _, key := range []string{"job", "name", "kind", "initial", "trace", "mode", "length", "extra", "duplicate", "version"} {
		rec := last
		o := *last.Outcome
		rec.Outcome = &o
		o.Members = slices.Clone(o.Members)
		o.ImageStates = slices.Clone(o.ImageStates)
		second := &o.Members[1]
		file := *second.File
		second.File = &file
		switch key {
		case "job":
			second.ID = "another"
		case "name":
			file.Name = "../" + file.Name
		case "kind":
			second.Task = "ZIP打包"
		case "initial":
			o.ImageStates[0] = "invalid"
		case "trace":
			second.Trace = []string{"get"}
		case "mode":
			rec.Request.Mode = "background"
		case "length":
			o.Members = o.Members[:1]
		case "extra":
			o.Job = o.Members[0]
		case "duplicate":
			*second = o.Members[0]
		case "version":
			rec.Revision = 12
		}
		if rec.validOutcome() {
			t.Fatal(key)
		}
	}
	f.restart()
}

func TestZoneImageBatchCancelAndLoss(t *testing.T) {
	f, sent := imageBatchTurn(t)
	q := pcObservation(sent, "run", "图片批量", "转格式", "jpg", firstPNG, secondPNG, "--bg")
	jobs := f.send(q, "submitted")["jobs"].([]row)
	a, b := jobs[0]["job"].(string), jobs[1]["job"].(string)
	if r := f.send(pcObservation(sent, "cancel", b), "cancel"); r["remaining"] != 2 {
		t.Fatal(r)
	}
	ok := f.send(pcObservation(sent, "wait", a), "completed")
	f.restart()
	if len(f.z.slots) != 0 || f.z.findStationJob(b) != nil || f.z.turns[q.ID].output == nil {
		t.Fatal("missing preserved image or lost job resubmitted")
	}
	f.reject(pcObservation(sent, "wait", b))
	f.inFlush(3)
	f.restart()
	reply := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	file := reply["attachment"].(*labFile)
	if file.Name != ok["name"] || digestFile(file.Data) != ok["sha256"] || !strings.Contains(strings.Join(reply["parts"].([]string), ""), "结果未知") {
		t.Fatal("wrong retained image or lost-job notice")
	}
	f.send(zoneInput{Op: "ack", ID: reply["id"].(string)}, "ack")
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestZoneImageBatchBlocks(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":true}`, "")
	canvas := image.NewNRGBA(image.Rect(0, 0, 384, 320))
	// An opaque, deterministic noise field forces both transfer directions
	// over the inline limit while staying below the durable history budget.
	var seed uint32 = 279
	for i := 0; i < len(canvas.Pix); i += 4 {
		seed = seed*1664525 + 1013904223
		canvas.Pix[i], canvas.Pix[i+1], canvas.Pix[i+2], canvas.Pix[i+3] = byte(seed>>24), byte(seed>>16), byte(seed>>8), 255
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, canvas); err != nil || raw.Len() <= 256<<10 {
		t.Fatal(raw.Len(), err)
	}
	sent := assistantFolderTurn(f, "codex", "a.png", raw.String())
	q := pcObservation(sent, "run", "图片批量", "转格式", "png", firstPNG, firstPNG)
	got := f.send(q, "completed")
	for _, item := range got["jobs"].([]row) {
		trace := item["requests"].([]string)
		if !slices.Contains(trace, "xfer.pc") || !slices.Contains(trace, "run") || trace[len(trace)-1] != "sum" || item["size"].(int) <= 256<<10 {
			t.Fatal(item)
		}
	}
	f.restart()
	finishGet(f, q.ID)
	for i := 0; i < 2; i++ {
		action := "notice"
		if i == 0 {
			action = "outbox"
		}
		r := f.send(zoneInput{Op: "dispatch-peek"}, action)
		file := r["attachment"].(*labFile)
		if !bytes.Equal(file.Data, raw.Bytes()) {
			t.Fatal("changed PNG", file.Name)
		}
		f.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
	}
}
