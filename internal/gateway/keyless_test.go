package gateway

import (
	"net/http"
	"strings"
	"testing"
)

func TestAKeylessClientLetsRequestsInWithoutAKey(t *testing.T) {
	y := newYard(t)
	if res, _ := y.send("GET", "/v1/models", "", "Authorization", ""); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without a keyless client: %d", res.StatusCode)
	}
	k, err := y.g.store.AddKeyless("lane", Limits{})
	if err != nil || !k.Keyless {
		t.Fatalf("add keyless: %+v, %v", k, err)
	}
	res, body := y.send("GET", "/v1/models", "", "Authorization", "")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `"data"`) {
		t.Fatalf("a keyless request: %d %s", res.StatusCode, body)
	}
	if res, _ := y.send("GET", "/v1/models", "", "Authorization", "Bearer no-key"); res.StatusCode != http.StatusOK {
		t.Fatalf("the no-key placeholder with a keyless client: %d", res.StatusCode)
	}
	if res, _ := y.send("GET", "/v1/models", "", "Authorization", "Bearer iy_wrong"); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a wrong key with a keyless client: %d", res.StatusCode)
	}
	if _, err := y.g.store.AddKeyless("another", Limits{}); err == nil {
		t.Fatal("a second keyless client was allowed")
	}
	if err := y.g.store.DropKey(k.ID); err != nil {
		t.Fatal(err)
	}
	if res, _ := y.send("GET", "/v1/models", "", "Authorization", ""); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("after removing the keyless client: %d", res.StatusCode)
	}
}
