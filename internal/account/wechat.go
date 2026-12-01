package account

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"
)

func wechatExchange(appID, appSecret string) func(context.Context, string) (string, error) {
	client := &http.Client{Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, code string) (string, error) {
		return exchangeCode(ctx, client, appID, appSecret, code)
	}
}

func exchangeCode(ctx context.Context, client *http.Client, appID, appSecret, code string) (string, error) {
	query := url.Values{"appid": {appID}, "secret": {appSecret}, "code": {code}, "grant_type": {"authorization_code"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.weixin.qq.com/sns/oauth2/access_token?"+query.Encode(), nil)
	if err != nil {
		return "", unavailable
	}
	resp, err := client.Do(req)
	// 传输错误可能包含完整 URL，其中包括应用密钥和授权码。
	if err != nil {
		return "", unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", unavailable
	}
	var result struct {
		OpenID      string `json:"openid"`
		AccessToken string `json:"access_token"`
		ErrCode     int    `json:"errcode"`
	}
	const limit = 16 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, &result) != nil {
		return "", unavailable
	}
	switch result.ErrCode {
	case 40029, 40163, 42003:
		return "", invalidCredential
	case 0:
		if identifier.MatchString(result.OpenID) && result.AccessToken != "" {
			return result.OpenID, nil
		}
	}
	return "", unavailable
}
