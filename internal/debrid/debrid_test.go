package debrid

import (
	"net/http"
	"testing"
)

func TestLinkRequestKeepsSecretsOutOfURL(t *testing.T) {
	const raw = "https://example.com/video?key=abc&v=2"
	req, err := linkRequest(t.Context(), "https://example.org/api", "secret", raw)
	if err != nil {
		t.Fatal(err)
	}
	if req.URL.RawQuery != "" || req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer secret" || req.PostFormValue("link") != raw {
		t.Fatal("invalid link request")
	}
}
