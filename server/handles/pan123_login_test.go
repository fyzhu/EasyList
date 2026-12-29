package handles

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-resty/resty/v2"
	"github.com/google/uuid"
)

type pan123Transport func(*http.Request) (*http.Response, error)

func (f pan123Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestPan123QRPayload(t *testing.T) {
	raw, err := pan123QRPayload("https://yun.123pan.cn/wx-app-login.html", "test-id")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Query().Get("uniID") != "test-id" || u.Query().Get("type") != "login" {
		t.Fatalf("invalid QR payload: %s (%v)", raw, err)
	}
	for _, invalid := range []string{"http://yun.123pan.cn/", "https://evil.example/", "https://yun.123pan.cn.evil.example/"} {
		if _, err := pan123QRPayload(invalid, "id"); err == nil {
			t.Fatalf("accepted unsafe URL: %s", invalid)
		}
	}
}

func TestPan123LoginStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name       string
		body       string
		wantStatus string
		wantToken  string
	}{
		{"waiting", `{"code":0,"data":{"loginStatus":0}}`, "waiting", ""},
		{"scanned", `{"code":0,"data":{"loginStatus":1}}`, "waiting", ""},
		{"expired", `{"code":0,"data":{"loginStatus":4}}`, "expired", ""},
		{"success", `{"code":200,"data":{"loginStatus":3,"token":"test-token"}}`, "success", "test-token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := uuid.NewString()
			client := resty.New()
			client.SetTransport(pan123Transport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Query().Get("uniID") != "private-id" || r.Header.Get("LoginUuid") != "login-id" {
					t.Error("missing provider session parameters")
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(tt.body)), Request: r}, nil
			}))
			pan123Sessions.Lock()
			pan123Sessions.items[id] = &pan123Session{client: client, loginID: "login-id", qrID: "private-id", expires: time.Now().Add(time.Minute)}
			pan123Sessions.Unlock()
			t.Cleanup(func() { pan123RemoveSession(id) })

			poll := func() (string, string) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodGet, "/?token="+id, nil)
				Pan123LoginStatus(c)
				var response struct {
					Data struct {
						Status     string `json:"status"`
						Credential string `json:"credential"`
					} `json:"data"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
					t.Fatal(err)
				}
				return response.Data.Status, response.Data.Credential
			}
			status, token := poll()
			if status != tt.wantStatus || token != tt.wantToken {
				t.Fatalf("got status %q and token %q", status, token)
			}
			if status == "success" || status == "expired" {
				status, token = poll()
				if status != "expired" || token != "" {
					t.Fatal("finished session was reusable")
				}
			}
		})
	}
}
