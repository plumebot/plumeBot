package qqbot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"plumebot/internal/domain/entity"
)

func TestIDMapSequenceStartAndRestartPersistence(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")

	m1, err := OpenIDMap(dataDir)
	if err != nil {
		t.Fatalf("OpenIDMap failed: %v", err)
	}

	botID, err := m1.ResolveOrCreate(IDKindBot, "102030405")
	if err != nil {
		t.Fatalf("ResolveOrCreate bot failed: %v", err)
	}
	if botID != "80000000001" {
		t.Fatalf("expected first short_id 80000000001, got %q", botID)
	}

	groupID, err := m1.ResolveOrCreate(IDKindGroup, "GROUP_OPENID_ALPHA")
	if err != nil {
		t.Fatalf("ResolveOrCreate group failed: %v", err)
	}
	if groupID != "80000000002" {
		t.Fatalf("expected second short_id 80000000002, got %q", groupID)
	}

	userID, err := m1.ResolveOrCreate(IDKindUser, "MEMBER_OPENID_BOB")
	if err != nil {
		t.Fatalf("ResolveOrCreate user failed: %v", err)
	}
	if userID != "80000000003" {
		t.Fatalf("expected third short_id 80000000003, got %q", userID)
	}

	// 重复解析幂等返回同一短号。
	again, err := m1.ResolveOrCreate(IDKindGroup, "GROUP_OPENID_ALPHA")
	if err != nil || again != groupID {
		t.Fatalf("expected idempotent %q, got %q (err=%v)", groupID, again, err)
	}

	if err := m1.Close(); err != nil {
		t.Fatalf("m1.Close failed: %v", err)
	}

	// 模拟进程重启：冷缓存回源查询已有记录 + 新分配序列号不回退。
	m2, err := OpenIDMap(dataDir)
	if err != nil {
		t.Fatalf("reopen OpenIDMap failed: %v", err)
	}
	defer m2.Close()

	kind, oid, ok := m2.LookupOpenID("80000000002")
	if !ok || kind != IDKindGroup || oid != "GROUP_OPENID_ALPHA" {
		t.Fatalf("cold LookupOpenID mismatch: ok=%v kind=%q oid=%q", ok, kind, oid)
	}

	persistedBot, err := m2.ResolveOrCreate(IDKindBot, "102030405")
	if err != nil || persistedBot != "80000000001" {
		t.Fatalf("persisted bot mismatch: got %q err=%v", persistedBot, err)
	}

	nextUser, err := m2.ResolveOrCreate(IDKindUser, "MEMBER_OPENID_ALICE")
	if err != nil {
		t.Fatalf("ResolveOrCreate after restart failed: %v", err)
	}
	if nextUser != "80000000004" {
		t.Fatalf("expected post-restart short_id 80000000004, got %q", nextUser)
	}
}

func TestIDMapConcurrentDeduplicationAndKindIsolation(t *testing.T) {
	m, err := OpenIDMap(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatalf("OpenIDMap failed: %v", err)
	}
	defer m.Close()

	// 相同 openid 在不同 kind 下互不冲突，分配不同短号。
	sharedOpenID := "SHARED_HEX_OPENID_7788"
	gShort, err := m.ResolveOrCreate(IDKindGroup, sharedOpenID)
	if err != nil {
		t.Fatal(err)
	}
	uShort, err := m.ResolveOrCreate(IDKindUser, sharedOpenID)
	if err != nil {
		t.Fatal(err)
	}
	bShort, err := m.ResolveOrCreate(IDKindBot, sharedOpenID)
	if err != nil {
		t.Fatal(err)
	}
	if gShort == uShort || gShort == bShort || uShort == bShort {
		t.Fatalf("expected distinct short_ids across kinds, got group=%s user=%s bot=%s", gShort, uShort, bShort)
	}

	records, err := m.LookupByOpenID(sharedOpenID)
	if err != nil {
		t.Fatalf("LookupByOpenID failed: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("expected 3 records for shared openid, got %d", len(records))
	}

	// 高并发竞争同一 openid 与多组新 openid，验证无重复分配、无 SQLITE_BUSY。
	const workers = 24
	const keys = 10
	results := make([][]string, keys)
	for k := range results {
		results[k] = make([]string, workers)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, workers*keys)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerIdx int) {
			defer wg.Done()
			for k := 0; k < keys; k++ {
				oid := fmt.Sprintf("CONCURRENT_OPENID_%02d", k)
				got, err := m.ResolveOrCreate(IDKindUser, oid)
				if err != nil {
					errCh <- err
					return
				}
				results[k][workerIdx] = got
				if kind, backOID, ok := m.LookupOpenID(got); !ok || kind != IDKindUser || backOID != oid {
					errCh <- fmt.Errorf("reverse lookup failed for %s: ok=%v kind=%s oid=%s", got, ok, kind, backOID)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent error: %v", err)
	}

	seenShort := make(map[string]int)
	for k := 0; k < keys; k++ {
		first := results[k][0]
		if first == "" {
			t.Fatalf("key %d empty short_id", k)
		}
		for w := 1; w < workers; w++ {
			if results[k][w] != first {
				t.Fatalf("key %d inconsistent short_id across goroutines: %q vs %q", k, first, results[k][w])
			}
		}
		if prevKey, dup := seenShort[first]; dup {
			t.Fatalf("short_id %s assigned to two distinct openids (%d and %d)", first, prevKey, k)
		}
		seenShort[first] = k
	}
}

func TestIDMapValidationReadOnlyAndClose(t *testing.T) {
	emptyDir := filepath.Join(t.TempDir(), "nonexistent")
	if _, err := OpenIDMapReadOnly(emptyDir); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing readonly db, got %v", err)
	}
	if _, statErr := os.Stat(emptyDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("OpenIDMapReadOnly should not create directory, statErr=%v", statErr)
	}

	dataDir := filepath.Join(t.TempDir(), "data")
	m, err := OpenIDMap(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.ResolveOrCreate("invalid_kind", "abc"); err == nil {
		t.Fatal("expected error for invalid kind")
	}
	if _, err := m.ResolveOrCreate(IDKindUser, "   "); err == nil {
		t.Fatal("expected error for empty openid")
	}
	if _, _, ok := m.LookupOpenID("123456789"); ok {
		t.Fatal("expected false for OneBot-style QQ number")
	}
	if _, _, ok := m.LookupOpenID("81000000001"); ok {
		t.Fatal("expected false for 810 reserved wechat range")
	}
	if _, _, ok := m.LookupOpenID("80099999999"); ok {
		t.Fatal("expected false for unallocated 800 short_id")
	}

	shortID, err := m.ResolveOrCreate(IDKindUser, "READONLY_TEST_USER")
	if err != nil {
		t.Fatal(err)
	}

	ro, err := OpenIDMapReadOnly(dataDir)
	if err != nil {
		t.Fatalf("OpenIDMapReadOnly failed: %v", err)
	}
	if _, err := ro.ResolveOrCreate(IDKindUser, "NEW_USER"); err == nil {
		t.Fatal("expected error when writing via read-only IDMap")
	}
	if k, oid, ok := ro.LookupOpenID(shortID); !ok || k != IDKindUser || oid != "READONLY_TEST_USER" {
		t.Fatalf("read-only LookupOpenID mismatch: ok=%v k=%q oid=%q", ok, k, oid)
	}
	if err := ro.Close(); err != nil {
		t.Fatalf("ro.Close failed: %v", err)
	}

	// 幂等关闭与关闭后安全拒绝。
	if err := m.Close(); err != nil {
		t.Fatalf("m.Close failed: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("second m.Close failed: %v", err)
	}
	if _, err := m.ResolveOrCreate(IDKindUser, "AFTER_CLOSE"); !errors.Is(err, entity.ErrClosed) {
		t.Fatalf("expected ErrClosed after Close, got %v", err)
	}
	if _, _, ok := m.LookupOpenID(shortID); ok {
		t.Fatal("expected LookupOpenID=false after Close")
	}

	// 写库关闭后冷打开只读实例：验证已知短号命中与并发查询未知短号无竞态。
	roCold, err := OpenIDMapReadOnly(dataDir)
	if err != nil {
		t.Fatalf("OpenIDMapReadOnly after Close failed: %v", err)
	}
	defer roCold.Close()

	if k, oid, ok := roCold.LookupOpenID(shortID); !ok || k != IDKindUser || oid != "READONLY_TEST_USER" {
		t.Fatalf("cold read-only LookupOpenID mismatch: ok=%v k=%q oid=%q", ok, k, oid)
	}
	var coldWG sync.WaitGroup
	for i := 0; i < 16; i++ {
		coldWG.Add(1)
		go func(idx int) {
			defer coldWG.Done()
			if idx%2 == 0 {
				if _, _, ok := roCold.LookupOpenID("80099999999"); ok {
					t.Errorf("expected unallocated short_id lookup=false")
				}
			} else {
				if k, oid, ok := roCold.LookupOpenID(shortID); !ok || k != IDKindUser || oid != "READONLY_TEST_USER" {
					t.Errorf("concurrent cold lookup mismatch: ok=%v k=%q oid=%q", ok, k, oid)
				}
			}
		}(i)
	}
	coldWG.Wait()
}
