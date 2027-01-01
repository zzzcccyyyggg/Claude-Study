package station

import "testing"

func TestFixedOutputFormats(t *testing.T) {
	formats := FixedOutputFormats()
	if len(formats) != 25 {
		t.Fatal(len(formats))
	}
	suffixes := 0
	for task, format := range formats {
		if format.Label == "" || format.Prefix == "" || format.Extension == "" || format.Extension == format.Alternative ||
			format != FixedOutputFormat(task) {
			t.Fatal("incomplete catalog", task)
		}
		for _, ext := range []string{format.Extension, format.Alternative} {
			if ext == "" {
				continue
			}
			suffixes++
			path := "成果/" + format.Prefix + "-demo-42." + ext
			if !format.Matches("demo-42", path) || format.Matches("42", path) ||
				format.Matches("demo-42", "目录/"+path) || format.Matches("demo-42", path+".other") ||
				format.Matches("demo-42", path+"/") || format.Matches("", path) {
				t.Fatal(task, path)
			}
		}
	}
	if suffixes != 29 {
		t.Fatal(suffixes)
	}
	delete(formats, "ZIP打包")
	if !FixedOutputFormat("ZIP打包").Matches("abc", "成果/packed-abc.zip") {
		t.Fatal("modified shared catalog")
	}
	for _, name := range []string{"", "未知", "自检", "视频抽帧", "ZIP解包", "文件校验"} {
		if f := FixedOutputFormat(name); f != (OutputFormat{}) || f.Matches("id", "成果/-id.") {
			t.Fatal("not an output field", name)
		}
	}
}
