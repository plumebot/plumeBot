package main

import (
	"net"
	"strconv"
	"testing"
	"time"
)

func TestListenAdminPortRetryAndFallback(t *testing.T) {
	t.Run("起始端口短暂占用释放后原端口恢复不漂移", func(t *testing.T) {
		holder, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_, portStr, _ := net.SplitHostPort(holder.Addr().String())
		port, err := strconv.Atoi(portStr)
		if err != nil {
			_ = holder.Close()
			t.Fatal(err)
		}

		go func() {
			time.Sleep(60 * time.Millisecond)
			_ = holder.Close()
		}()

		l, addr := listenAdminPort(port, port+5, 6, 30*time.Millisecond)
		if l == nil {
			t.Fatalf("期望在重试窗口内绑定起始端口 %d", port)
		}
		defer l.Close()

		want := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		if addr != want {
			t.Fatalf("监听地址 = %q，期望保持起始端口 %q", addr, want)
		}
	})

	t.Run("起始端口持续占用时顺延下一个端口", func(t *testing.T) {
		holder, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Close()

		_, portStr, _ := net.SplitHostPort(holder.Addr().String())
		port, err := strconv.Atoi(portStr)
		if err != nil {
			t.Fatal(err)
		}

		l, addr := listenAdminPort(port, port+10, 2, 10*time.Millisecond)
		if l == nil {
			t.Fatalf("起始端口持续占用时应顺延到后续可用端口")
		}
		defer l.Close()

		heldAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		if addr == heldAddr {
			t.Fatalf("不应监听到仍被占用的地址 %q", addr)
		}
	})
}
