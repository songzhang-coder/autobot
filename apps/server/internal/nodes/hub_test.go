package nodes

import (
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"

	"github.com/gorilla/websocket"
)

// TestConnLimits 校验 Hub 连接上限（S10 / M5.7）：
//   - 默认每节点 4 / 实例 1000：同节点第 5 条连接被拒；
//   - 断开（RemoveIfCurrent）后名额释放；
//   - 被替换的旧连接在清理时也释放名额（重连短暂占两条，不泄漏）；
//   - 实例总上限触发；
//   - 同一 Conn 重复 Register 不重复占名额。
func TestConnLimits(t *testing.T) {
	t.Run("默认每节点4条第5条被拒", func(t *testing.T) {
		if DefaultMaxConnsPerNode != 4 || DefaultMaxConnsTotal != 1000 {
			t.Fatalf("defaults = %d/%d, want 4/1000", DefaultMaxConnsPerNode, DefaultMaxConnsTotal)
		}
		h := NewHub()
		conns := make([]*recordingConn, 0, 4)
		for i := 0; i < 4; i++ {
			c := &recordingConn{}
			conns = append(conns, c)
			if _, ok := h.TryRegister("node-a", "tok", "fixture-token", c); !ok {
				t.Fatalf("conn %d rejected, want accepted", i+1)
			}
		}
		if _, ok := h.TryRegister("node-a", "tok", "fixture-token", &recordingConn{}); ok {
			t.Fatal("5th conn on same node accepted, want rejected")
		}
		// 其他节点不受影响。
		if _, ok := h.TryRegister("node-b", "tok", "fixture-token", &recordingConn{}); !ok {
			t.Fatal("other node rejected while node-a is full")
		}
		// 断开最后一条（当前连接）后名额释放。
		if !h.RemoveIfCurrent("node-a", conns[3]) {
			t.Fatal("RemoveIfCurrent(current) = false, want true")
		}
		if _, ok := h.TryRegister("node-a", "tok", "fixture-token", &recordingConn{}); !ok {
			t.Fatal("conn after disconnect rejected, want accepted (slot released)")
		}
	})

	t.Run("被替换旧连接清理时释放名额", func(t *testing.T) {
		h := NewHub()
		first := &recordingConn{}
		if _, ok := h.TryRegister("node-r", "tok", "fixture-token", first); !ok {
			t.Fatal("first register rejected")
		}
		second := &recordingConn{}
		old, ok := h.TryRegister("node-r", "tok", "fixture-token", second)
		if !ok {
			t.Fatal("second register rejected")
		}
		if old != first {
			t.Fatal("replacement did not return old conn")
		}
		// 旧连接稍后退出读循环：RemoveIfCurrent 返回 false（已不是当前连接），但必须释放名额。
		if h.RemoveIfCurrent("node-r", first) {
			t.Fatal("RemoveIfCurrent(replaced old) = true, want false")
		}
		if h.ActiveConns("node-r") != 1 {
			t.Fatalf("active conns = %d, want 1 after old released", h.ActiveConns("node-r"))
		}
		if h.TotalConns() != 1 {
			t.Fatalf("total conns = %d, want 1", h.TotalConns())
		}
		// 同一 Conn 重复 Register 不重复占名额。
		_, _ = h.TryRegister("node-r", "tok", "fixture-token", second)
		if h.ActiveConns("node-r") != 1 {
			t.Fatalf("active conns after re-register same conn = %d, want 1", h.ActiveConns("node-r"))
		}
	})

	t.Run("实例总上限触发", func(t *testing.T) {
		h := NewHubWithLimits(4, 2)
		c1 := &recordingConn{}
		if _, ok := h.TryRegister("node-1", "tok", "fixture-token", c1); !ok {
			t.Fatal("node-1 rejected")
		}
		if _, ok := h.TryRegister("node-2", "tok", "fixture-token", &recordingConn{}); !ok {
			t.Fatal("node-2 rejected")
		}
		if _, ok := h.TryRegister("node-3", "tok", "fixture-token", &recordingConn{}); ok {
			t.Fatal("3rd node accepted, want rejected by total limit")
		}
		if h.TotalConns() != 2 {
			t.Fatalf("total conns = %d, want 2", h.TotalConns())
		}
		if !h.RemoveIfCurrent("node-1", c1) {
			t.Fatal("remove node-1 = false")
		}
		if _, ok := h.TryRegister("node-3", "tok", "fixture-token", &recordingConn{}); !ok {
			t.Fatal("node-3 rejected after slot released")
		}
	})

	t.Run("非正数上限回退默认", func(t *testing.T) {
		h := NewHubWithLimits(0, -5)
		if h.MaxConnsPerNode() != DefaultMaxConnsPerNode || h.MaxConnsTotal() != DefaultMaxConnsTotal {
			t.Fatalf("limits = %d/%d, want defaults", h.MaxConnsPerNode(), h.MaxConnsTotal())
		}
	})
}

// TestConnLimitRejectWS 校验 WS 握手超限：回 node.reject{code:"too_many_connections"} 并以 1008 关闭，
// 断开后名额释放可再次连接。
func TestConnLimitRejectWS(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20, MaxConnsPerNode: 1, MaxConnsTotal: 4})
	first, resp, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial first: %v (resp=%v)", err, resp)
	}
	writeFrame(t, first, helloEnvelope(e.nodeID, defaultHelloData()))
	if welcome := readFrame(t, first, 2*time.Second); welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("first conn type = %s, want node.welcome", welcome.Type)
	}

	second, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial second: %v", err)
	}
	defer second.Close()
	writeFrame(t, second, helloEnvelope(e.nodeID, defaultHelloData()))

	rejected := false
	var closeCode int
	_ = second.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		kind, raw, rerr := second.ReadMessage()
		if rerr != nil {
			var ce *websocket.CloseError
			if asCloseError(rerr, &ce) {
				closeCode = ce.Code
			}
			break
		}
		if kind != websocket.TextMessage {
			continue
		}
		env, derr := v2proto.Decode(raw)
		if derr != nil {
			continue
		}
		if env.Type == v2proto.MsgNodeReject {
			code, _ := env.Data["code"].(string)
			msg, _ := env.Data["message"].(string)
			if code == "too_many_connections" && msg != "" {
				rejected = true
			}
		}
	}
	if !rejected {
		t.Fatal("no node.reject with code=too_many_connections observed")
	}
	if closeCode != 1008 {
		t.Fatalf("close code = %d, want 1008", closeCode)
	}

	// 断开第一条后名额释放；等待清理完成后重连成功。
	_ = first.Close()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		probe := &recordingConn{}
		if _, ok := e.m.hub.TryRegister(e.nodeID, e.tokenID, "fixture-token", probe); ok {
			// 只探测会占名额，随即释放。
			e.m.hub.RemoveIfCurrent(e.nodeID, probe)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	third, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial third: %v", err)
	}
	defer third.Close()
	writeFrame(t, third, helloEnvelope(e.nodeID, defaultHelloData()))
	if welcome := readFrame(t, third, 5*time.Second); welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("after disconnect, third conn type = %s, want node.welcome", welcome.Type)
	}
}
