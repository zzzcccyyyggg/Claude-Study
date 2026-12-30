package main

import (
	"fmt"
	"path"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

// The guard and batch fixtures contain only small text files and ZIPs.
func expectedOffer(name string, n int) string {
	ext := strings.TrimPrefix(path.Ext(name), ".")
	note := ""
	if ext == "zip" {
		note = "里面的内容看不到，"
	}
	return fmt.Sprintf("工作区里生成了文件「%s」（%s，%d B）。%s要的话发 /取 %s", name, ext, n, note, name)
}

func TestOutputReceiptVersion(t *testing.T) {
	f := deferredFlow(t)
	d := deferredZIP(f, "claude", "原件.txt", "供领取")
	const name = "交付.zip"
	data := d.download(f, name)
	f.send(assistCommand(d.id, "整理完成。"), "assistant")
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	peek := zoneInput{Op: "dispatch-peek"}
	saved := f.send(peek, "outbox")
	prompt := expectedOffer(name, len(data))
	if parts := saved["parts"].([]string); len(parts) != 2 || parts[1] != prompt {
		t.Fatal(parts)
	}
	f.restart()
	if resumed := f.send(peek, "outbox"); resumed["id"] != saved["id"] || resumed["parts"].([]string)[1] != prompt {
		t.Fatal(resumed)
	}
	dec := saved["file"].(wxbridge.FileDecision)
	if offerText(dec, true) != "如需领取文件，请回复 /取 "+name || offerText(dec, false) != prompt {
		t.Fatal(dec)
	}
}
