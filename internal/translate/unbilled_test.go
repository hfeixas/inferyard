package translate

import "testing"

func TestUnbilled(t *testing.T) {
	const line = `x-anthropic-billing-header: cc_version=2.1.355.6b9; cc_entrypoint=sdk-cli;` // as Claude Code 2.1.355 sent it
	for _, c := range []struct{ name, in, want string }{
		{"a block of its own", `{"model":"m","system":[{"type":"text","text":"` + line + `"},{"type":"text","text":"You are <b> & more","cache_control":{"type":"ephemeral"}}],"max_tokens":5}`,
			`{"max_tokens":5,"model":"m","system":[{"cache_control":{"type":"ephemeral"},"text":"You are <b> & more","type":"text"}]}`},
		{"before other text", `{"system":[{"type":"text","text":"` + line + `\n\nYou are\nhere"}]}`, `{"system":[{"text":"You are\nhere","type":"text"}]}`},
		{"one text", `{"system":"` + line + `\nYou are here"}`, `{"system":"You are here"}`},
		{"nothing else", `{"system":[{"type":"text","text":"` + line + `"}]}`, `{"system":[]}`},
		{"somebody talks about it", `{"system":"You are here","messages":[{"role":"user","content":"What is x-anthropic-billing-header: for?"}]}`, ""},
		{"later in the instructions", `{"system":[{"type":"text","text":"You are"},{"type":"text","text":"` + line + `"}]}`, ""},
		{"none", `{"system":"You are here"}`, ""},
		{"no instructions", `{"messages":[{"role":"user","content":"` + line + `"}]}`, ""},
		{"not JSON", `{"system":"` + line, ""},
	} {
		want := c.want
		if want == "" {
			want = c.in // left word for word
		}
		if got := string(Unbilled([]byte(c.in))); got != want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, want)
		}
	}
}
