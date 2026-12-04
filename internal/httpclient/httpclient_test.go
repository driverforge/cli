package httpclient

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewSetsVersionedUserAgent(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("User-Agent")
	}))
	defer srv.Close()

	resp, err := New(time.Second).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !strings.HasPrefix(got, "driverforge-cli/") || !strings.Contains(got, " (") || got != UserAgent() {
		t.Fatalf("User-Agent = %q, want %q", got, UserAgent())
	}
}

func TestTransportKeepsExplicitUserAgentAndDoesNotMutate(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("User-Agent")
	}))
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	resp, err := (&http.Client{Transport: Transport(nil)}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if req.Header.Get("User-Agent") != "" {
		t.Fatal("caller's request was mutated")
	}

	req, _ = http.NewRequest(http.MethodGet, srv.URL, nil)
	req.Header.Set("User-Agent", "custom/1")
	resp, err = (&http.Client{Transport: Transport(nil)}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got != "custom/1" {
		t.Fatalf("User-Agent = %q, want custom/1", got)
	}
}

// isCheckedSource reports whether path is a non-test Go file the bypass check
// should read.
func isCheckedSource(d fs.DirEntry, path string, allowed map[string]bool) bool {
	if d.IsDir() || allowed[path] {
		return false
	}
	return strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")
}

// Every outgoing client must come from this package, or releases lose the
// version signal. The agent client talks to a controller on the local network,
// not to Driverforge, and pins its own TLS transport.
func TestNoClientBypassesThisPackage(t *testing.T) {
	allowed := map[string]bool{
		filepath.Join("..", "httpclient", "httpclient.go"): true,
		filepath.Join("..", "agent", "client.go"):          true,
	}
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || !isCheckedSource(d, path, allowed) {
			return err
		}
		src, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		for _, banned := range []string{"http.Client{", "http.DefaultClient", "http.Get(", "http.Post("} {
			if strings.Contains(string(src), banned) {
				t.Errorf("%s uses %s; build the client with httpclient.New so it sends the versioned User-Agent", path, banned)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
