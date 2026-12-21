package translate

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"regexp"
)

// Some engines number a reply's tool calls from the start in every reply (call_1, functions.read:0), so the same id
// comes back turn after turn. Claude Code pairs calls and results by id over the whole conversation: it drops the second
// call_1 and its result, and the model, never seeing the result, asks again without end. So each such id is made unique
// on its way out, and turned back on its way in: the engine sees exactly what it wrote, and its prompt cache still fits.

var (
	numbered = regexp.MustCompile(`("id"\s*:\s*")((?:call_|toolu_|tool_|functions\.[\w.-]+:)?\d{1,4})(")`)
	made     = regexp.MustCompile(`("(?:id|tool_use_id|tool_call_id|call_id)"\s*:\s*")([\w.:-]*?)_sy[0-9a-f]{10}(")`)
	calls    = [][]byte{[]byte("tool_calls"), []byte("tool_use"), []byte("function_call")}
)

// UniqueIDs gives each numbered tool call in a piece of an answer an id of its own.
func UniqueIDs(data []byte) []byte {
	some := false
	for _, c := range calls {
		some = some || bytes.Contains(data, c)
	}
	if !some {
		return data
	}
	return numbered.ReplaceAllFunc(data, func(m []byte) []byte {
		b := make([]byte, 5)
		rand.Read(b)
		return append(append(append([]byte{}, m[:len(m)-1]...), "_sy"+hex.EncodeToString(b)...), '"')
	})
}

// OwnIDs turns the ids in a request back into the engine's own.
func OwnIDs(data []byte) []byte {
	if !bytes.Contains(data, []byte("_sy")) {
		return data
	}
	return made.ReplaceAll(data, []byte("$1$2$3"))
}
