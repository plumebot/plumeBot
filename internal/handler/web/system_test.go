package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/response"
	"plumebot/internal/infra/logfile"
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/service/admin"
	logsvc "plumebot/internal/service/log"
	"plumebot/internal/service/memory"
	"plumebot/pkg/jwt"
)

type fakeUpdateService struct {
	versionInfo    entity.VersionInfo
	checkFn        func(ctx context.Context, refresh bool) (*entity.ReleaseCheckResult, error)
	startFn        func(ctx context.Context, by, targetTag string) (entity.UpdateStatus, error)
	requestRestart func(ctx context.Context, by string) error
	status         entity.UpdateStatus
}

func (f *fakeUpdateService) VersionInfo() entity.VersionInfo {
	return f.versionInfo
}

func (f *fakeUpdateService) CheckReleases(ctx context.Context, refresh bool) (*entity.ReleaseCheckResult, error) {
	return f.checkFn(ctx, refresh)
}

func (f *fakeUpdateService) StartUpdate(ctx context.Context, by, targetTag string) (entity.UpdateStatus, error) {
	return f.startFn(ctx, by, targetTag)
}

func (f *fakeUpdateService) Status() entity.UpdateStatus {
	return f.status
}

func (f *fakeUpdateService) RequestRestart(ctx context.Context, by string) error {
	if f.requestRestart != nil {
		return f.requestRestart(ctx, by)
	}
	return nil
}

func newTestRouterWithUpdate(t *testing.T, upd domain.UpdateService) *gin.Engine {
	t.Helper()
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	logDir := t.TempDir()
	writeTestLogs(t, logDir)
	mgr := jwt.NewManager("test-secret", time.Hour)
	memSvc := memory.NewMemoryService(memory.NewWindow(), store, nil, memory.BuilderConfig{})
	svc := admin.NewService(store, memSvc, mgr)
	return NewRouter(svc, logsvc.New(logfile.New(logDir)), upd, mgr, writeTestWebDir(t))
}

func TestSystemEndpoints(t *testing.T) {
	checkedAt := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)
	pubAt := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

	var lastRefresh bool
	var lastCheckProxy, lastCheckHasProxy bool
	var lastStartProxy, lastStartHasProxy bool
	var lastBy, lastTag string

	upd := &fakeUpdateService{
		versionInfo: entity.VersionInfo{
			Version:       "v0.1.0",
			Commit:        "abc1234",
			BuildTime:     "2026-11-26T10:00:00Z",
			OS:            "windows",
			Arch:          "amd64",
			UpdateEnabled: true,
			CanUpdate:     true,
			UseProxy:      true,
		},
		checkFn: func(ctx context.Context, refresh bool) (*entity.ReleaseCheckResult, error) {
			lastRefresh = refresh
			lastCheckProxy, lastCheckHasProxy = domain.UpdateProxyFrom(ctx)
			useProxy := true
			if lastCheckHasProxy {
				useProxy = lastCheckProxy
			}
			return &entity.ReleaseCheckResult{
				CurrentVersion: "v0.1.0",
				LatestVersion:  "v0.2.0",
				HasUpdate:      true,
				UseProxy:       useProxy,
				CheckedAt:      checkedAt,
				Source:         entity.ReleaseSourceMirror,
				Items: []entity.ReleaseSummary{
					{
						Tag:         "v0.2.0",
						Name:        "v0.2.0",
						PublishedAt: pubAt,
						Body:        "新增自动更新",
						AssetName:   "plumebot_v0.2.0_windows_amd64.zip",
						AssetSize:   1024000,
					},
				},
			}, nil
		},
		startFn: func(ctx context.Context, by, targetTag string) (entity.UpdateStatus, error) {
			lastBy, lastTag = by, targetTag
			lastStartProxy, lastStartHasProxy = domain.UpdateProxyFrom(ctx)
			useProxy := true
			if lastStartHasProxy {
				useProxy = lastStartProxy
			}
			return entity.UpdateStatus{
				Stage:     entity.UpdateStageFetching,
				TargetTag: targetTag,
				UseProxy:  useProxy,
				Message:   "正在获取目标版本信息…",
				StartedAt: checkedAt,
				UpdatedAt: checkedAt,
			}, nil
		},
		status: entity.UpdateStatus{
			Stage:           entity.UpdateStageDownloading,
			TargetTag:       "v0.2.0",
			UseProxy:        true,
			DownloadedBytes: 512,
			TotalBytes:      1024,
			ProgressPercent: 50,
			Message:         "正在下载更新包…",
			StartedAt:       checkedAt,
			UpdatedAt:       checkedAt,
		},
	}

	r := newTestRouterWithUpdate(t, upd)
	// POST /system/update 无 token 也必须被拦截为 401/4011
	if status, env := doJSON(t, r, http.MethodPost, "/api/v1/system/update", "", map[string]string{"tag": "v0.2.0"}); status != http.StatusUnauthorized || env["code"] != float64(response.CodeUnauthorized) {
		t.Fatalf("未鉴权 POST /system/update 应 401/4011, 实际 %d %v", status, env)
	}

	token := registerAndLogin(t, r)

	// 1. GET /system/version
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/system/version", token, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /system/version 应 200, 实际 %d %v", status, env)
	}
	vData := env["data"].(map[string]any)
	if vData["version"] != "v0.1.0" || vData["can_update"] != true || vData["os"] != "windows" || vData["use_proxy"] != true {
		t.Fatalf("版本信息不符: %v", vData)
	}

	// 2. GET /system/releases?refresh=true&use_proxy=false
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/system/releases?refresh=true&use_proxy=false", token, nil)
	if status != http.StatusOK || !lastRefresh || !lastCheckHasProxy || lastCheckProxy {
		t.Fatalf("GET /system/releases 失败或未透传参数: status=%d refresh=%v proxy=(%v,%v) env=%v", status, lastRefresh, lastCheckProxy, lastCheckHasProxy, env)
	}
	rData := env["data"].(map[string]any)
	if rData["has_update"] != true || rData["source"] != "mirror" || rData["latest_version"] != "v0.2.0" || rData["use_proxy"] != false {
		t.Fatalf("releases 数据不符: %v", rData)
	}
	if items := rData["items"].([]any); len(items) != 1 || items[0].(map[string]any)["asset_name"] != "plumebot_v0.2.0_windows_amd64.zip" {
		t.Fatalf("releases items 不符: %v", items)
	}

	// 非法 refresh / use_proxy → 400/4001
	if status, env := doJSON(t, r, http.MethodGet, "/api/v1/system/releases?refresh=bad", token, nil); status != http.StatusBadRequest || env["code"] != float64(response.CodeBadRequest) {
		t.Fatalf("非法 refresh 应 400/4001, 实际 %d %v", status, env)
	}
	if status, env := doJSON(t, r, http.MethodGet, "/api/v1/system/releases?use_proxy=bad", token, nil); status != http.StatusBadRequest || env["code"] != float64(response.CodeBadRequest) {
		t.Fatalf("非法 use_proxy 应 400/4001, 实际 %d %v", status, env)
	}

	// 3. POST /system/update（透传 use_proxy=false）
	status, env = doJSON(t, r, http.MethodPost, "/api/v1/system/update", token, map[string]any{"tag": "v0.2.0", "use_proxy": false})
	if status != http.StatusOK {
		t.Fatalf("POST /system/update 应 200, 实际 %d %v", status, env)
	}
	if lastBy != "admin" || lastTag != "v0.2.0" || !lastStartHasProxy || lastStartProxy {
		t.Fatalf("审计操作者、目标 tag 或 use_proxy 不符: by=%q tag=%q proxy=(%v,%v)", lastBy, lastTag, lastStartProxy, lastStartHasProxy)
	}
	if sData := env["data"].(map[string]any); sData["stage"] != "fetching" || sData["target_tag"] != "v0.2.0" || sData["use_proxy"] != false {
		t.Fatalf("StartUpdate 返回状态不符: %v", sData)
	}

	// 4. GET /system/update/status
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/system/update/status", token, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /system/update/status 应 200, 实际 %d %v", status, env)
	}
	if stData := env["data"].(map[string]any); stData["stage"] != "downloading" || stData["progress_percent"] != float64(50) || stData["use_proxy"] != true {
		t.Fatalf("status 返回不符: %v", stData)
	}

	// 5. 首页 HTML 正确返回（业务 Tab 由根目录 Vue 前端提供）
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	html := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(html, "PlumeBot 管理") {
		t.Fatalf("首页应 200 且包含标题, 实际 %d", w.Code)
	}
}

func TestSystemErrorMappings(t *testing.T) {
	t.Run("错误映射覆盖4031_4091_4001_502", func(t *testing.T) {
		upd := &fakeUpdateService{
			checkFn: func(ctx context.Context, refresh bool) (*entity.ReleaseCheckResult, error) {
				return nil, fmt.Errorf("%w: timeout", entity.ErrUpstreamUnavailable)
			},
			startFn: func(ctx context.Context, by, targetTag string) (entity.UpdateStatus, error) {
				switch targetTag {
				case "disabled":
					return entity.UpdateStatus{}, fmt.Errorf("%w: 当前为本地开发版本（dev）", entity.ErrUpdateDisabled)
				case "busy":
					return entity.UpdateStatus{}, entity.ErrUpdateInProgress
				default:
					return entity.UpdateStatus{}, entity.ValidationErrorf("目标版本不高于当前版本")
				}
			},
		}
		r := newTestRouterWithUpdate(t, upd)
		token := registerAndLogin(t, r)

		status, env := doJSON(t, r, http.MethodGet, "/api/v1/system/releases", token, nil)
		if status != http.StatusBadGateway || env["code"] != float64(response.CodeInternal) {
			t.Fatalf("上游不可达应 502/5000, 实际 %d %v", status, env)
		}

		status, env = doJSON(t, r, http.MethodPost, "/api/v1/system/update", token, map[string]string{"tag": "disabled"})
		if status != http.StatusForbidden || env["code"] != float64(response.CodeForbidden) {
			t.Fatalf("禁用更新应 403/4031, 实际 %d %v", status, env)
		}
		if msg, _ := env["message"].(string); strings.Contains(msg, "update disabled") || !strings.Contains(msg, "dev") {
			t.Fatalf("禁用提示应返回可读中文原因: %q", msg)
		}

		status, env = doJSON(t, r, http.MethodPost, "/api/v1/system/update", token, map[string]string{"tag": "busy"})
		if status != http.StatusConflict || env["code"] != float64(response.CodeConflict) {
			t.Fatalf("并发冲突应 409/4091, 实际 %d %v", status, env)
		}

		status, env = doJSON(t, r, http.MethodPost, "/api/v1/system/update", token, map[string]string{"tag": "v0.0.1"})
		if status != http.StatusBadRequest || env["code"] != float64(response.CodeBadRequest) {
			t.Fatalf("非法版本应 400/4001, 实际 %d %v", status, env)
		}
	})

	t.Run("idle态零值时间不输出且nil服务不panic", func(t *testing.T) {
		r := newTestRouterWithUpdate(t, nil)
		token := registerAndLogin(t, r)

		status, env := doJSON(t, r, http.MethodGet, "/api/v1/system/update/status", token, nil)
		if status != http.StatusOK {
			t.Fatalf("nil service status 应 200, 实际 %d", status)
		}
		raw, _ := json.Marshal(env["data"])
		if strings.Contains(string(raw), "started_at") || strings.Contains(string(raw), "updated_at") {
			t.Fatalf("idle 态零值时间应省略: %s", string(raw))
		}

		// nil service 下的 version / releases / update 也应安全兜底不 panic
		status, env = doJSON(t, r, http.MethodGet, "/api/v1/system/version", token, nil)
		if status != http.StatusOK || env["data"].(map[string]any)["can_update"] != false {
			t.Fatalf("nil service version 应 200 且 can_update=false: %d %v", status, env)
		}
		if status, env = doJSON(t, r, http.MethodPost, "/api/v1/system/update", token, map[string]string{"tag": "v0.2.0"}); status != http.StatusForbidden || env["code"] != float64(response.CodeForbidden) {
			t.Fatalf("nil service startUpdate 应 403/4031: %d %v", status, env)
		}
		if status, env = doJSON(t, r, http.MethodPost, "/api/v1/system/restart", token, nil); status != http.StatusForbidden || env["code"] != float64(response.CodeForbidden) {
			t.Fatalf("nil service restart 应 403/4031: %d %v", status, env)
		}
	})
}

func TestSystemRestartEndpoint(t *testing.T) {
	var calledBy []string
	busy := false
	upd := &fakeUpdateService{
		requestRestart: func(ctx context.Context, by string) error {
			if busy {
				return entity.ErrUpdateInProgress
			}
			calledBy = append(calledBy, by)
			return nil
		},
	}
	r := newTestRouterWithUpdate(t, upd)

	// 1. 未鉴权 → 401/4011。
	if status, env := doJSON(t, r, http.MethodPost, "/api/v1/system/restart", "", nil); status != http.StatusUnauthorized || env["code"] != float64(response.CodeUnauthorized) {
		t.Fatalf("未鉴权 POST /system/restart 应 401/4011, 实际 %d %v", status, env)
	}

	token := registerAndLogin(t, r)

	// 2. 空请求体与空 JSON 对象 {} 均可成功触发重启。
	reqEmpty := httptest.NewRequest(http.MethodPost, "/api/v1/system/restart", nil)
	reqEmpty.Header.Set("Authorization", "Bearer "+token)
	wEmpty := httptest.NewRecorder()
	r.ServeHTTP(wEmpty, reqEmpty)
	if wEmpty.Code != http.StatusOK {
		t.Fatalf("空体 POST /system/restart 应 200, 实际 %d %s", wEmpty.Code, wEmpty.Body.String())
	}

	status, env := doJSON(t, r, http.MethodPost, "/api/v1/system/restart", token, map[string]any{})
	if status != http.StatusOK || env["code"] != float64(response.CodeOK) {
		t.Fatalf("空 JSON POST /system/restart 应 200/0, 实际 %d %v", status, env)
	}
	data := env["data"].(map[string]any)
	if data["restarting"] != true || strings.TrimSpace(fmt.Sprint(data["message"])) == "" {
		t.Fatalf("重启响应字段不符: %v", data)
	}
	if len(calledBy) != 2 || calledBy[0] != "admin" || calledBy[1] != "admin" {
		t.Fatalf("RequestRestart 未收到操作者标识: %+v", calledBy)
	}

	// 3. 非法 JSON 请求体 → 400/4001。
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/restart", strings.NewReader("{bad"))
	badReq.Header.Set("Authorization", "Bearer "+token)
	badReq.Header.Set("Content-Type", "application/json")
	badW := httptest.NewRecorder()
	r.ServeHTTP(badW, badReq)
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("非法 JSON 应 400, 实际 %d %s", badW.Code, badW.Body.String())
	}

	// 4. 更新进行中并发冲突 → 409/4091。
	busy = true
	status, env = doJSON(t, r, http.MethodPost, "/api/v1/system/restart", token, nil)
	if status != http.StatusConflict || env["code"] != float64(response.CodeConflict) {
		t.Fatalf("更新进行中触发重启应 409/4091, 实际 %d %v", status, env)
	}
}
