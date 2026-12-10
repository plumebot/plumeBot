package onebot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"plumebot/internal/domain/entity"
)

func TestOneBotQRConnectLifecycle(t *testing.T) {
	const token = "napcat-webui-secret"
	sum := sha256.Sum256([]byte(token + ".napcat"))
	expectedHash := hex.EncodeToString(sum[:])
	var pollStep atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			var req struct {
				Hash string `json:"hash"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Hash != expectedHash {
				t.Fatalf("WebUI 登录哈希不匹配: got=%q want=%q", req.Hash, expectedHash)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"Credential": "bearer-cred-123"},
			})
		case "/api/QQLogin/GetQQLoginQrcode":
			if r.Header.Get("Authorization") != "Bearer bearer-cred-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"qrcode": "https://xui.ptlogin2.qq.com/sslui/qr?t=998"},
			})
		case "/api/QQLogin/CheckLoginStatus":
			if pollStep.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{"isLogin": false},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"isLogin": true, "uin": "2847192034", "nick": "小羽测试号"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	provider := NewQRConnectProvider(QRConnectOptions{HTTPClient: srv.Client()})

	if _, err := provider.Start(context.Background(), entity.QRConnectTarget{WebUIURL: "ws://bad-scheme"}); err == nil {
		t.Fatal("非法 WebUI URL 应报错")
	}

	startRes, err := provider.Start(context.Background(), entity.QRConnectTarget{
		ConfigName: "napcat-main",
		WebUIURL:   srv.URL,
		WebUIToken: token,
	})
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if !strings.HasPrefix(startRes.QRImage, "data:image/png;base64,") {
		t.Fatalf("应生成本地 PNG DataURL: %q", startRes.QRImage[:min(32, len(startRes.QRImage))])
	}

	p1, err := provider.Poll(context.Background(), startRes.Handle)
	if err != nil || p1.Status != entity.QRStatusPending {
		t.Fatalf("第 1 次轮询应为 pending, 实际: %+v err=%v", p1, err)
	}

	p2, err := provider.Poll(context.Background(), startRes.Handle)
	if err != nil || p2.Status != entity.QRStatusSucceeded {
		t.Fatalf("第 2 次轮询应成功, 实际: %+v err=%v", p2, err)
	}
	if p2.SelfID != "2847192034" || !strings.Contains(p2.AccountHint, "2847192034") {
		t.Fatalf("应返回回填 QQ 号与昵称, 实际: %+v", p2)
	}
}
