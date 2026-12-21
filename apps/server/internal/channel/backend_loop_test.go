package channel

import (
	"testing"

	"autoai/agent/internal/agentloop"
)

// P78-B：backend.go 拆分出 backend_loop.go（agentLoopBackend 整块）后，
// 提示文本解析抽成 agentLoopPromptText，便于单测直接覆盖；
// 同时固定 agentLoopBackend 仍然是 sessionBackend 实现。
func TestAgentLoopPromptText(t *testing.T) {
	for _, tc := range []struct {
		name string
		job  string
		body []byte
		want string
	}{
		{name: "uses job text and trims spaces", job: "  你好  ", want: "你好"},
		{name: "falls back to payload text", body: []byte(`{"text":"  from payload "}`), want: "from payload"},
		{name: "job text wins over payload", job: "queue", body: []byte(`{"text":"payload"}`), want: "queue"},
		{name: "both empty", want: ""},
		{name: "payload without text keeps raw fallback", body: []byte(`{"images":["a.png"]}`), want: `{"images":["a.png"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := agentLoopPromptText(promptRun{Job: PromptJob{Text: tc.job}, Payload: tc.body})
			if got != tc.want {
				t.Fatalf("agentLoopPromptText = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAgentLoopBackendSatisfiesSessionBackend(t *testing.T) {
	var _ sessionBackend = (*agentLoopBackend)(nil)
	if got := (&agentLoopBackend{}).Protocol(); got != backendProtocolLoop {
		t.Fatalf("protocol = %q, want %q", got, backendProtocolLoop)
	}
	if (&agentLoopBackend{}).Alive() {
		t.Fatal("empty backend must not be alive")
	}
	if err := (&agentLoopBackend{}).Steer("hi"); err != agentloop.ErrSteerInactive {
		t.Fatalf("steer err = %v, want ErrSteerInactive", err)
	}
}
