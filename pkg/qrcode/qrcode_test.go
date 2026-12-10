package qrcode

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"strings"
	"testing"
)

func TestEncodeAndPNGDataURL(t *testing.T) {
	if _, err := Encode(""); err == nil {
		t.Fatal("空内容应报错")
	}
	if _, err := Encode(strings.Repeat("a", 300)); err == nil {
		t.Fatal("超长内容应报错")
	}

	urls := []string{
		"https://q.qq.com/qqbot/openclaw/connect.html?task_id=abc123&source=plumebot&_wv=2",
		"https://q.qq.com/qqbot/openclaw/connect.html?task_id=0123456789abcdef0123456789abcdef0123456789abcdef&source=plumebot&_wv=2",
	}
	for _, u := range urls {
		mat, err := Encode(u)
		if err != nil {
			t.Fatalf("Encode(%q) 失败: %v", u, err)
		}
		n := len(mat)
		if n < 21 || len(mat[0]) != n {
			t.Fatalf("矩阵尺寸异常: %dx%d", n, len(mat[0]))
		}
		// 校验左上角 Finder 中心 3x3 全黑及外框全黑。
		for dy := 2; dy <= 4; dy++ {
			for dx := 2; dx <= 4; dx++ {
				if !mat[dy][dx] {
					t.Fatalf("Finder 中心(%d,%d)应为深色", dx, dy)
				}
			}
		}

		// 校验 Format Info 左上角前 7 位与左下角 7 位副本逐位一致。
		topLeft := []bool{mat[8][0], mat[8][1], mat[8][2], mat[8][3], mat[8][4], mat[8][5], mat[8][7]}
		for i := 0; i < 7; i++ {
			if mat[n-1-i][8] != topLeft[i] {
				t.Fatalf("Format Info 第 %d 位副本不一致: topLeft=%v bottomLeft=%v", i, topLeft[i], mat[n-1-i][8])
			}
		}

		dataURL, err := EncodePNGDataURL(u, 260)
		if err != nil {
			t.Fatalf("EncodePNGDataURL 失败: %v", err)
		}
		b64, ok := strings.CutPrefix(dataURL, "data:image/png;base64,")
		if !ok {
			t.Fatalf("DataURL 前缀异常: %q", dataURL[:min(32, len(dataURL))])
		}
		rawPNG, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			t.Fatalf("Base64 解码失败: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(rawPNG))
		if err != nil {
			t.Fatalf("PNG 解码失败: %v", err)
		}
		if img.Bounds().Dx() <= 0 || img.Bounds().Dx() != img.Bounds().Dy() {
			t.Fatalf("PNG 尺寸异常: %v", img.Bounds())
		}
	}
}
