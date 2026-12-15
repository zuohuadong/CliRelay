package xai

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestXAIDeviceCodeFlowRoundTrip(t *testing.T) {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"grok@example.com","sub":"user_123"}`))
	idToken := "eyJhbGciOiJub25lIn0." + claims + ".sig"
	deviceEndpoint := Issuer + "/oauth/device"
	tokenEndpoint := Issuer + "/oauth/token"
	verifyEndpoint := Issuer + "/activate"
	var polls int32

	auth := NewXAIAuth(nil)
	auth.SetMinPollInterval(2 * time.Millisecond)
	auth.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case DiscoveryURL:
				body := `{"device_authorization_endpoint":"` + deviceEndpoint + `","token_endpoint":"` + tokenEndpoint + `"}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			case deviceEndpoint:
				body := `{"device_code":"dc-1","user_code":"ABCD-1234","verification_uri":"` + verifyEndpoint + `","verification_uri_complete":"` + verifyEndpoint + `?user_code=ABCD-1234","expires_in":600,"interval":0}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			case tokenEndpoint:
				n := atomic.AddInt32(&polls, 1)
				if n == 1 {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(`{"error":"authorization_pending"}`)),
					}, nil
				}
				body := `{"access_token":"xai-at-1","refresh_token":"xai-rt-1","id_token":"` + idToken + `","token_type":"Bearer","expires_in":3600}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			default:
				t.Fatalf("unexpected request URL: %s", req.URL.String())
				return nil, nil
			}
		}),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	dc, err := auth.StartDeviceFlow(ctx)
	if err != nil {
		t.Fatalf("StartDeviceFlow error: %v", err)
	}
	if dc.UserCode != "ABCD-1234" || dc.TokenEndpoint != tokenEndpoint {
		t.Fatalf("unexpected device code response: %+v", dc)
	}
	bundle, err := auth.WaitForAuthorization(ctx, dc)
	if err != nil {
		t.Fatalf("WaitForAuthorization error: %v", err)
	}
	if bundle.TokenData.AccessToken != "xai-at-1" || bundle.TokenData.Email != "grok@example.com" {
		t.Fatalf("unexpected token bundle: %+v", bundle.TokenData)
	}
}
