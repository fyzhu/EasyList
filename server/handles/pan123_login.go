package handles

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
	"github.com/go-resty/resty/v2"
	"github.com/google/uuid"
	"github.com/skip2/go-qrcode"
)

const pan123LoginURL = "https://user.123pan.cn"
const pan123SessionLifetime = 3 * time.Minute

type pan123Session struct {
	mu       sync.Mutex
	client   *resty.Client
	loginID  string
	qrID     string
	expires  time.Time
	finished bool
}

var pan123Sessions = struct {
	sync.Mutex
	items map[string]*pan123Session
}{items: make(map[string]*pan123Session)}

type pan123LoginResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		URL       string `json:"url"`
		UniID     string `json:"uniID"`
		Status    int    `json:"loginStatus"`
		Platform  int    `json:"scanPlatform"`
		LoginType int    `json:"login_type"`
		Token     string `json:"token"`
	} `json:"data"`
}

func pan123QRPayload(raw, id string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil ||
		(u.Hostname() != "yun.123pan.cn" && u.Hostname() != "www.123pan.com") ||
		(u.Port() != "" && u.Port() != "443") || id == "" || len(id) > 256 {
		return "", errors.New("invalid 123 cloud QR response")
	}
	q := u.Query()
	q.Set("env", "production")
	q.Set("uniID", id)
	q.Set("source", "123pan")
	q.Set("type", "login")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func pan123Request(c *gin.Context, s *pan123Session, path string, query map[string]string) (*pan123LoginResponse, error) {
	var result pan123LoginResponse
	resp, err := s.client.R().
		SetContext(c.Request.Context()).
		SetHeaders(map[string]string{
			"Origin":      pan123LoginURL,
			"Referer":     pan123LoginURL + "/centerlogin",
			"platform":    "web",
			"app-version": "132",
			"LoginUuid":   s.loginID,
		}).
		SetQueryParams(query).
		SetResult(&result).
		Get(pan123LoginURL + path)
	if err != nil {
		return nil, err
	}
	if resp.IsError() {
		return nil, fmt.Errorf("123 cloud login request failed (HTTP %d)", resp.StatusCode())
	}
	return &result, nil
}

func Pan123LoginQRCode(c *gin.Context) {
	s := &pan123Session{client: base.NewRestyClient(), loginID: uuid.NewString()}
	s.client.SetTimeout(15 * time.Second)
	result, err := pan123Request(c, s, "/api/user/qr-code/generate", nil)
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	if result.Code != 0 {
		common.ErrorStrResp(c, "123 cloud QR request failed", 500)
		return
	}
	payload, err := pan123QRPayload(result.Data.URL, result.Data.UniID)
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	png, err := qrcode.Encode(payload, qrcode.Medium, 320)
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	s.qrID = result.Data.UniID
	s.expires = time.Now().Add(pan123SessionLifetime)
	id := uuid.NewString()
	pan123Sessions.Lock()
	for key, existing := range pan123Sessions.items {
		if time.Now().After(existing.expires) {
			delete(pan123Sessions.items, key)
		}
	}
	if len(pan123Sessions.items) >= 100 {
		pan123Sessions.Unlock()
		common.ErrorStrResp(c, "too many active 123 cloud login sessions", 429)
		return
	}
	pan123Sessions.items[id] = s
	pan123Sessions.Unlock()
	common.SuccessResp(c, gin.H{"token": id, "qr": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)})
}

func Pan123LoginStatus(c *gin.Context) {
	id := c.Query("token")
	if _, err := uuid.Parse(id); err != nil {
		common.ErrorStrResp(c, "invalid login session", 400)
		return
	}
	pan123Sessions.Lock()
	s := pan123Sessions.items[id]
	pan123Sessions.Unlock()
	if s == nil {
		common.SuccessResp(c, gin.H{"status": "expired"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished || time.Now().After(s.expires) {
		pan123RemoveSession(id)
		common.SuccessResp(c, gin.H{"status": "expired"})
		return
	}
	result, err := pan123Request(c, s, "/api/user/qr-code/result", map[string]string{
		"uniID": s.qrID, "remember": "true", "gray": "true",
	})
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	if result.Code != 0 && result.Code != 200 {
		common.ErrorStrResp(c, "123 cloud login request failed", 500)
		return
	}
	status := result.Data.Status
	if result.Code == 200 {
		status = 3
	}
	switch status {
	case 0, 1:
		common.SuccessResp(c, gin.H{"status": "waiting"})
	case 3:
		if result.Data.Platform == 4 || result.Data.LoginType == 4 {
			pan123RemoveSession(id)
			s.finished = true
			common.ErrorStrResp(c, "use the 123 cloud app rather than WeChat to scan", 400)
			return
		}
		if strings.TrimSpace(result.Data.Token) == "" {
			common.ErrorStrResp(c, "123 cloud login returned no token", 500)
			return
		}
		s.finished = true
		pan123RemoveSession(id)
		common.SuccessResp(c, gin.H{"status": "success", "credential": result.Data.Token})
	case 2, 4:
		s.finished = true
		pan123RemoveSession(id)
		common.SuccessResp(c, gin.H{"status": "expired"})
	default:
		common.ErrorStrResp(c, "unrecognized 123 cloud login status", 500)
	}
}

func pan123RemoveSession(id string) {
	pan123Sessions.Lock()
	delete(pan123Sessions.items, id)
	pan123Sessions.Unlock()
}
