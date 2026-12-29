package handles

import (
	"net/http"
	"regexp"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
)

// Aliyun Drive QR code login through the official OpenList token service, which
// is also what the AliyundriveOpen driver uses to renew tokens. It is proxied by
// the server because the service relies on cookies that browsers would block.
const (
	aliyunTokenServiceURL = "https://api.oplist.org/alicloud"
	aliyunQRCodeURL       = "https://openapi.alipan.com/oauth/qrcode/"
)

var aliyunSidPattern = regexp.MustCompile(`^[A-Za-z0-9]+$`)

func AliyunLoginQRCode(c *gin.Context) {
	var resp struct {
		Text string `json:"text"`
		Sid  string `json:"sid"`
	}
	_, err := base.RestyClient.R().
		SetContext(c.Request.Context()).
		SetQueryParams(map[string]string{"driver_txt": "alicloud_qr", "server_use": "true"}).
		ForceContentType("application/json").
		SetResult(&resp).
		SetError(&resp).
		Get(aliyunTokenServiceURL + "/requests")
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	if resp.Sid == "" {
		common.ErrorStrResp(c, "failed to get aliyun qrcode: "+resp.Text, 500)
		return
	}
	// For this service `text` is the URL of the QR code image.
	common.SuccessResp(c, gin.H{"token": resp.Sid, "qr": resp.Text})
}

func AliyunLoginStatus(c *gin.Context) {
	sid := c.Query("token")
	if !aliyunSidPattern.MatchString(sid) {
		common.ErrorStrResp(c, "invalid token", 400)
		return
	}
	var state struct {
		Status string `json:"status"`
	}
	_, err := base.RestyClient.R().
		SetContext(c.Request.Context()).
		ForceContentType("application/json").
		SetResult(&state).
		Get(aliyunQRCodeURL + sid + "/status")
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	switch state.Status {
	case "WaitLogin", "ScanSuccess":
		common.SuccessResp(c, gin.H{"status": "waiting"})
	case "QRCodeExpired":
		common.SuccessResp(c, gin.H{"status": "expired"})
	case "LoginSuccess":
		var token struct {
			RefreshToken string `json:"refresh_token"`
			Text         string `json:"text"`
		}
		_, err := base.RestyClient.R().
			SetContext(c.Request.Context()).
			SetCookies([]*http.Cookie{
				{Name: "driver_txt", Value: "alicloud_qr"},
				{Name: "server_use", Value: "true"},
			}).
			SetQueryParams(map[string]string{"code": sid, "server_use": "true"}).
			ForceContentType("application/json").
			SetResult(&token).
			SetError(&token).
			Get(aliyunTokenServiceURL + "/callback")
		if err != nil {
			common.ErrorResp(c, err, 500)
			return
		}
		if token.RefreshToken == "" {
			common.ErrorStrResp(c, "failed to get aliyun token: "+token.Text, 500)
			return
		}
		common.SuccessResp(c, gin.H{"status": "success", "credential": token.RefreshToken})
	default:
		common.ErrorStrResp(c, "aliyun login failed: "+state.Status, 500)
	}
}
