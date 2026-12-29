package handles

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
	"github.com/go-resty/resty/v2"
	"github.com/google/uuid"
	"github.com/skip2/go-qrcode"
)

// Quark web QR code login. It is proxied by the server because browsers can
// neither call these endpoints cross-origin nor read the resulting cookies.
const (
	quarkLoginClientID = "532"
	quarkTokenURL      = "https://uop.quark.cn/cas/ajax/getTokenForQrcodeLogin"
	quarkTicketURL     = "https://uop.quark.cn/cas/ajax/getServiceTicketByQrcodeToken"
	quarkQRPageURL     = "https://su.quark.cn/4_eMHBJ"
	quarkAccountURL    = "https://pan.quark.cn/account/info"
	quarkConfigURL     = "https://drive-pc.quark.cn/1/clouddrive/config"

	quarkStatusOK      = 2000000
	quarkStatusWaiting = 50004001
	quarkStatusExpired = 50004002
)

type quarkLoginResp struct {
	Status  int    `json:"status"`
	Message string `json:"message"`
	Data    struct {
		Members struct {
			Token         string `json:"token"`
			ServiceTicket string `json:"service_ticket"`
		} `json:"members"`
	} `json:"data"`
}

func quarkLoginRequest(c *gin.Context, client *resty.Client, u string, query map[string]string) (*quarkLoginResp, error) {
	var resp quarkLoginResp
	_, err := client.R().
		SetContext(c.Request.Context()).
		SetQueryParams(map[string]string{
			"client_id":  quarkLoginClientID,
			"v":          "1.2",
			"request_id": uuid.NewString(),
		}).
		SetQueryParams(query).
		ForceContentType("application/json").
		SetResult(&resp).
		SetError(&resp).
		Get(u)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

func QuarkLoginQRCode(c *gin.Context) {
	resp, err := quarkLoginRequest(c, base.NewRestyClient(), quarkTokenURL, nil)
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	token := resp.Data.Members.Token
	if resp.Status != quarkStatusOK || token == "" {
		common.ErrorStrResp(c, "failed to get quark qrcode: "+resp.Message, 500)
		return
	}
	content := quarkQRPageURL + "?" + url.Values{
		"token":        {token},
		"client_id":    {quarkLoginClientID},
		"ssb":          {"weblogin"},
		"uc_param_str": {""},
		"uc_biz_str":   {"S:custom|SHOWHEAD:0|SHOWHOME:0|SHOWNAVI:0"},
	}.Encode()
	png, err := qrcode.Encode(content, qrcode.Medium, 320)
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	common.SuccessResp(c, gin.H{
		"token": token,
		"qr":    "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
	})
}

func QuarkLoginStatus(c *gin.Context) {
	token := c.Query("token")
	if token == "" {
		common.ErrorStrResp(c, "token is required", 400)
		return
	}
	// A dedicated client keeps the cookie jar of one login isolated.
	client := base.NewRestyClient()
	resp, err := quarkLoginRequest(c, client, quarkTicketURL, map[string]string{"token": token})
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	switch resp.Status {
	case quarkStatusWaiting:
		common.SuccessResp(c, gin.H{"status": "waiting"})
	case quarkStatusExpired:
		common.SuccessResp(c, gin.H{"status": "expired"})
	case quarkStatusOK:
		cookie, err := quarkExchangeTicket(c, client, resp.Data.Members.ServiceTicket)
		if err != nil {
			common.ErrorResp(c, err, 500)
			return
		}
		common.SuccessResp(c, gin.H{"status": "success", "credential": cookie})
	default:
		common.ErrorStrResp(c, "quark login failed: "+resp.Message, 500)
	}
}

func quarkExchangeTicket(c *gin.Context, client *resty.Client, ticket string) (string, error) {
	_, err := client.R().
		SetContext(c.Request.Context()).
		SetQueryParams(map[string]string{"st": ticket, "lw": "scan"}).
		Get(quarkAccountURL)
	if err != nil {
		return "", err
	}
	// The drive API issues the __puus cookie.
	_, err = client.R().
		SetContext(c.Request.Context()).
		SetHeader("Referer", "https://pan.quark.cn").
		SetQueryParams(map[string]string{"pr": "ucpro", "fr": "pc"}).
		Get(quarkConfigURL)
	if err != nil {
		return "", err
	}
	return quarkCookieString(client.GetClient().Jar, quarkAccountURL, quarkConfigURL)
}

func quarkCookieString(jar http.CookieJar, urls ...string) (string, error) {
	var pairs []string
	seen := map[string]bool{}
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil {
			return "", err
		}
		for _, cookie := range jar.Cookies(u) {
			if !seen[cookie.Name] {
				seen[cookie.Name] = true
				pairs = append(pairs, cookie.Name+"="+cookie.Value)
			}
		}
	}
	if !seen["__pus"] {
		return "", errors.New("quark did not return a login cookie")
	}
	return strings.Join(pairs, "; "), nil
}
