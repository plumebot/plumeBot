package logfile

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
)

// base 是测试样本的时间基准（避免依赖真实时钟）。
var base = time.Date(2026, 9, 21, 10, 0, 0, 0, time.UTC)

// writeLog 向 dir 追加一行 zap 形状的 JSON 日志（ts=EpochTimeEncoder 浮点秒）。
func writeLog(t *testing.T, dir, file string, ts time.Time, level, msg string, extra map[string]any) {
	t.Helper()
	line := map[string]any{
		"ts":    float64(ts.UnixNano()) / 1e9,
		"level": level,
		"msg":   msg,
	}
	for k, v := range extra {
		line[k] = v
	}
	b, err := json.Marshal(line)
	if err != nil {
		t.Fatalf("序列化样本失败: %v", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("打开日志文件失败: %v", err)
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		t.Fatalf("写入日志失败: %v", err)
	}
}

// writeRaw 追加原始文本行（用于损坏行/非 JSON 场景）。
func writeRaw(t *testing.T, dir, file, line string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("打开文件失败: %v", err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
}

// newReader 造一个含多级别样本的目录：info 3 条（含 trace_id）、warn 1、error 1、fatal 1、debug 1。
func newReader(t *testing.T) *Reader {
	t.Helper()
	dir := t.TempDir()
	writeLog(t, dir, "info.log", base.Add(1*time.Minute), "info", "消息A", map[string]any{"trace_id": "group:100"})
	writeLog(t, dir, "info.log", base.Add(2*time.Minute), "info", "消息B", map[string]any{"trace_id": "group:100"})
	writeLog(t, dir, "info.log", base.Add(3*time.Minute), "info", "消息C", map[string]any{"trace_id": "private:200"})
	writeLog(t, dir, "warn.log", base.Add(4*time.Minute), "warn", "限流", map[string]any{"trace_id": "group:100"})
	writeLog(t, dir, "error.log", base.Add(5*time.Minute), "error", "故障", map[string]any{"caller": "x.go:1"})
	writeLog(t, dir, "fatal.log", base.Add(6*time.Minute), "fatal", "启动失败", nil)
	writeLog(t, dir, "debug.log", base.Add(7*time.Minute), "debug", "细节", nil)
	// gin.log 为文本格式，不应被读取；另放一个无等级前缀的 JSON 文件同样应被忽略。
	writeRaw(t, dir, "gin.log", `[GIN] 2026/09/21 - 200 | 1ms | 127.0.0.1 | GET "/ping"`)
	writeLog(t, dir, "other.log", base.Add(8*time.Minute), "info", "不应出现", nil)
	return New(dir)
}

func query(t *testing.T, r *Reader, q entity.LogQuery) entity.LogPage {
	t.Helper()
	if q.Limit == 0 {
		q.Limit = 100
	}
	page, err := r.Query(context.Background(), q)
	if err != nil {
		t.Fatalf("Query 失败: %v", err)
	}
	return page
}

// TestQueryAllLevelsNewestFirst 验证全部级别合并读取，且按时间倒序（最新在前）。
func TestQueryAllLevelsNewestFirst(t *testing.T) {
	page := query(t, newReader(t), entity.LogQuery{})

	var msgs []string
	for _, e := range page.Items {
		msgs = append(msgs, e.Message)
	}
	want := []string{"细节", "启动失败", "故障", "限流", "消息C", "消息B", "消息A"}
	if len(msgs) != len(want) {
		t.Fatalf("条数 = %d，期望 %d（%v）——gin.log/other.log 不应被读取", len(msgs), len(want), msgs)
	}
	for i := range want {
		if msgs[i] != want[i] {
			t.Fatalf("第 %d 条 = %q，期望 %q（%v）", i, msgs[i], want[i], msgs)
		}
	}
	// 条目自带 level（前端染色），且 ts 被正确解析。
	if page.Items[0].Level != "debug" || page.Items[0].TS.Unix() != base.Add(7*time.Minute).Unix() {
		t.Fatalf("首条 level/ts 不符：%+v", page.Items[0])
	}
}

// TestQueryErrorAndFatalSeparate 验证 error 与 fatal 各自独立检索，互不混入。
func TestQueryErrorAndFatalSeparate(t *testing.T) {
	r := newReader(t)

	errPage := query(t, r, entity.LogQuery{Levels: []entity.LogLevel{entity.LogLevelError}})
	if len(errPage.Items) != 1 || errPage.Items[0].Level != "error" || errPage.Items[0].Message != "故障" {
		t.Fatalf("levels=error 应仅返回 error.log 1 条，实际 %+v", errPage.Items)
	}

	fatalPage := query(t, r, entity.LogQuery{Levels: []entity.LogLevel{entity.LogLevelFatal}})
	if len(fatalPage.Items) != 1 || fatalPage.Items[0].Level != "fatal" || fatalPage.Items[0].Message != "启动失败" {
		t.Fatalf("levels=fatal 应仅返回 fatal.log 1 条，实际 %+v", fatalPage.Items)
	}
}

// TestQueryTraceID 验证 trace_id 精确过滤（跨级别）。
func TestQueryTraceID(t *testing.T) {
	page := query(t, newReader(t), entity.LogQuery{TraceID: "group:100"})

	if len(page.Items) != 3 {
		t.Fatalf("trace_id=group:100 应命中 3 条，实际 %d", len(page.Items))
	}
	for _, e := range page.Items {
		if e.TraceID != "group:100" {
			t.Fatalf("命中非目标 trace_id：%+v", e)
		}
	}
}

// TestQueryTimeRange 验证时间段边界（含端点）。
func TestQueryTimeRange(t *testing.T) {
	r := newReader(t)
	begin := base.Add(2 * time.Minute)
	end := base.Add(4 * time.Minute)
	page := query(t, r, entity.LogQuery{Begin: &begin, End: &end})

	var msgs []string
	for _, e := range page.Items {
		msgs = append(msgs, e.Message)
	}
	want := []string{"限流", "消息C", "消息B"}
	if len(msgs) != len(want) {
		t.Fatalf("时间范围命中 %v，期望 %v", msgs, want)
	}
	for i := range want {
		if msgs[i] != want[i] {
			t.Fatalf("时间范围第 %d 条 = %q，期望 %q", i, msgs[i], want[i])
		}
	}
}

// TestQueryPaging 验证 limit/offset/has_more 语义。
func TestQueryPaging(t *testing.T) {
	r := newReader(t)

	first, err := r.Query(context.Background(), entity.LogQuery{Limit: 3})
	if err != nil {
		t.Fatalf("Query 失败: %v", err)
	}
	if len(first.Items) != 3 || !first.HasMore {
		t.Fatalf("首页应为 3 条且 has_more=true，实际 %d/%v", len(first.Items), first.HasMore)
	}
	if first.Items[0].Message != "细节" {
		t.Fatalf("首页首条应为最新「细节」，实际 %q", first.Items[0].Message)
	}

	second, err := r.Query(context.Background(), entity.LogQuery{Limit: 3, Offset: 3})
	if err != nil {
		t.Fatalf("Query 失败: %v", err)
	}
	if len(second.Items) != 3 || second.Items[0].Message != "限流" {
		t.Fatalf("第二页首条应为「限流」，实际 %+v", second.Items)
	}

	last, err := r.Query(context.Background(), entity.LogQuery{Limit: 3, Offset: 6})
	if err != nil {
		t.Fatalf("Query 失败: %v", err)
	}
	if len(last.Items) != 1 || last.Items[0].Message != "消息A" || last.HasMore {
		t.Fatalf("末页应为 1 条且 has_more=false，实际 %+v has_more=%v", last.Items, last.HasMore)
	}
}

// TestQuerySkipsBrokenLines 验证损坏行/非 JSON 行被静默跳过，不影响其余条目。
func TestQuerySkipsBrokenLines(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "info.log", base, "info", "正常", nil)
	writeRaw(t, dir, "info.log", "{ 这不是合法 JSON")
	writeRaw(t, dir, "info.log", "[GIN] 文本行")
	writeLog(t, dir, "info.log", base.Add(time.Minute), "info", "仍然可读", nil)

	page := query(t, New(dir), entity.LogQuery{})
	if len(page.Items) != 2 || page.Items[0].Message != "仍然可读" {
		t.Fatalf("损坏行应被跳过且不影响其余条目，实际 %+v", page.Items)
	}
}

// TestQueryMissingDir 验证日志目录不存在时返回空页而非错误（首次运行场景）。
func TestQueryMissingDir(t *testing.T) {
	page := query(t, New(filepath.Join(t.TempDir(), "not-exist")), entity.LogQuery{})
	if len(page.Items) != 0 || page.HasMore {
		t.Fatalf("目录缺失应返回空页，实际 %+v", page)
	}
}

// TestHasLevelPrefix 验证文件名匹配边界（gin.log 与无关文件不被误匹配）。
func TestHasLevelPrefix(t *testing.T) {
	prefixes := levelFiles[entity.LogLevelInfo]
	cases := map[string]bool{
		"info.log":                         true,
		"info-2026-09-21T10-00-00.000.log": true,
		"gin.log":                          false,
		"information.log":                  false,
		"info.log.1":                       false,
	}
	for name, want := range cases {
		if got := hasLevelPrefix(name, prefixes); got != want {
			t.Fatalf("hasLevelPrefix(%q) = %v，期望 %v", name, got, want)
		}
	}
}

// TestQuerySkipsOversizedLineWithoutSkippingFile 验证单行超 1MB（含位于文件首行与中间行）仅跳过该行本身，其余正常日志仍可读。
func TestQuerySkipsOversizedLineWithoutSkippingFile(t *testing.T) {
	dir := t.TempDir()
	oversized := func(ts time.Time) string {
		return fmt.Sprintf(`{"ts":%v,"level":"info","msg":"%s"}`,
			float64(ts.UnixNano())/1e9, strings.Repeat("a", maxLineBytes+1024))
	}
	writeRaw(t, dir, "info.log", oversized(base)) // 位于文件首行（无前导 \n）
	writeLog(t, dir, "info.log", base.Add(1*time.Minute), "info", "超长行之前", nil)
	writeRaw(t, dir, "info.log", oversized(base.Add(2*time.Minute))) // 位于文件中间
	writeLog(t, dir, "info.log", base.Add(3*time.Minute), "info", "超长行之后", nil)

	page := query(t, New(dir), entity.LogQuery{})
	if len(page.Items) != 2 {
		t.Fatalf("期望 2 条正常日志，实际 %d: %+v", len(page.Items), page.Items)
	}
	if page.Items[0].Message != "超长行之后" || page.Items[1].Message != "超长行之前" {
		t.Fatalf("顺序或内容不符：%+v", page.Items)
	}
}

// TestQueryReverseChunkAcrossBoundaries 验证跨多个 64KB 块的尾部逆向读取、分页与 Begin 提前截断。
func TestQueryReverseChunkAcrossBoundaries(t *testing.T) {
	dir := t.TempDir()
	pad := strings.Repeat("x", 1024)
	const total = 160 // ~165KB，跨 3 个 64KB 块
	for i := 0; i < total; i++ {
		writeLog(t, dir, "info.log", base.Add(time.Duration(i)*time.Second), "info",
			fmt.Sprintf("msg-%03d", i), map[string]any{"pad": pad})
	}

	r := New(dir)
	p1, err := r.Query(context.Background(), entity.LogQuery{Limit: 30, Offset: 0})
	if err != nil {
		t.Fatalf("Query 失败: %v", err)
	}
	if len(p1.Items) != 30 || !p1.HasMore || p1.Items[0].Message != "msg-159" || p1.Items[29].Message != "msg-130" {
		t.Fatalf("首页分页不符：len=%d hasMore=%v first=%v last=%v",
			len(p1.Items), p1.HasMore, p1.Items[0].Message, p1.Items[len(p1.Items)-1].Message)
	}

	begin := base.Add(140 * time.Second)
	p2 := query(t, r, entity.LogQuery{Begin: &begin})
	if len(p2.Items) != 20 || p2.Items[0].Message != "msg-159" || p2.Items[19].Message != "msg-140" {
		t.Fatalf("Begin 截断结果不符：len=%d first=%v", len(p2.Items), p2.Items[0].Message)
	}
}

// TestQueryPrioritizesActiveFileOnSameModTime 验证活跃文件与备份同 mtime 时，优先读取活跃文件。
func TestQueryPrioritizesActiveFileOnSameModTime(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 205; i++ {
		writeLog(t, dir, "info-2026-09-21T10-00-00.000.log", base.Add(time.Duration(i)*time.Second),
			"info", fmt.Sprintf("backup-%03d", i), nil)
	}
	writeLog(t, dir, "info.log", base.Add(300*time.Second), "info", "active-latest", nil)

	same := base.Add(500 * time.Second)
	for _, name := range []string{"info-2026-09-21T10-00-00.000.log", "info.log"} {
		if err := os.Chtimes(filepath.Join(dir, name), same, same); err != nil {
			t.Fatalf("Chtimes 失败: %v", err)
		}
	}

	page := query(t, New(dir), entity.LogQuery{Limit: 10})
	if len(page.Items) == 0 || page.Items[0].Message != "active-latest" {
		t.Fatalf("同 mtime 下首条应来自活跃文件，实际 %+v", page.Items)
	}
}

// TestFingerprintChangesOnAppendAndQuery 验证指纹幂等、追加写后变化、无关文件不变及缺失目录稳定返回。
func TestFingerprintChangesOnAppendAndQuery(t *testing.T) {
	missing := New(filepath.Join(t.TempDir(), "missing"))
	fpMissing1, err := missing.Fingerprint(context.Background(), entity.LogQuery{})
	if err != nil || fpMissing1 == "" {
		t.Fatalf("缺失目录应返回稳定非空指纹，实际 %q err=%v", fpMissing1, err)
	}
	fpMissing2, err := missing.Fingerprint(context.Background(), entity.LogQuery{})
	if err != nil || fpMissing1 != fpMissing2 {
		t.Fatalf("缺失目录两次指纹应一致：%q vs %q", fpMissing1, fpMissing2)
	}

	dir := t.TempDir()
	writeLog(t, dir, "info.log", base, "info", "初始", nil)
	r := New(dir)

	fp1, err := r.Fingerprint(context.Background(), entity.LogQuery{Levels: []entity.LogLevel{entity.LogLevelInfo}})
	if err != nil {
		t.Fatalf("Fingerprint 失败: %v", err)
	}
	fp1Dup, err := r.Fingerprint(context.Background(), entity.LogQuery{
		Levels: []entity.LogLevel{entity.LogLevelInfo, entity.LogLevelInfo},
		Limit:  defaultLimit,
	})
	if err != nil || fp1 != fp1Dup {
		t.Fatalf("规范化等价查询应命中同一指纹：%q vs %q (err=%v)", fp1, fp1Dup, err)
	}

	// 写入无关文件（gin.log）不影响日志指纹。
	writeRaw(t, dir, "gin.log", "[GIN] 200")
	fpAfterGin, _ := r.Fingerprint(context.Background(), entity.LogQuery{Levels: []entity.LogLevel{entity.LogLevelInfo}})
	if fpAfterGin != fp1 {
		t.Fatalf("gin.log 不应影响指纹：%q vs %q", fpAfterGin, fp1)
	}

	// 追加目标级别新日志，指纹必须变化。
	writeLog(t, dir, "info.log", base.Add(time.Minute), "info", "新增", nil)
	fpAfterAppend, _ := r.Fingerprint(context.Background(), entity.LogQuery{Levels: []entity.LogLevel{entity.LogLevelInfo}})
	if fpAfterAppend == fp1 {
		t.Fatalf("追加日志后指纹应变化，仍为 %q", fpAfterAppend)
	}
}

// TestQueryAndFingerprintRespectContextCancel 验证已取消的 ctx 会立即中止 Query 与 Fingerprint。
func TestQueryAndFingerprintRespectContextCancel(t *testing.T) {
	r := newReader(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := r.Query(ctx, entity.LogQuery{}); err != context.Canceled {
		t.Fatalf("Query 应返回 context.Canceled，实际 %v", err)
	}
	if _, err := r.Fingerprint(ctx, entity.LogQuery{}); err != context.Canceled {
		t.Fatalf("Fingerprint 应返回 context.Canceled，实际 %v", err)
	}
}

// TestQueryPagingSameModTimeAcrossLevels 验证所有级别文件 mtime 完全相同时（Linux 粗粒度时钟场景），
// 分页读取不会因先扫其他级别凑满 need 而漏读后续级别；同时验证重复 Levels 不会导致重复条目。
func TestQueryPagingSameModTimeAcrossLevels(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "info.log", base.Add(1*time.Minute), "info", "消息A", map[string]any{"trace_id": "group:100"})
	writeLog(t, dir, "info.log", base.Add(2*time.Minute), "info", "消息B", map[string]any{"trace_id": "group:100"})
	writeLog(t, dir, "info.log", base.Add(3*time.Minute), "info", "消息C", map[string]any{"trace_id": "private:200"})
	writeLog(t, dir, "warn.log", base.Add(4*time.Minute), "warn", "限流", map[string]any{"trace_id": "group:100"})
	writeLog(t, dir, "error.log", base.Add(5*time.Minute), "error", "故障", map[string]any{"caller": "x.go:1"})
	writeLog(t, dir, "fatal.log", base.Add(6*time.Minute), "fatal", "启动失败", nil)
	writeLog(t, dir, "debug.log", base.Add(7*time.Minute), "debug", "细节", nil)

	same := base.Add(10 * time.Minute)
	for _, name := range []string{"info.log", "warn.log", "error.log", "fatal.log", "debug.log"} {
		if err := os.Chtimes(filepath.Join(dir, name), same, same); err != nil {
			t.Fatalf("Chtimes 失败: %v", err)
		}
	}

	r := New(dir)

	first, err := r.Query(context.Background(), entity.LogQuery{Limit: 3})
	if err != nil {
		t.Fatalf("Query 失败: %v", err)
	}
	if len(first.Items) != 3 || !first.HasMore {
		t.Fatalf("首页应为 3 条且 has_more=true，实际 %d/%v", len(first.Items), first.HasMore)
	}
	if first.Items[0].Message != "细节" {
		t.Fatalf("同 mtime 下首页首条应为最新「细节」，实际 %q", first.Items[0].Message)
	}

	second, err := r.Query(context.Background(), entity.LogQuery{Limit: 3, Offset: 3})
	if err != nil {
		t.Fatalf("Query 失败: %v", err)
	}
	if len(second.Items) != 3 || !second.HasMore || second.Items[0].Message != "限流" {
		t.Fatalf("第二页应为 3 条且 has_more=true、首条为「限流」，实际 %+v has_more=%v", second.Items, second.HasMore)
	}

	last, err := r.Query(context.Background(), entity.LogQuery{Limit: 3, Offset: 6})
	if err != nil {
		t.Fatalf("Query 失败: %v", err)
	}
	if len(last.Items) != 1 || last.Items[0].Message != "消息A" || last.HasMore {
		t.Fatalf("末页应为 1 条且 has_more=false，实际 %+v has_more=%v", last.Items, last.HasMore)
	}

	dupLevels, err := r.Query(context.Background(), entity.LogQuery{
		Levels: []entity.LogLevel{entity.LogLevelWarn, entity.LogLevelInfo, entity.LogLevelWarn},
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("Query 失败: %v", err)
	}
	if len(dupLevels.Items) != 4 {
		t.Fatalf("重复 Levels 应去重返回 4 条，实际 %d: %+v", len(dupLevels.Items), dupLevels.Items)
	}
}

// TestQueryHighVolumeLevelDoesNotShadowOtherLevels 验证高频级别（info.log 最新且条数超过 need）
// 不会吞掉穿插在时间线中的低频级别（error.log）日志。
func TestQueryHighVolumeLevelDoesNotShadowOtherLevels(t *testing.T) {
	dir := t.TempDir()
	for i := 1; i <= 20; i++ {
		writeLog(t, dir, "info.log", base.Add(time.Duration(i)*time.Second), "info", fmt.Sprintf("info-%02d", i), nil)
	}
	writeLog(t, dir, "error.log", base.Add(25*time.Second), "error", "error-between", nil)
	writeLog(t, dir, "info.log", base.Add(30*time.Second), "info", "info-latest", nil)

	if err := os.Chtimes(filepath.Join(dir, "error.log"), base.Add(25*time.Second), base.Add(25*time.Second)); err != nil {
		t.Fatalf("Chtimes error.log 失败: %v", err)
	}
	if err := os.Chtimes(filepath.Join(dir, "info.log"), base.Add(30*time.Second), base.Add(30*time.Second)); err != nil {
		t.Fatalf("Chtimes info.log 失败: %v", err)
	}

	page := query(t, New(dir), entity.LogQuery{Limit: 5, Offset: 0})
	if len(page.Items) != 5 || !page.HasMore {
		t.Fatalf("期望 5 条且 has_more=true，实际 len=%d has_more=%v", len(page.Items), page.HasMore)
	}
	if page.Items[0].Message != "info-latest" || page.Items[1].Message != "error-between" {
		t.Fatalf("高频 info 不应遮蔽 error-between，实际前两条：%s, %s", page.Items[0].Message, page.Items[1].Message)
	}
}
