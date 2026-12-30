package station

import "testing"

func TestImageFormatsTaskArguments(t *testing.T) {
	for _, ext := range []string{"png", "JpG", "jPeG", "WeBp", "BMP"} {
		src := "素材/截图 1." + ext
		for _, q := range []TaskRequest{
			{"图片改尺寸", []string{src, "16"}},
			{"图片改尺寸", []string{src, "8192"}},
			{"图片裁剪", []string{src, "0", "2", "1", "16777216"}},
			{"图片转格式", []string{src, "JPG"}},
			{"图片转格式", []string{src, "jpeg"}},
			{"图片转格式", []string{src, "PnG"}},
		} {
			if err := q.Validate(); err != nil {
				t.Errorf("rejected %+v: %v", q, err)
			}
		}
	}
	for _, src := range []string{"素材/图.bmp", "素材/图.webp"} {
		for _, q := range []TaskRequest{
			{"图片转格式", []string{src, "bmp"}},
			{"图片转格式", []string{src, "WEBP"}},
			{"图片转格式", []string{src, ".jpg"}},
			{"图片转格式", []string{src, "png", "jpg"}},
			{"图片改尺寸", []string{src, "15"}},
			{"图片改尺寸", []string{src, "8193"}},
			{"图片改尺寸", []string{src, "016"}},
			{"图片裁剪", []string{src, "0", "0", "0", "4"}},
			{"图片裁剪", []string{src, "16777217", "0", "1", "1"}},
			{"图片裁剪", []string{src, "-1", "0", "1", "1"}},
			{"图片批量", []string{"转格式", "jpg", src, src}},
			{"图片放大", []string{src}},
			{"OCR文字识别", []string{src}},
		} {
			if q.Validate() == nil {
				t.Errorf("accepted %+v", q)
			}
		}
	}
	for _, src := range []string{"a.bmp", "素材/../a.webp", "素材/图", "素材/图.gif", "素材/图.bmp.exe", "素材/图.webp/", "素材/图.webp.png.exe"} {
		q := TaskRequest{Task: "图片转格式", Args: []string{src, "jpg"}}
		if q.Validate() == nil {
			t.Errorf("accepted source %q", src)
		}
	}
}
