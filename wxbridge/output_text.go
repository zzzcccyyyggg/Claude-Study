package wxbridge

import (
	"fmt"
	"strings"
	"time"
)

// OutputOffer formats a previously checked attachment. The file guard
// accepts JPEG spelling variants but the bridge reports the canonical type.
func OutputOffer(d FileDecision) string {
	if d.Status != "offered" || !VisibleOutputName(d.Name) || d.Size < 0 {
		return ""
	}
	ext := strings.ToLower(d.Name[strings.LastIndexByte(d.Name, '.')+1:])
	if ext == "jpeg" || ext == "jpe" {
		ext = "jpg"
	}
	warning := ""
	if d.Reason == "confirmation" {
		warning = "里面的内容看不到，"
	}
	return fmt.Sprintf("工作区里生成了文件「%s」（%s，%s）。%s要的话发 /取 %s", d.Name, ext, journalSizeText(d.Size), warning, d.Name)
}

// Only application-defined error codes reach a chat, never an underlying
// I/O error, raw protocol reply, or a local path.
func outputWhy(code string) string {
	switch code {
	case "not-configured":
		return "文件通道没打开（管理页面里这个通讯区的「文件通道」开关）"
	case "unreachable":
		return "文件通道暂时不通"
	case "timeout":
		return "文件通道超时"
	case "not-found":
		return "工作区 out/ 里已经没有这个文件了"
	case "too-big":
		return "文件太大"
	case "busy":
		return "工作区那边正忙"
	case "full":
		return "工作区那边的空间满了"
	case "bad-request", "bad-name", "bad-size", "bad-hash", "exists-different", "unavailable", "bad-reply", "list", "fetch":
		return "文件通道出错（" + code + "）"
	}
	return "文件通道出错"
}

func OutputFailure(name, code string, auto bool) string {
	if !VisibleOutputName(name) {
		if code == "not-configured" {
			return "没法取文件：" + outputWhy(code)
		}
		return "没法看工作区 out/ 里有什么：" + outputWhy(code) + "，稍后再试"
	}
	if code == "stage" {
		return "文件「" + name + "」取下来了，但通讯区存不下（磁盘满了？），没有发"
	}
	if auto {
		return "工作区里生成了文件「" + name + "」，但没取下来（" + outputWhy(code) + "）。稍后发 /取 " + name + " 再试"
	}
	return "没取到「" + name + "」：" + outputWhy(code) + "，稍后再发一次 /取 " + name
}

func MentionListFailure(code string) string {
	if code == "not-configured" {
		return "答复里提到了 out/ 里的文件，但" + outputWhy(code) + "，发不回来"
	}
	return "答复里提到了 out/ 里的文件，但" + outputWhy(code) + "，没能发回来。稍后发 /取 文件名 再试"
}

func OutputHeld(d FileDecision) string {
	// The offline store keeps a redacted marker, not the held contents.
	if !VisibleOutputName(d.Name) {
		return "文件名未通过检查。"
	}
	reason := "没有发"
	switch d.Reason {
	case "secret":
		reason = "内容里像是有密钥或口令，不发"
	case "type":
		reason = "这种类型不发（只发 png、jpg、gif、webp 图片和 txt、md、json、csv、log、pdf、docx、xlsx、pptx、zip）"
	case "too-big":
		reason = "太大了（图片最多 10 MB，文件最多 20 MB）"
	case "name-ext-mismatch":
		reason = "扩展名和内容对不上，不发"
	case "empty":
		reason = "是空文件，不发"
	}
	return "工作区 out/ 里的文件「" + d.Name + "」" + reason
}

// OutputMiss only considers entries that are already visible to this peer.
// Resolve all matches before selecting the ten most recent ones.
func OutputMiss(now time.Time, want string, available []OfferInfo) string {
	if !outputSelector(want) || heldName(want) {
		return "没有找到可领取的文件。"
	}
	var names []string
	for _, a := range available {
		names = append(names, a.Name)
	}
	_, many := MatchOutput(want, names)
	if len(many) > 0 {
		set := map[string]bool{}
		for _, n := range many {
			set[n] = true
		}
		var matched []OfferInfo
		for _, a := range available {
			if set[a.Name] {
				matched = append(matched, a)
			}
		}
		return "「" + want + "」对上了好几个，写完整一点：\n" + RecentOutputLines(now, matched)
	}
	if recent := RecentOutputLines(now, available); recent != "" {
		return "工作区 out/ 里没有「" + want + "」。现在有的：\n" + recent
	}
	return "工作区 out/ 里没有「" + want + "」，现在那里是空的"
}
