package handles

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	driver115 "github.com/SheltonZhu/115driver/pkg/driver"
	"github.com/gin-gonic/gin"
	"github.com/go-resty/resty/v2"
	"github.com/google/uuid"
)

type pan115Transport func(*http.Request) (*http.Response, error)

func (f pan115Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func pan115TestClient(t *testing.T, statusBody, loginBody string) *driver115.Pan115Client {
	t.Helper()
	client := resty.New()
	client.SetTransport(pan115Transport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.String() {
		case driver115.ApiQrcodeToken:
			body = statusBody
		default:
			switch r.URL.Path {
			case "/get/status/":
				if r.URL.Query().Get("uid") != "provider-uid" || r.URL.Query().Get("sign") != "provider-sign" {
					t.Error("provider session parameters missing")
				}
				body = statusBody
			case "/app/1.0/tv/1.0/login/qrcode":
				if err := r.ParseForm(); err != nil || r.Form.Get("account") != "provider-uid" {
					t.Error("provider login parameters missing")
				}
				body = loginBody
			default:
				t.Errorf("unexpected provider request: %s", r.URL.Path)
				body = `{}`
			}
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	}))
	return driver115.New(driver115.WithRestyClient(client))
}

type pan115TestResponse struct {
	Code int `json:"code"`
	Data struct {
		Status     string `json:"status"`
		Credential string `json:"credential"`
		Token      string `json:"token"`
		QR         string `json:"qr"`
		ExpiresIn  int    `json:"expires_in"`
	} `json:"data"`
}

func pan115ReadResponse(t *testing.T, w *httptest.ResponseRecorder) pan115TestResponse {
	t.Helper()
	var response pan115TestResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response
}

func TestPan115StartQRCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name string
		body string
		code int
	}{
		{"valid", `{"state":1,"data":{"qrcode":"https://115.com/scan?code=example","uid":"uid","sign":"sign","time":42}}`, 200},
		{"untrusted URL", `{"state":1,"data":{"qrcode":"https://example.com/","uid":"uid","sign":"sign","time":42}}`, 500},
		{"missing session", `{"state":1,"data":{"qrcode":"https://115.com/scan","time":42}}`, 500},
		{"provider error", `{"state":0,"code":99}`, 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			pan115StartQRCode(c, pan115TestClient(t, tt.body, ""))
			response := pan115ReadResponse(t, w)
			if response.Code != tt.code {
				t.Fatalf("got code %d, want %d", response.Code, tt.code)
			}
			if tt.code == 200 {
				t.Cleanup(func() { pan115RemoveSession(response.Data.Token) })
				if _, err := uuid.Parse(response.Data.Token); err != nil ||
					!strings.HasPrefix(response.Data.QR, "data:image/png;base64,") ||
					response.Data.ExpiresIn != 120 {
					t.Fatal("invalid QR login response")
				}
			}
		})
	}
}

func TestPan115LoginStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name       string
		statusBody string
		loginBody  string
		wantCode   int
		wantStatus string
		wantCookie string
	}{
		{"waiting", `{"state":1,"data":{"status":0}}`, "", 200, "waiting", ""},
		{"scanned", `{"state":1,"data":{"status":1}}`, "", 200, "waiting", ""},
		{"expired", `{"state":1,"data":{"status":-1}}`, "", 200, "expired", ""},
		{"cancelled", `{"state":1,"data":{"status":-2}}`, "", 200, "expired", ""},
		{"provider expiry", `{"state":0,"code":40199002}`, "", 200, "expired", ""},
		{"success", `{"state":1,"data":{"status":2}}`, `{"state":1,"data":{"cookie":{"UID":"u","CID":"c","SEID":"s","KID":"k"}}}`, 200, "success", "UID=u;CID=c;SEID=s;KID=k"},
		{"missing cookie", `{"state":1,"data":{"status":2}}`, `{"state":1,"data":{"cookie":{"UID":"u"}}}`, 500, "", ""},
		{"unknown status", `{"state":1,"data":{"status":42}}`, "", 500, "", ""},
		{"provider error", `{"state":0,"code":99}`, "", 500, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := uuid.NewString()
			pan115Sessions.Lock()
			pan115Sessions.items[id] = &pan115Session{
				client:  pan115TestClient(t, tt.statusBody, tt.loginBody),
				qr:      &driver115.QRCodeSession{UID: "provider-uid", Sign: "provider-sign", Time: 42},
				expires: time.Now().Add(time.Minute),
			}
			pan115Sessions.Unlock()
			t.Cleanup(func() { pan115RemoveSession(id) })
			poll := func() pan115TestResponse {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodGet, "/?token="+id, nil)
				Pan115LoginStatus(c)
				return pan115ReadResponse(t, w)
			}
			response := poll()
			if response.Code != tt.wantCode || response.Data.Status != tt.wantStatus || response.Data.Credential != tt.wantCookie {
				t.Fatalf("unexpected response: code %d, status %q", response.Code, response.Data.Status)
			}
			if tt.wantStatus == "success" || tt.wantStatus == "expired" {
				if next := poll(); next.Code != 200 || next.Data.Status != "expired" || next.Data.Credential != "" {
					t.Fatal("finished session was reusable")
				}
			}
		})
	}
}

func TestPan115ExpiresWhilePolling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := resty.New()
	called := false
	session := &pan115Session{
		qr:      &driver115.QRCodeSession{UID: "uid", Sign: "sign", Time: 42},
		expires: time.Now().Add(time.Minute),
	}
	client.SetTransport(pan115Transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/get/status/" {
			t.Error("expired session attempted credential exchange")
		}
		called = true
		session.expires = time.Now().Add(-time.Second)
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"state":1,"data":{"status":2}}`)),
			Request:    r,
		}, nil
	}))
	session.client = driver115.New(driver115.WithRestyClient(client))
	id := uuid.NewString()
	pan115Sessions.Lock()
	pan115Sessions.items[id] = session
	pan115Sessions.Unlock()
	t.Cleanup(func() { pan115RemoveSession(id) })
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/?token="+id, nil)
	Pan115LoginStatus(c)
	response := pan115ReadResponse(t, w)
	if !called || response.Code != 200 || response.Data.Status != "expired" {
		t.Fatal("session was not expired after polling")
	}
}
