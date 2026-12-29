package _123

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/go-resty/resty/v2"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestFileListResponse(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		wantCount int
		wantError bool
	}{
		{"files", 200, `{"code":0,"data":{"InfoList":[{"FileName":"example","FileId":1}],"Total":1,"Next":"-1"}}`, 1, false},
		{"empty", 200, `{"code":0,"data":{"InfoList":[],"Total":0,"Next":"-1"}}`, 0, false},
		{"invalid html", 200, `<html>not an api</html>`, 0, true},
		{"missing code", 200, `{"data":{"InfoList":[]}}`, 0, true},
		{"missing file list", 200, `{"code":0,"data":{}}`, 0, true},
		{"http error", 404, `{"code":0,"data":{"InfoList":[]}}`, 0, true},
		{"expired token", 401, `{"code":401,"message":"expired"}`, 0, true},
	}
	original := base.RestyClient
	t.Cleanup(func() { base.RestyClient = original })
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := resty.New()
			client.SetTransport(testTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "api.123panapi.com" || req.URL.Path != "/b/api/file/list/new" {
					t.Errorf("unexpected API endpoint: %s", req.URL.Host+req.URL.Path)
				}
				return &http.Response{StatusCode: tt.status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(tt.body)), Request: req}, nil
			}))
			base.RestyClient = client
			driver := &Pan123{}
			files, err := driver.getFiles(context.Background(), "0", "root")
			if (err != nil) != tt.wantError {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tt.wantError && len(files) != tt.wantCount {
				t.Fatalf("got %d files, want %d", len(files), tt.wantCount)
			}
		})
	}
}
