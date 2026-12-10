package qqbot

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"plumebot/internal/domain/entity"
)

func TestQQBotQRConnectLifecycle(t *testing.T) {
	var capturedKey []byte
	var pollStep atomic.Int32
	const expectedSecret = "super-qqbot-secret-xyz"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/lite/create_bind_task":
			var req createBindTaskReq
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("解码 create_bind_task 请求失败: %v", err)
			}
			k, err := base64.StdEncoding.DecodeString(req.Key)
			if err != nil || len(k) != 32 {
				t.Fatalf("客户端提交的 key 非法: len=%d err=%v", len(k), err)
			}
			capturedKey = k
			_ = json.NewEncoder(w).Encode(map[string]any{
				"retcode": 0,
				"data":    map[string]any{"task_id": "task-9988"},
			})
		case "/lite/poll_bind_result":
			step := pollStep.Add(1)
			if step == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"retcode": 0,
					"data":    map[string]any{"status": bindStatusNone},
				})
				return
			}
			if step == 2 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"retcode": 0,
					"data":    map[string]any{"status": bindStatusPending},
				})
				return
			}
			if step == 3 {
				block, _ := aes.NewCipher(capturedKey)
				gcm, _ := cipher.NewGCM(block)
				iv := make([]byte, 12)
				_, _ = rand.Read(iv)
				cipherAndTag := gcm.Seal(nil, iv, []byte(expectedSecret), nil)
				payload := append(iv, cipherAndTag...)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"retcode": 0,
					"data": map[string]any{
						"status":             bindStatusCompleted,
						"bot_appid":          102030405, // 同时验证数字型 bot_appid
						"bot_encrypt_secret": base64.StdEncoding.EncodeToString(payload),
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"retcode": 0,
				"data":    map[string]any{"status": bindStatusExpired},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	provider := NewQRConnectProvider(QRConnectOptions{
		BaseURL:        srv.URL,
		ConnectBaseURL: "https://q.qq.com/qqbot/openclaw/connect.html",
		HTTPClient:     srv.Client(),
	})

	startRes, err := provider.Start(context.Background(), entity.QRConnectTarget{ConfigName: "qqbot-prod"})
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if !strings.HasPrefix(startRes.QRImage, "data:image/png;base64,") {
		t.Fatalf("QRImage 格式异常: %q", startRes.QRImage[:min(32, len(startRes.QRImage))])
	}
	if !strings.Contains(startRes.QRURL, "task_id=task-9988") {
		t.Fatalf("QRURL 缺少 task_id: %q", startRes.QRURL)
	}

	// 1. 等待扫码。
	p1, err := provider.Poll(context.Background(), startRes.Handle)
	if err != nil || p1.Status != entity.QRStatusPending {
		t.Fatalf("第 1 次轮询应为 pending, 实际: %+v err=%v", p1, err)
	}

	// 2. 已扫码待确认。
	pScanned, err := provider.Poll(context.Background(), startRes.Handle)
	if err != nil || pScanned.Status != entity.QRStatusScanned {
		t.Fatalf("第 2 次轮询应为 scanned, 实际: %+v err=%v", pScanned, err)
	}

	// 3. 绑定成功：本地解密获取 AppID 与 ClientSecret，并自动清零句柄内密钥。
	p2, err := provider.Poll(context.Background(), startRes.Handle)
	if err != nil || p2.Status != entity.QRStatusSucceeded {
		t.Fatalf("第 3 次轮询应成功, 实际: %+v err=%v", p2, err)
	}
	if p2.AppID != "102030405" || p2.ClientSecret != expectedSecret {
		t.Fatalf("解密凭证不符: appID=%q secret=%q", p2.AppID, p2.ClientSecret)
	}

	// 密钥已清零，再次轮询应拒绝。
	if _, err := provider.Poll(context.Background(), startRes.Handle); err == nil {
		t.Fatal("密钥清零后继续轮询应返回错误")
	}

	// 4. 测试过期分支与 Cleanup。
	pollStep.Store(3)
	start2, err := provider.Start(context.Background(), entity.QRConnectTarget{})
	if err != nil {
		t.Fatal(err)
	}
	pExp, err := provider.Poll(context.Background(), start2.Handle)
	if err != nil || pExp.Status != entity.QRStatusExpired {
		t.Fatalf("第 3 次轮询应返回 expired, 实际: %+v err=%v", pExp, err)
	}
	provider.Cleanup(start2.Handle)
}

func TestDecryptAESGCMBase64TamperedFails(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	iv := make([]byte, 12)
	payload := append(iv, gcm.Seal(nil, iv, []byte("secret"), nil)...)
	payload[len(payload)-1] ^= 0xff // 篡改 tag

	if _, err := decryptAESGCMBase64(base64.StdEncoding.EncodeToString(payload), key); err == nil {
		t.Fatal("篡改密文应校验失败")
	}
}
