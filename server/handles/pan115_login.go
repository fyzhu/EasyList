package handles

import (
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/server/common"
	driver115 "github.com/SheltonZhu/115driver/pkg/driver"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const pan115SessionLifetime = 2 * time.Minute

type pan115Session struct {
	mu       sync.Mutex
	client   *driver115.Pan115Client
	qr       *driver115.QRCodeSession
	expires  time.Time
	finished bool
}

var pan115Sessions = struct {
	sync.Mutex
	items map[string]*pan115Session
}{items: make(map[string]*pan115Session)}

func Pan115LoginQRCode(c *gin.Context) {
	client := driver115.New(driver115.UA())
	client.Client.SetTimeout(45 * time.Second)
	pan115StartQRCode(c, client)
}

func pan115StartQRCode(c *gin.Context, client *driver115.Pan115Client) {
	qr, err := client.QRCodeStart()
	if err != nil {
		common.ErrorStrResp(c, "failed to get 115 QR code", 500)
		return
	}
	qrURL, err := url.Parse(qr.QrcodeContent)
	if err != nil || qrURL.Scheme != "https" || qrURL.Hostname() != "115.com" ||
		qrURL.User != nil || (qrURL.Port() != "" && qrURL.Port() != "443") ||
		qr.UID == "" || qr.Sign == "" || qr.Time <= 0 {
		common.ErrorStrResp(c, "invalid 115 QR code response", 500)
		return
	}
	png, err := qr.QRCode()
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	now := time.Now()
	s := &pan115Session{
		client:  client,
		qr:      qr,
		expires: now.Add(pan115SessionLifetime),
	}
	id := uuid.NewString()
	pan115Sessions.Lock()
	for key, existing := range pan115Sessions.items {
		if now.After(existing.expires) {
			delete(pan115Sessions.items, key)
		}
	}
	if len(pan115Sessions.items) >= 100 {
		pan115Sessions.Unlock()
		common.ErrorStrResp(c, "too many active 115 login sessions", 429)
		return
	}
	pan115Sessions.items[id] = s
	pan115Sessions.Unlock()
	common.SuccessResp(c, gin.H{
		"token":      id,
		"qr":         "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		"expires_in": int(pan115SessionLifetime.Seconds()),
	})
}

func Pan115LoginStatus(c *gin.Context) {
	id := c.Query("token")
	if _, err := uuid.Parse(id); err != nil {
		common.ErrorStrResp(c, "invalid login session", 400)
		return
	}
	pan115Sessions.Lock()
	s := pan115Sessions.items[id]
	pan115Sessions.Unlock()
	if s == nil {
		common.SuccessResp(c, gin.H{"status": "expired"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished || time.Now().After(s.expires) {
		pan115RemoveSession(id)
		common.SuccessResp(c, gin.H{"status": "expired"})
		return
	}
	status, err := s.client.QRCodeStatus(s.qr)
	if time.Now().After(s.expires) {
		s.finished = true
		pan115RemoveSession(id)
		common.SuccessResp(c, gin.H{"status": "expired"})
		return
	}
	if errors.Is(err, driver115.ErrQrcodeExpired) {
		s.finished = true
		pan115RemoveSession(id)
		common.SuccessResp(c, gin.H{"status": "expired"})
		return
	}
	if err != nil {
		common.ErrorStrResp(c, "failed to check 115 QR code", 500)
		return
	}
	switch {
	case status.IsWaiting(), status.IsScanned():
		common.SuccessResp(c, gin.H{"status": "waiting"})
	case status.IsExpired(), status.IsCanceled():
		s.finished = true
		pan115RemoveSession(id)
		common.SuccessResp(c, gin.H{"status": "expired"})
	case status.IsAllowed():
		credential, err := s.client.QRCodeLoginWithApp(s.qr, driver115.LoginAppTV)
		if err != nil {
			common.ErrorStrResp(c, "failed to complete 115 login", 500)
			return
		}
		if strings.TrimSpace(credential.UID) == "" || strings.TrimSpace(credential.CID) == "" ||
			strings.TrimSpace(credential.SEID) == "" {
			common.ErrorStrResp(c, "115 login returned incomplete credentials", 500)
			return
		}
		s.finished = true
		pan115RemoveSession(id)
		common.SuccessResp(c, gin.H{"status": "success", "credential": credential.Cookie()})
	default:
		common.ErrorStrResp(c, "unrecognized 115 QR login status", 500)
	}
}

func pan115RemoveSession(id string) {
	pan115Sessions.Lock()
	delete(pan115Sessions.items, id)
	pan115Sessions.Unlock()
}
