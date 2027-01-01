package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
)

const archiveDigestA = "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"

func archiveReceipt(task, state, extra string) string {
	if extra != "" {
		extra = "," + extra
	}
	return fmt.Sprintf(`{"id":"job-1","task":%q,"state":%q%s}`, task, state, extra)
}

// Exercise the command parser and on-wire request order with no native
// task, package, station inventory or operating system connection.
func runArchiveReplies(t *testing.T, args []string, bodies ...string) (string, error) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PC_STATION", "")
	t.Setenv("PC_SOCKET", "")
	t.Setenv("COMPUTE_GATE_SOCKET", "")
	f := pcFixture{t: t}
	for _, body := range bodies {
		f.replies = append(f.replies, proto.Msg{T: "reply", Body: json.RawMessage(body)})
	}
	out, err := capturePCStdout(t, func() error {
		return runWithInventory(args, f.dial, f.dial, func(string) *stationCatalog { return nil })
	})
	calls := f.verify()
	if len(f.paths) != 1 {
		t.Fatalf("unexpected connections %v", f.paths)
	}
	argv := args
	if argv[0] == "--json" {
		argv = argv[1:]
	}
	for i, call := range calls {
		op := "wait"
		if i == 0 {
			op = argv[0]
		}
		if call["t"] != op {
			t.Fatalf("call %d = %v, expected %s", i, call, op)
		}
		raw := call["body"].(json.RawMessage)
		if op == "run" {
			var q station.TaskRequest
			input := slices.DeleteFunc(slices.Clone(argv[1:]), func(s string) bool { return s == "--bg" })
			if json.Unmarshal(raw, &q) != nil || q.Task != input[0] || !slices.Equal(q.Args, input[1:]) {
				t.Fatalf("unexpected run request %s", raw)
			}
		} else if string(raw) != `{"id":"job-1"}` {
			t.Fatalf("unexpected %s request %s", op, raw)
		}
	}
	return out, err
}

func TestPCArchiveResults(t *testing.T) {
	for _, tc := range []struct {
		name, task, file, detail, summary string
	}{
		{"digest", "文件校验", "素材/a.txt", `"checksum":{"sha256":"` + archiveDigestA + `","bytes":0}`, "SHA-256：" + archiveDigestA + "\n大小：0 字节"},
		{"digest-limit", "文件校验", "素材/a.txt", `"checksum":{"sha256":"` + archiveDigestA + `","bytes":4294967296}`, "SHA-256：" + archiveDigestA + "\n大小：4294967296 字节"},
		{"pack", "ZIP打包", "素材/a.txt", `"output":{"path":"成果/packed-job-1.zip","bytes":1536}`, "ZIP：成果/packed-job-1.zip\n大小：1.5 KB"},
		{"pack-limit", "ZIP打包", "素材/a.txt", `"output":{"path":"成果/packed-job-1.zip","bytes":4294967295}`, "ZIP：成果/packed-job-1.zip\n大小：4.0 GB"},
		{"unpack-empty", "ZIP解包", "素材/a.zip", `"unpacked":{"path":"成果/unpacked-job-1","files":0,"bytes":0}`, "目录：成果/unpacked-job-1\n文件：0 个，0 B"},
		{"unpack-limit", "ZIP解包", "素材/a.zip", `"unpacked":{"path":"成果/unpacked-job-1","files":2048,"bytes":1073741824}`, "目录：成果/unpacked-job-1\n文件：2048 个，1.0 GB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			final := archiveReceipt(tc.task, "done", tc.detail)
			line := "job-1  " + tc.task + "  已完成\n" + tc.summary + "\n"
			request := []string{"run", tc.task, tc.file}
			if tc.task == "文件校验" {
				request = append(request, strings.ToUpper(archiveDigestA))
			}
			for _, mode := range []string{"run", "poll", "bg", "wait", "cancel", "json"} {
				t.Run(mode, func(t *testing.T) {
					args := slices.Clone(request)
					replies := []string{final}
					want := line
					switch mode {
					case "poll", "json":
						replies = []string{archiveReceipt(tc.task, "queued", ""), final}
						want = "job-1  " + tc.task + "  排队中\n" + line
						if mode == "json" {
							args = append([]string{"--json"}, args...)
						}
					case "bg":
						args = append(args, "--bg")
					case "wait", "cancel":
						args = []string{mode, "job-1"}
					}
					out, err := runArchiveReplies(t, args, replies...)
					if err != nil {
						t.Fatal(err)
					}
					if mode == "json" {
						var got, expected map[string]any
						if json.Unmarshal([]byte(out), &got) != nil || json.Unmarshal([]byte(final), &expected) != nil || !reflect.DeepEqual(got, expected) || strings.Count(out, "\n") != 1 {
							t.Fatalf("unexpected JSON result %q", out)
						}
					} else if out != want {
						t.Fatalf("result %q, want %q", out, want)
					}
				})
			}
		})
	}
}

func TestPCArchiveExpectedDigest(t *testing.T) {
	request := []string{"run", "文件校验", "素材/a.txt", strings.Repeat("B", 64)}
	final := archiveReceipt("文件校验", "done", `"checksum":{"sha256":"`+archiveDigestA+`","bytes":1}`)
	for _, mode := range []string{"run", "poll", "bg", "json"} {
		t.Run(mode, func(t *testing.T) {
			args := slices.Clone(request)
			replies := []string{final}
			want := ""
			switch mode {
			case "poll":
				replies = []string{archiveReceipt("文件校验", "running", ""), final}
				want = "job-1  文件校验  运行中\n"
			case "bg":
				args = append(args, "--bg")
			case "json":
				args = append([]string{"--json"}, args...)
			}
			out, err := runArchiveReplies(t, args, replies...)
			if pcExitCode(err) != 1 || err.Error() != "算力站返回的 SHA-256 与指定值不一致："+archiveDigestA || out != want {
				t.Fatalf("out=%q, err=%v", out, err)
			}
		})
	}
}

func TestPCArchiveRejectsInvalidResult(t *testing.T) {
	const (
		badDigest = "算力站返回的 SHA-256 或文件大小不正确"
		badPack   = "算力站返回的文件路径或大小不正确"
		noPack    = "算力站没有返回结果文件"
		badUnpack = "算力站返回的解包目录或文件数、大小不正确"
		ambiguous = "算力站回复格式无效"
		hash      = `"checksum":{"sha256":"` + archiveDigestA + `"`
		packed    = `"output":{"path":"成果/packed-job-1.zip"`
		unpacked  = `"unpacked":{"path":"成果/unpacked-job-1"`
	)
	for _, tc := range []struct{ name, task, detail, want string }{
		{"missing-checksum", "文件校验", "", badDigest},
		{"empty-checksum", "文件校验", `"checksum":null`, badDigest},
		{"uppercase", "文件校验", `"checksum":{"sha256":"` + strings.ToUpper(archiveDigestA) + `","bytes":1}`, badDigest},
		{"short-hash", "文件校验", `"checksum":{"sha256":"abc","bytes":0}`, badDigest},
		{"missing-length", "文件校验", hash + `}`, badDigest},
		{"null-length", "文件校验", hash + `,"bytes":null}`, badDigest},
		{"boolean-length", "文件校验", hash + `,"bytes":false}`, badDigest},
		{"decimal-length", "文件校验", hash + `,"bytes":1.0}`, badDigest},
		{"negative-length", "文件校验", hash + `,"bytes":-1}`, badDigest},
		{"digest-over-limit", "文件校验", hash + `,"bytes":4294967297}`, badDigest},
		{"repeated-length", "文件校验", hash + `,"bytes":9,"bytes":0}`, badDigest},
		{"case-alias", "文件校验", hash + `,"Bytes":0}`, badDigest},
		{"other-result", "文件校验", hash + `,"bytes":2},` + packed + `,"bytes":2}`, ambiguous},
		{"missing-output", "ZIP打包", "", noPack},
		{"null-output", "ZIP打包", `"output":null`, noPack},
		{"array-output", "ZIP打包", `"output":[]`, noPack},
		{"empty-object", "ZIP打包", `"output":{}`, badPack},
		{"wrong-job", "ZIP打包", `"output":{"path":"成果/packed-other.zip","bytes":1}`, badPack},
		{"wrong-directory", "ZIP打包", `"output":{"path":"素材/packed-job-1.zip","bytes":1}`, badPack},
		{"wrong-extension", "ZIP打包", `"output":{"path":"成果/packed-job-1.ZIP","bytes":1}`, badPack},
		{"zero-output", "ZIP打包", packed + `,"bytes":0}`, badPack},
		{"pack-limit", "ZIP打包", packed + `,"bytes":4294967296}`, badPack},
		{"output-string-length", "ZIP打包", packed + `,"bytes":"1"}`, badPack},
		{"duplicate-output", "ZIP打包", packed + `,"bytes":2},` + packed + `,"bytes":1}`, ambiguous},
		{"missing-unpacked", "ZIP解包", "", badUnpack},
		{"wrong-unpack-path", "ZIP解包", `"unpacked":{"path":"成果/unpacked-job-1/","bytes":1,"files":1}`, badUnpack},
		{"missing-count", "ZIP解包", unpacked + `,"bytes":1}`, badUnpack},
		{"null-count", "ZIP解包", unpacked + `,"files":null,"bytes":1}`, badUnpack},
		{"decimal-count", "ZIP解包", unpacked + `,"files":1.0,"bytes":1}`, badUnpack},
		{"negative-count", "ZIP解包", unpacked + `,"files":-1,"bytes":0}`, badUnpack},
		{"too-many-files", "ZIP解包", unpacked + `,"files":2049,"bytes":1}`, badUnpack},
		{"missing-total", "ZIP解包", unpacked + `,"files":0}`, badUnpack},
		{"null-total", "ZIP解包", unpacked + `,"files":0,"bytes":null}`, badUnpack},
		{"negative-total", "ZIP解包", unpacked + `,"files":0,"bytes":-1}`, badUnpack},
		{"too-large", "ZIP解包", unpacked + `,"files":1,"bytes":1073741825}`, badUnpack},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := archiveReceipt(tc.task, "done", tc.detail)
			for _, args := range [][]string{{"wait", "job-1"}, {"--json", "run", tc.task, "素材/input.zip", "--bg"}} {
				out, err := runArchiveReplies(t, args, body)
				if pcExitCode(err) != 1 || err.Error() != tc.want || out != "" {
					t.Fatalf("%v: invalid receipt printed %q, err=%v, want %s", args, out, err, tc.want)
				}
			}
		})
	}
}

func TestPCArchiveOtherStates(t *testing.T) {
	for _, tc := range []struct {
		name, state, display string
		background           bool
		code                 int
	}{
		{"queued-bg", "queued", "排队中", true, 0},
		{"running-bg", "running", "运行中", true, 0},
		{"failed-bg", "failed", "失败", true, 0},
		{"cancelled-bg", "cancelled", "已取消", true, 0},
		{"failed", "failed", "失败", false, 1},
		{"cancelled", "cancelled", "已取消", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"run", "文件校验", "素材/a.txt", archiveDigestA}
			if tc.background {
				args = append(args, "--bg")
			}
			out, err := runArchiveReplies(t, args, archiveReceipt("文件校验", tc.state, `"message":"提示"`))
			if pcExitCode(err) != tc.code || out != "job-1  文件校验  "+tc.display+"  提示\n" {
				t.Fatal(out, err)
			}
		})
	}
}

func TestPCArchiveReceiptOrder(t *testing.T) {
	const ready = `"output":{"path":"成果/packed-job-1.zip","bytes":9}`
	for _, tc := range []struct{ name, body, want string }{
		{"not-an-object", `[]`, "本地算力站回复不对，稍后再试"},
		{"null-job", `null`, "本地算力站回复不对，稍后再试"},
		{"other-bad-type", `{"task":"自检","id":1,"state":"done"}`, "算力站返回的任务编号或状态不对"},
		{"task-shadow", archiveReceipt("ZIP打包", "done", `"Task":"自检"`), "算力站回复格式无效"},
		{"state-shadow", archiveReceipt("ZIP打包", "done", `"State":"failed"`), "算力站回复格式无效"},
		{"id-shadow", `{"task":"自检","id":"other","ID":"job-1","state":"done"}`, "算力站回复格式无效"},
		{"duplicate-shadow", archiveReceipt("ZIP打包", "done", `"task":"自检"`), "算力站回复格式无效"},
		{"image-array", archiveReceipt("图片转格式", "done", `"output":[]`), "算力站没有返回结果文件"},
		{"image-empty", archiveReceipt("图片转格式", "done", `"output":{}`), "算力站返回的文件路径或大小不正确"},
		{"other-bad-step", `{"task":"自检","id":"job-1","state":"running","step":3}`, "算力站回复格式无效"},
		{"different-id", `{"task":"ZIP打包","id":"other","state":"done"}`, "算力站返回的任务编号或状态不对"},
		{"bad-state", archiveReceipt("ZIP打包", "complete", ready), "算力站返回的任务编号或状态不对"},
		{"duplicate-id", archiveReceipt("ZIP打包", "done", `"id":"job-1",`+ready), "算力站回复格式无效"},
		{"duplicate-task", archiveReceipt("ZIP打包", "done", `"task":"ZIP打包",`+ready), "算力站回复格式无效"},
		{"unexpected-key", archiveReceipt("ZIP打包", "done", `"unknown":42,`+ready), "算力站回复格式无效"},
		{"vm-scoped", `{"task":"ZIP打包","id":"vm-job-1","state":"done"}`, "算力站返回的任务编号或状态不对"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runArchiveReplies(t, []string{"wait", "job-1"}, tc.body)
			if pcExitCode(err) != 1 || err.Error() != tc.want || out != "" {
				t.Fatalf("invalid frame printed %q, err=%v, want %s", out, err, tc.want)
			}
		})
	}
}

func TestPCArchiveBadFinalPoll(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"different-task", archiveReceipt("文件校验", "done", ""), "算力站返回的任务名称不对"},
		{"missing-result", archiveReceipt("ZIP打包", "done", ""), "算力站没有返回结果文件"},
		{"wrong-result", archiveReceipt("ZIP打包", "done", `"output":{"path":"成果/packed-job-2.zip","bytes":1}`), "算力站返回的文件路径或大小不正确"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runArchiveReplies(t, []string{"--json", "run", "ZIP打包", "素材/input.txt"}, archiveReceipt("ZIP打包", "running", ""), tc.body)
			if pcExitCode(err) != 1 || err.Error() != tc.want || out != "" {
				t.Fatalf("invalid final reply printed %q, err=%v, want %s", out, err, tc.want)
			}
		})
	}
}
