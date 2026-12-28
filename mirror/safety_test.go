package mirror

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPublicOnlyBlocksLoopback(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	defer s.Close()
	_, err := Mirror(context.Background(), s.URL, t.TempDir(), Options{PublicOnly: true})
	if !errors.Is(err, ErrPrivateAddress) {
		t.Fatalf("got %v, want ErrPrivateAddress", err)
	}
}

func TestFolderName(t *testing.T) {
	for _, bad := range []string{"", ".", ".."} {
		if _, err := FolderName(bad); err == nil {
			t.Errorf("FolderName(%q) accepted", bad)
		}
	}
	if got, _ := FolderName("../x"); got != ".._x" {
		t.Errorf("got %q", got)
	}
}
