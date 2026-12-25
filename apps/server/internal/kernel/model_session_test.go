package kernel

import (
	"testing"

	"autoai/agent/internal/common/config"
)

func TestSessionModelExportsBinding(t *testing.T) {
	k := &Kernel{defaultModel: config.Model{Protocol: "openai", BaseURL: "https://d.test/", Model: "d-1", APIKey: "dk"}}
	got, err := k.SessionModel(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := RuntimeModel{Protocol: "openai", BaseURL: "https://d.test", Name: "d-1", APIKey: "dk"}
	if got != want {
		t.Fatalf("default got=%+v want=%+v", got, want)
	}
	got, err = k.SessionModel(map[string]string{
		KeyModelProtocol:  "anthropic",
		KeyModelBaseURL:   "https://a.test",
		KeyModel:          "m-1",
		KeyModelAPIKey:    "k-1",
		KeyModelAuthToken: "t-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	want = RuntimeModel{Protocol: "anthropic", BaseURL: "https://a.test", Name: "m-1", APIKey: "k-1", AuthToken: "t-1"}
	if got != want {
		t.Fatalf("override got=%+v want=%+v", got, want)
	}
}
