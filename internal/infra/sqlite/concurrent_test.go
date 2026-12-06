package sqlite

// 并发读写回归测试（数据面与 web 管理面共用同一 *sql.DB）。
//
// 背景：Open 曾以裸 DSN（无 _busy_timeout / _journal_mode）打开库，SQLite 默认
// rollback journal + busy_timeout=0：任一连接持写锁时，其余连接的读写立即返回
// SQLITE_BUSY（"database is locked"）。实测 8 goroutine × 120 轮并发下 960 次操作
// 失败 902 次——表现为管理页请求间歇 500、按钮「点了没反应」、群配置保存不落库
// （改 auto 不生效）、消息管线落库失败导致回复静默丢失。
// 修复：DSN 加 _busy_timeout=5000 + _journal_mode=WAL（见 storage.go Open）。

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"plumebot/internal/domain/entity"
)

// TestConcurrentReadWriteNoBusy 并发读写不应出现 SQLITE_BUSY：
// 混合模拟消息管线写（SaveMessage/UpsertChatGroupMeta/UpsertChatMemberMeta）与管理面读写（GetGroupConfig/UpsertGroupConfig/ListGroupSummaries）。
func TestConcurrentReadWriteNoBusy(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	const goroutines, rounds = 8, 60
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		ok    int
		busy  int
		other int
	)
	record := func(err error) {
		if err == nil {
			mu.Lock()
			ok++
			mu.Unlock()
			return
		}
		mu.Lock()
		if strings.Contains(strings.ToLower(err.Error()), "database is locked") {
			busy++
		} else {
			other++
		}
		mu.Unlock()
	}

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				record(st.SaveMessage(ctx, fmt.Sprintf("g%d", n%3), entity.Message{
					MessageID:   fmt.Sprintf("m-%d-%d", n, j),
					GroupID:     fmt.Sprintf("g%d", n%3),
					UserID:      "u1",
					Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "hi"}},
					Timestamp:   int64(j),
					MessageType: "group",
				}))
				record(st.UpsertChatGroupMeta(ctx, fmt.Sprintf("g%d", n%3), "群名", int64(j)))
				record(st.UpsertChatMemberMeta(ctx, fmt.Sprintf("g%d", n%3), "u1", "成员", int64(j)))
				record(st.UpsertGroupConfig(ctx, entity.GroupConfig{GroupID: "g1", Mode: "auto"}))

				if _, err := st.GetGroupConfig(ctx, "g1"); err != nil && !errors.Is(err, entity.ErrNotFound) {
					record(err)
				}
				if _, err := st.ListGroupSummaries(ctx); err != nil {
					record(err)
				}
			}
		}(i)
	}
	wg.Wait()

	t.Logf("并发读写 ok=%d busy=%d otherErr=%d", ok, busy, other)
	if busy > 0 {
		t.Fatalf("出现 %d 次 SQLITE_BUSY（database is locked）：DSN 缺 busy_timeout/WAL 导致并发锁冲突", busy)
	}
	if other > 0 {
		t.Fatalf("出现 %d 次非锁类错误", other)
	}
}

// TestConcurrentReadThenWriteTransactions 验证 WAL + _txlock=immediate 下，
// 含先读后写事务（UpsertLLMModel / UpdateAgent）与高频 SaveMessage 并发执行时不会触发 SQLITE_BUSY_SNAPSHOT。
func TestConcurrentReadThenWriteTransactions(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	if err := st.CreateLLMModel(ctx, entity.LLMModel{Name: "chat", Model: "m1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAgent(ctx, entity.AgentProfile{
		Name:      "PlumeBot",
		IsActive:  true,
		Platform:  entity.PlatformOneBot,
		ChatModel: "chat",
	}); err != nil {
		t.Fatal(err)
	}

	const goroutines, rounds = 6, 40
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		busy  int
		other int
	)
	record := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if strings.Contains(strings.ToLower(err.Error()), "database is locked") || strings.Contains(strings.ToLower(err.Error()), "sqlite_busy") {
			busy++
		} else {
			other++
		}
		mu.Unlock()
	}

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				record(st.SaveMessage(ctx, fmt.Sprintf("g%d", n%2), entity.Message{
					MessageID:   fmt.Sprintf("txm-%d-%d", n, j),
					GroupID:     fmt.Sprintf("g%d", n%2),
					UserID:      "u1",
					Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "hi"}},
					Timestamp:   int64(j),
					MessageType: "group",
				}))
				record(st.UpsertLLMModel(ctx, entity.LLMModel{
					Name:  "chat",
					Model: fmt.Sprintf("m-%d", j%3),
				}))
				if _, err := st.UpdateAgent(ctx, entity.AgentProfile{
					Name:         "PlumeBot",
					Description:  fmt.Sprintf("desc-%d-%d", n, j),
					Platform:     entity.PlatformOneBot,
					ChatModel:    "chat",
					SystemPrompt: "prompt",
				}); err != nil {
					record(err)
				}
			}
		}(i)
	}
	wg.Wait()

	if busy > 0 {
		t.Fatalf("出现 %d 次 SQLITE_BUSY/SNAPSHOT 锁冲突", busy)
	}
	if other > 0 {
		t.Fatalf("出现 %d 次非锁类并发错误", other)
	}
}
